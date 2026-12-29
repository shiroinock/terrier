package xsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/xapi"
	"github.com/shiroinock/terrier/cli/internal/xgone"
	"github.com/shiroinock/terrier/cli/internal/xpost"
)

// The monthly rescan looks at whether the posts it took in are still on X. It is slow on purpose: it
// has a budget of its own per day, remembers where it is, and goes on the next day. It takes anything
// away only at the end, only for posts that X named as not found, and not at all when that is a lot
// of posts at once. A post that X names as not readable (protected, or its owner is suspended) loses
// nothing: it gets a mark (x.state: unreadable), a person looks at the list and purges what they choose,
// and the mark goes when the post can be read again. Marks do not count towards the limit.
const (
	rescanEvery = 28 * 24 * time.Hour // a rescan is started at most this often
	// a post asked about by id is not the user's own, and X counts it five times what one of the user's own costs
	lookupCost = 5
	// X gives only the newest few hundred bookmarks: a walk that came to this many is taken to have been cut short
	bookmarkReachDefault = 700
	rescanStale          = 14 * 24 * time.Hour // the lookups are asked again when none was made for this long
	// a big library takes weeks to ask about at the budget of every day (a post asked about costs 5), so the lookups
	// are stale by the day of the last one, and a lookup that has gone on this long altogether is started again
	rescanLookupSpan = 60 * 24 * time.Hour
	// reading the bookmarks goes on over days (it has a budget of its own), so it is given longer: a walk
	// that has not come to its end in a month is started again
	rescanWalkStale = 30 * 24 * time.Hour

	// Many "gone" at once says more about the answer than about the posts: nothing is removed. The
	// limit is a tenth of the items looked at, at least minGone and at most maxGone; a person who has
	// seen the list (--dry-run) can raise it for one run (--max-gone).
	goneShare = 10
	minGone   = 3
	maxGone   = 50
)

// Phases of a rescan.
const (
	phaseWalk   = "walk"   // reading the bookmarks, to see which posts are still bookmarked
	phaseLookup = "lookup" // asking for the posts that were not among them
	phaseReady  = "ready"  // everything is known; what is to be done is not done yet
	phaseHeld   = "held"   // too many posts were gone at once: nothing was removed
)

// RescanState is where a rescan stands. It is kept in the state of the library on this Mac.
type RescanState struct {
	Started    string   `json:"started"`
	LookupAt   string   `json:"lookup_at,omitempty"`   // when the last of the posts was asked about (when the list was made, before any)
	LookupFrom string   `json:"lookup_from,omitempty"` // when the list of posts to ask about was made
	Phase      string   `json:"phase"`
	WalkToken  string   `json:"walk_token,omitempty"`
	Seen       []string `json:"seen,omitempty"`       // posts met while reading the bookmarks
	Cands      []string `json:"cands,omitempty"`      // posts that were not met: they are asked for
	Cursor     int      `json:"cursor,omitempty"`     // how many of Cands are answered
	Exists     []string `json:"exists,omitempty"`     // answered: still on X
	Gone       []string `json:"gone,omitempty"`       // answered: not found
	Unreadable []string `json:"unreadable,omitempty"` // answered: not readable (protected, suspended): marked, not removed
	Eligible   int      `json:"eligible,omitempty"`   // items that were looked at (what the limit is a share of)
}

// RescanOptions of Rescan.
type RescanOptions struct {
	Options
	Force   bool // start even when the last rescan was less than four weeks ago
	MaxGone int  // raise the limit of posts that may be removed at once (0: the usual limit)
}

// RescanResult of Rescan.
type RescanResult struct {
	Locked, Disabled, NotDue bool
	Phase                    string // where it stands at the end ("" when it is done or was not started)
	Pages, Looked            int
	Exists, Gone, Unreadable int // answered: still on X, not found, not readable
	Marked                   int // posts whose x.state was set ("removed" or "active")
	Flagged                  int // posts that got the mark "unreadable" (nothing of them was taken away)
	FlaggedTotal             int // posts that carry the mark when the run is over (or would, in a dry run)
	Removed                  int // items whose content of X was taken away (the copies in conflicts/ among them)
	Copies                   int // of those, copies in conflicts/
	Failed                   int // items that could not be written this time (they are tried at the next run)
	Held                     bool
	HeldAgain                bool // it was held already: the person was told then
	StaleHeld                bool // and its answers are too old to be used: only --force goes on
	Limit                    int
	Stopped                  string
	Warnings                 []string
	Plan                     []string // what a dry run would do, or what is held
	Next                     time.Time
}

