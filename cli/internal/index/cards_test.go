package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const postSrc = "---\nid: 01jfa2n4w8k3m5q7r9s1t2v6xz\ntype: clip\ntitle: 見本\nurl: https://x.com/mihon/status/12\nsite: x.com\nstatus: inbox\ncreated: 2026-12-21T09:20:11+09:00\nupdated: 2026-12-21T09:20:11+09:00\n---\n## メモ\n\n自分のメモ\n\n## 本文\n\n投稿の文。\n\n![画像](https://pbs.twimg.com/media/a.jpg)\n\n![画像](https://pbs.twimg.com/media/b.jpg)\n\n> **引用:** 見本 (@m) · 2026-12-20\n>\n> 元の投稿\n>\n> https://x.com/m/status/9\n\n投稿: 2026-12-21 09:00(JST)\n"

func TestCards(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	post := "items/clip/2026/12/01jfa2n4w8k3m5q7r9s1t2v6xz-a.md"
	write(t, root, post, postSrc)
	write(t, root, "items/clip/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a.md", clipSrc)
	if _, err := Build(Options{Root: root, StateDir: state}); err != nil {
		t.Fatal(err)
	}
	lib := openRO(t, filepath.Join(root, "index/library.sqlite"))
	if got := one(t, lib, `SELECT count(*) FROM cards`); got != "1" {
		t.Errorf("カードは X の投稿だけ: %q", got)
	}
	want := `投稿の文。|["https://pbs.twimg.com/media/a.jpg","https://pbs.twimg.com/media/b.jpg"]|見本 (@m)|元の投稿`
	if got := one(t, lib, `SELECT text||'|'||images||'|'||quote_author||'|'||quote_text FROM cards`); got != want {
		t.Errorf("card=%q", got)
	}

	// 中身を消した投稿には、画像も引用も残らない
	i := strings.Index(postSrc, "投稿の文。")
	write(t, root, post, postSrc[:i]+"X で消されたか非公開になった(2026-12-29 に確かめた)。\n")
	if _, err := Build(Options{Root: root, StateDir: state}); err != nil {
		t.Fatal(err)
	}
	lib2 := openRO(t, filepath.Join(root, "index/library.sqlite"))
	if got := one(t, lib2, `SELECT images||coalesce(quote_text,'') FROM cards`); got != "[]" {
		t.Errorf("消えた投稿の中身が残った: %q", got)
	}
}

// 前の形の索引は、資料が変わっていなくても、間隔を待たずに出し直す。資料は読み直さない。
func TestOlderLibraryIsPublishedAgain(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	write(t, root, "items/clip/2026/12/01jfa2n4w8k3m5q7r9s1t2v6xz-a.md", postSrc)
	if _, err := Build(Options{Root: root, StateDir: state}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "index/manifest.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "library_schema")
	b, _ = json.Marshal(m)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	o := Options{Root: root, StateDir: state, MinInterval: time.Hour}
	res, err := Build(o)
	if err != nil || !res.Published || res.Reread != 0 {
		t.Fatalf("出し直し: %+v %v", res, err)
	}
	if res, err = Build(o); err != nil || res.Published {
		t.Fatalf("2 回目は出さない: %+v %v", res, err)
	}
}

func TestCut(t *testing.T) {
	if cut("あいう", 3) != "あいう" || cut("あいうえ", 3) != "あいう…" {
		t.Error("cut")
	}
}
