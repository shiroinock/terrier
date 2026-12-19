package doc

import (
	"regexp"
	"strings"
	"time"
)

// Section is "## <Heading>\n\n<Text>" in a body.
type Section struct{ Heading, Text string }

var managedHeadings = map[string]bool{"本文": true, "字幕": true}

var jst = time.FixedZone("JST", 9*3600)

// Stamp formats t as ISO 8601 in +09:00, the way every frontmatter date is written.
func Stamp(t time.Time) string { return t.In(jst).Format("2006-01-02T15:04:05-07:00") }

var h12 = regexp.MustCompile(`^ {0,3}#{1,2}(\s|$)`)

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
			// an indented "## x" is a heading to Markdown too: the indent goes, so "####" starts the line
			l = "##" + strings.TrimLeft(l, " ")
		}
		out = append(out, l)
	}
	if f.open() {
		out = append(out, f.closer()) // close a fence the captured text left open
	}
	return strings.Join(out, "\n")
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

// fence follows the code fences of a text the way CommonMark reads them: a fence opens with three or
// more backticks or tildes (a backtick line must not hold another backtick: that is inline code), and
// closes with the same character, at least as long, and nothing else on the line.
type fence struct {
	ch byte
	n  int
}

func (f fence) open() bool { return f.n > 0 }

func (f fence) closer() string { return strings.Repeat(string(f.ch), f.n) }

func (f *fence) feed(line string) {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return
	}
	ch := t[0]
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	if n < 3 {
		return
	}
	rest := t[n:]
	if f.n > 0 {
		if ch == f.ch && n >= f.n && strings.TrimSpace(rest) == "" {
			*f = fence{}
		}
		return
	}
	if ch == '`' && strings.Contains(rest, "`") {
		return
	}
	*f = fence{ch: ch, n: n}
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