// warn adds a warning once.
func (r *RescanResult) warn(w string) {
	for _, x := range r.Warnings {
		if x == w {
			return
		}
	}
	r.Warnings = append(r.Warnings, w)
}

func (o *Options) rescanKeysToday(st *State) map[string]bool {
	day := o.now().UTC().Format("2006-01-02")
	if st.RescanDay != day {
		st.RescanDay, st.RescanKeys = day, nil
	}
	m := map[string]bool{}
	for _, k := range st.RescanKeys {
		m[k] = true
	}
	return m
}

type rescanner struct {
	o     *RescanOptions
	cfg   Config
	st    *State
	rs    *RescanState
	res   *RescanResult
	sess  *session
	keys  map[string]bool
	per   int
	walks int // restarts of the walk in this run (an expired place is restarted once)
}

func (r *rescanner) remaining() int { return r.cfg.RescanBudget - len(r.keys) }

func (r *rescanner) persist() error {
	r.st.RescanKeys = r.st.RescanKeys[:0]
	for k := range r.keys {
		r.st.RescanKeys = append(r.st.RescanKeys, k)
	}
	r.st.Rescan = r.rs
	return saveState(r.o.StateDir, r.o.Root, *r.st)
}

// Rescan goes on with the monthly rescan, or starts one when it is due.
func Rescan(ctx context.Context, ro RescanOptions) (*RescanResult, error) {
	o := ro.Options
	if ro.Force && o.DryRun {
		return nil, errors.New("--force は前の見回りを捨てて始め直す。--dry-run と一緒には使えない")
	}
	if o.Client == nil || o.Store == nil {
		return nil, errors.New("xsync: Client と Store が要る")
	}
	if st, err := os.Stat(o.Root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("置き場 %s が開けない(iCloud がまだ無い・パスの打ち間違い?)。作らずに止める", o.Root)
	}
	if ro.MaxGone < 0 {
		return nil, errors.New("--max-gone は 0 以上")
	}
	cfg, warn, err := LoadConfig(o.Root)
	if err != nil {
		return nil, err
	}
	res := &RescanResult{Warnings: warn}
	if !cfg.On() {
		res.Disabled = true
		return res, nil
	}
	unlock, err := lockWait(ctx, o.CacheDir, o.LockWait, func() {
		if o.LockWait > 0 {
			o.logf("ingest か別の書き込みが動いている。終わるのを待つ(最長 %d 分)", int(o.LockWait.Minutes()))
		}
	})
	if errors.Is(err, errLockBusy) {
		res.Locked = true
		return res, nil
	}
	if err != nil {
		return nil, err
	}
	defer unlock()
	now := o.now()
	st, err := loadState(o.StateDir, o.Root)
	if err != nil {
		return nil, err
	}
	if st.UserID == "" {
		return nil, errors.New("X にログインしていない。terrier x login を流す")
	}
	if at, perr := time.Parse(time.RFC3339, st.LastRescan); st.Rescan == nil && perr == nil && now.Sub(at) < rescanEvery && !ro.Force {
		res.NotDue, res.Next = true, at.Add(rescanEvery) // nothing is due: an expired login is not told every day for it
		return res, nil
	}
	rs := st.Rescan
	if rs != nil {
		switch {
		case ro.Force:
			o.logf("--force: 前の見回りは使わずに最初からやり直す")
			rs = nil
		case rs.Phase == phaseHeld:
			// a held rescan waits for a person: it is not started over by itself
		case rs.Phase == phaseWalk:
			if at, perr := time.Parse(time.RFC3339, rs.Started); perr != nil || now.Sub(at) > rescanWalkStale {
				o.logf("前の見回りは古すぎる(%d 日より前に始めた)ので、使わずに最初からやり直す", int(rescanWalkStale.Hours()/24))
				rs = nil
			}
		default:
			at, perr := time.Parse(time.RFC3339, rs.LookupAt)
			from, ferr := time.Parse(time.RFC3339, rs.LookupFrom)
			if ferr != nil {
				from = at // a state from before the day of the start was kept
			}
			if perr != nil || now.Sub(at) > rescanStale || now.Sub(from) > rescanLookupSpan {
				o.logf("前の見回りの答えは古すぎる(最後に聞いてから %d 日・聞き始めてから %d 日より前)ので、使わずに最初からやり直す", int(rescanStale.Hours()/24), int(rescanLookupSpan.Hours()/24))
				rs = nil
			}
		}
	}
	if st.LoginRequired && (rs == nil || rs.Phase == phaseWalk || rs.Phase == phaseLookup) { // what is known is finished without X
		res.Stopped = StopLoginRequired
		return res, nil
	}
	if rs == nil {
		if at, perr := time.Parse(time.RFC3339, st.LastRescan); perr == nil && now.Sub(at) < rescanEvery && !ro.Force {
			res.NotDue, res.Next = true, at.Add(rescanEvery)
			return res, nil
		}
		rs = &RescanState{Started: stamp(now), Phase: phaseWalk}
	}
	r := &rescanner{o: &ro, cfg: cfg, st: &st, rs: rs, res: res, per: 1}
	r.keys = o.rescanKeysToday(&st)
	if rs.Phase == phaseWalk || rs.Phase == phaseLookup {
		r.sess, err = openSession(o.Client, o.Store, st.UserID, o.now)
		if err != nil {
			return res, r.stop(ctx, err)
		}
		if err := r.read(ctx); err != nil {
			_ = r.persist()
			return res, err
		}
	}
	if r.rs != nil && (r.rs.Phase == phaseReady || r.rs.Phase == phaseHeld) {
		if err := r.finish(ctx, now); err != nil {
			_ = r.persist()
			return res, err
		}
	}
	if err := r.persist(); err != nil {
		return res, err
	}
	if r.rs != nil {
		res.Phase = r.rs.Phase
	}
	if !o.DryRun {
		total, _ := loadSeenCount(o.Root)
		ms := ManifestStatus{Connected: true, LoginRequired: st.LoginRequired, LastRun: st.LastRun, Created: st.LastCreated, Merged: st.LastMerged,
			Used: st.Used(), Budget: cfg.DailyBudget, BackfillDone: st.BackfillDone, Total: total, LastError: st.LastError, LastErrorAt: st.LastErrorAt,
			LastRescan: st.LastRescan, RescanHeld: heldPosts(st)}
		if merr := index.WriteXStatus(o.Root, ms); merr != nil {
			o.logf("manifest に書けない: %v", merr)
		}
	}
	telemetry.Logger().InfoContext(ctx, "x rescan finished", "pages", res.Pages, "looked", res.Looked, "exists", res.Exists, "gone", res.Gone,
		"marked", res.Marked, "flagged", res.Flagged, "unreadable", res.Unreadable, "removed", res.Removed, "held", res.Held, "stopped", res.Stopped)
	return res, nil
}

