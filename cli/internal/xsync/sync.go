package xsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/xapi"
	"github.com/shiroinock/terrier/cli/internal/xpost"
	"github.com/shiroinock/terrier/cli/internal/xseen"
	"github.com/shiroinock/terrier/cli/internal/xtoken"
)

// Options of Sync, Status and Logout.
type Options struct {
	Root, StateDir, CacheDir string
	PicturesDir              string       // where the Mac app keeps its copies of the pictures; "" when there is none
	Client                   *xapi.Client // the addresses; the client id comes from the stored login
	Store                    xtoken.Store
	Now                      func() time.Time
	Log                      io.Writer
	// Notify is told (once) when the login has run out. It gets a fixed text.
	Notify          func(text string)
	DryRun          bool
	BackfillOnly    bool
	PublishInterval time.Duration // an index is not published more often than this (5 minutes)
	LockWait        time.Duration // how long to wait for ingest (or another writer) to let go of the lock; 0 does not wait
}

func (o *Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *Options) logf(format string, a ...any) {
	if o.Log != nil {
		fmt.Fprintf(o.Log, format+"\n", a...)
	}
}

// Why a run stopped before it was done.
const (
	StopBudget        = "budget"         // the day's resources are used up
	StopRateLimited   = "rate_limited"   // X says too many requests
	StopCredits       = "credits"        // no credit left, or the spending limit is reached
	StopLoginRequired = "login_required" // the login ran out
	StopError         = "error"          // anything else (no network, a failure of X)
)

// Result of Sync.
type Result struct {
	Locked, Disabled bool
	Created, Merged  int
	Known            int // posts already taken in
	Failed           int // posts that could not be written
	Pages            int
	Counted          int // resources counted by this run
	Used, Budget     int // resources of today so far, and the limit
	BackfillDone     bool
	Stopped          string
	Warnings         []string
	Plan             []string // what a dry run would do
}

const (
	maxReserve     = 40 // resources kept back from the backfill, for the incremental reads
	perPost        = 3  // resources a bookmark costs at first guess: the post, its author, the quoted post or a picture
	maxIncremental = 10 // pages of one incremental read
	maxBackfill    = 50 // pages of old bookmarks in one run
)

