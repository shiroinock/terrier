package index

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const clipSrc = "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: clip\ntitle: Transformer の推論を速くする\nurl: https://example.com/a\nsite: example.com\ncollections: [01hx2kq8w3e5r7t9y1v3j5m7pa]\ntags: [機械学習, 推論]\nstatus: inbox\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\ncapture: {state: done}\n---\n## メモ\n\n自分のメモ\n\n## 本文\n\nattention の計算量を減らす。\n"

const vidSrc = "---\nid: 01jeq5p9q4z1x6w0d8r2e3f7hk\ntype: video\ntitle: 某動画\nurl: https://www.youtube.com/watch?v=dQw4w9WgXcQ\nstatus: inbox\ncreated: 2026-12-07T11:00:00+09:00\nupdated: 2026-12-07T11:00:00+09:00\nvideo: {id: dQw4w9WgXcQ, channel_name: 某チャンネル, duration: 512, shorts: false}\nwatch: {state: unwatched, at: null, by: null}\n---\n"

const colSrc = "---\nid: 01hx2kq8w3e5r7t9y1v3j5m7pa\ntype: collection\ntitle: 機械学習\nkind: normal\nparents: []\norder: 3\nsort: added_desc\ncreated: 2026-11-01T09:00:00+09:00\nupdated: 2026-11-01T09:00:00+09:00\n---\n説明。\n"

