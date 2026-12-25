package summarize

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
)

// Options of Run.
type Options struct {
	Root, StateDir, CacheDir string
	Runner                   Runner
	Now                      func() time.Time
	Limit                    int           // drafts per run (10)
	Only                     string        // one item id: made even after failures, and a draft is made again
	DryRun                   bool          // list what would be done; write nothing
	LockWait                 time.Duration // how long to wait for the library lock when writing (60 s)
	Log                      io.Writer
}

// Result of Run.
type Result struct {
	Candidates int      // items waiting for a first draft (before the limit)
	Written    int      // drafts written
	Skipped    int      // items that changed while the model worked, or were held back after failures
	Failed     int      // failed this run
	Reconciled int      // drafts that a person had edited: the draft mark came off
	Aborted    bool     // stopped early: the tool is not usable
	LastError  string   // kind of the last failure
	WouldMake  []string // ids (DryRun)
}

// Status is the "summarize" block of index/manifest.json.
type Status struct {
	LastRun     string `json:"last_run"`
	Written     int    `json:"written"`
	Failed      int    `json:"failed_this_run"`
	Waiting     int    `json:"waiting"`
	GivenUp     int    `json:"given_up"`
	LastError   string `json:"last_error,omitempty"`
	AbortedRun  bool   `json:"aborted,omitempty"`
	Reconciled  int    `json:"reconciled,omitempty"`
	LastErrorAt string `json:"last_error_at,omitempty"`
}

var retryWait = []time.Duration{5 * time.Minute, time.Hour, 24 * time.Hour}

// maxFailures is how many failures end the tries: the first one and three retries (after 5 minutes, an
// hour, a day); then the item is left to `terrier summarize <id>`.
var maxFailures = len(retryWait) + 1

// stopAfter is how many unusable-tool failures in a row end a run.
const stopAfter = 3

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

type failure struct {
	Count int    `json:"count"`
	Last  string `json:"last"`
	Kind  string `json:"kind,omitempty"`
}

type state struct {
	Failures map[string]failure `json:"failures"`
}

func (o *Options) statePath() string {
	sum := sha256.Sum256([]byte(o.Root))
	return filepath.Join(o.StateDir, "summarize", hex.EncodeToString(sum[:8])+".json")
}

func (o *Options) loadState() state {
	st := state{Failures: map[string]failure{}}
	if b, err := os.ReadFile(o.statePath()); err == nil {
		_ = json.Unmarshal(b, &st)
		if st.Failures == nil {
			st.Failures = map[string]failure{}
		}
	}
	return st
}

func (o *Options) saveState(st state) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	p := o.statePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return doc.WriteFileAtomic(p, append(b, '\n'))
}

// due reports whether an item that failed before may be tried now.
func (f failure) due(now time.Time) bool {
	if f.Count >= maxFailures {
		return false
	}
	if f.Count <= 0 {
		return true
	}
	at, err := time.Parse(time.RFC3339, f.Last)
	return err != nil || !now.Before(at.Add(retryWait[f.Count-1]))
}

type item struct{ id, path string }

// scan reads the head of every item file: the ones waiting for a first draft, and the drafts to look at.
func scan(root string) (waiting, drafts []item, err error) {
	err = filepath.WalkDir(filepath.Join(root, "items"), func(p string, de fs.DirEntry, werr error) error {
		if werr != nil || de.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		d, herr := doc.ReadHead(p)
		if herr != nil {
			return nil
		}
		switch {
		case d.Nested("summary", "state") == StateDraft:
			drafts = append(drafts, item{d.String("id"), p})
		case Eligible(d):
			// the head has no body: the whole file is read to see a summary written by hand
			if full, ferr := readDoc(p); ferr == nil && Eligible(full) {
				waiting = append(waiting, item{d.String("id"), p})
			}
		}
		return nil
	})
	// newest first: ids are ULIDs
	sort.Slice(waiting, func(i, j int) bool { return waiting[i].id > waiting[j].id })
	return waiting, drafts, err
}

