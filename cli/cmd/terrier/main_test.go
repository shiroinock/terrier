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
	if err := run([]string{"launchd", "plist", "--root", root, "--bin", "/bin/terrier", "--log", "/tmp/x.log", "--job", "x-sync"}); err != nil {
		t.Errorf("x-sync の plist: %v", err)
	}
	if err := run([]string{"launchd", "plist", "--root", root, "--bin", "/bin/terrier", "--log", "/tmp/x.log", "--job", "x-sync", "--claude", "/bin/claude"}); err == nil {
		t.Error("x-sync に --claude が通った")
	}
	if err := run([]string{"launchd", "plist", "--root", root, "--bin", "/bin/terrier", "--log", "/tmp/x.log", "--state-home", "rel"}); err == nil {
		t.Error("相対の --state-home が通った")
	}
	if err := run([]string{"capture", "not-an-id", "--root", root}); err == nil {
		t.Error("不正な id が通った")
	}
}

// 手元の TERRIER_X_TOKEN_STORE は x-sync の plist にだけ写る。間違った値が ingest の plist を壊さない。
func TestTokenStoreEnvOnlyReachesTheXJob(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TERRIER_X_TOKEN_STORE", "File")
	base := []string{"launchd", "plist", "--root", root, "--bin", "/bin/terrier", "--log", "/tmp/x.log"}
	if err := run(append(append([]string{}, base...), "--job", "ingest")); err != nil {
		t.Errorf("ingest の plist が環境変数で壊れた: %v", err)
	}
	if err := run(append(append([]string{}, base...), "--job", "x-sync")); err == nil {
		t.Error("x-sync に不正な環境変数が通った")
	}
	if err := run(append(append([]string{}, base...), "--job", "x-rescan")); err == nil {
		t.Error("x-rescan に不正な環境変数が通った(トークンの置き場が plist に写らない)")
	}
}

// terrier summarize を、偽の claude(TERRIER_CLAUDE)で通す。本物の claude にも X にも出ない。
func TestSummarizeCommandWithAFakeClaude(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("TERRIER_ROOT", "")
	root := filepath.Join(tmp, "terrier")
	item := "---\nid: 01jfa2n4w8k3m5q7r9s1t2v6xz\ntype: clip\ncreated: 2026-12-21T09:00:00+09:00\nupdated: 2026-12-21T09:00:00+09:00\n" +
		"capture:\n  state: done\nx:\n  id: \"1869000000000000000\"\n  name: 作り物\n  username: sample\n  state: active\n---\n## 本文\n\n作り物の本文\n"
	p := filepath.Join(root, "items", "clip", "2026", "12", "01jfa2n4w8k3m5q7r9s1t2v6xz-x.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(item), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(tmp, "claude")
	script := "#!/bin/sh\ncat > /dev/null\nprintf '%s' '{\"is_error\":false,\"structured_output\":{\"points\":[\"作り物の要点\"]},\"modelUsage\":{\"fake-model\":{\"outputTokens\":3}}}'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERRIER_CLAUDE", fake)
	if err := run([]string{"summarize", "--root", root, "--dry-run"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != item {
		t.Fatal("--dry-run で書いた")
	}
	if err := run([]string{"summarize", "--root", root, "--limit", "5"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	for _, want := range []string{"summary:\n  state: draft\n  by: claude\n  model: fake-model\n", "## 要約\n\n<!-- terrier: Claude の下書き", "- 作り物の要点\n\n## 本文"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%q が無い:\n%s", want, b)
		}
	}
	if err := run([]string{"summarize", "01jfa2n4w8k3m5q7r9s1t2v6xz", "extra"}); err == nil {
		t.Error("余計な引数が通った")
	}
}

func TestLaunchdPlistXRescanAndClaudeIsRefused(t *testing.T) {
	root := t.TempDir()
	base := []string{"launchd", "plist", "--root", root, "--bin", "/bin/terrier", "--log", "/tmp/x.log", "--job", "x-rescan"}
	if err := run(base); err != nil {
		t.Errorf("x-rescan の plist: %v", err)
	}
	if err := run(append(append([]string{}, base...), "--claude", "/bin/claude")); err == nil {
		t.Error("x-rescan に --claude が通った")
	}
}
