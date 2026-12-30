// Package handed looks after the copies the Mac app makes when a person hands items to another app. The
// library is in iCloud Drive, which macOS does not let every program read; the copies are outside of it,
// in $XDG_STATE_HOME/terrier/handed, for this user only.
//
// One folder for an item, named after its ID (HandedStore.swift writes it):
//
//	item.md                       the file of the item, as it was. Its time is when it was handed
//	root                          the path of the library it came from
//	<mark of the URL>-<w>x<h>.jpg the small copies of its pictures
//
// This package only finds and deletes. A copy goes after a week, when its item is deleted, and when the
// content of its post is taken out.
package handed

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/ulid"
)

// Life is how long a copy is kept.
const Life = 7 * 24 * time.Hour

const (
	itemFile = "item.md"
	rootFile = "root"
	// what a run of the app that was cut off leaves: ".<something>.tmp"
	leftoverLife = time.Hour
)

// Dir is where the copies are ("" for no state folder).
func Dir(stateDir string) string {
	if stateDir == "" {
		return ""
	}
	return filepath.Join(stateDir, "handed")
}

// Find gives the copy of one item and when it was handed. ok is false when there is none, or it is too old.
func Find(dir, id string, now time.Time) (path string, at time.Time, ok bool) {
	if dir == "" || !ulid.Valid(id) {
		return "", time.Time{}, false
	}
	if fi, err := os.Lstat(filepath.Join(dir, id)); err != nil || !fi.IsDir() {
		return "", time.Time{}, false
	}
	path = filepath.Join(dir, id, itemFile)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) >= Life {
		return "", time.Time{}, false
	}
	return path, fi.ModTime(), true
}

// Expire deletes the copies that are too old, and what was left half made.
func Expire(dir string, now time.Time) error {
	_, err := expire(dir, now)
	return err
}

// expire also gives the IDs of the copies that stay.
func expire(dir string, now time.Time) (left []string, err error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, e := range entries {
		name, old := e.Name(), false
		switch {
		case ulid.Valid(name):
			_, _, ok := Find(dir, name, now)
			old = !ok
		case strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp"):
			fi, ierr := e.Info()
			old = ierr == nil && now.Sub(fi.ModTime()) >= leftoverLife
		default:
			continue // not ours
		}
		if old && ulid.Valid(name) {
			errs = append(errs, removeOld(dir, name, now))
		} else if old {
			errs = append(errs, os.RemoveAll(filepath.Join(dir, name)))
		} else if ulid.Valid(name) {
			left = append(left, name)
		}
	}
	return left, errors.Join(errs...)
}

// removeOld deletes a copy that was seen to be too old. The app may put a new one in its place at any time, so
// it is first moved aside and looked at again.
func removeOld(dir, id string, now time.Time) error {
	aside, err := os.MkdirTemp(dir, ".old-*.tmp")
	if err != nil {
		return err
	}
	defer os.RemoveAll(aside)
	place, moved := filepath.Join(dir, id), filepath.Join(aside, id)
	if err := os.Rename(place, moved); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if _, _, ok := Find(aside, id, now); ok {
		if err := os.Rename(moved, place); err != nil && !errors.Is(err, fs.ErrExist) && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}
	return nil
}

// Sweep is Expire, and also deletes the copies of items that are not in the library root any more, or whose
// content was taken out of it since. A copy from another library stays until it is too old.
func Sweep(dir, root string, now time.Time) error {
	ids, err := expire(dir, now)
	errs := []error{err}
	mine := map[string][]string{}
	for _, id := range ids {
		if from, rerr := os.ReadFile(filepath.Join(dir, id, rootFile)); rerr == nil && sameFolder(string(from), root) {
			mine[id] = nil
		}
	}
	if len(mine) == 0 {
		return errors.Join(errs...)
	}
	away := map[string]bool{} // on iCloud only: not deleted
	err = filepath.WalkDir(filepath.Join(root, "items"), func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(de.Name(), ".")
		if len(name) < 26 || de.IsDir() {
			return nil
		}
		id := name[:26]
		if _, ok := mine[id]; !ok {
			return nil
		}
		if strings.HasSuffix(name, ".md.icloud") {
			away[id] = true
		} else if name == de.Name() && strings.HasSuffix(name, ".md") {
			mine[id] = append(mine[id], p)
		}
		return nil
	})
	if err != nil { // a part of the library can not be seen: nothing is taken for deleted
		return errors.Join(append(errs, err)...)
	}
	for id, files := range mine {
		if len(files) == 0 && !away[id] || takenOut(filepath.Join(dir, id, itemFile), files) {
			errs = append(errs, os.RemoveAll(filepath.Join(dir, id)))
		}
	}
	return errors.Join(errs...)
}

func sameFolder(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// takenOut says whether the copy has the content of a post, and the item does not have it any more.
func takenOut(copied string, files []string) bool {
	if !hasPost(copied) {
		return false
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			if d, err := doc.Parse(b); err == nil && !isPost(d) {
				return true
			}
		}
	}
	return false
}

func hasPost(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	d, err := doc.Parse(b)
	return err == nil && isPost(d)
}

// isPost: `purge --all` takes the whole x block away, the others leave the state "unavailable".
func isPost(d *doc.Doc) bool { return d.Get("x") != nil && d.Nested("x", "state") != "unavailable" }
