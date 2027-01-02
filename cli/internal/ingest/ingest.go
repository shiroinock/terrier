// Package ingest turns inbox files into items and fetches their bodies.
// Only the CLI creates item files; everything else adds to the inbox.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/shiroinock/terrier/cli/internal/capture"
	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/inbox"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/slug"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/ulid"
	"github.com/shiroinock/terrier/cli/internal/urlnorm"
	"github.com/shiroinock/terrier/cli/internal/xoembed"
	"github.com/shiroinock/terrier/cli/internal/xpost"
	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

// Options of Run.
type Options struct {
	Root, StateDir, CacheDir string
	Fetcher                  *capture.Fetcher
	Now                      func() time.Time
	MaxCaptures              int           // per run (50)
	PublishInterval          time.Duration // at most one index publish per interval (5 min)
	Log                      io.Writer
}

// Result of Run.
type Result struct {
	Locked                                  bool // another ingest holds the lock; nothing was done
	Seen, Created, Merged, Failed, Deferred int  // inbox files
	Captured, CaptureFailed                 int
	Warnings                                []string
	Index                                   *index.Result
}

// Status is the "ingest" block of manifest.json.
type Status struct {
	LastRun            string `json:"last_run"`
	Created            int    `json:"created"`
	Merged             int    `json:"merged"`
	InboxFailed        int    `json:"inbox_failed"`
	Captured           int    `json:"captured"`
	CaptureFailed      int    `json:"capture_failed_this_run"`
	CaptureFailedTotal int    `json:"capture_failed_total"`
}

var retryWait = []time.Duration{5 * time.Minute, time.Hour, 24 * time.Hour}

const maxRetries = 3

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

// Run processes the inbox, fetches pending bodies and publishes the index.
func Run(ctx context.Context, o Options) (*Result, error) {
	if o.MaxCaptures <= 0 {
		o.MaxCaptures = 50
	}
	if o.Fetcher == nil {
		o.Fetcher = capture.New()
	}
	unlock, err := acquire(o.CacheDir)
	if err != nil {
		return nil, err
	}
	if unlock == nil {
		return &Result{Locked: true}, nil
	}
	defer unlock()

	if st, err := os.Stat(o.Root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("置き場 %s が開けない(iCloud がまだ無い・パスの打ち間違い?)。作らずに止める", o.Root)
	}
	for _, d := range []string{"inbox/done", "inbox/failed"} {
		if err := os.MkdirAll(filepath.Join(o.Root, d), 0o755); err != nil {
			return nil, err
		}
	}
	res := &Result{}
	iopt := index.Options{Root: o.Root, StateDir: o.StateDir}
	so := iopt
	so.SnapshotOnly = true
	sr, err := index.Build(so)
	if err != nil {
		return nil, err
	}
	lib := NewLibrary(sr.Snapshot)
	if sr.Snapshot != nil && sr.Snapshot.Unreadable > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("読めないファイルが %d 件ある(iCloud から落ちていない・壊れた frontmatter)。同じ URL の資料が重複して作られることがある。terrier check で確かめる", sr.Snapshot.Unreadable))
	}
	cfg := loadConfig(o.Root)

	files, err := inbox.List(o.Root)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		res.Seen++
		if err := o.processOne(f, lib, cfg, res); err != nil {
			o.logf("受付箱 %s: %v", filepath.Base(f), err)
			telemetry.Logger().WarnContext(ctx, "inbox entry not processed", telemetry.Err(err))
		}
	}

	// bodies
	requests, err := o.requestedPDFs(lib)
	if err != nil {
		return nil, err
	}
	cands := append(requests, lib.captureCandidates(o.now())...)
	for i, ref := range cands {
		if ctx.Err() != nil || i >= o.MaxCaptures {
			break
		}
		var request *index.ItemRef
		if i < len(requests) {
			request = &ref
		}
		ok, err := o.captureRequested(ctx, filepath.Join(o.Root, ref.Path), o.now(), request)
		if errors.Is(err, errStalePDFRequest) {
			continue
		}
		if err != nil {
			o.logf("取り込み %s: %v", ref.ID, err)
			telemetry.Logger().WarnContext(ctx, "capture errored", "item.id", ref.ID, "item.type", ref.Type, telemetry.Err(err))
			res.CaptureFailed++
		} else if ok {
			res.Captured++
		} else {
			res.CaptureFailed++
		}
	}

	io2 := iopt
	if o.PublishInterval > 30*time.Second {
		// the previous run stamped the manifest after its own fetches; leave some grace
		io2.MinInterval = o.PublishInterval - 30*time.Second
	}
	ir, err := index.Build(io2)
	if err != nil {
		return nil, err
	}
	res.Index = ir
	st := Status{LastRun: o.now().UTC().Format(time.RFC3339), Created: res.Created, Merged: res.Merged,
		InboxFailed: res.Failed, Captured: res.Captured, CaptureFailed: res.CaptureFailed, CaptureFailedTotal: ir.CaptureFailed}
	if err := index.WriteIngestStatus(o.Root, st); err != nil {
		return nil, err
	}
	telemetry.Logger().InfoContext(ctx, "ingest finished", "inbox.seen", res.Seen, "created", res.Created, "merged", res.Merged,
		"inbox.failed", res.Failed, "deferred", res.Deferred, "captured", res.Captured, "capture.failed", res.CaptureFailed,
		"warnings", len(res.Warnings))
	return res, nil
}