// Sync reads the new bookmarks, then goes on with the old ones while the day's budget lasts.
func Sync(ctx context.Context, o Options) (*Result, error) {
	if o.PublishInterval <= 0 {
		o.PublishInterval = 5 * time.Minute
	}
	if o.Client == nil || o.Store == nil {
		return nil, errors.New("xsync: Client と Store が要る")
	}
	if st, err := os.Stat(o.Root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("置き場 %s が開けない(iCloud がまだ無い・パスの打ち間違い?)。作らずに止める", o.Root)
	}
	cfg, warn, configErr := LoadConfig(o.Root)
	res := &Result{Warnings: warn, Budget: cfg.DailyBudget}
	if configErr == nil && !cfg.On() {
		res.Disabled = true
		return res, nil
	}
	if !o.DryRun {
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
	}
	now := o.now()
	st, err := loadState(o.StateDir, o.Root)
	if err != nil {
		return nil, err
	}
	st.rollover(now)
	// 台帳を読めないときも、ロックを放す前に失敗を記録する。
	fail := func(stop, reason string, cause error) error {
		if o.DryRun || st.UserID == "" {
			return cause
		}
		st.record(now, stop, reason, 0)
		serr := saveState(o.StateDir, o.Root, st)
		if serr != nil {
			st.LastError, st.LastFailure = StopError, "state_write"
		}
		merr := index.WriteXStatus(o.Root, st.manifest(o.Root, cfg.DailyBudget))
		return errors.Join(cause, serr, merr)
	}
	if configErr != nil {
		cfg.DailyBudget = 0 // 未検証の値は共有しない
		return nil, fail(StopError, "config_read", configErr)
	}
	res.Used, res.BackfillDone = st.Used(), st.BackfillDone
	if st.UserID == "" {
		return nil, errors.New("X にログインしていない。terrier x login を流す")
	}
	if st.LoginRequired {
		res.Stopped = StopLoginRequired
		if st.IndexPending && !o.DryRun {
			// posts written before the login ran out are still waiting for their index
			if _, ierr := index.Build(index.Options{Root: o.Root, StateDir: o.StateDir}); ierr == nil {
				st.IndexPending = false
			}
		}
		return res, fail(StopLoginRequired, StopLoginRequired, nil)
	}
	seen, err := xseen.Load(o.Root)
	if err != nil {
		if errors.Is(err, syscall.EDEADLK) {
			return nil, fail(StopError, "seen_dataless", err)
		}
		return nil, fail(StopError, "seen_read", err)
	}
	r := &runner{o: &o, res: res, st: &st, seen: seen, cfg: cfg, now: now, keys: map[string]bool{}, per: max(perPost, st.PerPost)}
	for _, k := range st.Keys {
		r.keys[k] = true
	}
	if o.DryRun {
		r.plan()
		return res, nil
	}
	// 台帳の読み取りまたは保存が成功した時点の件数だけを使う。
	st.LastTotal = new(seen.Len())
	err = r.run(ctx)
	if err != nil && res.Stopped == "" {
		res.Stopped = StopError
	}
	// the state is written whatever happened: the day's keys and the place of the backfill must not be lost
	res.Used = len(r.keys)
	if r.obs > 0 {
		st.PerPost = r.obs // what this run saw: one odd page does not shrink the pages for good
	}
	st.LastRun, st.LastCreated, st.LastMerged = stamp(now), res.Created, res.Merged
	stop, reason := r.outcome()
	res.BackfillDone = st.BackfillDone
	// an index for what was written, or the first one (the manifest is where the app reads the state of
	// the sync). An index held back for being too soon after the last one is made at the next run.
	_, mserr := os.Stat(filepath.Join(o.Root, "index", "manifest.json"))
	wrote := res.Created+res.Merged > 0
	if wrote || st.IndexPending || mserr != nil {
		io2 := index.Options{Root: o.Root, StateDir: o.StateDir}
		if wrote && o.PublishInterval > 30*time.Second {
			io2.MinInterval = o.PublishInterval - 30*time.Second
		}
		ir, ierr := index.Build(io2)
		switch {
		case ierr != nil:
			o.logf("索引を作れない: %v", ierr)
			st.IndexPending = true
			if reason == "" && res.Pages > 0 {
				stop, reason = StopError, "index_write"
				res.Stopped = stop
				err = fmt.Errorf("索引を作れない: %w", ierr)
			}
		default:
			st.IndexPending = wrote && !ir.Published
		}
	}
	previous := st.Health
	st.record(o.now(), stop, reason, res.Pages)
	if serr := r.persist(); serr != nil {
		if res.Pages > 0 || reason != "" {
			st.Health = previous
			st.record(o.now(), StopError, "state_write", 0)
		}
		res.Stopped = StopError
		err = errors.Join(err, serr)
	}
	ms := st.manifest(o.Root, cfg.DailyBudget)
	if merr := index.WriteXStatus(o.Root, ms); merr != nil {
		o.logf("manifest に書けない: %v", merr)
	}
	telemetry.Logger().InfoContext(ctx, "x sync finished", "created", res.Created, "merged", res.Merged, "known", res.Known,
		"failed", res.Failed, "pages", res.Pages, "resources.counted", res.Counted, "resources.today", res.Used, "stopped", res.Stopped)
	return res, err
}

// runner is one run of Sync.
type runner struct {
	o            *Options
	res          *Result
	st           *State
	seen         *xseen.Set
	cfg          Config
	now          time.Time
	keys         map[string]bool
	per          int // resources a post costs (the most seen so far, at least perPost): the page is sized by it
	obs          int // the most seen in this run (kept for the next run)
	lib          *ingest.Library
	colls        []string
	sess         *session
	writeFailure string
}

// 途中で投稿を保存できなくても、その後に止まった理由を優先する。
func (r *runner) outcome() (string, string) {
	stop := r.res.Stopped
	if r.writeFailure != "" {
		return StopError, r.writeFailure
	}
	if r.res.Failed > 0 && (stop == "" || stop == StopBudget) {
		return StopError, "post_write"
	}
	if stop == StopBudget {
		return "", ""
	}
	return stop, stop
}