func openRO(t *testing.T, p string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func one(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var s sql.NullString
	if err := db.QueryRow(q, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s.String
}

func TestBuild(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	write(t, root, "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a.md", clipSrc)
	write(t, root, "items/video/某チャンネル/01jeq5p9q4z1x6w0d8r2e3f7hk-v.md", vidSrc)
	write(t, root, "collections/01hx2kq8w3e5r7t9y1v3j5m7pa-ml.md", colSrc)
	write(t, root, "items/clip/2026/12/broken.md", "---\nid: [\n---\n")
	write(t, root, "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a 2.md", clipSrc) // 衝突コピー
	write(t, root, "vault/v/items/01jeq3m7k2x9v4t8b6n0c1d5fj-a.md", clipSrc)        // 保管庫は見ない

	res, err := Build(Options{Root: root, StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	if res.Items != 2 || res.Collections != 1 || res.Conflicts != 2 || !res.Published || res.Generation != 1 {
		t.Fatalf("結果: %+v", res)
	}

	lib := openRO(t, filepath.Join(root, "index/library.sqlite"))
	if got := one(t, lib, `SELECT title FROM items WHERE id='01jeq5p9q4z1x6w0d8r2e3f7hk'`); got != "某動画" {
		t.Errorf("title=%q", got)
	}
	if got := one(t, lib, `SELECT watch_state||'/'||duration||'/'||channel_name FROM items WHERE type='video'`); got != "unwatched/512/某チャンネル" {
		t.Errorf("video=%q", got)
	}
	if got := one(t, lib, `SELECT group_concat(tag) FROM item_tags WHERE item_id='01jeq3m7k2x9v4t8b6n0c1d5fh'`); !strings.Contains(got, "推論") {
		t.Errorf("tags=%q", got)
	}
	if got := one(t, lib, `SELECT collection_id FROM item_collections`); got != "01hx2kq8w3e5r7t9y1v3j5m7pa" {
		t.Errorf("collection=%q", got)
	}
	if got := one(t, lib, `SELECT excerpt FROM items WHERE type='clip'`); !strings.HasPrefix(got, "自分のメモ attention") {
		t.Errorf("excerpt=%q", got)
	}
	if got := one(t, lib, `SELECT path FROM items WHERE type='clip'`); strings.Contains(got, root) || !strings.HasPrefix(got, "items/clip/") {
		t.Errorf("path は置き場からの相対パス: %q", got)
	}
	// FTS(trigram): 3 字以上は当たる、2 字は当たらず LIKE に落とす
	if got := one(t, lib, `SELECT count(*) FROM items_fts WHERE items_fts MATCH '推論を速'`); got != "1" {
		t.Errorf("fts 3 字=%q", got)
	}
	if got := one(t, lib, `SELECT count(*) FROM items WHERE title LIKE '%推論%'`); got != "1" {
		t.Errorf("like=%q", got)
	}
	if got := one(t, lib, `SELECT group_concat(kind) FROM conflicts`); !strings.Contains(got, "duplicate-id") || !strings.Contains(got, "parse-error") {
		t.Errorf("conflicts=%q", got)
	}
	ft := openRO(t, filepath.Join(root, "index/fulltext.sqlite"))
	if got := one(t, ft, `SELECT id FROM fts WHERE fts MATCH 'attention'`); got != "01jeq3m7k2x9v4t8b6n0c1d5fh" {
		t.Errorf("fulltext=%q", got)
	}

	// manifest の sha256 が本物と合う
	var man Manifest
	b, _ := os.ReadFile(filepath.Join(root, "index/manifest.json"))
	if err := json.Unmarshal(b, &man); err != nil {
		t.Fatal(err)
	}
	for name, fi := range man.Files {
		sum, size, _ := sha(filepath.Join(root, "index", name))
		if sum != fi.SHA256 || size != fi.Bytes {
			t.Errorf("%s の manifest が合わない", name)
		}
	}
	if man.Generation != 1 || man.Counts["items"] != 2 {
		t.Errorf("manifest: %+v", man)
	}
	if ents, _ := filepath.Glob(filepath.Join(root, "index", "*.tmp")); len(ents) != 0 {
		t.Errorf("tmp が残った: %v", ents)
	}

	// 変わりが無ければ出し直さない
	res, err = Build(Options{Root: root, StateDir: state})
	if err != nil || res.Published || res.Reread != 0 || res.Generation != 1 {
		t.Fatalf("2 回目: %+v %v", res, err)
	}

	// 1 件編集、1 件削除 → 差分だけ読んで世代が進む
	write(t, root, "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a.md", strings.Replace(clipSrc, "Transformer の推論を速くする", "題を変えた", 1)+"追記\n")
	_ = os.Remove(filepath.Join(root, "items/clip/2026/12/broken.md"))
	_ = os.Remove(filepath.Join(root, "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a 2.md"))
	res, err = Build(Options{Root: root, StateDir: state})
	if err != nil || !res.Published || res.Reread != 1 || res.Removed != 2 || res.Generation != 2 || res.Conflicts != 0 {
		t.Fatalf("3 回目: %+v %v", res, err)
	}
	lib2 := openRO(t, filepath.Join(root, "index/library.sqlite"))
	if got := one(t, lib2, `SELECT title FROM items WHERE id='01jeq3m7k2x9v4t8b6n0c1d5fh'`); got != "題を変えた" {
		t.Errorf("反映されない: %q", got)
	}

	// --full は全件を読み直す
	res, err = Build(Options{Root: root, StateDir: state, Full: true})
	if err != nil || res.Reread != 3 {
		t.Fatalf("full: %+v %v", res, err)
	}
}

func TestBuildNeedsRoot(t *testing.T) {
	if _, err := Build(Options{Root: filepath.Join(t.TempDir(), "none"), StateDir: t.TempDir()}); err == nil {
		t.Fatal("置き場が無いのに通った")
	}
}

func TestDanglingSymlinkDoesNotAbort(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	write(t, root, "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a.md", clipSrc)
	if err := os.Symlink(filepath.Join(root, "none.md"), filepath.Join(root, "items/clip/2026/12/dangling.md")); err != nil {
		t.Fatal(err)
	}
	res, err := Build(Options{Root: root, StateDir: state})
	if err != nil || res.Items != 1 || res.Conflicts != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestNewDanglingSymlinkChangesOutput(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	write(t, root, "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a.md", clipSrc)
	if _, err := Build(Options{Root: root, StateDir: state}); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(filepath.Join(root, "none.md"), filepath.Join(root, "items/clip/2026/12/x.md"))
	res, err := Build(Options{Root: root, StateDir: state})
	if err != nil || !res.Published || res.Conflicts != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestBrokenFileIsRetriedWithoutMtimeChange(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	p := "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a.md"
	write(t, root, p, clipSrc)
	if err := os.Chmod(filepath.Join(root, p), 0); err != nil {
		t.Fatal(err)
	}
	res, err := Build(Options{Root: root, StateDir: state})
	if err != nil || res.Conflicts != 1 || res.Items != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if err := os.Chmod(filepath.Join(root, p), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = Build(Options{Root: root, StateDir: state})
	if err != nil || res.Items != 1 || res.Conflicts != 0 || !res.Published {
		t.Fatalf("直しても戻らない: %+v %v", res, err)
	}
}

func TestIcloudPlaceholder(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	write(t, root, "items/clip/2026/12/.x.md.icloud", "")
	res, err := Build(Options{Root: root, StateDir: state})
	if err != nil || res.Conflicts != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}
