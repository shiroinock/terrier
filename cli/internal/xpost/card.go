package xpost

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/urlnorm"
)

// Card is what a small card shows of a post. It is read back from the text that Body wrote.
type Card struct {
	Text        string
	Images      []string // pictures of the post itself, served by X
	QuoteAuthor string
	QuoteText   string
}

var (
	cardImage = regexp.MustCompile(`^!\[[^\]]*\]\((https://[^\s()<>]+)\)$`)
	tailReply = regexp.MustCompile(`^返信先: https://\S+$`)
	tailDate  = regexp.MustCompile(`^投稿: \d{4}-\d{2}-\d{2}( \d{2}:\d{2}\(JST\))?$`)
	dayOnly   = regexp.MustCompile(`^投稿: \d{4}-\d{2}-\d{2}$`)
	quoteHead = regexp.MustCompile(`^> \*\*引用:\*\*(.*)$`)
	quoteDay  = regexp.MustCompile(`\s*· \d{4}-\d{2}-\d{2}$`)
	escaped   = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")
)

// ParseBody takes the "## 本文" section of a post apart, from the end: the closing lines, the quoted
// post, the pictures. What is left is the text. Something that a person changed by hand just stays in
// the text. source is the "x.source" of the item ("" when it is not known).
func ParseBody(section, source string) Card {
	var c Card
	lines := strings.Split(strings.TrimSpace(section), "\n")
	trim := func() {
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
	}
	last := func() string {
		trim()
		if len(lines) == 0 {
			return ""
		}
		return strings.TrimSpace(lines[len(lines)-1])
	}
	inert := source == "oembed" // its text was escaped by InertMarkdown
	// Body writes at most one line of each, next to each other. A line of the post that looks the same stays.
	if tailDate.MatchString(last()) {
		// only oEmbed gives a day without a time
		inert = inert || (source == "" && dayOnly.MatchString(last()))
		lines = lines[:len(lines)-1]
		if n := len(lines); n > 0 && tailReply.MatchString(strings.TrimSpace(lines[n-1])) {
			lines = lines[:n-1]
		}
	} else if tailReply.MatchString(last()) {
		lines = lines[:len(lines)-1]
	}
	if strings.HasPrefix(last(), ">") {
		start := len(lines) - 1
		for start > 0 && strings.HasPrefix(lines[start-1], ">") {
			start--
		}
		if m := quoteHead.FindStringSubmatch(lines[start]); m != nil {
			c.QuoteAuthor = unescape(strings.TrimSpace(quoteDay.ReplaceAllString(strings.TrimSpace(m[1]), "")))
			var q []string
			for _, l := range lines[start+1:] {
				q = append(q, strings.TrimPrefix(strings.TrimPrefix(l, ">"), " "))
			}
			if n := len(q); n > 0 && urlnorm.IsXPost(q[n-1]) {
				q = q[:n-1]
			}
			c.QuoteText = strings.TrimSpace(strings.Join(q, "\n"))
			lines = lines[:start]
		}
	}
	// Body writes the pictures after the text; an item taken from the page has them anywhere
	var text []string
	for _, l := range lines {
		m := cardImage.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			if strings.TrimSpace(l) != "" || len(text) == 0 || text[len(text)-1] != "" {
				text = append(text, strings.TrimRight(l, " "))
			}
		} else if fromX(m[1]) {
			c.Images = append(c.Images, m[1])
		}
	}
	c.Text = doc.Promote(strings.TrimSpace(strings.Join(text, "\n")))
	if inert {
		c.Text = unescape(c.Text)
	}
	return c
}

func unescape(s string) string { return escaped.ReplaceAllString(s, "$1") }

func fromX(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "twimg.com" || strings.HasSuffix(h, ".twimg.com")
}
