// Package index builds the SQLite indexes and manifest.
//
// The work state (parsed frontmatter and bodies, keyed by path / mtime / size)
// lives outside iCloud in the XDG state dir. library.sqlite and fulltext.sqlite
// are written fresh to "<name>.tmp" in <root>/index and renamed into place, so
// a half-written database is never visible, and manifest.json goes last.
package index

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/handed"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/urlnorm"
	"github.com/shiroinock/terrier/cli/internal/xpost"
	_ "modernc.org/sqlite"
)

// Options of Build.
type Options struct {
	Root     string
	StateDir string
	Full     bool
	// SnapshotOnly refreshes the work state in memory and returns Result.Snapshot
	// without publishing or keeping anything (ingest uses it to look things up).
	SnapshotOnly bool
	// MinInterval keeps the outputs from being published more often than this;
	// the changes stay pending and are picked up by the next build.
	MinInterval time.Duration
}

// Result of Build.
type Result struct {
	Items, Collections, Conflicts int
	Reread, Removed               int
	Generation                    int
	Published                     bool
	CaptureFailed                 int
	Snapshot                      *Snapshot
}

// ItemRef is what ingest needs to know about a file.
type ItemRef struct {
	ID, Path, Type, URL, Title string
	CaptureState, CaptureAt    string
	Attempts                   int
	Collections                []string
}

// CollRef is a collection as seen by ingest.
type CollRef struct{ ID, Path, Title string }

// Snapshot is a read-only view of the library, taken from the work state.
type Snapshot struct {
	Items       []ItemRef
	Collections []CollRef
	Unreadable  int // files that could not be read or parsed
}

func makeSnapshot(all []row) *Snapshot {
	snap := &Snapshot{}
	seen := map[string]bool{}
	for _, r := range all {
		if r.Err != "" {
			snap.Unreadable++
			continue
		}
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		if r.Meta.Type == "collection" {
			snap.Collections = append(snap.Collections, CollRef{ID: r.ID, Path: r.Path, Title: r.Meta.Title})
			continue
		}
		snap.Items = append(snap.Items, ItemRef{ID: r.ID, Path: r.Path, Type: r.Meta.Type, URL: r.Meta.URL, Title: r.Meta.Title,
			CaptureState: r.Meta.Capture.State, CaptureAt: r.Meta.Capture.At, Attempts: r.Meta.Capture.Attempts,
			Collections: r.Meta.Collections})
	}
	return snap
}

type meta struct {
	ID          string   `yaml:"id"`
	Type        string   `yaml:"type"`
	Title       string   `yaml:"title"`
	URL         string   `yaml:"url"`
	Site        string   `yaml:"site"`
	Collections []string `yaml:"collections"`
	Tags        []string `yaml:"tags"`
	Status      string   `yaml:"status"`
	Created     string   `yaml:"created"`
	Updated     string   `yaml:"updated"`
	Published   string   `yaml:"published"`
	Thumbnail   string   `yaml:"thumbnail"`
	Capture     struct {
		State    string `yaml:"state"`
		At       string `yaml:"at"`
		Attempts int    `yaml:"attempts"`
	} `yaml:"capture"`
	Video struct {
		ID       string `yaml:"id"`
		Channel  string `yaml:"channel"`
		Name     string `yaml:"channel_name"`
		Duration int    `yaml:"duration"`
		Shorts   bool   `yaml:"shorts"`
	} `yaml:"video"`
	Watch struct {
		State string `yaml:"state"`
	} `yaml:"watch"`
	X struct {
		// empty also for a file that was read before this field was added
		Source string `yaml:"source"`
	} `yaml:"x"`
	// collections
	Kind    string   `yaml:"kind"`
	Parents []string `yaml:"parents"`
	Order   int      `yaml:"order"`
	Sort    string   `yaml:"sort"`
}

type row struct {
	Path    string // relative, forward slashes
	ID      string
	Meta    meta
	Excerpt string
	Body    string
	Err     string
}

