package ingest

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func holdLock(t *testing.T, cache string) func() {
	t.Helper()
	_ = os.MkdirAll(cache, 0o755)
	f, err := os.OpenFile(filepath.Join(cache, "ingest.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	return func() { f.Close() }
}
