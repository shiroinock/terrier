package xpost

import (
	"net/url"
	"regexp"
	"strings"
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
	cardTail  = regexp.MustCompile(`^(返信先: https://\S+|投稿: \d{4}-\d{2}-\d{2}( \d{2}:\d{2}\(JST\))?)$`)
	dayOnly   = regexp.MustCompile(`^投稿: \d{4}-\d{2}-\d{2}$`)
	quoteHead = regexp.MustCompile(`^> \*\*引用:\*\*(.*)$`)
	quoteDay  = regexp.MustCompile(`\s*· \d{4}-\d{2}-\d{2}$`)
	postURL   = regexp.MustCompile(`(?i)^https?://((www|mobile)\.)?(x|twitter)\.com/[^?#]+/status/\d+`)
	escaped   = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")
)

// IsPostURL reports whether the address is one of a post on X.
func IsPostURL(raw string) bool { return postURL.MatchString(raw) }

// ParseBody takes the "## 本文" section of a post apart, from the end: the closing lines, the quoted
// post, the pictures. What is left is the text. Something that a person changed by hand just stays in
// the text.
func ParseBody(section string) Card {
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
	inert := false // the text of oEmbed (it gives a day without a time) was escaped by InertMarkdown
	for cardTail.MatchString(last()) {
		inert = inert || dayOnly.MatchString(last())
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
			if n := len(q); n > 0 && IsPostURL(q[n-1]) {
				q = q[:n-1]
			}
			c.QuoteText = strings.TrimSpace(strings.Join(q, "\n"))
			lines = lines[:start]
		}
	}
	for {
		m := cardImage.FindStringSubmatch(last())
		if m == nil {
			break
		}
		if fromX(m[1]) {
			c.Images = append([]string{m[1]}, c.Images...)
		}
		lines = lines[:len(lines)-1]
	}
	c.Text = strings.TrimSpace(strings.Join(lines, "\n"))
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
