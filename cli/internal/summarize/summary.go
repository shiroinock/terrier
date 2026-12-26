// Package summarize writes drafts of summaries ("## 要約") for items that came from X, by asking the
// `claude` CLI. It never calls the X API: the material is read from the item file.
package summarize

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/shiroinock/terrier/cli/internal/doc"
)

// Heading is the section of the summary. It sits between "## メモ" and "## 本文".
const Heading = "要約"

// Marker is the line at the top of a draft. It goes away when the summary is edited.
const Marker = "<!-- terrier: Claude の下書き。手直しするとこの印は外れる -->"

const markerPrefix = "<!-- terrier:"

// States of summary.state.
const (
	StateDraft  = "draft"
	StateEdited = "edited"
)

// normalize is the text a hash is made of: no marker line, no trailing spaces, no blank lines.
func normalize(text string) string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		l = strings.TrimRight(l, " \t")
		if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), markerPrefix) {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// Hash is "sha256:<hex>" of the section text, with the whitespace evened out. A change of blank lines
// or trailing spaces is not an edit.
func Hash(sectionText string) string {
	sum := sha256.Sum256([]byte(normalize(sectionText)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// DraftText is the text of a draft section: the marker and the points.
func DraftText(points []string) string {
	var b strings.Builder
	b.WriteString(Marker + "\n")
	for _, p := range points {
		b.WriteString("\n- " + p)
	}
	return b.String()
}

// Reconcile looks at a summary that is still a draft: when the section no longer has the text that was
// written (a person or a tool changed it, or removed it), the summary becomes the person's own: state
// "edited", the hash and the marker line go. It reports whether d changed. A summary that is "edited"
// (or absent) is never touched.
func Reconcile(d *doc.Doc) bool {
	if d.Nested("summary", "state") != StateDraft {
		return false
	}
	text, ok := doc.SectionText(d.Body, Heading)
	if ok && Hash(text) == d.Nested("summary", "hash") {
		return false
	}
	d.SetFields("summary", "state", doc.Str(StateEdited))
	d.DeleteFields("summary", "hash")
	if ok {
		d.Body = doc.SetSection(d.Body, Heading, withoutMarker(text), "本文")
	}
	return true
}

func withoutMarker(text string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), markerPrefix) {
			continue
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// IsDraft reports whether d carries a draft whose text is the one that was written.
func IsDraft(d *doc.Doc) bool {
	if d.Nested("summary", "state") != StateDraft {
		return false
	}
	text, ok := doc.SectionText(d.Body, Heading)
	return ok && Hash(text) == d.Nested("summary", "hash")
}

// Input is what the model is given: read from the item file, not from X.
type Input struct {
	ID        string
	Name      string // display name of the author
	Username  string
	Published string // frontmatter "published"
	Post      string // the text of "## 本文": the post, the quoted post, the alt texts
	Memo      string // the person's own "## メモ" (it points the summary at what matters to them)
}

// InputOf reads the material out of an item. It returns an error when there is nothing to summarise.
func InputOf(d *doc.Doc) (Input, error) {
	in := Input{ID: d.String("id"), Name: d.Nested("x", "name"), Username: d.Nested("x", "username"), Published: d.String("published")}
	in.Post, _ = doc.SectionText(d.Body, "本文")
	in.Memo, _ = doc.SectionText(d.Body, "メモ")
	if strings.TrimSpace(in.Post) == "" {
		return in, fmt.Errorf("本文が空")
	}
	return in, nil
}

// Eligible reports whether an item should get a first draft: an X post whose text was taken in, that
// is still on X, and that has no summary at all (a draft or a person's own summary is left alone).
func Eligible(d *doc.Doc) bool {
	if d.Get("x") == nil || d.Get("summary") != nil {
		return false
	}
	if _, has := doc.SectionText(d.Body, Heading); has {
		return false // a summary written by hand, without the frontmatter
	}
	if st := d.Nested("x", "state"); st != "" && st != "active" && st != "removed" && st != "unreadable" { // not a bookmark any more, or not readable at X, is still held
		return false
	}
	return d.Nested("capture", "state") == "done"
}

// BodyHash is the hash of the text of "## 本文": a draft is written only when it did not change while
// the model was working.
func BodyHash(d *doc.Doc) string {
	t, _ := doc.SectionText(d.Body, "本文")
	return Hash(t)
}