// acquire takes the ingest lock; it returns (nil, nil) when someone else holds it.
func acquire(cacheDir string) (func(), error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(cacheDir, "ingest.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, nil
		}
		return nil, err
	}
	return func() { syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); lock.Close() }, nil
}

// Lock takes the ingest lock for other commands that write the library or the
// index (index build, nou import). It fails when ingest or another writer holds it.
func Lock(cacheDir string) (func(), error) {
	unlock, err := acquire(cacheDir)
	if err != nil {
		return nil, err
	}
	if unlock == nil {
		return nil, errors.New("ingest か別の書き込みが動いている。終わってから流し直す")
	}
	return unlock, nil
}

// ---- library lookups ----

type Library struct {
	byKey   map[string]index.ItemRef
	items   []index.ItemRef
	byID    map[string]bool
	colls   map[string]string // id → id
	byTitle map[string]string // NFC title → id
	// unreadable is the number of files the snapshot could not read: items may be missing from the view
	unreadable int
}

// NewLibrary is a view of the library for lookups by URL key and by id.
func NewLibrary(s *index.Snapshot) *Library {
	l := &Library{byKey: map[string]index.ItemRef{}, byID: map[string]bool{}, colls: map[string]string{}, byTitle: map[string]string{}}
	if s == nil {
		return l
	}
	l.unreadable = s.Unreadable
	for _, it := range s.Items {
		l.add(it)
	}
	for _, c := range s.Collections {
		l.colls[c.ID] = c.ID
		if _, dup := l.byTitle[norm.NFC.String(c.Title)]; !dup {
			l.byTitle[norm.NFC.String(c.Title)] = c.ID
		}
	}
	return l
}

func (l *Library) add(it index.ItemRef) {
	l.items = append(l.items, it)
	l.byID[it.ID] = true
	if it.URL != "" {
		if k, err := urlnorm.Normalize(it.URL); err == nil {
			if _, ok := l.byKey[k.Key]; !ok {
				l.byKey[k.Key] = it
			}
		}
	}
}

