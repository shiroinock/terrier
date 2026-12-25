package xoembed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// serve answers every request with the status and body; the last request is kept.
func serve(t *testing.T, status int, body string) (*httptest.Server, *http.Request) {
	t.Helper()
	var last http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = *r.Clone(context.Background())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &last
}

func answerJSON(t *testing.T, html string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"url": "https://twitter.com/fake_user/status/1869000000000000001", "author_name": "作り物さん",
		"author_url": "https://twitter.com/fake_user", "html": html, "type": "rich", "version": "1.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const goodHTML = `<blockquote class="twitter-tweet"><p lang="ja" dir="ltr">一行目<br>二行目 <a href="https://t.co/abcdEFGH">pic.twitter.com/abcdEFGH</a></p>&mdash; 作り物さん (@fake_user) <a href="https://twitter.com/fake_user/status/1869000000000000001?ref_src=twsrc%5Etfw">December 19, 2026</a></blockquote>
`

func TestFetchReadsTextAuthorAndDay(t *testing.T) {
	srv, last := serve(t, 200, answerJSON(t, goodHTML))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL+"/oembed", "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "1869000000000000001" || m.Username != "fake_user" || m.Name != "作り物さん" {
		t.Errorf("%+v", m)
	}
	if m.Text != "一行目\n二行目 https://t.co/abcdEFGH" {
		t.Errorf("text %q", m.Text)
	}
	if m.CreatedAt.Format("2006-01-02") != "2026-12-19" || !m.DateOnly {
		t.Errorf("day %v dateOnly %v", m.CreatedAt, m.DateOnly)
	}
	q := last.URL.Query()
	if q.Get("url") != "https://x.com/i/status/1869000000000000001" || q.Get("omit_script") != "true" || q.Get("dnt") != "true" {
		t.Errorf("query %v", q)
	}
	if last.Header.Get("Authorization") != "" || last.Header.Get("Cookie") != "" {
		t.Error("認証の印を送っている")
	}
	if !strings.Contains(m.Body(), "投稿: 2026-12-19") || strings.Contains(m.Body(), "JST") {
		t.Errorf("本文に日だけが出ない: %q", m.Body())
	}
}

func TestTheHTMLIsNotTrusted(t *testing.T) {
	evil := `<blockquote class="twitter-tweet"><p>前<script>alert(1)</script><style>p{}</style><img src="https://evil.example/x.png" onerror="alert(1)"><iframe src="https://evil.example/"></iframe>` +
		`<a href="javascript:alert(1)">[罠](https://evil.example/)</a><br>` +
		`# 見出しに化ける<br>- 箇条書きに化ける<br>&gt; 引用に化ける<br>![画像](https://evil.example/t.png)<br>&lt;b&gt;タグ&lt;/b&gt; 後</p>` +
		`&mdash; x <a href="https://twitter.com/fake_user/status/1869000000000000001">December 19, 2026</a></blockquote>`
	srv, _ := serve(t, 200, answerJSON(t, evil))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	body := m.Body()
	for _, bad := range []string{"<script", "onerror", "<img", "<iframe", "evil.example/x.png", "javascript:", "alert(1)"} {
		if strings.Contains(body, bad) {
			t.Errorf("%q が残っている: %q", bad, body)
		}
	}
	if regexp.MustCompile(`(^|[^\\])[<\[]`).MatchString(body) {
		t.Errorf("エスケープされていない < か [ がある: %q", body)
	}
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "#") || strings.HasPrefix(l, "- ") || strings.HasPrefix(l, ">") || strings.HasPrefix(l, "=") || strings.HasPrefix(l, "~") {
			t.Errorf("行が Markdown の記法になる: %q", l)
		}
	}
}

func TestTheAuthorFieldsAreChecked(t *testing.T) {
	a := answerJSON(t, goodHTML)
	var v map[string]any
	_ = json.Unmarshal([]byte(a), &v)
	v["author_url"] = "https://evil.example/fake_user"
	v["author_name"] = "名前\x00\u202e偽\n二行目"
	b, _ := json.Marshal(v)
	srv, _ := serve(t, 200, string(b))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if m.Username != "" {
		t.Errorf("X でない作者の URL から名前を取った: %q", m.Username)
	}
	if strings.ContainsAny(m.Name, "\x00\u202e\n") {
		t.Errorf("名前に制御文字: %q", m.Name)
	}
}

func TestAnAnswerAboutAnotherPostIsRefused(t *testing.T) {
	srv, _ := serve(t, 200, answerJSON(t, goodHTML))
	if _, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000002"); err == nil {
		t.Error("別の投稿の答えを受け取った")
	}
}

func TestADeletedOrProtectedPostIsGone(t *testing.T) {
	for _, st := range []int{404, 403, 410} {
		srv, _ := serve(t, st, `{"error":"x"}`)
		_, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
		if err != ErrGone {
			t.Errorf("%d: %v", st, err)
		}
	}
}

func TestOtherFailuresAreErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"500":         {500, `{}`},
		"429":         {429, `{}`},
		"not json":    {200, `<html>`},
		"no html":     {200, `{"html":""}`},
		"no post":     {200, `{"html":"<div>hi</div>"}`},
		"empty":       {200, `{"html":"<blockquote></blockquote>"}`},
		"too large":   {200, `{"html":"` + strings.Repeat("a", 2<<20) + `"}`},
		"no words":    {200, answerJSON(t, `<blockquote><a href="https://x.com/fake_user/status/1869000000000000001">不明</a></blockquote>`)},
		"wrong class": {200, answerJSON(t, `<p>x</p>`)},
	} {
		srv, _ := serve(t, tc.status, tc.body)
		if _, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001"); err == nil {
			t.Errorf("%s: 通った", name)
		}
	}
	if _, err := Fetch(context.Background(), http.DefaultClient, "http://localhost.invalid/", "12ab"); err == nil {
		t.Error("数字でない id が通った")
	}
}

func TestAnUnreachableEndpointDoesNotLeakItsAddressInTheError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close() // nothing listens here any more
	_, err := Fetch(context.Background(), http.DefaultClient, addr+"/oembed", "1869000000000000001")
	if err == nil || strings.Contains(err.Error(), strings.TrimPrefix(addr, "http://")) {
		t.Errorf("%v", err)
	}
}

func TestALongTextIsCut(t *testing.T) {
	long := strings.Repeat("あ", 20000)
	h := `<blockquote><p>` + long + `</p>&mdash; x <a href="https://x.com/fake_user/status/1869000000000000001">December 19, 2026</a></blockquote>`
	srv, _ := serve(t, 200, answerJSON(t, h))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(m.Text)); n > maxText {
		t.Errorf("%d 文字", n)
	}
}

func TestMarkdownLookalikesStayText(t *testing.T) {
	h := `<blockquote><p>前<br>~~~<br>後 **強調** と _斜め_ と __太字__ と fake_user と &amp;lt; と [a](b)<br>見出し<br>=====<br>1. 番号<br>    字下げ</p>&mdash; x <a href="https://x.com/fake_user/status/1869000000000000001">December 19, 2026</a></blockquote>`
	srv, _ := serve(t, 200, answerJSON(t, h))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	body := m.Body()
	for _, want := range []string{`\~\~\~`, `\*\*強調\*\*`, `\_斜め\_`, "字下げ", "fake_user", `\&lt;`, `\[a\]`, `\=====`, `1\. 番号`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q が無い: %q", want, body)
		}
	}
	if strings.Contains(m.Title(), `\`) {
		t.Errorf("題にエスケープが入った: %q", m.Title())
	}
}

func TestAScriptInsideALinkIsNotWords(t *testing.T) {
	h := `<blockquote><p><a href="https://example.invalid/"><script>alert(1)</script>写真</a></p>&mdash; x <a href="https://x.com/fake_user/status/1869000000000000001">December 19, 2026</a></blockquote>`
	srv, _ := serve(t, 200, answerJSON(t, h))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if m.Text != "写真" {
		t.Errorf("%q", m.Text)
	}
}

func TestUnicodeSpacesDoNotHideMarkdownMarks(t *testing.T) {
	h := `<blockquote><p>前<br>　~~~<br>　# 見出し<br>　- 項目<br>` + "\u00a0" + `&gt; 引用<br>１. 全角<br>後</p>&mdash; x <a href="https://x.com/fake_user/status/1869000000000000001">December 19, 2026</a></blockquote>`
	srv, _ := serve(t, 200, answerJSON(t, h))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(m.Body(), "\n") {
		if l == "" || strings.HasPrefix(l, "投稿:") {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(l); unicode.IsSpace(r) || strings.ContainsRune("~#->=|", r) {
			t.Errorf("行の頭に空白か記法が残っている: %q", l)
		}
	}
	for _, want := range []string{`\~\~\~`, `\# 見出し`, `\- 項目`, `\> 引用`, `１\. 全角`} {
		if !strings.Contains(m.Body(), want) {
			t.Errorf("%q が無い: %q", want, m.Body())
		}
	}
}

func TestATableCannotBeMadeOfPostText(t *testing.T) {
	h := `<blockquote><p>a | b<br>:-:|:-:<br>c | d</p>&mdash; x <a href="https://x.com/fake_user/status/1869000000000000001">December 19, 2026</a></blockquote>`
	srv, _ := serve(t, 200, answerJSON(t, h))
	m, err := Fetch(context.Background(), srv.Client(), srv.URL, "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ReplaceAll(m.Body(), `\|`, ""), "|") || strings.Contains(m.Body(), "\n:") {
		t.Errorf("表になりうる: %q", m.Body())
	}
}
