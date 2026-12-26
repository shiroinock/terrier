// Package xgone takes what came from X out of an item: the text of the post, its picture, and the
// summary that was made from it. It is the one part both `terrier x rescan` (a post that is gone from
// X) and `terrier x purge` (X or the author asked for it) use.
//
// What the person put there is never touched: the URL, the notes ("## メモ"), tags, collections, and
// a summary the person has edited (unless the person asked for that to go too: Purge). Nothing here
// talks to X; deciding that something must go is the caller's job.
package xgone

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/summarize"
	"gopkg.in/yaml.v3"
)

// Mode says how much goes.
type Mode int

const (
	// Unavailable: X says the post is not found (deleted). The text and the picture go, and a draft of
	// a summary with them. A summary the person edited stays (marked as written about a post that is
	// not readable any more).
	Unavailable Mode = iota
	// Purge: X or the author asked. As Unavailable, and the edited summary goes too, and so do the author and the other
	// posts named in the x block and the date the post was written (the id of the post stays: the list of taken-in posts
	// is kept by it).
	Purge
	// Wipe: the end of the contract (`purge --all`). As Purge, and the whole x block goes (the id, the author, the
	// other posts named in it), and the date the post was written. The URL stays: it is the person's own link.
	Wipe
)

// The state of x.state that every mode leaves behind.
const stateUnavailable = "unavailable"

// Effects is what a mode would do to an item. It is what a dry run shows.
type Effects struct {
	Body          bool   // the text of "## 本文" is replaced by a short note
	Thumbnail     bool   // the picture of X (a link) goes
	Title         bool   // the title was made from the post: it becomes "@name の投稿(読めない)" (X says it is gone) or "X の投稿(読めない)"
	DraftSummary  bool   // a draft of a summary goes
	EditedSummary string // "" (none), "keep" (stays, marked) or "remove"
	Profile       bool   // the x block goes, with the author and the related posts in it (Wipe)
}

// None says nothing would change.
func (e Effects) None() bool { return e == Effects{} }

func (e Effects) String() string {
	var p []string
	if e.Body {
		p = append(p, "本文を消す")
	}
	if e.Thumbnail {
		p = append(p, "サムネイルを外す")
	}
	if e.Title {
		p = append(p, "題を直す")
	}
	if e.DraftSummary {
		p = append(p, "要約の下書きを消す")
	}
	switch e.EditedSummary {
	case "keep":
		p = append(p, "手直し済みの要約は残す")
	case "remove":
		p = append(p, "手直し済みの要約を消す")
	}
	if e.Profile {
		p = append(p, "投稿者の名前・関連の投稿・投稿の日時を外す")
	}
	if len(p) == 0 {
		return "変えるものは無い"
	}
	return strings.Join(p, "・")
}

// EffectsOf says what Apply would do to d. d is not changed.
func EffectsOf(d *doc.Doc, mode Mode) Effects {
	var e Effects
	if d.Get("x") == nil {
		return e
	}
	body, _ := doc.SectionText(d.Body, "本文")
	e.Body = strings.TrimSpace(body) != "" && !isNote(body)
	e.Thumbnail = xThumbnail(d.String("thumbnail"))
	e.Title = newTitle(d, mode) != ""
	switch {
	case summarize.IsDraft(d):
		e.DraftSummary = true
	case d.Get("summary") != nil || hasSection(d, summarize.Heading):
		switch {
		case mode != Unavailable:
			e.EditedSummary = "remove"
		case d.Get("summary") != nil:
			e.EditedSummary = "keep"
		}
	}
	if mode != Unavailable {
		e.Profile = profileLeft(d, mode)
	}
	return e
}

// EffectsFromBytes is EffectsOf for the text of an item file (nothing when it cannot be read).
func EffectsFromBytes(b []byte, mode Mode) Effects {
	d, err := doc.Parse(b)
	if err != nil {
		return Effects{}
	}
	summarize.Reconcile(d) // as Apply does: a draft that a person edited is not told as a draft
	return EffectsOf(d, mode)
}

func hasSection(d *doc.Doc, h string) bool { _, ok := doc.SectionText(d.Body, h); return ok }

// profileKeys are the parts of the x block that name the author and the other posts.
var profileKeys = []string{"author_id", "username", "name", "conversation_id", "quoted", "reply_to"}

func profileLeft(d *doc.Doc, mode Mode) bool {
	if mode == Wipe && d.Get("x") != nil {
		return true
	}
	if d.String("published") != "" {
		return true
	}
	for _, k := range profileKeys {
		if d.Nested("x", k) != "" {
			return true
		}
	}
	return false
}

