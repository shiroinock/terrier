package ingest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/testutil"
)

func TestEnsureCollectionMakesItOnceAndFindsItByTitleOrID(t *testing.T) {
	e := setup(t)
	now := e.now
	lib := e.library(t)
	id, made, err := EnsureCollection(e.root, lib, "X ブックマーク", now)
	if err != nil || !made || id == "" {
		t.Fatalf("%q %v %v", id, made, err)
	}
	// the same library view: found, not made again
	if id2, made, err := EnsureCollection(e.root, lib, " X ブックマーク ", now); err != nil || made || id2 != id {
		t.Errorf("%q %v %v", id2, made, err)
	}
	// a view taken later, by title and by id
	lib2 := e.library(t)
	for _, name := range []string{"X ブックマーク", id} {
		if id3, made, err := EnsureCollection(e.root, lib2, name, now); err != nil || made || id3 != id {
			t.Errorf("%s: %q %v %v", name, id3, made, err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(e.root, "collections", "*.md"))
	if len(files) != 1 {
		t.Fatalf("%v", files)
	}
	b, _ := os.ReadFile(files[0])
	if err := testutil.ValidateFrontmatter(testutil.Schemas(t), b); err != nil {
		t.Errorf("schema: %v", err)
	}
	d, _ := doc.Parse(b)
	if d.String("title") != "X ブックマーク" || d.String("kind") != "normal" || d.String("sort") != "added_desc" {
		t.Errorf("%s", b)
	}
	if _, _, err := EnsureCollection(e.root, lib, "  ", now); err == nil {
		t.Error("空の名前で作れた")
	}
}

func TestEnsureCollectionStopsWhenFilesCannotBeRead(t *testing.T) {
	e := setup(t)
	bad := filepath.Join(e.root, "collections", "01hx2kq8w3e5r7t9y1v3j5m7pa-壊れた.md")
	_ = os.MkdirAll(filepath.Dir(bad), 0o755)
	_ = os.WriteFile(bad, []byte("---\n: : not yaml\n"), 0o644)
	r, err := index.Build(index.Options{Root: e.root, StateDir: e.state, SnapshotOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	lib := NewLibrary(r.Snapshot)
	if lib.Unreadable() == 0 {
		t.Skip("壊れたファイルが数えられていない")
	}
	if _, _, err := EnsureCollection(e.root, lib, "X ブックマーク", time.Now()); err == nil || !strings.Contains(err.Error(), "読めない") {
		t.Errorf("%v", err)
	}
}

func TestTryLockDoesNotWait(t *testing.T) {
	dir := t.TempDir()
	unlock, ok, err := TryLock(dir)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if _, ok2, err := TryLock(dir); err != nil || ok2 {
		t.Errorf("2 つ目が取れた: %v %v", ok2, err)
	}
	unlock()
	if u, ok3, err := TryLock(dir); err != nil || !ok3 {
		t.Errorf("%v %v", ok3, err)
	} else {
		u()
	}
}
