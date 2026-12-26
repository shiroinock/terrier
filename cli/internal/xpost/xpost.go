// Package xpost turns the body of an X API v2 response (data and includes) into the
// material of a library item. It is pure: nothing here reads the network or the disk.
//
// The material (Material) keeps the parts of a post as they are, so that a later step can use the
// full text, the quoted post, the author and the dates without reading Markdown again. Body renders
// them as the text of the "## 本文" section.
package xpost

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/urlnorm"
)

// ---- the shape of the response ----

// Response is the part of an X API v2 response that is read here. "data" is one post or a list.
type Response struct {
	Data     []Tweet  `json:"-"`
	Includes Includes `json:"includes"`
	Errors   []Error  `json:"errors"`
	Meta     Meta     `json:"meta"`
}

// Tweet is a post (a "Tweet" object of the API).
type Tweet struct {
	ID               string       `json:"id"`
	Text             string       `json:"text"`
	AuthorID         string       `json:"author_id"`
	CreatedAt        string       `json:"created_at"`
	ConversationID   string       `json:"conversation_id"`
	Lang             string       `json:"lang"`
	Entities         Entities     `json:"entities"`
	NoteTweet        *NoteTweet   `json:"note_tweet"`
	ReferencedTweets []Reference  `json:"referenced_tweets"`
	Attachments      *Attachments `json:"attachments"`
}

// NoteTweet is the full text of a long post.
type NoteTweet struct {
	Text     string   `json:"text"`
	Entities Entities `json:"entities"`
}

// Entities holds the links of a text.
type Entities struct {
	URLs []URLEntity `json:"urls"`
}

// URLEntity is one t.co link.
type URLEntity struct {
	URL         string `json:"url"`
	ExpandedURL string `json:"expanded_url"`
	MediaKey    string `json:"media_key"`
}

// Reference is a post this post replies to, quotes or repeats.
type Reference struct {
	Type string `json:"type"` // replied_to | quoted | retweeted
	ID   string `json:"id"`
}

// Attachments lists the media of a post.
type Attachments struct {
	MediaKeys []string `json:"media_keys"`
}

// Includes are the expansions that come with the posts.
type Includes struct {
	Users  []User  `json:"users"`
	Tweets []Tweet `json:"tweets"`
	Media  []Media `json:"media"`
}

// User is an account.
type User struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

