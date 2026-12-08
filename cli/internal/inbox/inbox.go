// Package inbox reads and writes the inbox.
package inbox

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/urlnorm"
)

const maxSize = 1 << 20

// Entry is one inbox file.
type Entry struct {
	Path        string   `json:"-"`
	V           int      `json:"v"`
	URL         string   `json:"url,omitempty"`
	Title       string   `json:"title,omitempty"`
	Note        string   `json:"note,omitempty"`
	Collections []string `json:"collections,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Source      string   `json:"source,omitempty"`
	Created     string   `json:"created,omitempty"`
}

// List returns the inbox files (*.json and *.txt), oldest name first.
func List(root string) ([]string, error) {
	ents, err := os.ReadDir(filepath.Join(root, "inbox"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasPrefix(n, ".") {
			continue
		}
		if ext := strings.ToLower(filepath.Ext(n)); ext == ".json" || ext == ".txt" {
			out = append(out, filepath.Join(root, "inbox", n))
		}
	}
	sort.Strings(out)
	return out, nil
}

// Parse reads one inbox file. A .txt file has the URL on the first line and
// the note on the following lines.
func Parse(path string) (*Entry, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() > maxSize {
		return nil, errors.New("ファイルが大きすぎる")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	e := &Entry{Path: path}
	if strings.EqualFold(filepath.Ext(path), ".txt") {
		lines := strings.SplitN(strings.ReplaceAll(strings.TrimPrefix(string(b), "\ufeff"), "\r\n", "\n"), "\n", 2)
		e.V = 1
		e.URL = strings.TrimSpace(lines[0])
		if len(lines) == 2 {
			e.Note = strings.TrimSpace(lines[1])
		}
	} else {
		// Shortcuts writes v as a Number: accept 1, 1.0 and "1"
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(bytes.TrimPrefix(b, []byte("\ufeff")), &raw); err != nil {
			return nil, fmt.Errorf("JSON が読めない: %w", err)
		}
		if rv, ok := raw["v"]; ok {
			f, perr := strconv.ParseFloat(strings.Trim(strings.TrimSpace(string(rv)), `"`), 64)
			if perr != nil || f != float64(int(f)) {
				return nil, fmt.Errorf("v が読めない(%s)", rv)
			}
			raw["v"] = json.RawMessage(strconv.Itoa(int(f)))
		}
		nb, _ := json.Marshal(raw)
		if err := json.Unmarshal(nb, e); err != nil {
			return nil, fmt.Errorf("JSON が読めない: %w", err)
		}
		if e.V != 1 {
			return nil, fmt.Errorf("v が 1 でない(%d)", e.V)
		}
	}
	e.URL = strings.TrimSpace(e.URL)
	if e.URL == "" && strings.TrimSpace(e.Note) == "" {
		return nil, errors.New("url も note も無い")
	}
	if e.URL != "" {
		if _, err := urlnorm.Normalize(e.URL); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Write puts a new entry into the inbox and returns its path.
func Write(root string, e Entry, device string, now time.Time) (string, error) {
	e.V = 1
	if e.Created == "" {
		e.Created = now.Format(time.RFC3339)
	}
	if e.URL != "" {
		if _, err := urlnorm.Normalize(e.URL); err != nil {
			return "", err
		}
	} else if strings.TrimSpace(e.Note) == "" {
		return "", errors.New("url も note も無い")
	}
	var r [2]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	if device == "" {
		device = "cli"
	}
	name := now.UTC().Format("20060102T150405Z") + "-" + sanitize(device) + "-" + hex.EncodeToString(r[:]) + ".json"
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return "", fmt.Errorf("置き場 %s が開けない(作らずに止める)", root)
	}
	dir := filepath.Join(root, "inbox")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return "", err
	}
	// write under a dot name (List skips it) and rename, so a reader never sees half a file
	p := filepath.Join(dir, name)
	tmp := filepath.Join(dir, "."+name+".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return p, nil
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}