// persist writes the state: the resources counted today, and where the backfill stands. It is done after
// every page, so a run that is killed (a laptop closed, a timeout) does not lose its place.
func (r *runner) persist() error {
	r.st.Keys = r.st.Keys[:0]
	for k := range r.keys {
		r.st.Keys = append(r.st.Keys, k)
	}
	err := saveState(r.o.StateDir, r.o.Root, *r.st)
	if err != nil {
		r.writeFailure = "state_write"
	}
	return err
}

// checkDay starts a new count when the UTC day turned while the run was going. It is looked at before
// a page is asked for, so a page is counted in the day it was asked in.
func (r *runner) checkDay() {
	if day := r.o.now().UTC().Format("2006-01-02"); day != r.st.Day {
		r.st.Day, r.keys = day, map[string]bool{}
	}
}

func (r *runner) remaining() int { return r.cfg.DailyBudget - len(r.keys) }

// reserve is what the backfill leaves for the incremental reads: 40, or a sixth of a small budget.
func (r *runner) reserve() int { return min3(maxReserve, r.cfg.DailyBudget/6) }

// backfillSize is how many posts the backfill may ask for: the budget left, less the reserve, over what a post cost so far.
func (r *runner) backfillSize() int {
	return min3(r.cfg.BackfillPage, (r.remaining()-r.reserve())/r.per)
}

func min3(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// firstRun: no page was read since the login. The backfill alone reads from the newest, so the
// same bookmarks are not read twice.
func (r *runner) firstRun() bool { return !r.st.Walked }

func (r *runner) plan() {
	res := r.res
	add := func(f string, a ...any) { res.Plan = append(res.Plan, fmt.Sprintf(f, a...)) }
	add("今日(UTC)の resource: %d / %d", len(r.keys), r.cfg.DailyBudget)
	if r.remaining() <= 0 {
		add("予算を使い切っているので、今日はもう読まない")
		return
	}
	if !r.o.BackfillOnly && !r.firstRun() {
		resume := ""
		if r.st.IncToken != "" {
			resume = "(前の回の続きから)"
		}
		add("新しいブックマークを 1 ページ %d 件ずつ読む%s", min3(r.cfg.IncrementalPage, r.remaining()/r.per), resume)
	}
	switch {
	case r.st.BackfillDone:
		add("backfill は済んでいる")
	case r.backfillSize() < 1:
		add("backfill に回せる予算が無い")
	default:
		from := "新しい方から"
		if r.st.BackfillToken != "" {
			from = "前の回の続きから"
		}
		add("backfill は%s 1 ページ %d 件まで(1 件 %d resource の見込みで、今日はおよそ %d 件)", from, r.backfillSize(), r.per, (r.remaining()-r.reserve())/r.per)
	}
}

func (r *runner) run(ctx context.Context) error {
	o, res, st := r.o, r.res, r.st
	if r.remaining() <= 0 {
		res.Stopped = StopBudget
		return nil
	}
	so := index.Options{Root: o.Root, StateDir: o.StateDir, SnapshotOnly: true}
	sr, err := index.Build(so)
	if err != nil {
		return err
	}
	r.lib = ingest.NewLibrary(sr.Snapshot)
	if sr.Snapshot != nil && sr.Snapshot.Unreadable > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("読めないファイルが %d 件ある(iCloud から落ちていない・壊れた frontmatter)。同じ投稿の資料が重複して作られることがある", sr.Snapshot.Unreadable))
	}
	if n := ingest.ReconcileSeen(r.lib, r.seen); n > 0 {
		o.logf("消された資料 %d 件の控えを「取り込み済み・資料なし」にした", n)
	}
	id, created, err := ingest.EnsureCollection(o.Root, r.lib, r.cfg.Collection, r.now)
	if err != nil {
		return err
	}
	if created {
		o.logf("コレクション「%s」を作った", r.cfg.Collection)
	}
	r.colls = []string{id}
	r.sess, err = openSession(o.Client, o.Store, st.UserID, o.now)
	if err != nil {
		return r.stop(ctx, err)
	}
	if !o.BackfillOnly && !r.firstRun() {
		if err := r.incremental(ctx); err != nil || res.Stopped != "" {
			return err
		}
	}
	if !st.BackfillDone {
		return r.backfill(ctx)
	}
	return nil
}