const stateSchema = `
CREATE TABLE IF NOT EXISTS docs (
  path TEXT PRIMARY KEY, mtime INTEGER NOT NULL, size INTEGER NOT NULL,
  id TEXT, meta TEXT, excerpt TEXT, body TEXT, err TEXT
);`

// stateFile is per root, so two roots never share parsed results.
func stateFile(o Options) string {
	sum := sha256.Sum256([]byte(o.Root))
	return filepath.Join(o.StateDir, "index-work-"+hex.EncodeToString(sum[:4])+".sqlite")
}

// Build refreshes the work state and publishes the indexes when something changed.
func Build(o Options) (*Result, error) {
	start := time.Now()
	res, err := build(o)
	l := telemetry.Logger()
	switch {
	case err != nil:
		l.Error("index build failed", "full", o.Full, "snapshot_only", o.SnapshotOnly, telemetry.Err(err))
	case o.SnapshotOnly:
		l.Debug("index snapshot read", "items", res.Items, "collections", res.Collections, "duration_ms", time.Since(start).Milliseconds())
	default:
		l.Info("index built", "items", res.Items, "collections", res.Collections, "conflicts", res.Conflicts,
			"reread", res.Reread, "removed", res.Removed, "generation", res.Generation, "published", res.Published,
			"full", o.Full, "duration_ms", time.Since(start).Milliseconds())
		// the copies that were handed to another app follow the library. The index is good without it
		if herr := handed.Sweep(handed.Dir(o.StateDir), o.Root, time.Now()); herr != nil {
			l.Warn("handed copies not swept", telemetry.Err(herr))
		}
	}
	return res, err
}