func (l *Library) resolve(names []string, def string) (ids []string, missing []string) {
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if id, ok := l.colls[n]; ok {
			ids = appendUnique(ids, id)
		} else if id, ok := l.byTitle[norm.NFC.String(n)]; ok {
			ids = appendUnique(ids, id)
		} else {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 && def != "" {
		if id, ok := l.colls[def]; ok {
			ids = appendUnique(ids, id)
		} else if id, ok := l.byTitle[norm.NFC.String(def)]; ok {
			ids = appendUnique(ids, id)
		}
	}
	return ids, missing
}

// captureCandidates are items whose body should be fetched now, oldest first.
func (l *Library) captureCandidates(now time.Time) []index.ItemRef {
	var out []index.ItemRef
	for _, it := range l.items {
		if it.URL == "" || (it.Type != "clip" && it.Type != "video") {
			continue
		}
		switch it.CaptureState {
		case "pending":
			out = append(out, it)
		case "failed":
			if it.Attempts >= 1 && it.Attempts <= maxRetries {
				if at, err := time.Parse(time.RFC3339, it.CaptureAt); err == nil && !now.Before(at.Add(retryWait[it.Attempts-1])) {
					out = append(out, it)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func appendUnique(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

// ---- config ----

type config struct {
	DefaultCollection string `yaml:"default_collection"`
}

func loadConfig(root string) config {
	var c config
	if b, err := os.ReadFile(filepath.Join(root, "config", "ingest.yaml")); err == nil {
		_ = yaml.Unmarshal(b, &c)
	}
	return c
}

// ---- one inbox file ----

func (o *Options) processOne(path string, lib *Library, cfg config, res *Result) error {
	e, err := inbox.Parse(path)
	if err != nil {
		if st, serr := os.Stat(path); serr == nil && o.now().Sub(st.ModTime()) < time.Minute {
			// probably still being written (iCloud / a non-atomic writer): look again next run
			res.Deferred++
			return fmt.Errorf("書き込み中かもしれない(次回に回す): %w", err)
		}
		res.Failed++
		return o.fail(path, err)
	}
	var key urlnorm.Result
	if e.URL != "" {
		key, _ = urlnorm.Normalize(e.URL)
	}
	colls, missing := lib.resolve(e.Collections, cfg.DefaultCollection)
	for _, m := range missing {
		res.Warnings = append(res.Warnings, fmt.Sprintf("コレクション %q が見つからない(%s)", m, filepath.Base(path)))
	}
	now := o.now()
	if e.URL != "" {
		if ex, ok := lib.byKey[key.Key]; ok {
			if err := o.merge(filepath.Join(o.Root, ex.Path), e, colls, now); err != nil {
				// maybe not downloaded from iCloud yet: leave it in the inbox
				res.Deferred++
				return fmt.Errorf("既存の資料に足せない(次回に回す): %w", err)
			}
			res.Merged++
			telemetry.Logger().Debug("inbox entry merged into an item", "item.id", ex.ID, "item.type", ex.Type)
			return o.done(path, now)
		}
	}
	ref, err := o.create(e, key, colls, now)
	if err != nil {
		res.Deferred++
		return fmt.Errorf("資料を作れない(次回に回す): %w", err)
	}
	lib.add(ref)
	res.Created++
	telemetry.Logger().Debug("item created from inbox", "item.id", ref.ID, "item.type", ref.Type)
	return o.done(path, now)
}

func (o *Options) fail(path string, cause error) error {
	dst := filepath.Join(o.Root, "inbox", "failed", filepath.Base(path))
	if err := os.Rename(path, dst); err != nil {
		return err
	}
	_ = os.WriteFile(dst+".error", []byte(cause.Error()+"\n"), 0o644)
	return cause
}

func (o *Options) done(path string, now time.Time) error {
	dir := filepath.Join(o.Root, "inbox", "done", now.In(time.FixedZone("JST", 9*3600)).Format("2006-01"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(dir, filepath.Base(path)))
}

func (o *Options) merge(path string, e *inbox.Entry, colls []string, now time.Time) error {
	_, err := mergeItem(path, mergeSpec{colls: colls, tags: e.Tags, title: e.Title, note: e.Note}, now)
	return err
}

// mergeSpec is what is added to an item that already exists. Nothing a person wrote (the title, the
// notes) is overwritten.
type mergeSpec struct {
	colls, tags []string
	title, note string
	x           *xSpec // an X post that is the same post as the item
}

// mergeItem reports whether it wrote the file (it does not when there is nothing to add).
func mergeItem(path string, m mergeSpec, now time.Time) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	d, err := doc.Parse(b)
	if err != nil {
		return false, err
	}
	changed := false
	if nl, ok := unionList(d, "collections", m.colls); ok {
		d.Set("collections", nl)
		changed = true
	}
	if nl, ok := unionList(d, "tags", m.tags); ok {
		d.Set("tags", nl)
		changed = true
	}
	if d.String("title") == "" && m.title != "" {
		d.Set("title", doc.Str(m.title))
		changed = true
	}
	if n := strings.TrimSpace(m.note); n != "" {
		d.Body = doc.AppendToSection(d.Body, "メモ", doc.Demote(n))
		changed = true
	}
	if m.x != nil && m.x.mergeInto(d, now) {
		changed = true
	}
	if !changed {
		return false, nil
	}
	d.Set("updated", doc.TS(doc.Stamp(now)))
	out, err := d.Render()
	if err != nil {
		return false, err
	}
	if err := doc.WriteFileAtomic(path, out); err != nil {
		return false, err
	}
	return true, nil
}

func unionList(d *doc.Doc, key string, add []string) (*yaml.Node, bool) {
	var cur []string
	if n := d.Get(key); n != nil && n.Kind == yaml.SequenceNode {
		for _, c := range n.Content {
			cur = append(cur, c.Value)
		}
	}
	added := false
	for _, a := range add {
		a = strings.TrimSpace(a)
		if a != "" {
			if n := appendUnique(cur, a); len(n) != len(cur) {
				cur, added = n, true
			}
		}
	}
	return doc.List(cur), added
}

func (o *Options) create(e *inbox.Entry, key urlnorm.Result, colls []string, now time.Time) (index.ItemRef, error) {
	typ := "note"
	switch {
	case e.URL == "":
	case key.Kind == urlnorm.YouTube:
		typ = "video"
	default:
		typ = "clip"
	}
	title := strings.TrimSpace(e.Title)
	if typ == "note" && title == "" {
		title = firstLine(e.Note)
	}
	return createItem(o.Root, newItem{typ: typ, title: title, url: e.URL, key: key, colls: colls, tags: e.Tags, note: e.Note}, now)
}

// newItem is an item to be created: from an inbox file, or from an X post (x set).
type newItem struct {
	typ, title, url string
	key             urlnorm.Result
	colls, tags     []string
	note            string
	x               *xSpec
}

// createItem writes a new item file and returns its entry for the library lookups. It is the one
// place that makes item files.
func createItem(root string, n newItem, now time.Time) (index.ItemRef, error) {
	typ, title := n.typ, n.title
	jst := time.FixedZone("JST", 9*3600)
	id := ulid.New(now)
	d := doc.New()
	d.Set("id", doc.Str(id))
	d.Set("type", doc.Str(typ))
	d.Set("title", doc.OptStr(title))
	d.Set("url", doc.OptStr(n.url))
	site := ""
	if u, err := url.Parse(n.url); err == nil {
		site = strings.ToLower(u.Hostname())
	}
	d.Set("site", doc.OptStr(site))
	d.Set("collections", doc.List(n.colls))
	d.Set("tags", doc.List(cleanList(n.tags)))
	d.Set("status", doc.Str("inbox"))
	d.Set("archived", doc.Null())
	d.Set("created", doc.TS(doc.Stamp(now)))
	d.Set("updated", doc.TS(doc.Stamp(now)))
	if n.x != nil {
		d.Set("published", doc.TS(stampOrEmpty(n.x.m.CreatedAt)))
		d.Set("thumbnail", doc.OptStr(n.x.m.Thumbnail()))
	} else {
		d.Set("published", doc.Null())
		d.Set("thumbnail", doc.Null())
	}
	switch {
	case n.x != nil:
		d.Set("capture", doc.Map("state", doc.Str("done"), "at", doc.TS(doc.Stamp(now)), "error", doc.Null(), "attempts", doc.Int(0)))
	case typ != "note":
		d.Set("capture", doc.Map("state", doc.Str("pending"), "at", doc.Null(), "error", doc.Null(), "attempts", doc.Int(0)))
	}
	d.Set("related", doc.List(nil))
	if typ == "video" {
		d.Set("video", doc.Map("id", doc.Str(n.key.ID), "channel", doc.Null(), "channel_name", doc.Null(),
			"duration", doc.Int(0), "shorts", doc.Bool(urlnorm.IsShortsURL(n.url))))
		d.Set("watch", doc.Map("state", doc.Str("unwatched"), "at", doc.Null(), "by", doc.Null()))
	}
	if n.x != nil {
		d.Set("x", n.x.node(now))
	}
	switch {
	case typ == "note":
		d.Body = strings.TrimSpace(n.note) + "\n"
	case strings.TrimSpace(n.note) != "":
		d.Body = "## メモ\n\n" + doc.Demote(strings.TrimSpace(n.note)) + "\n"
	}
	if n.x != nil {
		// the text from X is the "## 本文" section, after any "## メモ"
		d.Body = doc.ReplaceManaged(d.Body, n.x.sections())
	}
	t := now.In(jst)
	var rel string
	name := slug.FileName(id, title)
	if typ == "video" {
		// the channel is only known after yt-dlp has run, and files are never moved
		rel = filepath.Join("items", "video", "_", t.Format("2006"), t.Format("01"), name)
	} else {
		rel = filepath.Join("items", typ, t.Format("2006"), t.Format("01"), name)
	}
	data, err := d.Render()
	if err != nil {
		return index.ItemRef{}, err
	}
	if err := doc.WriteFileAtomic(filepath.Join(root, rel), data); err != nil {
		return index.ItemRef{}, err
	}
	ref := index.ItemRef{ID: id, Path: filepath.ToSlash(rel), Type: typ, URL: n.url, Title: title}
	switch {
	case n.x != nil:
		ref.CaptureState = "done"
	case typ != "note":
		ref.CaptureState = "pending"
	}
	return ref, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	r := []rune(s)
	if len(r) > 60 {
		r = r[:60]
	}
	return string(r)
}

func cleanList(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = appendUnique(out, s)
		}
	}
	return out
}

// ---- capture ----

// CaptureByID re-fetches one item whatever its state (terrier capture <id>).
func CaptureByID(ctx context.Context, o Options, id string) error {
	if o.Fetcher == nil {
		o.Fetcher = capture.New()
	}
	if !ulidLike(id) {
		return errors.New("id は 26 字の ULID")
	}
	unlock, err := acquire(o.CacheDir)
	if err != nil {
		return err
	}
	if unlock == nil {
		return errors.New("ingest が動いている。終わってから流し直す")
	}
	defer unlock()
	var found []string
	_ = filepath.WalkDir(filepath.Join(o.Root, "items"), func(p string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() && strings.HasPrefix(de.Name(), id) && strings.HasSuffix(p, ".md") {
			found = append(found, p)
		}
		return nil
	})
	switch {
	case len(found) == 0:
		return fmt.Errorf("%s の資料が見つからない", id)
	case len(found) > 1:
		return fmt.Errorf("%s のファイルが複数ある(衝突コピー?): %s。terrier check で確かめる", id, strings.Join(found, ", "))
	}
	if fb, rerr := os.ReadFile(found[0]); rerr != nil {
		return rerr
	} else if fd, perr := doc.Parse(fb); perr != nil {
		return perr
	} else if t := fd.String("type"); (t != "clip" && t != "video") || strings.TrimSpace(fd.String("url")) == "" {
		return fmt.Errorf("%s は URL のある clip・video ではない(取れる本文が無い)", id)
	}
	ok, err := o.captureFile(ctx, found[0], o.now())
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("本文を取れなかった(frontmatter の capture.error を見る)")
	}
	return nil
}

func ulidLike(s string) bool { return ulid.Valid(s) }

// captureFile fetches the body of one item file and writes the result into it.
// It returns (false, nil) when the fetch failed and the failure was recorded.
func (o *Options) captureFile(ctx context.Context, path string, now time.Time) (bool, error) {
	return o.captureRequested(ctx, path, now, nil)
}

var errStalePDFRequest = errors.New("PDF の取り直しの対象ではなくなった")

func (o *Options) captureRequested(ctx context.Context, path string, now time.Time, request *index.ItemRef) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	d, err := doc.Parse(b)
	if err != nil {
		return false, err
	}
	if request != nil {
		matches, err := o.takePDFRequest(*request, d)
		if err != nil {
			return false, err
		}
		if !matches {
			return false, errStalePDFRequest
		}
	}
	if TakenOut(d) {
		return false, errors.New("X で読めない(または、消すよう求められた)投稿なので、取り直さない")
	}
	raw := d.String("url")
	stamp := doc.Stamp(now)
	itemID, itemType := d.String("id"), d.String("type")
	fail := func(cause error) (bool, error) {
		// re-read: the file may have been edited while we were fetching
		fb, rerr := os.ReadFile(path)
		if rerr != nil {
			return false, rerr
		}
		fd, rerr := doc.Parse(fb)
		if rerr != nil {
			return false, rerr
		}
		telemetry.Logger().WarnContext(ctx, "capture failed", "item.id", itemID, "item.type", itemType,
			"attempt", captureAttempts(fd)+1, telemetry.Err(cause))
		msg := strings.TrimSpace(cause.Error())
		if rs := []rune(msg); len(rs) > 300 {
			msg = string(rs[:300])
		}
		fd.SetFields("capture", "state", doc.Str("failed"), "at", doc.TS(stamp), "error", doc.Str(msg),
			"attempts", doc.Int(captureAttempts(fd)+1))
		return false, writeDoc(path, fd)
	}
	key, err := urlnorm.Normalize(raw)
	if err != nil {
		return fail(err)
	}
	var r *capture.Result
	var ferr error
	if key.Kind == urlnorm.X {
		done, src := captureDone(d), xSourceOf(d)
		switch {
		case done && src == XSourceAPI:
			// the sync owns this post (its pictures, its quote): the page is no better, and nothing is fetched
			return false, errors.New("API の同期が持つ投稿なので、取り直さない(本文はそのまま)")
		case done && src == XSourceOEmbed:
			// asked for again by hand: oEmbed once more; when it cannot answer, the body stays as it is
			m, oerr := xoembed.Fetch(ctx, o.Fetcher.HTTP, o.Fetcher.OEmbedBase, key.ID)
			if oerr != nil {
				return false, fmt.Errorf("oEmbed から取り直せなかった(本文はそのまま): %w", oerr)
			}
			return o.applyOEmbed(ctx, path, m, raw, now, true)
		case !done && src != XSourceAPI:
			// a post shared by hand that has no body yet: oEmbed gives its text, author and day. When it
			// cannot (deleted, protected, X unreachable) the page is fetched as before, and the failure is
			// recorded as before.
			m, oerr := xoembed.Fetch(ctx, o.Fetcher.HTTP, o.Fetcher.OEmbedBase, key.ID)
			if oerr == nil {
				return o.applyOEmbed(ctx, path, m, raw, now, false)
			}
			telemetry.Logger().DebugContext(ctx, "oembed not used", "item.id", itemID, telemetry.Err(oerr))
		}
		// otherwise (a body from the page, or an item of the sync that has no body yet) the page is fetched, as before
	}
	if key.Kind == urlnorm.YouTube {
		r, ferr = o.Fetcher.YouTube(ctx, raw, urlnorm.IsShortsURL(raw))
	} else {
		r, ferr = o.Fetcher.Web(ctx, raw)
	}
	if ferr != nil {
		return fail(ferr)
	}
	// 添付の保存中にも iCloud の同期やメモの編集が入る。保存後に資料を読み直す。
	if r.PDF != nil {
		if err := savePDF(path, r.PDF); err != nil {
			return fail(err)
		}
	}
	// apply the result onto a fresh copy: the user may have edited the file during the fetch
	b, err = os.ReadFile(path)
	if err != nil {
		return false, err
	}
	d, err = doc.Parse(b)
	if err != nil {
		return false, err
	}
	attempts := captureAttempts(d)
	if t := d.String("title"); (t == "" || t == raw) && r.Title != "" {
		d.Set("title", doc.Str(r.Title))
	}
	if d.String("published") == "" && !r.Published.IsZero() {
		d.Set("published", doc.TS(doc.Stamp(r.Published)))
	}
	if d.String("thumbnail") == "" && r.Thumbnail != "" {
		d.Set("thumbnail", doc.Str(r.Thumbnail))
	}
	if r.PDF != nil && len(r.Sections) == 0 {
		d.Body = doc.RemoveSection(d.Body, "本文")
	}
	if r.Video != nil {
		d.SetFields("video", "id", doc.Str(r.Video.ID), "channel", doc.OptStr(r.Video.Channel),
			"channel_name", doc.OptStr(r.Video.ChannelName), "duration", doc.Int(r.Video.Duration), "shorts", doc.Bool(r.Video.Shorts))
		if d.Get("watch") == nil {
			d.Set("watch", doc.Map("state", doc.Str("unwatched"), "at", doc.Null(), "by", doc.Null()))
		}
	}
	d.Body = doc.ReplaceManaged(d.Body, r.Sections)
	d.SetFields("capture", "state", doc.Str("done"), "at", doc.TS(stamp), "error", doc.Null(), "attempts", doc.Int(attempts))
	d.Set("updated", doc.TS(stamp))
	telemetry.Logger().InfoContext(ctx, "captured", "item.id", itemID, "item.type", itemType, "attempt", attempts+1)
	return true, writeDoc(path, d)
}

// applyOEmbed writes what oEmbed said about a post into the item (the file is read again: the person
// may have edited it while we were fetching). The "x:" block says source: oembed; a title the person
// wrote stays.
func (o *Options) applyOEmbed(ctx context.Context, path string, m *xpost.Material, raw string, now time.Time, refresh bool) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	d, err := doc.Parse(b)
	if err != nil {
		return false, err
	}
	if TakenOut(d) {
		return true, nil // what came from X was taken out while we were fetching: it is not put back
	}
	if captureDone(d) && !refresh {
		return true, nil // the body came in while we were fetching: the item has it, nothing to write
	}
	if t := d.String("title"); t == raw || strings.TrimSpace(t) == "" {
		d.Set("title", doc.Str(m.Title()))
	}
	spec := &xSpec{m: m, source: XSourceOEmbed}
	if refresh {
		d.Body = doc.ReplaceManaged(d.Body, spec.sections())
		d.SetFields("capture", "state", doc.Str("done"), "at", doc.TS(doc.Stamp(now)), "error", doc.Null(), "attempts", doc.Int(captureAttempts(d)))
		d.SetFields("x", "checked", doc.TS(doc.Stamp(now)))
	} else {
		spec.mergeInto(d, now)
		if xSourceOf(d) != XSourceOEmbed {
			d.SetFields("x", "source", doc.Str(XSourceOEmbed)) // the body of this item came from oEmbed, whatever the block said
		}
	}
	d.Set("updated", doc.TS(doc.Stamp(now)))
	telemetry.Logger().InfoContext(ctx, "captured", "item.id", d.String("id"), "item.type", d.String("type"), "via", "oembed")
	return true, writeDoc(path, d)
}

func captureAttempts(d *doc.Doc) int {
	c := d.Get("capture")
	if c == nil || c.Kind != yaml.MappingNode {
		return 0
	}
	for i := 0; i+1 < len(c.Content); i += 2 {
		if c.Content[i].Value == "attempts" {
			var n int
			fmt.Sscanf(c.Content[i+1].Value, "%d", &n)
			return n
		}
	}
	return 0
}

func writeDoc(path string, d *doc.Doc) error {
	out, err := d.Render()
	if err != nil {
		return err
	}
	return doc.WriteFileAtomic(path, out)
}