// stop records why the run pauses, as Sync does.
func (r *rescanner) stop(ctx context.Context, err error) error {
	var xe *xapi.Error
	switch {
	case ctx.Err() != nil:
		r.res.Stopped = StopError
		return ctx.Err()
	case errors.Is(err, errLoginRequired) || (errors.As(err, &xe) && xe.Rejected()):
		r.res.Stopped = StopLoginRequired
		r.st.LoginRequired = true
		if r.o.Notify != nil {
			r.o.Notify("X のログインが切れた。terrier x login をやり直してください")
		}
		return r.saveStateOnly()
	case errors.As(err, &xe) && xe.Billing():
		r.res.Stopped = StopCredits
		return nil
	case errors.As(err, &xe) && xe.RateLimited():
		r.res.Stopped = StopRateLimited
		return nil
	}
	r.res.Stopped = StopError
	r.o.logf("X の読み込みを止めた: %v", err)
	return nil
}

func (r *rescanner) saveStateOnly() error { return saveState(r.o.StateDir, r.o.Root, *r.st) }

func (r *rescanner) call(ctx context.Context, f func(access string) ([]byte, error)) ([]byte, error) {
	access, err := r.sess.Access(ctx)
	if err != nil {
		return nil, err
	}
	b, err := f(access)
	var xe *xapi.Error
	if errors.As(err, &xe) && xe.Status == 401 && !r.sess.refreshed {
		if access, err = r.sess.refresh(ctx); err != nil {
			return nil, err
		}
		b, err = f(access)
	}
	if errors.As(err, &xe) && xe.Status == 401 {
		return nil, fmt.Errorf("%w: %v", errLoginRequired, err)
	}
	return b, err
}