func build(o Options) (*Result, error) {
	if err := os.MkdirAll(o.StateDir, 0o755); err != nil {
		return nil, err
	}
	if st, err := os.Stat(o.Root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("置き場が開けない: %s", o.Root)
	}
	state, err := sql.Open("sqlite", stateFile(o))
	if err != nil {
		return nil, err
	}
	defer state.Close()
	state.SetMaxOpenConns(1)
	for _, q := range []string{`PRAGMA journal_mode=WAL`, `PRAGMA synchronous=NORMAL`, stateSchema} {
		if _, err := state.Exec(q); err != nil {
			return nil, err
		}
	}
	res := &Result{}
	if o.Full {
		if _, err := state.Exec(`DELETE FROM docs`); err != nil {
			return nil, err
		}
	}
	known := map[string]struct{ mtime, size int64 }{}
	rows, err := state.Query(`SELECT path, mtime, size FROM docs`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		var m, s int64
		if err := rows.Scan(&p, &m, &s); err != nil {
			rows.Close()
			return nil, err
		}
		known[p] = struct{ mtime, size int64 }{m, s}
	}
	rows.Close()

	tx, err := state.Begin()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, sub := range []string{"items", "collections"} {
		base := filepath.Join(o.Root, sub)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(p string, de fs.DirEntry, err error) error {
			rel, _ := filepath.Rel(o.Root, p)
			rel = filepath.ToSlash(rel)
			if err != nil { // unreadable directory: record it and go on
				seen[rel] = true
				if k, ok := known[rel]; !ok || k.mtime != 0 {
					res.Reread++ // newly unreadable: the output must change
				}
				_, e := tx.Exec(`INSERT OR REPLACE INTO docs(path,mtime,size,id,meta,excerpt,body,err) VALUES(?,?,?,?,?,?,?,?)`,
					rel, 0, 0, "", "{}", "", "", "読めない: "+err.Error())
				if e != nil {
					return e
				}
				if de != nil && de.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !de.IsDir() && strings.HasPrefix(de.Name(), ".") && strings.HasSuffix(de.Name(), ".md.icloud") {
				// iCloud placeholder: the file is not downloaded
				seen[rel] = true
				if k, ok := known[rel]; !ok || k.mtime != 0 {
					res.Reread++
				}
				_, e := tx.Exec(`INSERT OR REPLACE INTO docs(path,mtime,size,id,meta,excerpt,body,err) VALUES(?,?,?,?,?,?,?,?)`,
					rel, 0, 0, "", "{}", "", "", "iCloud から落ちていない(プレースホルダ)")
				return e
			}
			if de.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			info, err := os.Stat(p) // follows symlinks, so edits behind a link are seen
			if err != nil {         // e.g. a dangling symlink
				seen[rel] = true
				if k, ok := known[rel]; !ok || k.mtime != 0 {
					res.Reread++ // newly unreadable: the output must change
				}
				_, e := tx.Exec(`INSERT OR REPLACE INTO docs(path,mtime,size,id,meta,excerpt,body,err) VALUES(?,?,?,?,?,?,?,?)`,
					rel, 0, 0, "", "{}", "", "", "読めない: "+err.Error())
				return e
			}
			seen[rel] = true
			if k, ok := known[rel]; ok && k.mtime != 0 && k.mtime == info.ModTime().UnixNano() && k.size == info.Size() {
				return nil
			}
			r := parseFile(p, rel)
			mj, _ := json.Marshal(r.Meta)
			mt, sz := info.ModTime().UnixNano(), info.Size()
			if r.Err != "" {
				// a broken file is looked at again on every build (it may be
				// fixed without its mtime or size changing); it only counts as
				// a change the first time
				mt, sz = 0, 0
				if k, ok := known[rel]; ok && k.mtime == 0 {
					_, err = tx.Exec(`INSERT OR REPLACE INTO docs(path,mtime,size,id,meta,excerpt,body,err) VALUES(?,?,?,?,?,?,?,?)`,
						rel, mt, sz, r.ID, string(mj), r.Excerpt, r.Body, r.Err)
					return err
				}
			}
			_, err = tx.Exec(`INSERT OR REPLACE INTO docs(path,mtime,size,id,meta,excerpt,body,err) VALUES(?,?,?,?,?,?,?,?)`,
				rel, mt, sz, r.ID, string(mj), r.Excerpt, r.Body, r.Err)
			res.Reread++
			return err
		})
		if err != nil {
			tx.Rollback()
			return nil, err
		}
	}
	for p := range known {
		if !seen[p] {
			if _, err := tx.Exec(`DELETE FROM docs WHERE path=?`, p); err != nil {
				tx.Rollback()
				return nil, err
			}
			res.Removed++
		}
	}
	// The work state is committed only after the outputs are published, so a
	// failure in between makes the next build see the same changes again.
	committed := false
	defer func() {
		if !committed {
			tx.Rollback()
		}
	}()

	// load everything for the output
	var all []row
	rows, err = tx.Query(`SELECT path, id, meta, excerpt, body, err FROM docs ORDER BY path`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r row
		var mj string
		if err := rows.Scan(&r.Path, &r.ID, &mj, &r.Excerpt, &r.Body, &r.Err); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(mj), &r.Meta)
		all = append(all, r)
	}
	rows.Close()

	idxDir := filepath.Join(o.Root, "index")
	prev := readManifest(filepath.Join(idxDir, "manifest.json"))
	res.Generation = prev.Generation
	unchanged := res.Reread == 0 && res.Removed == 0 && prev.Generation > 0 && prev.LibrarySchema == librarySchemaVersion &&
		fileExists(filepath.Join(idxDir, "library.sqlite")) && fileExists(filepath.Join(idxDir, "fulltext.sqlite"))

	conflicts := findConflicts(all)
	counted := map[string]bool{}
	for _, r := range all {
		if r.Err != "" || counted[r.ID] {
			continue
		}
		counted[r.ID] = true
		if r.Meta.Type == "collection" {
			res.Collections++
		} else {
			res.Items++
			if r.Meta.Capture.State == "failed" {
				res.CaptureFailed++
			}
		}
	}
	res.Conflicts = len(conflicts)
	if o.SnapshotOnly {
		res.Snapshot = makeSnapshot(all)
		return res, nil
	}
	if unchanged {
		committed = true
		return res, tx.Commit()
	}

	if o.MinInterval > 0 && prev.Generation > 0 && prev.LibrarySchema == librarySchemaVersion {
		if t, err := time.Parse(time.RFC3339, prev.BuiltAt); err == nil && time.Since(t) < o.MinInterval {
			return res, nil // too soon: the work state is not committed, so this is retried
		}
	}
	if err := os.MkdirAll(idxDir, 0o755); err != nil {
		return nil, err
	}
	libTmp := filepath.Join(idxDir, "library.sqlite.tmp")
	ftTmp := filepath.Join(idxDir, "fulltext.sqlite.tmp")
	if err := writeLibrary(libTmp, all, conflicts); err != nil {
		return nil, err
	}
	if err := writeFulltext(ftTmp, all); err != nil {
		return nil, err
	}
	libSum, libSize, err := sha(libTmp)
	if err != nil {
		return nil, err
	}
	ftSum, ftSize, err := sha(ftTmp)
	if err != nil {
		return nil, err
	}
	if err := os.Rename(libTmp, filepath.Join(idxDir, "library.sqlite")); err != nil {
		return nil, err
	}
	if err := os.Rename(ftTmp, filepath.Join(idxDir, "fulltext.sqlite")); err != nil {
		return nil, err
	}
	res.Generation = prev.Generation + 1
	man := Manifest{
		Version:    1,
		Generation: res.Generation,

		LibrarySchema: librarySchemaVersion,
		BuiltAt:       time.Now().UTC().Format(time.RFC3339),
		Counts: map[string]int{"items": res.Items, "collections": res.Collections, "conflicts": res.Conflicts,
			"capture_failed": res.CaptureFailed},
		Ingest:    prev.Ingest,
		Summarize: prev.Summarize,
		X:         prev.X,
		Files: map[string]FileInfo{
			"library.sqlite":  {SHA256: libSum, Bytes: libSize},
			"fulltext.sqlite": {SHA256: ftSum, Bytes: ftSize},
		},
	}
	data, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := doc.WriteFileAtomic(filepath.Join(idxDir, "manifest.json"), append(data, '\n')); err != nil {
		return nil, err
	}
	committed = true
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	res.Published = true
	return res, nil
}

