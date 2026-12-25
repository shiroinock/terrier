package ingest

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/slug"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/ulid"
	"golang.org/x/text/unicode/norm"
)

// TryLock takes the library lock without waiting. ok is false (and err nil) when ingest or another
// writer holds it: the caller should do nothing and say so.
func TryLock(cacheDir string) (unlock func(), ok bool, err error) {
	u, err := acquire(cacheDir)
	if err != nil {
		return nil, false, err
	}
	if u == nil {
		return nil, false, nil
	}
	return u, true, nil
}

// CollectionID returns the id of the collection called name (an id, or a title), or "" when there is none.
func (l *Library) CollectionID(name string) string {
	name = strings.TrimSpace(name)
	if id, ok := l.colls[name]; ok {
		return id
	}
	return l.byTitle[norm.NFC.String(name)]
}

// EnsureCollection returns the id of the collection called name (an id or a title) and makes the
// collection when there is none. created says whether it was made.
func EnsureCollection(root string, lib *Library, name string, now time.Time) (id string, created bool, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false, errors.New("コレクションの名前が空")
	}
	if id := lib.CollectionID(name); id != "" {
		return id, false, nil
	}
	if lib.unreadable > 0 {
		// a collection of this name may be among the files that could not be read: do not make a second one
		return "", false, errors.New("読めないファイルがあるので、コレクションを作らずに止める(iCloud の同期を待つか terrier check で確かめる)")
	}
	id = ulid.New(now)
	d := doc.New()
	d.Set("id", doc.Str(id))
	d.Set("type", doc.Str("collection"))
	d.Set("title", doc.Str(name))
	d.Set("kind", doc.Str("normal"))
	d.Set("parents", doc.List(nil))
	d.Set("order", doc.Int(0))
	d.Set("sort", doc.Str("added_desc"))
	d.Set("url", doc.Null())
	d.Set("created", doc.TS(doc.Stamp(now)))
	d.Set("updated", doc.TS(doc.Stamp(now)))
	data, err := d.Render()
	if err != nil {
		return "", false, err
	}
	if err := doc.WriteFileAtomic(filepath.Join(root, "collections", slug.FileName(id, name)), data); err != nil {
		return "", false, err
	}
	lib.colls[id] = id
	lib.byTitle[norm.NFC.String(name)] = id
	telemetry.Logger().Debug("collection created", "item.id", id)
	return id, true, nil
}
