// Package xseen keeps the list of X posts that were already taken in: config/x-seen.tsv in the library.
//
// One line per post: "<post id>\t<first seen, RFC 3339>\t<item id, or empty>". A post stays in the
// list after its item is deleted (the item id is then empty), so it is never taken in again. The file
// lives in the library, so it follows the library to another Mac. Lines that are not understood are
// kept as they are when the file is written back.
package xseen

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
)

// Entry is one line.
type Entry struct {
	PostID string
	At     string // first seen (RFC 3339); kept as written
	ItemID string // "" when the item was deleted (a tombstone) or is not known
}

// Set is the whole file.
type Set struct {
	path    string
	byID    map[string]*Entry
	order   []string // post ids, as in the file
	extra   []string // lines that are not entries (comments, lines of a newer format)
	dups    []string // second lines of a post id (a conflicted copy); written after the entries, so the first still wins
	Skipped int      // lines that could not be understood when loading (kept in extra)
}

var postID = regexp.MustCompile(`^[0-9]{1,20}$`)

// Path is the place of the file in a library.
func Path(root string) string { return filepath.Join(root, "config", "x-seen.tsv") }

// Load reads the file; a file that does not exist is an empty set.
func Load(root string) (*Set, error) {
	s := &Set{path: Path(root), byID: map[string]*Entry{}}
	b, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			s.extra = append(s.extra, line)
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 2 || !postID.MatchString(f[0]) {
			s.extra = append(s.extra, line)
			s.Skipped++
			continue
		}
		if _, dup := s.byID[f[0]]; dup {
			// the first line wins; the other is kept as it is (a conflicted copy may carry state)
			s.dups = append(s.dups, line)
			continue
		}
		e := &Entry{PostID: f[0], At: f[1]}
		if len(f) >= 3 {
			e.ItemID = strings.TrimSpace(f[2])
		}
		s.byID[f[0]] = e
		s.order = append(s.order, f[0])
	}
	if err := sc.Err(); err != nil {
		return nil, err // a half-read set must not be saved over the file
	}
	return s, nil
}

// Has reports whether the post was taken in once (even if its item is gone now).
func (s *Set) Has(id string) bool { _, ok := s.byID[id]; return ok }

// Get returns the entry of a post.
func (s *Set) Get(id string) (Entry, bool) {
	e, ok := s.byID[id]
	if !ok {
		return Entry{}, false
	}
	return *e, true
}

// Len is the number of posts.
func (s *Set) Len() int { return len(s.order) }

// Add records a post and the item it became. An entry that exists keeps its first-seen time and
// takes the new item id (an empty item id leaves it as it was).
func (s *Set) Add(id string, at time.Time, itemID string) {
	if !postID.MatchString(id) {
		return
	}
	if e, ok := s.byID[id]; ok {
		if itemID != "" {
			e.ItemID = itemID
		}
		return
	}
	s.byID[id] = &Entry{PostID: id, At: doc.Stamp(at), ItemID: itemID}
	s.order = append(s.order, id)
}

// ForgetItem empties the item id of a post: its item was deleted, so the post stays as a tombstone.
func (s *Set) ForgetItem(id string) {
	if e, ok := s.byID[id]; ok {
		e.ItemID = ""
	}
}

// Entries are all the entries, in the order of the file.
func (s *Set) Entries() []Entry {
	out := make([]Entry, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, *s.byID[id])
	}
	return out
}

// Save writes the file back atomically. Nothing is written when the set is empty and the file is
// not there.
func (s *Set) Save() error {
	if len(s.order) == 0 && len(s.extra) == 0 && len(s.dups) == 0 {
		if _, err := os.Stat(s.path); err != nil {
			return nil
		}
	}
	var b strings.Builder
	extra := append([]string(nil), s.extra...)
	sort.SliceStable(extra, func(i, j int) bool { return strings.HasPrefix(extra[i], "#") && !strings.HasPrefix(extra[j], "#") })
	for _, l := range extra {
		b.WriteString(l + "\n")
	}
	for _, id := range s.order {
		e := s.byID[id]
		b.WriteString(e.PostID + "\t" + e.At + "\t" + e.ItemID + "\n")
	}
	for _, l := range s.dups {
		b.WriteString(l + "\n")
	}
	return doc.WriteFileAtomic(s.path, []byte(b.String()))
}
