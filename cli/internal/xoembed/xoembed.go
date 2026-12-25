// Package xoembed reads a public X post through the oEmbed endpoint (no login, no cost). The answer
// carries a piece of HTML; it comes from outside and is never trusted: it is parsed, and only plain
// text, the author's name and the date are taken from it. No HTML is kept.
package xoembed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/shiroinock/terrier/cli/internal/xpost"
	"golang.org/x/net/html"
)

// DefaultBase is the endpoint of X's oEmbed.
const DefaultBase = "https://publish.x.com/oembed"

const (
	maxAnswer = 1 << 20 // bytes of the JSON answer
	maxText   = 10000   // characters of the text of a post
	maxName   = 200
)

// ErrGone is returned when X says the post is not there for everybody (deleted, protected, suspended).
var ErrGone = errors.New("投稿が読めない(消された・非公開など)")

var (
	userForm = regexp.MustCompile(`^[A-Za-z0-9_]{1,15}$`)
	idForm   = regexp.MustCompile(`^[0-9]{1,20}$`)
)

type answer struct {
	URL        string `json:"url"`
	AuthorName string `json:"author_name"`
	AuthorURL  string `json:"author_url"`
	HTML       string `json:"html"`
	Type       string `json:"type"`
}

// Fetch asks the oEmbed endpoint base for the post with the id and returns what the answer says about
// it. hc is the client to use (the caller decides what addresses it may reach). A post that was
// deleted or is protected gives ErrGone.
func Fetch(ctx context.Context, hc *http.Client, base, id string) (*xpost.Material, error) {
	if !idForm.MatchString(id) {
		return nil, errors.New("投稿の id が数字でない")
	}
	if base == "" {
		base = DefaultBase
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("url", "https://x.com/i/status/"+id)
	q.Set("omit_script", "true")
	q.Set("dnt", "true")
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "terrier")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, errors.New("oEmbed に届かない") // the address is fixed and known; the error text adds nothing
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone:
		return nil, ErrGone
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, fmt.Errorf("oEmbed が HTTP %d を返した", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return nil, errors.New("oEmbed の答えを読めない")
	}
	if len(b) > maxAnswer {
		return nil, errors.New("oEmbed の答えが大きすぎる")
	}
	var a answer
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, errors.New("oEmbed の答えが JSON ではない")
	}
	return parse(a, id)
}

func parse(a answer, id string) (*xpost.Material, error) {
	if strings.TrimSpace(a.HTML) == "" {
		return nil, errors.New("oEmbed の答えに HTML が無い")
	}
	root, err := html.Parse(strings.NewReader(a.HTML))
	if err != nil {
		return nil, errors.New("oEmbed の HTML を読めない")
	}
	bq := find(root, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "blockquote" })
	if bq == nil {
		return nil, errors.New("oEmbed の HTML に投稿が無い")
	}
	// the link to the post itself must be the post that was asked for
	var when time.Time
	foundID := false
	walk(bq, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "a" {
			return
		}
		if pid := statusID(attr(n, "href")); pid != "" {
			if pid == id {
				foundID = true
				if t := parseDate(text(n)); !t.IsZero() {
					when = t
				}
			}
		}
	})
	if !foundID {
		return nil, errors.New("oEmbed の HTML の投稿が、頼んだ投稿と合わない")
	}
	m := &xpost.Material{ID: id, CreatedAt: when, DateOnly: !when.IsZero()}
	if user := userOf(a.AuthorURL); user != "" {
		m.Username = user
	}
	m.Name = clean(a.AuthorName, maxName, true)
	p := find(bq, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "p" })
	if p != nil {
		m.Text = plain(p)
	}
	if m.Text == "" && m.Username == "" && m.Name == "" {
		return nil, errors.New("oEmbed の答えから何も取れなかった")
	}
	return m, nil
}

// statusID is the post id in a link to a post on x.com or twitter.com ("" for anything else).
func statusID(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "x.com", "www.x.com", "twitter.com", "www.twitter.com":
	default:
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if (parts[i] == "status" || parts[i] == "statuses") && idForm.MatchString(parts[i+1]) {
			return parts[i+1]
		}
	}
	return ""
}

// userOf is the account name in the author's URL ("" when it is not a plain account link).
func userOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "x.com", "www.x.com", "twitter.com", "www.twitter.com":
	default:
		return ""
	}
	name := strings.Trim(u.Path, "/")
	if strings.Contains(name, "/") || !userForm.MatchString(name) {
		return ""
	}
	return name
}

// parseDate reads "December 19, 2026" (what X writes in the link) as that day at 00:00 UTC.
func parseDate(s string) time.Time {
	t, err := time.Parse("January 2, 2006", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

func find(n *html.Node, ok func(*html.Node) bool) *html.Node {
	if ok(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if r := find(c, ok); r != nil {
			return r
		}
	}
	return nil
}

func walk(n *html.Node, f func(*html.Node)) {
	f(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, f)
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func text(n *html.Node) string {
	var sb strings.Builder
	walk(n, func(c *html.Node) {
		if c.Type == html.TextNode {
			sb.WriteString(c.Data)
		}
	})
	return sb.String()
}

// plain is the text of the paragraph as plain text: <br> is a line break, a link is its address (the
// shortened t.co link) or its words, and no tag, script or style is kept. The text is then made safe
// for Markdown.
func plain(p *html.Node) string {
	var sb strings.Builder
	var rec func(n *html.Node)
	rec = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch {
			case c.Type == html.TextNode:
				sb.WriteString(c.Data)
			case c.Type == html.ElementNode && c.Data == "br":
				sb.WriteString("\n")
			case c.Type == html.ElementNode && (c.Data == "script" || c.Data == "style" || c.Data == "iframe"):
				// nothing of these
			case c.Type == html.ElementNode && c.Data == "a":
				if href := attr(c, "href"); strings.HasPrefix(href, "https://t.co/") && !strings.ContainsAny(href, " \t\r\n()<>") {
					sb.WriteString(href)
				} else {
					sb.WriteString(text(c))
				}
			case c.Type == html.ElementNode:
				rec(c)
			}
		}
	}
	rec(p)
	return markdownSafe(clean(sb.String(), maxText, false))
}

// clean drops control characters and, when oneLine, folds white space.
func clean(s string, max int, oneLine bool) string {
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			sb.WriteRune(r)
		case r == '\r':
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
		default:
			sb.WriteRune(r)
		}
	}
	out := sb.String()
	if oneLine {
		out = strings.Join(strings.Fields(out), " ")
	}
	rs := []rune(strings.TrimSpace(out))
	if len(rs) > max {
		rs = rs[:max]
	}
	return strings.TrimSpace(string(rs))
}

var lineStart = regexp.MustCompile(`^(\s*)([#>+\-*]|[0-9]+[.)]|\|)`)

// markdownSafe keeps the text a text: no HTML tags, links or images, and no line that turns into a
// heading, a list, a quote or a table.
func markdownSafe(s string) string {
	s = strings.NewReplacer("\\", "\\\\", "<", "\\<", "[", "\\[", "]", "\\]", "`", "\\`").Replace(s)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = lineStart.ReplaceAllString(l, `$1\$2`)
	}
	return strings.Join(lines, "\n")
}
