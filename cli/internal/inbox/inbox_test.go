package inbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteParseList(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 7, 0, 12, 33, 0, time.UTC)
	p, err := Write(root, Entry{URL: "https://example.com/a", Note: "メモ", Collections: []string{"機械学習"}, Tags: []string{"x"}, Source: "cli"}, "my mac!", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(p), "20261207T001233Z-my-mac--") {
		t.Errorf("名前: %s", p)
	}
	e, err := Parse(p)
	if err != nil || e.URL != "https://example.com/a" || e.Note != "メモ" || e.Collections[0] != "機械学習" {
		t.Fatalf("%+v %v", e, err)
	}
	txt := filepath.Join(root, "inbox", "20261207T000000Z-sc-aaaa.txt")
	_ = os.WriteFile(txt, []byte("https://example.com/b\r\nメモ1\r\nメモ2\r\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "inbox", ".hidden.json"), []byte("{}"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "inbox", "done"), 0o755)
	l, _ := List(root)
	if len(l) != 2 || l[0] != txt {
		t.Fatalf("List=%v", l)
	}
	if e, err := Parse(txt); err != nil || e.URL != "https://example.com/b" || e.Note != "メモ1\nメモ2" {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := Write(root, Entry{}, "x", now); err == nil {
		t.Error("空の項目が通った")
	}
	if _, err := Write(root, Entry{URL: "ftp://x"}, "x", now); err == nil {
		t.Error("ftp が通った")
	}
	if l, err := List(t.TempDir()); err != nil || len(l) != 0 {
		t.Errorf("受付箱が無い: %v %v", l, err)
	}
}
