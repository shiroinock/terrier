package ingest

import (
	"fmt"
	"path/filepath"
	"regexp"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/xpost"
	"github.com/shiroinock/terrier/cli/internal/xseen"
	"gopkg.in/yaml.v3"
)

// X sources of an item (the "x.source" field).
const (
	XSourceAPI    = "api"
	XSourceOEmbed = "oembed"
	XSourceShare  = "share"
)

// xSpec is an X post on its way into an item.
type xSpec struct {
	m          *xpost.Material
	source     string
	bookmarked time.Time // zero when not known
}

func stampOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return doc.Stamp(t)
}

// node is the "x:" block of the frontmatter. The post id is a string: it has 19 digits.
func (x *xSpec) node(now time.Time) *yaml.Node {
	m := x.m
	quoted := ""
	if m.Quoted != nil {
		quoted = m.Quoted.ID
	}
	src := x.source
	if src == "" {
		src = XSourceAPI
	}
	return doc.Map(
		"id", doc.Str(m.ID),
		"author_id", doc.OptStr(m.AuthorID),
		"username", doc.OptStr(m.Username),
		"name", doc.OptStr(m.Name),
		"conversation_id", doc.OptStr(m.ConversationID),
		"quoted", doc.OptStr(quoted),
		"reply_to", doc.OptStr(m.ReplyTo),
		"bookmarked", doc.TS(stampOrEmpty(x.bookmarked)),
		"source", doc.Str(src),
		"state", doc.Str("active"),
		"checked", doc.TS(doc.Stamp(now)),
	)
}

// isAPI reports whether the post comes from the API (the default source).
func (x *xSpec) isAPI() bool { return x.source == "" || x.source == XSourceAPI }

// sections are the sections the CLI owns for a post: "## 本文" only. The person's own "## メモ" (and
// anything else) is never part of it.
func (x *xSpec) sections() []doc.Section {
	return []doc.Section{{Heading: "本文", Text: x.m.Body()}}
}

// TakenOutMark is what `terrier x purge --all` leaves in capture.error of an item: the x block is gone from it, and
// this says its content was taken out on purpose, so that it is not filled again from X by a post that comes in or a capture.
const TakenOutMark = "X から取った内容を消した"

// TakenOut reports whether the content that came from X was taken out of the item (it is gone at X, or it was asked for).
func TakenOut(d *doc.Doc) bool {
	return d.Nested("x", "state") == "unavailable" || d.Nested("capture", "error") == TakenOutMark
}

// mergeInto adds what an X post knows to an item that is the same post (for example one that was
// shared from a phone). The x block is added when missing. While the body of the item has not been
// fetched (capture is not done), the text from X fills it. It reports whether d changed.
func (x *xSpec) mergeInto(d *doc.Doc, now time.Time) bool {
	if TakenOut(d) {
		// X said the post is gone, or the content was taken out because it was asked for: what came from X is not put back
		return false
	}
	if x.isAPI() && xSourceOf(d) == XSourceOEmbed && captureDone(d) && (d.Nested("x", "state") == "" || d.Nested("x", "state") == "active") {
		// the body of this item came from oEmbed (text, author, a day): what the API gives is more (pictures,
		// the quoted post, the reply, the time, the whole of a long post), so the item is raised to it. What a
		// person wrote (title, notes, a summary, tags, collections) is not touched.
		// the known keys are set one by one: a key somebody else put under x: stays
		nd := x.node(now)
		var kv []any
		for i := 0; i+1 < len(nd.Content); i += 2 {
			kv = append(kv, nd.Content[i].Value, nd.Content[i+1])
		}
		d.SetFields("x", kv...)
		telemetry.Logger().Debug("an oembed item raised to the api result", "item.id", d.String("id"))
		d.Body = doc.ReplaceManaged(d.Body, x.sections())
		if d.String("published") == "" && !x.m.CreatedAt.IsZero() {
			d.Set("published", doc.TS(doc.Stamp(x.m.CreatedAt)))
		}
		if d.String("thumbnail") == "" && x.m.Thumbnail() != "" {
			d.Set("thumbnail", doc.Str(x.m.Thumbnail()))
		}
		return true
	}
	changed := false
	if d.Get("x") == nil {
		d.Set("x", x.node(now))
		changed = true
	}
	if captureDone(d) {
		return changed
	}
	if d.String("title") == "" {
		d.Set("title", doc.Str(x.m.Title()))
	}
	if d.String("published") == "" && !x.m.CreatedAt.IsZero() && !x.m.DateOnly {
		d.Set("published", doc.TS(doc.Stamp(x.m.CreatedAt)))
	}
	if d.String("thumbnail") == "" && x.m.Thumbnail() != "" {
		d.Set("thumbnail", doc.Str(x.m.Thumbnail()))
	}
	d.Body = doc.ReplaceManaged(d.Body, x.sections())
	d.SetFields("capture", "state", doc.Str("done"), "at", doc.TS(doc.Stamp(now)), "error", doc.Null(), "attempts", doc.Int(captureAttempts(d)))
	return true
}