// Run reconciles the drafts, then writes up to Limit new drafts. A failure of the model never stops
// anything else: an item that failed is tried again later (5 minutes, an hour, a day), three times.
func Run(ctx context.Context, o Options) (*Result, error) {
	if o.Limit <= 0 {
		o.Limit = 10
	}
	if o.LockWait <= 0 {
		o.LockWait = 60 * time.Second
	}
	if o.Runner == nil {
		o.Runner = &Claude{Dir: filepath.Join(o.CacheDir, "claude")}
	}
	if st, err := os.Stat(o.Root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("置き場 %s が開けない(iCloud がまだ無い・パスの打ち間違い?)。作らずに止める", o.Root)
	}
	res := &Result{}
	waiting, drafts, err := scan(o.Root)
	if err != nil {
		return nil, err
	}
	if !o.DryRun {
		for _, it := range drafts {
			if ctx.Err() != nil {
				break
			}
			if ok, err := o.reconcileOne(it, o.now()); err != nil {
				o.logf("下書き %s: %v", it.id, err)
				if errors.Is(err, errLockBusy) {
					break // ingest keeps the lock: the rest is looked at next time
				}
			} else if ok {
				res.Reconciled++
			}
		}
	}
	st := o.loadState()
	now := o.now()
	todo := waiting
	if o.Only != "" {
		todo = nil
		it, err := findOne(o.Root, o.Only)
		if err != nil {
			return nil, err
		}
		if err := o.checkOnly(it); err != nil {
			return nil, err
		}
		todo = []item{it}
	} else {
		var ready []item
		for _, it := range waiting {
			if st.Failures[it.id].due(now) {
				ready = append(ready, it)
			} else {
				res.Skipped++
			}
		}
		todo = ready
	}
	res.Candidates = len(todo)
	if len(todo) > o.Limit {
		todo = todo[:o.Limit]
	}
	if o.DryRun {
		for _, it := range todo {
			res.WouldMake = append(res.WouldMake, it.id)
		}
		return res, nil
	}
	unusable := 0
	busy := false
	upd := map[string]*failure{} // what this run changed: nil is a failure that was cleared
	for _, it := range todo {
		if ctx.Err() != nil {
			break
		}
		wrote, err := o.makeOne(ctx, it)
		switch {
		case err == nil && wrote:
			res.Written++
			upd[it.id] = nil
			unusable = 0
		case err == nil:
			res.Skipped++ // the file changed while the model worked: nothing is written, nothing counted as a failure
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			// the run was cancelled while the model worked: nothing failed
		case errors.Is(err, errLockBusy):
			res.Skipped++ // ingest kept the lock: tried again next time, not counted as a failure
			o.logf("要約 %s: ロックが空かない。この回はやめる", it.id)
			busy = true // more answers would be thrown away too
		default:
			f := st.Failures[it.id]
			kind := "write" // not the model: the item could not be read or written (an empty body, a lock timeout)
			var ce *Error
			if errors.As(err, &ce) {
				kind = string(ce.Kind)
			}
			res.Failed++
			res.LastError = kind
			// a tool that is not usable (no claude, logged out) says nothing about this item: it is not
			// counted against it, so a long outage does not give up the newest items
			if ce == nil || !ce.Unusable() {
				f.Count++
				f.Last, f.Kind = doc.Stamp(now), kind
				st.Failures[it.id] = f
				upd[it.id] = &f
			}
			telemetry.Logger().WarnContext(ctx, "summary failed", "item.id", it.id, "kind", kind, "attempt", f.Count)
			o.logf("要約 %s: %s", it.id, kind)
			if ce != nil && ce.Unusable() {
				unusable++
				if unusable >= stopAfter {
					res.Aborted = true
				}
			} else {
				unusable = 0
			}
		}
		if res.Aborted || busy {
			break
		}
	}
	// The state file and the manifest are read, changed and written back: under the library lock, and
	// only with what this run changed (another run may have recorded failures meanwhile; an index
	// published by ingest in between must not be replaced by the older one).
	stat := Status{LastRun: doc.Stamp(now), Written: res.Written, Failed: res.Failed, Waiting: max(res.Candidates-res.Written, 0),
		LastError: res.LastError, AbortedRun: res.Aborted, Reconciled: res.Reconciled}
	if res.LastError != "" {
		stat.LastErrorAt = doc.Stamp(now)
	}
	if unlock, err := o.lock(); err != nil {
		o.logf("状態を書けない: %v", err)
	} else {
		cur := o.loadState()
		for id, f := range upd {
			if f == nil {
				delete(cur.Failures, id)
			} else {
				cur.Failures[id] = *f
			}
		}
		if err := o.saveState(cur); err != nil {
			o.logf("状態を書けない: %v", err)
		}
		for _, f := range cur.Failures {
			if f.Count >= maxFailures {
				stat.GivenUp++
			}
		}
		if o.Only == "" { // one item by hand says nothing about the backlog
			if err := index.WriteSummarizeStatus(o.Root, stat); err != nil {
				o.logf("manifest に書けない: %v", err)
			}
		}
		unlock()
	}
	telemetry.Logger().InfoContext(ctx, "summarize finished", "written", res.Written, "failed", res.Failed, "skipped", res.Skipped,
		"reconciled", res.Reconciled, "aborted", res.Aborted)
	return res, nil
}