// stop records why the run ends, and returns the error that should be reported (nil for a pause).
func (r *runner) stop(ctx context.Context, err error) error {
	res := r.res
	var xe *xapi.Error
	switch {
	case ctx.Err() != nil:
		res.Stopped = StopError
		return ctx.Err()
	case errors.Is(err, errPartialPage):
		r.writeFailure = "post_write"
		res.Stopped = StopError
		r.o.logf("X の読み込みを止めた: %v", err)
		return nil
	case errors.Is(err, errLoginRequired) || (errors.As(err, &xe) && xe.Rejected()):
		res.Stopped = StopLoginRequired
		r.st.LoginRequired = true
		if r.o.Notify != nil {
			r.o.Notify("X のログインが切れた。terrier x login をやり直してください")
		}
		return nil
	case errors.As(err, &xe) && xe.Billing():
		res.Stopped = StopCredits
		return nil
	case errors.As(err, &xe) && xe.RateLimited():
		res.Stopped = StopRateLimited
		if !xe.RateResetAt.IsZero() {
			r.o.logf("X の回数の上限。%s まで待つ", xe.RateResetAt.Local().Format("15:04"))
		}
		return nil
	}
	res.Stopped = StopError
	r.o.logf("X の読み込みを止めた: %v", err)
	return nil
}

// maxPostFails is how many runs a post may fail to be written before the page goes on without it.
const maxPostFails = 3

func bump(m map[string]int, id string, n int) map[string]int {
	if m == nil {
		m = map[string]int{}
	}
	m[id] = n
	return m
}

// errPartialPage: some posts of a page could not be written.
var errPartialPage = errors.New("投稿を資料に書けなかった(次の回にやり直す)")

// page reads one page of bookmarks and writes the new posts. It returns the paging token and how many
// posts were new and how many were known.
func (r *runner) page(ctx context.Context, size int, token string, fromBackfill bool) (next string, fresh, known int, err error) {
	access, err := r.sess.Access(ctx)
	if err != nil {
		return "", 0, 0, err
	}
	b, err := r.sess.client.Bookmarks(ctx, access, r.st.UserID, size, token)
	var xe *xapi.Error
	if errors.As(err, &xe) && xe.Status == http.StatusUnauthorized && !r.sess.refreshed {
		// the access token we held is refused (it may have been revoked on its own): one refresh, one more try
		if access, err = r.sess.refresh(ctx); err != nil {
			return "", 0, 0, err
		}
		b, err = r.sess.client.Bookmarks(ctx, access, r.st.UserID, size, token)
	}
	if err != nil {
		if errors.As(err, &xe) && xe.Status == http.StatusUnauthorized {
			// the token was just refreshed: X no longer accepts this login
			return "", 0, 0, fmt.Errorf("%w: %v", errLoginRequired, err)
		}
		return "", 0, 0, err
	}
	resp, err := xpost.Parse(b)
	if err != nil {
		// X answered, so X has counted the page: what was asked for, at what a post cost so far, is counted here
		for i := 0; i < size*r.per; i++ {
			k := fmt.Sprintf("~%d/%d", len(r.keys), i)
			r.keys[k] = true
			r.res.Counted++
		}
		return "", 0, 0, err
	}
	r.res.Pages++
	ks := resourceKeys(resp)
	if n := len(resp.Data); n > 0 {
		if per := (len(ks) + n - 1) / n; per > r.per {
			r.per = per // the next page is sized by what these posts cost
		}
		if per := (len(ks) + n - 1) / n; per > r.obs {
			r.obs = per
		}
	}
	for _, k := range ks {
		if !r.keys[k] {
			r.keys[k] = true
			r.res.Counted++
		}
	}
	var at time.Time
	if !fromBackfill {
		at = r.now // when the bookmark was first seen; a bookmark read from the backfill has no known time
	}
	failed := 0
	for _, m := range xpost.Materials(resp) {
		out, _, perr := ingest.PutX(ingest.XOptions{Root: r.o.Root, Collections: r.colls, Source: ingest.XSourceAPI, Bookmarked: at, Now: r.now}, r.lib, r.seen, m)
		switch {
		case perr != nil:
			r.res.Failed++
			if n := r.st.PostFails[m.ID] + 1; n < maxPostFails {
				r.st.PostFails = bump(r.st.PostFails, m.ID, n)
				failed++ // the page is read again next run
			} else {
				// it has failed again and again (a broken item it should be added to): it does not hold the others back
				r.st.PostFails = bump(r.st.PostFails, m.ID, n)
			}
			telemetry.Logger().WarnContext(ctx, "x post not written", telemetry.Err(perr))
		case out == ingest.XCreated:
			delete(r.st.PostFails, m.ID)
			r.res.Created++
			fresh++
		case out == ingest.XMerged:
			delete(r.st.PostFails, m.ID)
			r.res.Merged++
			fresh++
		default:
			r.res.Known++
			known++
		}
	}
	if serr := r.seen.Save(); serr != nil {
		r.writeFailure = "seen_write"
		return "", fresh, known, fmt.Errorf("取り込み済みの控えを書けない: %w", serr)
	}
	r.st.LastTotal = new(r.seen.Len())
	if failed == 0 {
		r.st.Walked = true // a whole page is taken in: from here on a run reads the newest first, then the backfill
	}
	if failed > 0 {
		// the page is not done: the place is not moved on, the next run reads it again (what was written is known then)
		return "", fresh, known, errPartialPage
	}
	return resp.Meta.NextToken, fresh, known, nil
}

