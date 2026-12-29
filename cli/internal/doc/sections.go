package doc

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Section is "## <Heading>\n\n<Text>" in a body.
type Section struct{ Heading, Text string }

var managedHeadings = map[string]bool{"本文": true, "字幕": true}

var jst = time.FixedZone("JST", 9*3600)

// Stamp formats t as ISO 8601 in +09:00, the way every frontmatter date is written.
func Stamp(t time.Time) string { return t.In(jst).Format("2006-01-02T15:04:05-07:00") }

// the indent is any space, as the app trims it (it also drops U+3000 and no-break spaces)
var h12 = regexp.MustCompile(`^[\p{Zs}\t]*#{1,2}([\p{Zs}\t]|$)`)

// Demote is demote for text typed by a person (inbox notes).
func Demote(text string) string { return demote(text) }

// demote pushes "#" and "##" headings of captured text down, so they can not be
// mistaken for the section headings of the file; fenced code is left alone.
func demote(text string) string {
	var out []string
	var f fence
	for _, l := range strings.Split(text, "\n") {
		wasOpen := f.open()
		f.feed(l)
		if !wasOpen && !f.open() && h12.MatchString(l) {
			// the app shows an indented "## x" as a heading too: the indent goes, so "####" starts the line
			l = "##" + strings.TrimLeftFunc(l, unicode.IsSpace)
		}
		out = append(out, l)
	}
	if f.open() {
		out = append(out, f.closer()) // close a fence the captured text left open
	}
	return strings.Join(out, "\n")
}

var h34 = regexp.MustCompile(`^#{3,4}([\p{Zs}\t]|$)`)

// Promote takes the pushing down of demote back, for text that is shown outside the file. A "###" or
// "####" the author wrote cannot be told apart, and loses two marks as well.
func Promote(text string) string {
	lines := strings.Split(text, "\n")
	var f fence
	for i, l := range lines {
		wasOpen := f.open()
		f.feed(l)
		if !wasOpen && !f.open() && h34.MatchString(l) {
			lines[i] = l[2:]
		}
	}
	return strings.Join(lines, "\n")
}

// CloseFence closes a code fence that text leaves open (with the same marker), so what is written
// after it is not taken as code.
func CloseFence(text string) string {
	var f fence
	for _, l := range strings.Split(text, "\n") {
		f.feed(l)
	}
	if f.open() {
		return text + "\n" + f.closer()
	}
	return text
}

// fence follows the code fences of a text the way the Mac app's reader does (MarkdownBlocks): a line
// that starts with three backticks or three tildes (after any indent) opens a block, and the block ends
// at the next line that starts with the same three characters. The CLI must cut sections where the app
// shows them, so it keeps this rule, and not the stricter rules of CommonMark.
type fence struct{ marker string }

func (f fence) open() bool { return f.marker != "" }

func (f fence) closer() string { return f.marker }

func (f *fence) feed(line string) {
	t := strings.TrimSpace(line)
	if f.marker != "" {
		if strings.HasPrefix(t, f.marker) {
			f.marker = ""
		}
		return
	}
	switch {
	case strings.HasPrefix(t, "```"):
		f.marker = "```"
	case strings.HasPrefix(t, "~~~"):
		f.marker = "~~~"
	}
}

// split cuts a body at lines that start with "## ".
func split(body string) (pre string, secs []Section) {
	lines := strings.Split(body, "\n")
	var cur *Section
	var buf []string
	flush := func() {
		if cur != nil {
			cur.Text = strings.Trim(strings.Join(buf, "\n"), "\n")
			secs = append(secs, *cur)
		} else {
			pre = strings.Join(buf, "\n")
		}
		buf = nil
	}
	var f fence
	for _, l := range lines {
		wasOpen := f.open()
		f.feed(l)
		if !wasOpen && !f.open() && strings.HasPrefix(l, "## ") {
			flush()
			cur = &Section{Heading: strings.TrimSpace(l[3:])}
			continue
		}
		buf = append(buf, l)
	}
	flush()
	return pre, secs
}

func join(pre string, secs []Section) string {
	var b strings.Builder
	if strings.TrimSpace(pre) != "" {
		b.WriteString(strings.Trim(pre, "\n"))
		b.WriteString("\n\n")
	}
	for i, s := range secs {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## " + s.Heading + "\n\n")
		if s.Text != "" {
			b.WriteString(s.Text + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// ReplaceManaged rewrites the CLI-owned sections (## 本文, ## 字幕) that fresh carries and keeps
// everything else (the text before the first "## ", ## メモ, sections a person added).
func ReplaceManaged(body string, fresh []Section) string {
	pre, secs := split(body)
	have := map[string]bool{}
	for _, f := range fresh {
		have[f.Heading] = true
	}
	var keep []Section
	for _, s := range secs {
		// a managed section the fresh capture does not carry (subtitles that could
		// not be fetched this time) stays as it was
		if !managedHeadings[s.Heading] || !have[s.Heading] {
			keep = append(keep, s)
		}
	}
	for _, f := range fresh {
		keep = append(keep, Section{Heading: f.Heading, Text: demote(strings.TrimSpace(f.Text))})
	}
	return join(pre, keep)
}

// AppendToSection adds text at the end of "## heading", creating the section at
// the top of the body when it does not exist.
func AppendToSection(body, heading, text string) string {
	pre, secs := split(body)
	for i := range secs {
		if secs[i].Heading == heading {
			if secs[i].Text != "" {
				secs[i].Text += "\n\n"
			}
			secs[i].Text += strings.TrimSpace(text)
			return join(pre, secs)
		}
	}
	return join(pre, append([]Section{{Heading: heading, Text: strings.TrimSpace(text)}}, secs...))
}

// SectionText returns the text of "## heading" and whether the section exists.
func SectionText(body, heading string) (string, bool) {
	_, secs := split(body)
	for _, s := range secs {
		if s.Heading == heading {
			return s.Text, true
		}
	}
	return "", false
}

// SetSection puts text into "## heading". An existing section is rewritten where it is. A new one goes
// right before the section "before" (at the end when there is none), so that "## 要約" lands between
// "## メモ" and "## 本文". Other sections are kept as they are.
func SetSection(body, heading, text, before string) string {
	pre, secs := split(body)
	text = strings.TrimSpace(text)
	for i := range secs {
		if secs[i].Heading == heading {
			secs[i].Text = text
			return join(pre, secs)
		}
	}
	at := len(secs)
	for i, s := range secs {
		if s.Heading == before {
			at = i
			break
		}
	}
	out := append([]Section(nil), secs[:at]...)
	out = append(out, Section{Heading: heading, Text: text})
	out = append(out, secs[at:]...)
	return join(pre, out)
}

// RemoveSection drops "## heading" (nothing happens when it is not there).
func RemoveSection(body, heading string) string {
	pre, secs := split(body)
	var keep []Section
	for _, s := range secs {
		if s.Heading != heading {
			keep = append(keep, s)
		}
	}
	return join(pre, keep)
}