func findOne(root, id string) (item, error) {
	if len(id) != 26 {
		return item{}, errors.New("id は 26 字の ULID")
	}
	var found []string
	_ = filepath.WalkDir(filepath.Join(root, "items"), func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && strings.HasPrefix(de.Name(), id) && strings.HasSuffix(p, ".md") {
			found = append(found, p)
		}
		return nil
	})
	switch len(found) {
	case 0:
		return item{}, fmt.Errorf("%s の資料が見つからない", id)
	case 1:
		return item{id, found[0]}, nil
	}
	return item{}, fmt.Errorf("%s のファイルが複数ある(衝突コピー?): terrier check で確かめる", id)
}

// errLockBusy: the library lock stayed taken (ingest runs long). It says nothing about the item.
var errLockBusy = errors.New("ライブラリのロックが空かない")

// lock takes the library lock, waiting a little: a model call is long, the lock is held only to write.
func (o *Options) lock() (func(), error) {
	deadline := time.Now().Add(o.LockWait)
	for {
		unlock, err := ingest.Lock(o.CacheDir)
		if err == nil {
			return unlock, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%w: %v", errLockBusy, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func readDoc(path string) (*doc.Doc, error) {
	d, _, err := readDocBytes(path)
	return d, err
}

func readDocBytes(path string) (*doc.Doc, []byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	d, err := doc.Parse(b)
	return d, b, err
}

// writeDocIfSame writes d only when the file is still what was read: the app saves items too, with its
// own coordination, so the file is looked at once more right before it is replaced. It reports
// whether it wrote.
func writeDocIfSame(path string, was []byte, d *doc.Doc) (bool, error) {
	if cur, err := os.ReadFile(path); err != nil || !bytes.Equal(cur, was) {
		return false, err
	}
	return true, writeDoc(path, d)
}

func writeDoc(path string, d *doc.Doc) error {
	out, err := d.Render()
	if err != nil {
		return err
	}
	return doc.WriteFileAtomic(path, out)
}

// reconcileOne takes the draft mark off an item whose summary a person edited.
func (o *Options) reconcileOne(it item, now time.Time) (bool, error) {
	// most drafts are untouched: look first, without the lock (ingest may hold it for long)
	if d, err := readDoc(it.path); err != nil || !Reconcile(d) {
		return false, err
	}
	unlock, err := o.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	d, was, err := readDocBytes(it.path) // read again inside the lock
	if err != nil {
		return false, err
	}
	if !Reconcile(d) {
		return false, nil
	}
	d.Set("updated", doc.TS(doc.Stamp(now)))
	return writeDocIfSame(it.path, was, d)
}

// checkOnly refuses an item that must not get a draft by its id: not an X post, or the person's own
// summary is in it (only a draft can be made again).
func (o *Options) checkOnly(it item) error {
	d, err := readDoc(it.path)
	if err != nil {
		return err
	}
	switch {
	case d.Get("x") == nil:
		return errors.New("X の投稿の資料ではない")
	case d.Get("summary") != nil && !IsDraft(d):
		return errors.New("自分の要約が入っているので作り直さない(下書きだけ作り直せる)")
	}
	return nil
}

// makeOne asks the model about one item and writes the draft. It returns (false, nil) when the item
// changed while the model worked.
func (o *Options) makeOne(ctx context.Context, it item) (bool, error) {
	d, err := readDoc(it.path)
	if err != nil {
		return false, err
	}
	if o.Only == "" && !Eligible(d) {
		return false, nil
	}
	in, err := InputOf(d)
	if err != nil {
		return false, err
	}
	before := BodyHash(d)
	ans, err := o.Runner.Run(ctx, Prompt(in))
	if err != nil {
		return false, err
	}
	unlock, err := o.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	d, was, err := readDocBytes(it.path) // the person may have edited the file while the model worked
	if err != nil {
		return false, err
	}
	if BodyHash(d) != before {
		return false, nil
	}
	if o.Only == "" && !Eligible(d) {
		return false, nil
	}
	if o.Only != "" && d.Get("summary") != nil && !IsDraft(d) {
		return false, nil
	}
	if _, has := doc.SectionText(d.Body, Heading); has && !IsDraft(d) {
		return false, nil // a person wrote the section by hand (without the mark): it is theirs
	}
	text := DraftText(ans.Points)
	d.Body = doc.SetSection(d.Body, Heading, text, "本文")
	now := o.now()
	d.Set("summary", doc.Map("state", doc.Str(StateDraft), "by", doc.Str("claude"), "model", doc.Str(ans.Model),
		"at", doc.TS(doc.Stamp(now)), "hash", doc.Str(Hash(text))))
	d.Set("updated", doc.TS(doc.Stamp(now)))
	if ok, err := writeDocIfSame(it.path, was, d); err != nil || !ok {
		return false, err
	}
	telemetry.Logger().DebugContext(ctx, "summary draft written", "item.id", it.id, "points", len(ans.Points))
	return true, nil
}