// Manifest is index/manifest.json.
type Manifest struct {
	Version    int    `json:"version"`
	Generation int    `json:"generation"`
	BuiltAt    string `json:"built_at"`
	// LibrarySchema is the shape of library.sqlite. When it is not the one this CLI writes, the next
	// build publishes again even though no file changed.
	LibrarySchema int                 `json:"library_schema,omitempty"`
	Counts        map[string]int      `json:"counts"`
	Files         map[string]FileInfo `json:"files"`
	// Ingest is written by `terrier ingest` and carried over by index builds.
	Ingest json.RawMessage `json:"ingest,omitempty"`
	// Summarize is written by `terrier summarize` and carried over the same way.
	Summarize json.RawMessage `json:"summarize,omitempty"`
	// X is written by `terrier x sync` and carried over the same way.
	X json.RawMessage `json:"x,omitempty"`
}

// FileInfo describes one published file.
type FileInfo struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

func readManifest(p string) Manifest {
	var m Manifest
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func sha(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func parseFile(abs, rel string) row {
	r := row{Path: rel}
	data, err := os.ReadFile(abs)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	d, err := doc.Parse(data)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	if err := d.Decode(&r.Meta); err != nil {
		r.Err = "frontmatter の項目が読めない: " + err.Error()
		return r
	}
	r.ID = r.Meta.ID
	if r.ID == "" {
		r.Err = "id が無い"
	}
	r.Body = d.Body
	r.Excerpt = excerpt(d.Body)
	return r
}

func excerpt(body string) string {
	var parts []string
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		parts = append(parts, l)
	}
	rs := []rune(strings.Join(parts, " "))
	if len(rs) > 300 {
		rs = rs[:300]
	}
	return string(rs)
}

type conflict struct{ ID, Kind, Paths, Detail string }

func findConflicts(all []row) []conflict {
	byID := map[string][]string{}
	var out []conflict
	for _, r := range all {
		if r.Err != "" {
			out = append(out, conflict{ID: r.ID, Kind: "parse-error", Paths: r.Path, Detail: r.Err})
			continue
		}
		byID[r.ID] = append(byID[r.ID], r.Path)
	}
	ids := make([]string, 0, len(byID))
	for id, ps := range byID {
		if len(ps) > 1 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		out = append(out, conflict{ID: id, Kind: "duplicate-id", Paths: strings.Join(byID[id], "\n"), Detail: "同じ id のファイルが複数ある"})
	}
	return out
}

func openFresh(path string) (*sql.DB, error) {
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{`PRAGMA journal_mode=OFF`, `PRAGMA synchronous=OFF`} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

// librarySchemaVersion goes up when librarySchema or what is put into it changes. Tables and columns are
// only added: an app that is older than the index keeps working. 2: cards.
const librarySchemaVersion = 2

const librarySchema = `
CREATE TABLE items (
  id TEXT PRIMARY KEY, path TEXT NOT NULL, type TEXT, title TEXT, url TEXT, site TEXT, status TEXT,
  created TEXT, updated TEXT, published TEXT, thumbnail TEXT, excerpt TEXT, capture_state TEXT,
  watch_state TEXT, in_playlist INTEGER NOT NULL DEFAULT 0, video_id TEXT, channel TEXT,
  channel_name TEXT, duration INTEGER, shorts INTEGER
);
CREATE INDEX items_status_created ON items(status, created DESC);
CREATE INDEX items_type_created ON items(type, created DESC);
CREATE INDEX items_url ON items(url);
CREATE INDEX items_watch ON items(watch_state, published);
CREATE TABLE item_collections (item_id TEXT NOT NULL, collection_id TEXT NOT NULL, PRIMARY KEY(item_id, collection_id)) WITHOUT ROWID;
CREATE INDEX item_collections_c ON item_collections(collection_id);
CREATE TABLE item_tags (item_id TEXT NOT NULL, tag TEXT NOT NULL, PRIMARY KEY(item_id, tag)) WITHOUT ROWID;
CREATE INDEX item_tags_t ON item_tags(tag);
CREATE TABLE collections (
  id TEXT PRIMARY KEY, path TEXT NOT NULL, title TEXT, kind TEXT, "order" INTEGER, sort TEXT, url TEXT,
  created TEXT, updated TEXT, excerpt TEXT
);
CREATE TABLE collection_parents (collection_id TEXT NOT NULL, parent_id TEXT NOT NULL, PRIMARY KEY(collection_id, parent_id)) WITHOUT ROWID;
CREATE TABLE cards (item_id TEXT PRIMARY KEY, text TEXT, images TEXT, quote_author TEXT, quote_text TEXT) WITHOUT ROWID;
CREATE TABLE conflicts (id TEXT, kind TEXT NOT NULL, paths TEXT, detail TEXT);
CREATE VIRTUAL TABLE items_fts USING fts5(title, url, tags, excerpt, tokenize='trigram');
`

func writeLibrary(path string, all []row, conflicts []conflict) error {
	db, err := openFresh(path)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(librarySchema); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, r := range all {
		if r.Err != "" || seen[r.ID] {
			continue // a duplicated id: the first file (by path) wins, the rest are in conflicts
		}
		seen[r.ID] = true
		m := r.Meta
		if m.Type == "collection" {
			if _, err := tx.Exec(`INSERT INTO collections VALUES(?,?,?,?,?,?,?,?,?,?)`,
				r.ID, r.Path, m.Title, m.Kind, m.Order, m.Sort, nullStr(m.URL), m.Created, m.Updated, r.Excerpt); err != nil {
				return err
			}
			for _, p := range m.Parents {
				if _, err := tx.Exec(`INSERT OR IGNORE INTO collection_parents VALUES(?,?)`, r.ID, p); err != nil {
					return err
				}
			}
			continue
		}
		shorts := 0
		if m.Video.Shorts {
			shorts = 1
		}
		var vid, ch, chn any
		var dur, sh any
		watch := nullStr(m.Watch.State)
		if m.Type == "video" {
			vid, ch, chn, dur, sh = nullStr(m.Video.ID), nullStr(m.Video.Channel), nullStr(m.Video.Name), m.Video.Duration, shorts
		}
		if _, err := tx.Exec(`INSERT INTO items(id,path,type,title,url,site,status,created,updated,published,thumbnail,excerpt,
			capture_state,watch_state,in_playlist,video_id,channel,channel_name,duration,shorts)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,?,?,?,?,?)`,
			r.ID, r.Path, m.Type, m.Title, nullStr(m.URL), nullStr(m.Site), m.Status, m.Created, m.Updated,
			nullStr(m.Published), nullStr(m.Thumbnail), r.Excerpt, nullStr(m.Capture.State), watch, vid, ch, chn, dur, sh); err != nil {
			return err
		}
		if err := writeCard(tx, r); err != nil {
			return err
		}
		for _, c := range m.Collections {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO item_collections VALUES(?,?)`, r.ID, c); err != nil {
				return err
			}
		}
		for _, t := range m.Tags {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO item_tags VALUES(?,?)`, r.ID, t); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO items_fts(rowid,title,url,tags,excerpt) VALUES((SELECT rowid FROM items WHERE id=?),?,?,?,?)`,
			r.ID, m.Title, m.URL, strings.Join(m.Tags, " "), r.Excerpt); err != nil {
			return err
		}
	}
	for _, c := range conflicts {
		if _, err := tx.Exec(`INSERT INTO conflicts VALUES(?,?,?,?)`, nullStr(c.ID), c.Kind, c.Paths, c.Detail); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.Exec(`PRAGMA user_version=1`)
	return err
}

// writeCard keeps what the app shows of a post of X on its wall, taken from "## 本文" only: the excerpt
// has the person's notes and the summary in it, and only the first picture is in the frontmatter. A
// post that is gone has no pictures here, because its text was replaced.
func writeCard(tx *sql.Tx, r row) error {
	if !urlnorm.IsXPost(r.Meta.URL) {
		return nil
	}
	section, _ := doc.SectionText(r.Body, "本文")
	c := xpost.ParseBody(section, r.Meta.X.Source)
	images := c.Images
	if images == nil {
		images = []string{}
	}
	ij, err := json.Marshal(images)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO cards VALUES(?,?,?,?,?)`, r.ID, cut(c.Text, 600), string(ij), nullStr(c.QuoteAuthor), nullStr(cut(c.QuoteText, 300)))
	return err
}

// cut keeps the first n characters. A cut text ends with "…".
func cut(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return strings.TrimSpace(string(rs[:n])) + "…"
}

func writeFulltext(path string, all []row) error {
	db, err := openFresh(path)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE VIRTUAL TABLE fts USING fts5(id UNINDEXED, body, tokenize='trigram')`); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, r := range all {
		if r.Err != "" || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		text := r.Meta.Title + "\n" + r.Body
		if _, err := tx.Exec(`INSERT INTO fts(id, body) VALUES(?,?)`, r.ID, text); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.Exec(`PRAGMA user_version=1`)
	return err
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// WriteIngestStatus stores v as the "ingest" block of index/manifest.json. It does
// nothing when no manifest has been published yet.
func WriteIngestStatus(root string, v any) error { return writeBlock(root, "ingest", v) }

// WriteSummarizeStatus stores v as the "summarize" block of index/manifest.json (same rules).
func WriteSummarizeStatus(root string, v any) error { return writeBlock(root, "summarize", v) }

// WriteXStatus stores v as the "x" block of index/manifest.json (same rules).
func WriteXStatus(root string, v any) error { return writeBlock(root, "x", v) }

// RemoveXStatus deletes the "x" block of index/manifest.json (nothing when there is no manifest).
func RemoveXStatus(root string) error { return removeBlock(root, "x") }

func removeBlock(root, key string) error {
	p := filepath.Join(root, "index", "manifest.json")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if _, ok := m[key]; !ok {
		return nil
	}
	delete(m, key)
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return doc.WriteFileAtomic(p, append(out, '\n'))
}

func writeBlock(root, key string, v any) error {
	p := filepath.Join(root, "index", "manifest.json")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m[key] = raw
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return doc.WriteFileAtomic(p, append(out, '\n'))
}
