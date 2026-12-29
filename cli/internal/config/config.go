// Package config resolves where terrier reads and writes (XDG).
package config

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v
	}
	return filepath.Join(home(), fallback)
}

// ConfigFile is $XDG_CONFIG_HOME/terrier/config.toml.
func ConfigFile() string {
	return filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "terrier", "config.toml")
}

// CacheDir is $XDG_CACHE_HOME/terrier (the ingest lock lives here).
func CacheDir() string {
	return filepath.Join(xdg("XDG_CACHE_HOME", ".cache"), "terrier")
}

// StateDir is $XDG_STATE_HOME/terrier.
func StateDir() string {
	return filepath.Join(xdg("XDG_STATE_HOME", ".local/state"), "terrier")
}

// PicturesDir is where the Mac app (dev.shiroinock.terrier) keeps small copies of the pictures of X, one
// folder for an item. The place is fixed by the app, and the same for every way the CLI is started.
// "" on other systems.
func PicturesDir() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	return filepath.Join(home(), "Library", "Caches", "dev.shiroinock.terrier", "images")
}

// expand handles a leading "~/".
func expand(p string) string {
	if p == "~" {
		return home()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home(), p[2:])
	}
	return p
}

// Root resolves the library root: flag value, then $TERRIER_ROOT, then
// "root" in config.toml. There is deliberately no default, so nothing is
// written to a real iCloud folder by accident.
func Root(flagValue string) (string, error) {
	if flagValue != "" {
		return filepath.Abs(expand(flagValue))
	}
	if v := os.Getenv("TERRIER_ROOT"); v != "" {
		return filepath.Abs(expand(v))
	}
	if v, err := readRoot(ConfigFile()); err == nil && v != "" {
		return filepath.Abs(expand(v))
	}
	return "", errors.New("置き場のパスが決まらない: --root、$TERRIER_ROOT、または " + ConfigFile() + " の root を指定する")
}

// readRoot reads `root = "..."` from a TOML file (only that key is supported).
func readRoot(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			break // only top-level keys
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "root" {
			continue
		}
		v = strings.TrimSpace(v)
		if v != "" && (v[0] == '"' || v[0] == '\'') {
			if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
				return v[1 : 1+end], nil
			}
			return "", errors.New("root の引用符が閉じていない")
		}
		if i := strings.Index(v, "#"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		return v, nil
	}
	return "", sc.Err()
}