func (r *rescanner) count(keys []string) {
	for _, k := range keys {
		r.keys[k] = true
	}
}

// read goes on with the bookmarks and then the lookups, while the day's budget of the rescan lasts.
func (r *rescanner) read(ctx context.Context) error {
	if r.rs.Phase == phaseWalk {
		if err := r.walk(ctx); err != nil || r.res.Stopped != "" || r.rs.Phase == phaseWalk {
			return err
		}
	}
	if r.rs.Phase == phaseLookup {
		return r.lookup(ctx)
	}
	return nil
}

func (r *rescanner) walk(ctx context.Context) error {
	uid := r.st.UserID
	for p := 0; p < 100; p++ {
		size := min(xapi.MaxLookup, r.remaining()/r.per)
		if size < 1 {
			r.res.Stopped = StopBudget
			return nil
		}
		b, err := r.call(ctx, func(a string) ([]byte, error) { return r.sess.client.BookmarkIDs(ctx, a, uid, size, r.rs.WalkToken) })
		var xe *xapi.Error
		if errors.As(err, &xe) && xe.BadPageToken() && r.rs.WalkToken != "" && r.walks < 1 {
			r.walks++
			r.o.logf("続きの印が古い。新しい方から読み直す")
			r.rs.WalkToken, r.rs.Seen = "", nil
			continue
		}
		if err != nil {
			return r.stop(ctx, err)
		}
		resp, err := xpost.Parse(b)
		if err != nil {
			// X answered, so it counted the page: what was asked for, at what a post cost, is counted here
			for i := 0; i < size*r.per; i++ {
				r.keys[fmt.Sprintf("~%d/%d", len(r.keys), i)] = true
			}
			return r.stop(ctx, err)
		}
		r.res.Pages++
		ks := resourceKeys(resp)
		if n := len(resp.Data); n > 0 {
			if per := (len(ks) + n - 1) / n; per > r.per {
				r.per = per
			}
		}
		r.count(ks)
		for _, t := range resp.Data {
			r.rs.Seen = append(r.rs.Seen, t.ID)
		}
		r.rs.WalkToken = resp.Meta.NextToken
		if r.rs.WalkToken == "" {
			if err := r.startLookup(); err != nil {
				return err
			}
			return r.persist()
		}
		if err := r.persist(); err != nil {
			return err
		}
	}
	return nil
}

// startLookup makes the list of posts to ask about: the items whose post was not among the bookmarks.
func (r *rescanner) startLookup() error {
	items, unreadable, err := xgone.Scan(r.o.Root)
	if err != nil {
		return err
	}
	if unreadable > 0 {
		r.res.warn(fmt.Sprintf("読めないファイルが %d 件ある。その中の X の資料は見回れない", unreadable))
	}
	seen := map[string]bool{}
	for _, id := range r.rs.Seen {
		seen[id] = true
	}
	cand := map[string]bool{}
	r.rs.Eligible = 0
	for _, it := range items {
		if it.PostID == "" || (it.State != "" && it.State != "active" && it.State != "removed" && it.State != xgone.StateUnreadable) {
			continue
		}
		if !validPostID(it.PostID) {
			r.res.warn("x.id が数字でない資料がある。見回りの対象にしない")
			continue
		}
		r.rs.Eligible++
		if !seen[it.PostID] {
			cand[it.PostID] = true
		}
	}
	// a copy in conflicts/ may turn up after the item itself was cleared (another Mac that had not synced yet): its post is asked about
	// as long as the copy still holds the text, though it is not counted among the items the limit is a share of
	copies, cbad, cerr := xgone.ScanCopies(r.o.Root)
	if cerr != nil {
		return cerr
	}
	if cbad > 0 {
		r.res.warn(fmt.Sprintf("conflicts/ に読めないファイルが %d 件ある。その中の X の資料は見回れない", cbad))
	}
	for _, c := range copies {
		if validPostID(c.PostID) && (c.State == "" || c.State == "active" || c.State == "removed" || c.State == xgone.StateUnreadable) && !seen[c.PostID] {
			cand[c.PostID] = true
		}
	}
	r.rs.Cands = r.rs.Cands[:0]
	for id := range cand {
		r.rs.Cands = append(r.rs.Cands, id)
	}
	sort.Strings(r.rs.Cands)
	r.rs.Cursor, r.rs.Exists, r.rs.Gone, r.rs.Unreadable = 0, nil, nil, nil
	r.rs.LookupAt = stamp(r.o.now())
	r.rs.LookupFrom = r.rs.LookupAt
	r.rs.Phase = phaseLookup
	return nil
}

