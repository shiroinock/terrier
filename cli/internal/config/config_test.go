package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootOrder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "cfg"))
	t.Setenv("TERRIER_ROOT", "")
	if _, err := Root(""); err == nil {
		t.Fatal("既定が無いのに通った")
	}
	if err := os.MkdirAll(filepath.Join(dir, "cfg", "terrier"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ConfigFile(), []byte("# c\nroot = \"/a/b\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ConfigFile(), []byte("root = \"/a/b\" # iCloud\n[x]\nroot = \"/no\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, _ := Root(""); r != "/a/b" {
		t.Fatalf("config.toml: %s", r)
	}
	t.Setenv("TERRIER_ROOT", "/env")
	if r, _ := Root(""); r != "/env" {
		t.Fatalf("env: %s", r)
	}
	if r, _ := Root("/flag"); r != "/flag" {
		t.Fatalf("flag: %s", r)
	}
	t.Setenv("XDG_STATE_HOME", "/st")
	if StateDir() != "/st/terrier" {
		t.Fatal(StateDir())
	}
}