// xThumbnail reports whether a thumbnail is a picture served by X (a link to twimg.com).
func xThumbnail(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "twimg.com" || strings.HasSuffix(h, ".twimg.com")
}

// unreadable is the end of every title this package writes.
const unreadableSuffix = " の投稿(読めない)"

// machineTitle reports whether the title is one the CLI made from the post: "<name> (@user): <the
// first line of the post>", "<name> (@user)", "@user", "X の投稿 <id>", or what this package wrote. A
// title a person wrote or edited is left alone: the part after "<who>: " (or the whole title, when
// the post had no author) must be the beginning of a line of the post as it stands in "## 本文",
// which is where the CLI took it from.
func machineTitle(d *doc.Doc) bool {
	title := strings.TrimSpace(d.String("title"))
	if title == "" {
		return false
	}
	name, user, id := d.Nested("x", "name"), d.Nested("x", "username"), d.Nested("x", "id")
	if title == "X の投稿 "+id || title == "X"+unreadableSuffix || (user != "" && title == "@"+user+unreadableSuffix) {
		return true
	}
	who := ""
	switch {
	case name != "" && user != "":
		who = name + " (@" + user + ")"
	case user != "":
		who = "@" + user
	case name != "":
		who = name
	}
	tail := title
	if who != "" {
		switch {
		case title == who:
			return true
		case strings.HasPrefix(title, who+": "):
			tail = strings.TrimPrefix(title, who+": ")
		default:
			// the author changed the name or the username after the title was made: the form is still the one the CLI makes
			// (the name is the same: only a handle that was changed is told from a title a person wrote)
			if m := whoOnly.FindStringSubmatch(title); m != nil && name != "" && m[1] == name {
				return true
			}
			loc := whoPrefix.FindStringIndex(title)
			if loc == nil {
				return false
			}
			tail = title[loc[1]:]
		}
	}
	tail = plainLine(tail)
	if tail == "" {
		return false
	}
	body, _ := doc.SectionText(d.Body, "本文")
	n := 0
	for _, l := range strings.Split(body, "\n") {
		if l = plainLine(l); l == "" {
			continue
		}
		if who == "" {
			// the CLI took the whole first line (80 letters at most) when the post had no author: a part of a line is a person's
			if l == tail || (utf8.RuneCountInString(tail) >= 80 && strings.HasPrefix(l, tail)) {
				return true
			}
		} else if strings.HasPrefix(l, tail) {
			return true
		}
		if n++; n >= 40 {
			break
		}
	}
	return false
}

// whoPrefix is "<name> (@user): " and whoOnly is "<name> (@user)": how the CLI names an author in a title. What follows the prefix
// is still checked against the body.
var (
	whoPrefix = regexp.MustCompile(`^(?:.+? \(@[A-Za-z0-9_]{1,15}\)|@[A-Za-z0-9_]{1,15}): `)
	whoOnly   = regexp.MustCompile(`^(.+) \(@[A-Za-z0-9_]{1,15}\)$`)
)

// plainLine is a line without the marks the body adds (a quotation mark, the escapes of Markdown).
func plainLine(l string) string {
	l = strings.TrimSpace(l)
	l = strings.TrimSpace(strings.TrimPrefix(l, ">"))
	return strings.TrimSpace(strings.ReplaceAll(l, "\\", ""))
}

// newTitle is the title an item gets, or "" when it keeps the one it has (a title a person wrote is
// kept, and so is one that is already as it should be).
func newTitle(d *doc.Doc, mode Mode) string {
	if !machineTitle(d) {
		return ""
	}
	t := "X" + unreadableSuffix
	if u := d.Nested("x", "username"); u != "" && mode == Unavailable { // what X said is gone is named; what was asked for is not
		t = "@" + u + unreadableSuffix
	}
	if t == strings.TrimSpace(d.String("title")) {
		return ""
	}
	return t
}

var noteForm = regexp.MustCompile(`^(X で消されたか非公開になった\(\d{4}-\d{2}-\d{2} に確かめた\)。|X から取った内容を消した\(\d{4}-\d{2}-\d{2}\)。)$`)

// isNote reports whether the text is exactly the note this package leaves (so a second run is quiet). A post
// that only begins like the note is a post.
func isNote(text string) bool { return noteForm.MatchString(strings.TrimSpace(text)) }

func note(mode Mode, now time.Time) string {
	day := now.In(time.FixedZone("JST", 9*3600)).Format("2006-01-02")
	if mode == Unavailable {
		return "X で消されたか非公開になった(" + day + " に確かめた)。"
	}
	return "X から取った内容を消した(" + day + ")。"
}