// Media is a photo, a video or a GIF.
type Media struct {
	MediaKey        string `json:"media_key"`
	Type            string `json:"type"` // photo | video | animated_gif
	URL             string `json:"url"`
	PreviewImageURL string `json:"preview_image_url"`
	AltText         string `json:"alt_text"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
}

// Error is an entry of "errors" (a post that could not be returned).
type Error struct {
	Title        string `json:"title"`
	Type         string `json:"type"`
	Detail       string `json:"detail"`
	ResourceID   string `json:"resource_id"`
	ResourceType string `json:"resource_type"`
	Value        string `json:"value"`
	Parameter    string `json:"parameter"`
}

// Meta is the paging information of a list.
type Meta struct {
	NextToken   string `json:"next_token"`
	ResultCount int    `json:"result_count"`
}

// Parse reads a response. "data" may be one post (a lookup) or a list (the bookmarks).
func Parse(b []byte) (*Response, error) {
	var raw struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("X の応答が JSON として読めない: %w", err)
	}
	var r Response
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("X の応答が読めない: %w", err)
	}
	d := strings.TrimSpace(string(raw.Data))
	switch {
	case d == "" || d == "null":
	case strings.HasPrefix(d, "["):
		if err := json.Unmarshal(raw.Data, &r.Data); err != nil {
			return nil, fmt.Errorf("X の応答の data が読めない: %w", err)
		}
	default:
		var t Tweet
		if err := json.Unmarshal(raw.Data, &t); err != nil {
			return nil, fmt.Errorf("X の応答の data が読めない: %w", err)
		}
		r.Data = []Tweet{t}
	}
	return &r, nil
}

// ---- the material ----

// Material is one post, ready to become an item.
type Material struct {
	ID             string
	AuthorID       string
	Username       string
	Name           string
	Text           string // the full text: note_tweet when there is one, links written out
	CreatedAt      time.Time
	DateOnly       bool // CreatedAt is a day only (oEmbed says no time): the body shows the day, and there is no "published" time
	Inert          bool // Text is plain text from an untrusted source: the body writes it so that it cannot become Markdown
	ConversationID string
	ReplyTo        string // id of the post this one replies to ("" when none)
	Lang           string
	Media          []MediaItem
	Quoted         *Quoted // the quoted post (nil when there is none)
}

// MediaItem is a photo or the preview of a video or a GIF.
type MediaItem struct {
	Type, URL, PreviewURL, Alt string
	Width, Height              int
}

// Quoted is the post this post quotes. Text is empty when the response did not carry it.
type Quoted struct {
	ID        string
	Username  string
	Name      string
	Text      string
	CreatedAt time.Time
}

// ErrNoPost is returned when the response has no post with the id.
var ErrNoPost = errors.New("応答にその投稿が無い")

// Materials returns every post of data, in order. A post that does not carry an id is skipped.
func Materials(r *Response) []*Material {
	var out []*Material
	for _, t := range r.Data {
		if m := build(r, t); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// FromResponse returns the post with the given id.
func FromResponse(r *Response, id string) (*Material, error) {
	for _, t := range r.Data {
		if t.ID == id {
			if m := build(r, t); m != nil {
				return m, nil
			}
		}
	}
	return nil, ErrNoPost
}

func build(r *Response, t Tweet) *Material {
	if t.ID == "" {
		return nil
	}
	m := &Material{ID: t.ID, AuthorID: t.AuthorID, ConversationID: t.ConversationID, Lang: t.Lang}
	m.CreatedAt = parseTime(t.CreatedAt)
	if u := r.user(t.AuthorID); u != nil {
		m.Username, m.Name = u.Username, u.Name
	}
	var quotedID, repostID string
	for _, ref := range t.ReferencedTweets {
		switch ref.Type {
		case "replied_to":
			m.ReplyTo = ref.ID
		case "quoted":
			quotedID = ref.ID
		case "retweeted":
			repostID = ref.ID
		}
	}
	// A repost has no text of its own (the API gives a cut "RT @user: …"): the post it repeats is
	// shown as the quote, with its full text.
	if repostID != "" && quotedID == "" {
		quotedID = repostID
	} else {
		repostID = ""
	}
	if quotedID != "" {
		q := &Quoted{ID: quotedID}
		if qt := r.tweet(quotedID); qt != nil {
			q.Text = tweetText(*qt, quotedID, "")
			q.CreatedAt = parseTime(qt.CreatedAt)
			if u := r.user(qt.AuthorID); u != nil {
				q.Username, q.Name = u.Username, u.Name
			}
		}
		m.Quoted = q
	}
	if repostID == "" {
		m.Text = tweetText(t, t.ID, quotedID)
	}
	if t.Attachments != nil {
		for _, k := range t.Attachments.MediaKeys {
			for _, md := range r.Includes.Media {
				if md.MediaKey == k {
					m.Media = append(m.Media, MediaItem{Type: md.Type, URL: md.URL, PreviewURL: md.PreviewImageURL,
						Alt: md.AltText, Width: md.Width, Height: md.Height})
				}
			}
		}
	}
	return m
}

func (r *Response) user(id string) *User {
	if id == "" {
		return nil
	}
	for i := range r.Includes.Users {
		if r.Includes.Users[i].ID == id {
			return &r.Includes.Users[i]
		}
	}
	return nil
}

func (r *Response) tweet(id string) *Tweet {
	for i := range r.Includes.Tweets {
		if r.Includes.Tweets[i].ID == id {
			return &r.Includes.Tweets[i]
		}
	}
	return nil
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// tweetText is the full text of a post: the long text when there is one, the t.co links written out
// as the addresses they stand for, and the HTML escapes of the API undone. The links of the media, of
// the post itself and of the quoted post are dropped, because the media and the quote are shown on
// their own.
func tweetText(t Tweet, selfID, quotedID string) string {
	text, ents := t.Text, t.Entities.URLs
	if t.NoteTweet != nil && strings.TrimSpace(t.NoteTweet.Text) != "" {
		text, ents = t.NoteTweet.Text, t.NoteTweet.Entities.URLs
	}
	// the API escapes & < > in the text; undo that first, so that the addresses written in below
	// (which may hold "&copy=2" and the like) are not decoded a second time
	text = html.UnescapeString(text)
	// one pass over the text: an address written in is never looked at again
	var pairs []string
	for _, e := range ents {
		if e.URL == "" {
			continue
		}
		repl := e.ExpandedURL
		if repl == "" {
			repl = e.URL
		}
		if e.MediaKey != "" || pointsAt(e.ExpandedURL, selfID, quotedID) {
			repl = ""
		}
		pairs = append(pairs, e.URL, repl)
	}
	if len(pairs) > 0 {
		text = strings.NewReplacer(pairs...).Replace(text)
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func pointsAt(raw, selfID, quotedID string) bool {
	if raw == "" {
		return false
	}
	k, err := urlnorm.Normalize(raw)
	if err != nil || k.Kind != urlnorm.X {
		return false
	}
	return k.ID == selfID || (quotedID != "" && k.ID == quotedID)
}

// ---- what an item takes from the material ----

// URL is the address of the post: x.com/<username>/status/<id>, or x.com/i/web/status/<id> when the
// username is not known.
func (m *Material) URL() string { return PostURL(m.Username, m.ID) }

// PostURL is the address of a post.
func PostURL(username, id string) string {
	if username == "" {
		return "https://x.com/i/web/status/" + id
	}
	return "https://x.com/" + username + "/status/" + id
}

// Title is "<name> (@<username>): <the first line, up to 80 characters>".
func (m *Material) Title() string {
	who := ""
	switch {
	case m.Name != "" && m.Username != "":
		who = m.Name + " (@" + m.Username + ")"
	case m.Username != "":
		who = "@" + m.Username
	case m.Name != "":
		who = m.Name
	}
	line := firstLine(m.Text, 80)
	if line == "" && m.Quoted != nil {
		line = firstLine(m.Quoted.Text, 80)
	}
	switch {
	case who == "" && line == "":
		return "X の投稿 " + m.ID
	case who == "":
		return line
	case line == "":
		return who
	}
	return who + ": " + line
}

func firstLine(s string, n int) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if r := []rune(l); len(r) > n {
				return string(r[:n])
			}
			return l
		}
	}
	return ""
}

// Thumbnail is the first photo, or the preview of the first video or GIF ("" when there is none).
func (m *Material) Thumbnail() string {
	for _, md := range m.Media {
		if u := md.shown(); u != "" {
			return u
		}
	}
	return ""
}

// shown is the image that stands for the media: the photo itself, the preview of a video or a GIF.
func (md MediaItem) shown() string {
	u := md.URL
	if md.Type != "photo" {
		u = md.PreviewURL
	}
	if safeImageURL(u) {
		return u
	}
	return ""
}

func safeImageURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && !strings.ContainsAny(raw, " \t\r\n()<>")
}

// Body is the text of the "## 本文" section: the post, its images, the quoted post, the post it
// replies to and when it was posted. Only what comes from X is in it; the person's own notes live in
// "## メモ", a section of its own.
func (m *Material) Body() string {
	var parts []string
	if m.Text != "" {
		t := m.Text
		if m.Inert {
			t = InertMarkdown(t)
		}
		parts = append(parts, doc.CloseFence(t))
	}
	var imgs []string
	for _, md := range m.Media {
		u := md.shown()
		if u == "" {
			continue
		}
		alt := md.Alt
		if alt == "" {
			alt = map[string]string{"photo": "画像", "video": "動画のプレビュー", "animated_gif": "GIF のプレビュー"}[md.Type]
		}
		imgs = append(imgs, "!["+escapeAlt(alt)+"]("+u+")")
	}
	if len(imgs) > 0 {
		parts = append(parts, strings.Join(imgs, "\n\n"))
	}
	if q := m.Quoted; q != nil {
		parts = append(parts, q.markdown())
	}
	var tail []string
	if m.ReplyTo != "" {
		tail = append(tail, "返信先: https://x.com/i/web/status/"+m.ReplyTo)
	}
	if !m.CreatedAt.IsZero() && m.DateOnly {
		tail = append(tail, "投稿: "+m.CreatedAt.Format("2006-01-02"))
	} else if !m.CreatedAt.IsZero() {
		tail = append(tail, "投稿: "+m.CreatedAt.In(jst).Format("2006-01-02 15:04")+"(JST)")
	}
	if len(tail) > 0 {
		// two trailing spaces: a hard line break, so the lines stay lines
		parts = append(parts, strings.Join(tail, "  \n"))
	}
	return strings.Join(parts, "\n\n")
}

var jst = time.FixedZone("JST", 9*3600)

func escapeAlt(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("[", "(", "]", ")", "\\", "").Replace(s)
}

func (q *Quoted) markdown() string {
	var head string
	switch {
	case q.Username != "" && q.Name != "":
		head = escapeMD(q.Name) + " (@" + q.Username + ")"
	case q.Username != "":
		head = "@" + q.Username
	case q.Name != "":
		head = escapeMD(q.Name)
	}
	var lines []string
	line := "**引用:**"
	if head != "" {
		line += " " + head
	}
	if !q.CreatedAt.IsZero() {
		line += " · " + q.CreatedAt.In(jst).Format("2006-01-02")
	}
	lines = append(lines, line)
	if q.Text != "" {
		lines = append(lines, "")
		lines = append(lines, strings.Split(doc.CloseFence(q.Text), "\n")...)
	}
	lines = append(lines, "", PostURL(q.Username, q.ID))
	for i, l := range lines {
		if l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n")
}

// escapeMD keeps a display name (anyone can choose it) from becoming a link or markup in the quote header.
func escapeMD(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "`", "\\`", "*", "\\*", "_", "\\_", "<", "\\<", ">", "\\>").Replace(s)
}

var (
	lineStart = regexp.MustCompile(`^([#>+\-*=~|:])`)
	numbered  = regexp.MustCompile(`^(\p{N}+)([.)])`)
	entity    = regexp.MustCompile(`&([#A-Za-z])`)
)

// InertMarkdown writes plain text so that it stays text in Markdown: no HTML tag, link, image, entity,
// emphasis or code, and no line that turns into a heading, a list, a quote, a table, a fence or an
// indented code block. Each line loses its leading white space.
func InertMarkdown(s string) string {
	s = strings.NewReplacer("\\", "\\\\", "<", "\\<", "[", "\\[", "]", "\\]", "`", "\\`", "*", "\\*", "~", "\\~", "|", "\\|").Replace(s)
	s = entity.ReplaceAllString(s, `\&$1`)
	s = escapeUnderscores(s)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		l = strings.TrimLeftFunc(l, unicode.IsSpace)
		switch {
		case lineStart.MatchString(l):
			l = `\` + l
		case numbered.MatchString(l):
			l = numbered.ReplaceAllString(l, `$1\$2`)
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

// escapeUnderscores escapes every "_" that is not between two letters or digits (inside a word it is
// plain text: user_name stays as it is).
func escapeUnderscores(s string) string {
	rs := []rune(s)
	var sb strings.Builder
	for i, r := range rs {
		if r == '_' {
			inWord := i > 0 && i+1 < len(rs) && isWord(rs[i-1]) && isWord(rs[i+1])
			if !inWord {
				sb.WriteByte('\\')
			}
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// ---- lookups by id ----

// Verdict is what an answer to a lookup says about one post.
type Verdict int

// The four things an answer can say. Only Gone lets anything be taken away.
const (
	Unknown    Verdict = iota // the answer does not say (it is not in "data" and not named in "errors", or named for another reason)
	Exists                    // the post is in "data"
	Gone                      // X names the post as not found (it was deleted)
	Unreadable                // X names the post as not readable (protected, or its owner is suspended or blocks the reader): it may be there
)

// problem kinds X uses for a post that is not there ("resource-not-found") or that may not be read
// ("not-authorized-for-resource"). The title is checked as well: both must agree.
var goneTypes = map[string]struct {
	title   string
	verdict Verdict
}{
	"resource-not-found":          {"Not Found Error", Gone},
	"not-authorized-for-resource": {"Authorization Error", Unreadable},
}

// errorVerdict says what an entry of "errors" says for the post id: Gone (not found), Unreadable (not
// readable) or Unknown. Anything less plain than that (another title, another parameter, an entry for
// another kind of thing, an id that does not match) is Unknown.
func errorVerdict(e Error, id string) Verdict {
	if e.ResourceID != id && e.Value != id {
		return Unknown
	}
	if e.ResourceID != "" && e.Value != "" && e.ResourceID != e.Value {
		return Unknown
	}
	if e.ResourceType != "tweet" || (e.Parameter != "" && e.Parameter != "ids" && e.Parameter != "id") {
		return Unknown
	}
	kind := e.Type
	if i := strings.LastIndex(kind, "/"); i >= 0 {
		kind = kind[i+1:]
	}
	g, ok := goneTypes[kind]
	if !ok || e.Title != g.title {
		return Unknown
	}
	return g.verdict
}

// Verdicts reads the answer of a lookup of ids. A post in "data" Exists (even when "errors" names it
// too: the answer is not plain, so nothing is done). A post is Gone only when "errors" names that very
// id as not found, and Unreadable only when it names it as not readable; when it names it as both, the
// answer is not plain and the post is Unknown. A post that the answer does not mention at all stays
// Unknown, whatever the reason.
func Verdicts(r *Response, ids []string) map[string]Verdict {
	out := make(map[string]Verdict, len(ids))
	for _, id := range ids {
		out[id] = Unknown
	}
	for _, t := range r.Data {
		if _, asked := out[t.ID]; asked {
			out[t.ID] = Exists
		}
	}
	for _, id := range ids {
		if out[id] != Unknown {
			continue
		}
		var said Verdict
		for _, e := range r.Errors {
			switch v := errorVerdict(e, id); {
			case v == Unknown:
			case said == Unknown:
				said = v
			case said != v:
				said = -1 // both: not plain
			}
		}
		if said > Unknown {
			out[id] = said
		}
	}
	return out
}
