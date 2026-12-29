package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRun(t *testing.T) {
	root := t.TempDir()
	ok := "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: note\n---\nx\n"
	put(t, root, "items/note/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a.md", ok)
	put(t, root, "items/note/2026/12/01jeq3m7k2x9v4t8b6n0c1d5fh-a 2.md", ok)
	put(t, root, "items/note/2026/12/broken.md", "---\nid: [\n---\n")
	put(t, root, "items/note/2026/12/noid.md", "---\ntype: note\n---\n")
	put(t, root, "items/note/2026/12/.gone.md.icloud", "")
	put(t, root, "collections/01hx2kq8w3e5r7t9y1v3j5m7pa-c.md", "---\nid: 01hx2kq8w3e5r7t9y1v3j5m7pa\ntype: collection\n---\n")
	rep, err := Run(root)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files != 5 || len(rep.Duplicates) != 1 || len(rep.Duplicates[0]) != 2 || len(rep.Broken) != 2 || len(rep.NotDownloaded) != 1 || rep.Problems() != 4 {
		t.Fatalf("%+v", rep)
	}
	if s := rep.Summary(); !strings.Contains(s, "衝突コピー): 1 組") || !strings.Contains(s, ".gone.md.icloud") {
		t.Errorf("summary:\n%s", s)
	}
	clean := t.TempDir()
	put(t, clean, "items/note/a.md", ok)
	put(t, clean, "vault/v/changes/x.vault", "暗号文") // 保管庫は見ない
	put(t, clean, "vault/v/items/a.md", ok)
	if rep, _ := Run(clean); rep.Problems() != 0 || rep.Files != 1 {
		t.Errorf("問題の無い置き場: %+v", rep)
	}
	if _, err := Run(filepath.Join(root, "none")); err == nil {
		t.Error("置き場が無いのに通った")
	}
}