// Apply takes the content of X out of d. It is safe to run twice. It reports whether d changed.
func Apply(d *doc.Doc, mode Mode, now time.Time) bool {
	if d.Get("x") == nil {
		return false
	}
	before := renderOrEmpty(d)
	summarize.Reconcile(d) // a draft that a person edited is the person's own from here on
	e := EffectsOf(d, mode)
	retitled := newTitle(d, mode) // before the profile goes
	first := d.Nested("x", "state") != stateUnavailable
	if e.Body || d.Nested("x", "state") != stateUnavailable || !hasSection(d, "本文") {
		d.Body = doc.ReplaceManaged(d.Body, []doc.Section{{Heading: "本文", Text: noteIfWritten(d, mode, now)}})
	}
	if e.Thumbnail {
		d.Set("thumbnail", doc.Null())
	}
	if retitled != "" {
		d.Set("title", doc.Str(retitled))
	}
	switch {
	case e.DraftSummary:
		d.Body = doc.RemoveSection(d.Body, summarize.Heading)
		d.Meta.Content = dropKey(d.Meta.Content, "summary")
	case e.EditedSummary == "remove":
		d.Body = doc.RemoveSection(d.Body, summarize.Heading)
		d.Meta.Content = dropKey(d.Meta.Content, "summary")
	case e.EditedSummary == "keep" && d.Nested("summary", "source_removed") == "":
		d.SetFields("summary", "source_removed", doc.TS(doc.Stamp(now)))
	}
	xs := []any{"state", doc.Str(stateUnavailable)}
	if first {
		xs = append(xs, "checked", doc.TS(doc.Stamp(now))) // a second run does not move the day it was checked
	}
	if mode != Unavailable && d.Get("published") != nil {
		d.Set("published", doc.Null())
	}
	switch mode {
	case Wipe:
		d.Meta.Content = dropKey(d.Meta.Content, "x")
	case Purge:
		for _, k := range profileKeys {
			xs = append(xs, k, doc.Null())
		}
		d.SetFields("x", xs...)
	default:
		d.SetFields("x", xs...)
	}
	capErr := doc.Null()
	if mode == Wipe {
		capErr = doc.Str(ingest.TakenOutMark) // the x block is gone: this is what says the content was taken out
	}
	if first || d.Nested("capture", "state") != "skipped" || (mode == Wipe && d.Nested("capture", "error") != ingest.TakenOutMark) {
		d.SetFields("capture", "state", doc.Str("skipped"), "at", doc.TS(doc.Stamp(now)), "error", capErr)
	}
	after := renderOrEmpty(d)
	if bytes.Equal(before, after) {
		return false
	}
	d.Set("updated", doc.TS(doc.Stamp(now)))
	return true
}

// noteIfWritten keeps the date of the first note: a second run does not move it.
func noteIfWritten(d *doc.Doc, mode Mode, now time.Time) string {
	if t, ok := doc.SectionText(d.Body, "本文"); ok && isNote(t) {
		return strings.TrimSpace(t)
	}
	return note(mode, now)
}

func renderOrEmpty(d *doc.Doc) []byte {
	b, err := d.Render()
	if err != nil {
		return nil
	}
	return b
}

func dropKey(c []*yaml.Node, key string) []*yaml.Node {
	var out []*yaml.Node
	for i := 0; i+1 < len(c); i += 2 {
		if c[i].Value != key {
			out = append(out, c[i], c[i+1])
		}
	}
	return out
}

// ---- finding and writing items ----

// Item is an item that has an x block, as its head says.
type Item struct {
	ID, PostID, Path string
	State, Source    string
	Bookmarked       bool      // x.bookmarked has a time: the post was seen as a bookmark by the sync
	Created          time.Time // when the item was made (zero when the head does not say)
	Title, URL       string
	Checked          string // x.checked: when the post was last looked at
}

// StateUnreadable is x.state of an item whose post X would not let the reader see ("Authorization Error": it is
// protected, or its owner is suspended). Nothing of it is taken away: the mark only says so. A person may purge it.
const StateUnreadable = "unreadable"

// Scan reads the head of every item file (items/) and returns the ones with an x block. unreadable
// counts the files that could not be read: an iCloud file that is not downloaded yet (a ".….md.icloud"
// placeholder), a broken frontmatter. An item of X may be among them.
func Scan(root string) (items []Item, unreadable int, err error) {
	return scanDir(filepath.Join(root, "items"))
}

// ScanCopies is Scan for conflicts/: the other versions of an item that could not be merged hold the
// text of the post as well.
func ScanCopies(root string) (items []Item, unreadable int, err error) {
	return scanDir(filepath.Join(root, "conflicts"))
}