// incremental reads from the newest bookmark until a page has nothing new. When the first page is
// all known, one more page is read: bookmarks put back in order (an old post bookmarked again) can
// hide new ones below. When a run stops on the way (budget, an error), the place is kept and the next
// run goes on from there.
func (r *runner) incremental(ctx context.Context) error {
	token := r.st.IncToken
	for p := 0; p < maxIncremental; p++ {
		r.checkDay()
		size := min3(r.cfg.IncrementalPage, r.remaining()/r.per)
		if size < 1 {
			r.res.Stopped = StopBudget
			return nil
		}
		next, fresh, _, err := r.page(ctx, size, token, false)
		var xe *xapi.Error
		if errors.As(err, &xe) && xe.BadPageToken() && token != "" {
			r.o.logf("続きの印が古い。新しい方から読み直す")
			r.st.IncToken, token = "", ""
			continue
		}
		if err != nil {
			return r.stop(ctx, err)
		}
		if next == "" || (fresh == 0 && p > 0) {
			r.st.IncToken = ""
			return r.persist()
		}
		token, r.st.IncToken = next, next
		if err := r.persist(); err != nil {
			return err
		}
	}
	return nil // the cap of pages: the place is kept
}

// backfill goes on from where the last run stopped, to the old bookmarks.
func (r *runner) backfill(ctx context.Context) error {
	st := r.st
	for p := 0; p < maxBackfill; p++ {
		r.checkDay()
		size := r.backfillSize()
		if size < 1 {
			r.res.Stopped = StopBudget
			return nil
		}
		next, _, _, err := r.page(ctx, size, st.BackfillToken, true)
		var xe *xapi.Error
		if errors.As(err, &xe) && xe.BadPageToken() && st.BackfillToken != "" {
			// the token ran out of time: start again from the newest; what is known is skipped
			r.o.logf("続きの印が古い。新しい方から読み直す")
			st.BackfillToken = ""
			continue
		}
		if err != nil {
			return r.stop(ctx, err)
		}
		st.BackfillToken = next
		if next == "" {
			st.BackfillDone = true
		}
		if err := r.persist(); err != nil {
			return err
		}
		if next == "" {
			return nil
		}
	}
	return nil
}

// resourceKeys are the things X counts in a page: posts (the bookmarks and the ones they quote), authors, media.
func resourceKeys(r *xpost.Response) []string {
	var out []string
	for _, t := range r.Data {
		out = append(out, "post:"+t.ID)
	}
	for _, t := range r.Includes.Tweets {
		out = append(out, "post:"+t.ID)
	}
	for _, u := range r.Includes.Users {
		out = append(out, "user:"+u.ID)
	}
	for _, m := range r.Includes.Media {
		out = append(out, "media:"+m.MediaKey)
	}
	return out
}