func (r *rescanner) lookup(ctx context.Context) error {
	rs := r.rs
	for rs.Cursor < len(rs.Cands) {
		n := min(xapi.MaxLookup, len(rs.Cands)-rs.Cursor, r.remaining()/lookupCost)
		if n < 1 {
			r.res.Stopped = StopBudget
			return nil
		}
		ids := rs.Cands[rs.Cursor : rs.Cursor+n]
		b, err := r.call(ctx, func(a string) ([]byte, error) { return r.sess.client.Lookup(ctx, a, ids) })
		if err != nil {
			return r.stop(ctx, err)
		}
		resp, err := xpost.Parse(b)
		if err != nil {
			for i := 0; i < n*lookupCost; i++ {
				r.keys[fmt.Sprintf("~%d/%d", len(r.keys), i)] = true
			}
			return r.stop(ctx, err)
		}
		// a post asked about by id is not the user's own: X counts it at lookupCost (what is gone is counted too, to be safe)
		for _, id := range ids {
			for i := 0; i < lookupCost; i++ {
				r.keys[fmt.Sprintf("lookup:%s/%d", id, i)] = true
			}
		}
		v := xpost.Verdicts(resp, ids)
		for _, id := range ids {
			switch v[id] {
			case xpost.Exists:
				rs.Exists = append(rs.Exists, id)
			case xpost.Gone:
				rs.Gone = append(rs.Gone, id)
			case xpost.Unreadable:
				rs.Unreadable = append(rs.Unreadable, id)
			}
		}
		rs.Cursor += n
		rs.LookupAt = stamp(r.o.now())
		r.res.Looked += n
		if err := r.persist(); err != nil {
			return err
		}
	}
	rs.Phase = phaseReady
	return r.persist()
}

func validPostID(id string) bool {
	return id != "" && len(id) <= 20 && strings.Trim(id, "0123456789") == ""
}

// bookmarkReach is a variable for the tests.
var bookmarkReach = bookmarkReachDefault

// limit is how many posts that are gone may be removed in one run.
func (r *rescanner) limit() int {
	if r.o.MaxGone > 0 {
		return r.o.MaxGone
	}
	return min(maxGone, max(minGone, r.rs.Eligible*goneShare/100))
}