func scanDir(base string) (items []Item, unreadable int, err error) {
	if _, serr := os.Stat(base); errors.Is(serr, fs.ErrNotExist) {
		return nil, 0, nil
	}
	err = filepath.WalkDir(base, func(p string, de fs.DirEntry, werr error) error {
		if werr != nil {
			unreadable++
			return nil
		}
		if de.IsDir() {
			return nil
		}
		if strings.HasPrefix(de.Name(), ".") {
			if strings.HasSuffix(de.Name(), ".md.icloud") {
				unreadable++ // not downloaded: what is in it is not known
			}
			return nil
		}
		if !strings.HasSuffix(p, ".md") {
			return nil
		}
		d, herr := doc.ReadHead(p)
		if errors.Is(herr, doc.ErrNoFrontmatter) {
			return nil // a file that is not an item (a note put among them)
		}
		if herr != nil {
			unreadable++
			return nil
		}
		if d.Get("x") == nil {
			return nil
		}
		created, _ := time.Parse(time.RFC3339, d.String("created"))
		items = append(items, Item{ID: d.String("id"), PostID: d.Nested("x", "id"), Path: p, State: d.Nested("x", "state"),
			Source: d.Nested("x", "source"), Bookmarked: d.Nested("x", "bookmarked") != "", Created: created,
			Title: d.String("title"), URL: d.String("url"), Checked: d.Nested("x", "checked")})
		return nil
	})
	return items, unreadable, err
}

// ErrChanged: the file changed between reading and writing (the app or iCloud wrote it). Nothing was written.
var ErrChanged = errors.New("読んでいるあいだに資料が変わったので、書かなかった")

// Result of ApplyFile.
type Result struct {
	Effects Effects
	Changed bool
}

// ApplyFile takes the content of X out of one item file. The caller holds the library lock. It reads
// the file, checks that it is the post (x.id), applies, and writes only if the file is still what was
// read. A file that is not that post is an error and is not touched. When only is not empty, the item
// must be in one of those states (a post that is already unavailable is not asked about again).
func ApplyFile(path, postID string, mode Mode, now time.Time, onlyStates ...string) (Result, error) {
	was, err := os.ReadFile(path)
	if err != nil {
		return Result{}, err
	}
	d, err := doc.Parse(was)
	if err != nil {
		return Result{}, err
	}
	if d.Nested("x", "id") != postID {
		return Result{}, fmt.Errorf("この資料は投稿 %s のものではない", postID)
	}
	if len(onlyStates) > 0 {
		st, ok := d.Nested("x", "state"), false
		if st == "" {
			st = "active"
		}
		for _, s := range onlyStates {
			ok = ok || s == st
		}
		if !ok {
			return Result{}, nil
		}
	}
	summarize.Reconcile(d) // a draft that a person edited is not told as a draft
	res := Result{Effects: EffectsOf(d, mode)}
	if !Apply(d, mode, now) {
		return res, nil
	}
	out, err := d.Render()
	if err != nil {
		return res, err
	}
	if cur, rerr := os.ReadFile(path); rerr != nil || !bytes.Equal(cur, was) {
		if rerr != nil {
			return res, rerr
		}
		return res, ErrChanged
	}
	if err := doc.WriteFileAtomic(path, out); err != nil {
		return res, err
	}
	res.Changed = true
	return res, nil
}

// Mark sets x.state of an item that is in one of the states from (and nothing else about it): a post
// that is still on X but is not a bookmark any more is "removed", and "active" again when it is
// bookmarked again. The text stays. The caller holds the library lock. It reports whether it wrote.
func Mark(path, postID string, from []string, to string, now time.Time) (bool, error) {
	was, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	d, err := doc.Parse(was)
	if err != nil {
		return false, err
	}
	if d.Nested("x", "id") != postID {
		return false, fmt.Errorf("この資料は投稿 %s のものではない", postID)
	}
	st := d.Nested("x", "state")
	if st == "" {
		st = "active"
	}
	ok := false
	for _, f := range from {
		ok = ok || f == st
	}
	if !ok || st == to {
		return false, nil
	}
	d.SetFields("x", "state", doc.Str(to), "checked", doc.TS(doc.Stamp(now)))
	d.Set("updated", doc.TS(doc.Stamp(now)))
	out, err := d.Render()
	if err != nil {
		return false, err
	}
	if cur, rerr := os.ReadFile(path); rerr != nil || !bytes.Equal(cur, was) {
		if rerr != nil {
			return false, rerr
		}
		return false, ErrChanged
	}
	if err := doc.WriteFileAtomic(path, out); err != nil {
		return false, err
	}
	return true, nil
}
