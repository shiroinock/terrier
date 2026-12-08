package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// 試験用の nou の書き出し → import → index build を、一時ディレクトリの上で通す。
func TestEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("TERRIER_ROOT", "")
	sqlText, err := os.ReadFile("../../internal/nou/testdata/nou-fixture.sql")
	if err != nil {
		t.Fatal(err)
	}
	dbp := filepath.Join(tmp, "nou.db")
	db, _ := sql.Open("sqlite", dbp)
	if _, err := db.Exec(string(sqlText)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	root := filepath.Join(tmp, "terrier")
	if err := run([]string{"nou", "import", "--db", dbp, "--root", root}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"index", "build", "--root", root}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"AGENTS.md", "CLAUDE.md", "index/library.sqlite", "index/fulltext.sqlite", "index/manifest.json", "nou-export/import-report.md"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("%s が無い", f)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "CLAUDE.md")); string(b) != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "AGENTS.md")); !strings.Contains(string(b), "してはいけないこと") {
		t.Error("AGENTS.md の中身")
	}
	// 索引や状態は XDG と置き場の中だけに書く
	if m, _ := filepath.Glob(filepath.Join(tmp, "state", "terrier", "index-work-*.sqlite")); len(m) != 1 {
		t.Errorf("作業用の状態が XDG に無い: %v", m)
	}
}

func TestNoRootIsAnError(t *testing.T) {
	t.Setenv("TERRIER_ROOT", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := run([]string{"index", "build"}); err == nil {
		t.Fatal("置き場が決まらないのに通った")
	}
	if err := run([]string{"bogus"}); err == nil {
		t.Fatal("知らないコマンドが通った")
	}
}

func TestIngestCommands(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("TERRIER_ROOT", "")
	root := filepath.Join(tmp, "terrier")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// URL の無いメモなら、ネットワークに出ずに一通り通る
	if err := run([]string{"inbox", "add", "--root", root, "--note", "CLI から入れたメモ", "--tag", "t1", "--tag", "t2"}); err == nil {
		t.Fatal("URL の無い inbox add は引数の数で止まるはず")
	}
	if err := run([]string{"inbox", "add", "https://example.invalid/x", "--root", root, "--note", "メモ"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(root, "inbox", "*.json")); len(m) != 1 {
		t.Fatalf("受付箱: %v", m)
	}
	if err := run([]string{"check", "--root", root}); err != nil {
		t.Fatalf("空の置き場の check: %v", err)
	}
	if err := run([]string{"check", "--root", root, "extra"}); err == nil {
		t.Error("余計な引数が通った")
	}
	if err := run([]string{"launchd", "plist", "--root", root, "--bin", "/bin/terrier", "--log", "/tmp/x.log"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"launchd", "plist", "--root", root, "--bin", "terrier", "--log", "/tmp/x.log"}); err == nil {
		t.Error("相対の --bin が通った")
	}
	if err := run([]string{"capture", "not-an-id", "--root", root}); err == nil {
		t.Error("不正な id が通った")
	}
}