// finish does what the rescan learned (or says what it would do, or why it holds it back).
func (r *rescanner) finish(ctx context.Context, now time.Time) error {
	o, rs, res := &r.o.Options, r.rs, r.res
	res.Exists, res.Gone, res.Unreadable = len(rs.Exists), len(rs.Gone), len(rs.Unreadable)
	if at, perr := time.Parse(time.RFC3339, rs.LookupAt); rs.Phase == phaseHeld && (perr != nil || now.Sub(at) > rescanStale) {
		res.Held, res.HeldAgain, res.StaleHeld = true, true, true
		res.Limit = r.limit()
		res.warn(fmt.Sprintf("止めた見回りの答えが古い(%d 日より前)ので、何も消さない。--force で最初から聞き直す", int(rescanStale.Hours()/24)))
		return nil
	}
	items, unreadable, err := xgone.Scan(o.Root)
	if err != nil {
		return err
	}
	if unreadable > 0 {
		res.warn(fmt.Sprintf("読めないファイルが %d 件ある。その中の X の資料は見回れない", unreadable))
	}
	started, _ := time.Parse(time.RFC3339, rs.Started)
	seen, exists, gone, notReadable := set(rs.Seen), set(rs.Exists), set(rs.Gone), set(rs.Unreadable)
	// "not a bookmark any more" is said only when the walk can be trusted to have reached them all: X may answer with an empty
	// list, and it gives only the newest bookmarks (a few hundred), so a long list is cut short and what is beyond is not "removed"
	trust := len(rs.Seen) > 0 && len(rs.Seen) < bookmarkReach
	if len(rs.Seen) == 0 && rs.Eligible > 0 {
		res.warn("ブックマークが 1 件も返らなかったので、「ブックマークから外れた」印は付けない")
	} else if len(rs.Seen) >= bookmarkReach {
		res.warn("ブックマークが多く、X が返す範囲(新しい方から数百件)で足りないかもしれないので、「ブックマークから外れた」印は付けない")
	}
	type act struct {
		it      xgone.Item
		kind    string // "gone", "unreadable", "readable", "removed", "active"
		effects xgone.Effects
	}
	var acts []act
	for _, it := range items {
		st := it.State
		if st == "" {
			st = "active"
		}
		switch {
		case gone[it.PostID] && (st == "active" || st == "removed" || st == xgone.StateUnreadable):
			// not found: this is the one answer that takes anything away (an item that was only marked unreadable goes too)
			acts = append(acts, act{it: it, kind: "gone"})
		case notReadable[it.PostID] && (st == "active" || st == "removed"):
			// not readable: nothing is taken away, the item only says so
			acts = append(acts, act{it: it, kind: "unreadable"})
		case st == xgone.StateUnreadable && (seen[it.PostID] || exists[it.PostID]):
			acts = append(acts, act{it: it, kind: "readable"}) // it can be read again: the mark goes
		case st == "removed" && seen[it.PostID]:
			acts = append(acts, act{it: it, kind: "active"})
		case st == "active" && trust && exists[it.PostID] && (it.Bookmarked || it.Source == "api") && !it.Created.IsZero() && it.Created.Before(started):
			// an item made after the rescan began (the sync goes on meanwhile) was not among the bookmarks read at its start:
			// that says nothing about it
			acts = append(acts, act{it: it, kind: "removed"})
		}
	}
	// the other versions of an item that could not be merged (conflicts/) hold the same text
	copies, cbad, cerr := xgone.ScanCopies(o.Root)
	if cerr != nil {
		return cerr
	}
	if cbad > 0 {
		res.warn(fmt.Sprintf("conflicts/ に読めないファイルが %d 件ある。その中の X の資料は見回れない", cbad))
	}
	var goneCopies []xgone.Item
	for _, c := range copies {
		if gone[c.PostID] {
			goneCopies = append(goneCopies, c)
		}
	}
	// the copies carry the mark too: when a person takes the copy's version, the mark is not lost with the other one
	type copyMark struct {
		c    xgone.Item
		to   string
		from []string
	}
	var copyMarks []copyMark
	for _, c := range copies {
		st := c.State
		if st == "" {
			st = "active"
		}
		switch {
		case gone[c.PostID]:
		case notReadable[c.PostID] && (st == "active" || st == "removed"):
			copyMarks = append(copyMarks, copyMark{c, xgone.StateUnreadable, []string{"active", "removed"}})
		case st == xgone.StateUnreadable && (seen[c.PostID] || exists[c.PostID]):
			copyMarks = append(copyMarks, copyMark{c, "active", []string{xgone.StateUnreadable}})
		}
	}
	goneHere := map[string]bool{} // the posts that would go, the copies in conflicts/ among them
	for _, a := range acts {
		if a.kind == "gone" {
			goneHere[a.it.PostID] = true
		}
	}
	for _, c := range goneCopies {
		goneHere[c.PostID] = true
	}
	nGone := len(goneHere)
	res.Limit = r.limit()
	wasHeld := rs.Phase == phaseHeld // a held rescan is looked at every day: it tells the person once
	// a held rescan goes on only when the person says so (--max-gone): purging one of the posts by hand lowers the count,
	// but does not say "yes, remove the others"
	stillHeld := wasHeld && nGone > 0 && r.o.MaxGone == 0 && !o.DryRun
	over := nGone > res.Limit || stillHeld
	if over {
		res.Held, res.HeldAgain = true, wasHeld
		if !o.DryRun {
			rs.Phase = phaseHeld
			rs.Gone = rs.Gone[:0:0] // what waits for the person is what is left to remove (some may have been purged by hand)
			for id := range goneHere {
				rs.Gone = append(rs.Gone, id)
			}
			sort.Strings(rs.Gone)
		}
		if stillHeld && nGone <= res.Limit {
			res.Warnings = append(res.Warnings, fmt.Sprintf("止めたままの見回りがある(消す対象はあと %d 件)。何も消さない。terrier x rescan --dry-run で対象を見て、よければ --max-gone %d を付けて流し直す(捨てるなら --force)", nGone, nGone))
		} else if o.DryRun {
			res.Warnings = append(res.Warnings, fmt.Sprintf("X が「見つからない」(消された)と答えた投稿が %d 件あり、一度に消してよい数(%d 件)を超えている。このまま流すと何も消さずに止まる。対象を見て、よければ --max-gone %d を付けて流す", nGone, res.Limit, nGone))
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf("X が「見つからない」(消された)と答えた投稿が %d 件あり、一度に消してよい数(%d 件)を超えたので、何も消さずに止めた。terrier x rescan --dry-run で対象を見て、よければ --max-gone %d を付けて流し直す", nGone, res.Limit, nGone))
		}
		if !o.DryRun && !wasHeld && o.Notify != nil {
			o.Notify("X の見回りで、消えた投稿が多すぎたので何も消さずに止めた。terrier x rescan --dry-run で確かめてください")
		}
	}
	kinds := map[string]string{}
	for _, a := range acts {
		kinds[a.it.Path] = a.kind
	}
	res.FlaggedTotal = r.flaggedAfter(items, kinds, over)
	if o.DryRun && wasHeld && !over && nGone > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("止めた見回りが残っている。このまま(--max-gone 無しで)流しても何も消さない。上の一覧でよければ --max-gone %d を付けて流す", nGone))
	}
	if o.DryRun || over {
		for _, a := range acts {
			switch a.kind {
			case "gone":
				a.effects = describeEffects(a.it.Path)
				res.Plan = append(res.Plan, fmt.Sprintf("消す: 資料 %s(投稿 %s): %s", a.it.ID, a.it.PostID, a.effects))
			case "unreadable":
				res.Plan = append(res.Plan, fmt.Sprintf("読めない印: 資料 %s(投稿 %s): X が「読めない」(Authorization Error)と答えた。本文・画像・メモはそのまま残し、x.state: unreadable の印だけ付ける(消すなら terrier x purge %s)", a.it.ID, a.it.PostID, a.it.PostID))
			case "readable":
				res.Plan = append(res.Plan, fmt.Sprintf("印を外す: 資料 %s(投稿 %s): また読める(x.state: active)", a.it.ID, a.it.PostID))
			case "removed":
				res.Plan = append(res.Plan, fmt.Sprintf("印だけ: 資料 %s(投稿 %s): ブックマークから外れている(x.state: removed)。本文はそのまま", a.it.ID, a.it.PostID))
			case "active":
				res.Plan = append(res.Plan, fmt.Sprintf("印だけ: 資料 %s(投稿 %s): またブックマークされている(x.state: active)", a.it.ID, a.it.PostID))
			}
		}
		for _, m := range copyMarks {
			rel, _ := filepath.Rel(o.Root, m.c.Path)
			what := "読めない印"
			if m.to == "active" {
				what = "印を外す"
			}
			res.Plan = append(res.Plan, fmt.Sprintf("%s: 衝突コピー %s(投稿 %s): x.state: %s の印だけ。本文はそのまま", what, filepath.ToSlash(rel), m.c.PostID, m.to))
		}
		for _, c := range goneCopies {
			rel, _ := filepath.Rel(o.Root, c.Path)
			res.Plan = append(res.Plan, fmt.Sprintf("消す: 衝突コピー %s(投稿 %s): %s", filepath.ToSlash(rel), c.PostID, describeEffects(c.Path)))
		}
		sort.Strings(res.Plan)
		return nil
	}
	// the work: under the lock this run already holds
	var failed []string
	cleared := map[string]bool{} // the items without content: now, or since an earlier run
	for _, it := range items {
		cleared[it.ID] = it.State == "unavailable"
	}
	for _, a := range acts {
		var changed bool
		var werr error
		switch a.kind {
		case "gone":
			var rr xgone.Result
			if _, werr = dropPictures(o.PicturesDir, a.it.ID); werr == nil {
				rr, werr = xgone.ApplyFile(a.it.Path, a.it.PostID, xgone.Unavailable, now, "active", "removed", xgone.StateUnreadable)
			}
			changed = rr.Changed
			cleared[a.it.ID] = werr == nil
			if changed {
				res.Removed++
			}
		case "unreadable":
			changed, werr = xgone.Mark(a.it.Path, a.it.PostID, []string{"active", "removed"}, xgone.StateUnreadable, now)
			if changed && werr == nil {
				res.Flagged++
			}
		case "readable":
			changed, werr = xgone.Mark(a.it.Path, a.it.PostID, []string{xgone.StateUnreadable}, "active", now)
			if changed {
				res.Marked++
			}
		case "removed":
			changed, werr = xgone.Mark(a.it.Path, a.it.PostID, []string{"active"}, "removed", now)
			if changed {
				res.Marked++
			}
		case "active":
			changed, werr = xgone.Mark(a.it.Path, a.it.PostID, []string{"removed"}, "active", now)
			if changed {
				res.Marked++
			}
		}
		if werr != nil {
			res.Failed++
			if a.kind == "gone" {
				failed = append(failed, a.it.PostID)
			}
			o.logf("資料 %s を書けなかった(次の回にやり直す): %v", a.it.ID, werr)
			continue
		}
	}
	for _, c := range goneCopies {
		var rr xgone.Result
		_, werr := dropPictures(o.PicturesDir, c.ID)
		if werr == nil {
			rr, werr = xgone.ApplyFile(c.Path, c.PostID, xgone.Unavailable, now)
		}
		switch {
		case werr != nil:
			res.Failed++
			failed = append(failed, c.PostID)
			o.logf("衝突コピー %s を書けなかった(次の回にやり直す): %v", c.ID, werr)
		case rr.Changed:
			res.Removed++
			res.Copies++
		}
	}
	for _, m := range copyMarks {
		if _, werr := xgone.Mark(m.c.Path, m.c.PostID, m.from, m.to, now); werr != nil {
			res.Failed++
			o.logf("衝突コピー %s に印を付けられなかった(次の見回りでやり直す): %v", m.c.ID, werr)
		}
	}
	if res.Removed+res.Marked+res.Flagged > 0 {
		if _, ierr := index.Build(index.Options{Root: o.Root, StateDir: o.StateDir}); ierr != nil {
			o.logf("索引を作れない: %v", ierr)
			r.st.IndexPending = true
		}
	}
	for id, ok := range cleared {
		if !ok {
			continue
		}
		if _, perr := dropPictures(o.PicturesDir, id); perr != nil {
			o.logf("資料 %s: %v(次の見回りでやり直す)", id, perr)
		}
	}
	if len(failed) > 0 {
		rs.Gone, rs.Phase = failed, phaseReady // only what is left
		return nil
	}
	if res.Failed > 0 { // marks that failed are not worth holding a month for: the next rescan sees them again
		o.logf("印を付けられなかった資料が %d 件ある。次の見回りで見直す", res.Failed)
	}
	r.st.LastRescan = stamp(now)
	r.rs = nil // done: nothing is kept but the day
	return nil
}

func set(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// describeEffects reads the item and says what taking its content away would do.
func describeEffects(path string) xgone.Effects {
	b, err := os.ReadFile(path)
	if err != nil {
		return xgone.Effects{}
	}
	return xgone.EffectsFromBytes(b, xgone.Unavailable)
}

// heldPosts is how many gone posts a held rescan is waiting for a person about.
func heldPosts(st State) int {
	if st.Rescan != nil && st.Rescan.Phase == phaseHeld {
		return len(st.Rescan.Gone)
	}
	return 0
}

// flaggedAfter is how many items carry the mark "unreadable" when the run is over: the marks that are there now, and what
// the acts change (nothing when the run holds back).
func (r *rescanner) flaggedAfter(items []xgone.Item, kinds map[string]string, held bool) int {
	n := 0
	for _, it := range items {
		marked := it.State == xgone.StateUnreadable
		if k, ok := kinds[it.Path]; ok && !held {
			marked = k == "unreadable" || (marked && k != "gone" && k != "readable")
		}
		if marked {
			n++
		}
	}
	return n
}