// xSourceOf is the "x.source" of an item ("" when it has no x block).
func xSourceOf(d *doc.Doc) string {
	x := d.Get("x")
	if x == nil || x.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(x.Content); i += 2 {
		if x.Content[i].Value == "source" {
			return x.Content[i+1].Value
		}
	}
	return ""
}

func captureDone(d *doc.Doc) bool {
	c := d.Get("capture")
	if c == nil || c.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(c.Content); i += 2 {
		if c.Content[i].Value == "state" {
			return c.Content[i+1].Value == "done"
		}
	}
	return false
}

// XOptions of PutX.
type XOptions struct {
	Root        string
	Collections []string  // collection ids the item is put into
	Source      string    // XSourceAPI (default), XSourceOEmbed or XSourceShare
	Bookmarked  time.Time // when the post was first seen as a bookmark; zero when not known
	Now         time.Time
}

// XOutcome of PutX.
type XOutcome int

// What PutX did.
const (
	XCreated XOutcome = iota // a new item was written
	XMerged                  // the post was added to an item that already had it (shared earlier)
	XSkipped                 // the post was taken in before; nothing was written
)

var postIDForm = regexp.MustCompile(`^[0-9]{1,20}$`)

// PutX writes one X post into the library: a new item, or an addition to the item that already is
// this post (found by its post id, whatever form its URL has). A post that is in seen but has no item
// any more (the item was deleted) is not taken in again. seen is updated; the caller saves it.
// It returns the id of the item. Check err before the outcome: with an error the outcome is XSkipped.
func PutX(o XOptions, lib *Library, seen *xseen.Set, m *xpost.Material) (XOutcome, string, error) {
	if m == nil || !postIDForm.MatchString(m.ID) {
		return XSkipped, "", fmt.Errorf("投稿の id が数字でない")
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	switch o.Source {
	case "", XSourceAPI, XSourceOEmbed, XSourceShare:
	default:
		return XSkipped, "", fmt.Errorf("x.source が不明: %q", o.Source)
	}
	spec := &xSpec{m: m, source: o.Source, bookmarked: o.Bookmarked}
	if ex, ok := lib.byKey["x:"+m.ID]; ok {
		// the recorded item still exists (this one may be a second copy), or it is gone: a tombstone,
		// as ReconcileSeen would have made it
		if e, had := seen.Get(m.ID); had && (e.ItemID == "" || lib.byID[e.ItemID] || lib.unreadable == 0) {
			// already taken in; or the item was deleted (a tombstone) and the post was shared again by
			// hand: that item is the person's own, and the sync leaves it alone
			return XSkipped, ex.ID, nil
		}
		colls := append([]string(nil), o.Collections...)
		wrote, err := mergeItem(filepath.Join(o.Root, filepath.FromSlash(ex.Path)), mergeSpec{colls: colls, x: spec}, now)
		if err != nil {
			return XSkipped, ex.ID, fmt.Errorf("既存の資料に足せない: %w", err)
		}
		seen.Add(m.ID, now, ex.ID)
		if !wrote {
			return XSkipped, ex.ID, nil
		}
		telemetry.Logger().Debug("x post merged into an item", "item.id", ex.ID)
		return XMerged, ex.ID, nil
	}
	if seen.Has(m.ID) {
		return XSkipped, "", nil
	}
	ref, err := createItem(o.Root, newItem{typ: "clip", title: m.Title(), url: m.URL(), colls: o.Collections, x: spec}, now)
	if err != nil {
		return XSkipped, "", fmt.Errorf("資料を作れない: %w", err)
	}
	lib.add(ref)
	seen.Add(m.ID, now, ref.ID)
	telemetry.Logger().Debug("item created from an x post", "item.id", ref.ID)
	return XCreated, ref.ID, nil
}

// Unreadable is the number of library files that could not be read when the view was taken (an
// iCloud file that is not downloaded yet, a broken frontmatter). While it is not 0, an item that is
// the same post may be missing from the view and PutX can make a second one: the caller should warn.
func (l *Library) Unreadable() int { return l.unreadable }

// ReconcileSeen empties the item id of the posts whose item is gone from the library, so that the
// list says "taken in, item deleted". It does nothing when the view of the library is incomplete
// (files that could not be read). It returns how many entries it changed.
func ReconcileSeen(lib *Library, seen *xseen.Set) int {
	if lib.unreadable > 0 {
		return 0
	}
	n := 0
	for _, e := range seen.Entries() {
		if e.ItemID != "" && !lib.byID[e.ItemID] {
			seen.ForgetItem(e.PostID)
			n++
		}
	}
	return n
}
