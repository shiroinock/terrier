package xpost

import (
	"os"
	"strings"
	"testing"

	"github.com/shiroinock/terrier/cli/internal/doc"
)

func load(t *testing.T, name string) *Response {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseListAndSingle(t *testing.T) {
	r := load(t, "bookmarks.json")
	if len(r.Data) != 4 || r.Meta.NextToken != "tok" {
		t.Fatalf("%+v", r.Meta)
	}
	if got := len(Materials(r)); got != 3 {
		t.Errorf("id の無い投稿を飛ばして 3 件のはず: %d", got)
	}
	one := load(t, "lookup.json")
	m, err := FromResponse(one, "1869000000000000010")
	if err != nil || m.Username != "third" || m.Text != "単独の取得" {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := FromResponse(one, "1"); err != ErrNoPost {
		t.Errorf("%v", err)
	}
	if _, err := Parse([]byte("not json")); err == nil {
		t.Error("壊れた JSON が通った")
	}
}

func TestMaterialKeepsThePartsAsTheyAre(t *testing.T) {
	m, err := FromResponse(load(t, "bookmarks.json"), "1869000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if m.Username != "someone" || m.Name != "某さん" || m.AuthorID != "100" || m.ConversationID != "1869000000000000001" {
		t.Errorf("%+v", m)
	}
	// & は戻し、t.co は元の URL に、画像・引用・自分自身の URL は本文から外す
	if want := "推論を速くする話 & 小技 https://example.com/post?a=1&b=2"; m.Text != want {
		t.Errorf("Text = %q", m.Text)
	}
	if m.CreatedAt.UTC().Format("2006-01-02T15:04") != "2026-12-19T13:03" {
		t.Errorf("%v", m.CreatedAt)
	}
	if q := m.Quoted; q == nil || q.ID != "1868000000000000002" || q.Username != "other" || q.Name != "別の人" ||
		q.Text != "引用された投稿の全文\n\n2 行目 https://example.net/q" || q.CreatedAt.IsZero() {
		t.Errorf("%+v", q)
	}
	if len(m.Media) != 2 || m.Media[0].Type != "photo" || m.Media[1].PreviewURL == "" {
		t.Errorf("%+v", m.Media)
	}
	if m.URL() != "https://x.com/someone/status/1869000000000000001" {
		t.Error(m.URL())
	}
	if want := "某さん (@someone): 推論を速くする話 & 小技 https://example.com/post?a=1&b=2"; m.Title() != want {
		t.Errorf("Title = %q", m.Title())
	}
	if m.Thumbnail() != "https://pbs.example.com/media/sample1.jpg" {
		t.Error(m.Thumbnail())
	}
}

func TestBodyShape(t *testing.T) {
	m, _ := FromResponse(load(t, "bookmarks.json"), "1869000000000000001")
	want := "推論を速くする話 & 小技 https://example.com/post?a=1&b=2\n\n" +
		"![図 (1) の説明](https://pbs.example.com/media/sample1.jpg)\n\n" +
		"![動画のプレビュー](https://pbs.example.com/media/sample2_preview.jpg)\n\n" +
		"> **引用:** 別の人 (@other) · 2026-12-18\n>\n> 引用された投稿の全文\n>\n> 2 行目 https://example.net/q\n>\n> https://x.com/other/status/1868000000000000002\n\n" +
		"投稿: 2026-12-19 22:03(JST)"
	if got := m.Body(); got != want {
		t.Errorf("Body:\n%s\n--- want\n%s", got, want)
	}
}

func TestLongPostReplyAndMissingQuote(t *testing.T) {
	r := load(t, "bookmarks.json")
	long, _ := FromResponse(r, "1869000000000000003")
	if !strings.HasPrefix(long.Text, "# 長い投稿") || !strings.Contains(long.Text, "https://example.org/long") || strings.Contains(long.Text, "先頭だけ") {
		t.Errorf("note_tweet の全文を使う: %q", long.Text)
	}
	if long.ReplyTo != "1868990000000000009" || long.Username != "someone" {
		t.Errorf("%+v", long)
	}
	if b := long.Body(); !strings.Contains(b, "返信先: https://x.com/i/web/status/1868990000000000009  \n投稿: 2026-12-18 10:00(JST)") {
		t.Errorf("%s", b)
	}
	lost, _ := FromResponse(r, "1869000000000000004")
	if lost.Username != "" || lost.Name != "" || lost.URL() != "https://x.com/i/web/status/1869000000000000004" {
		t.Errorf("投稿者が応答に無いとき: %+v %s", lost, lost.URL())
	}
	if lost.Text != "引用が読めない投稿" || lost.Quoted == nil || lost.Quoted.Text != "" {
		t.Errorf("%+v %+v", lost, lost.Quoted)
	}
	if b := lost.Body(); !strings.Contains(b, "> **引用:**\n>\n> https://x.com/i/web/status/1860000000000000000") {
		t.Errorf("引用が読めないときは URL だけ: %s", b)
	}
	if lost.Title() != "引用が読めない投稿" {
		t.Error(lost.Title())
	}
}

func TestTitleIsShortAndUnsafeImagesAreDropped(t *testing.T) {
	m := &Material{ID: "1", Username: "u", Name: "N", Text: "\n  " + strings.Repeat("あ", 100) + "\n二行目"}
	if got := m.Title(); got != "N (@u): "+strings.Repeat("あ", 80) {
		t.Errorf("%q", got)
	}
	m = &Material{ID: "2", Media: []MediaItem{
		{Type: "photo", URL: "http://pbs.example.com/a.jpg"},    // https でない
		{Type: "photo", URL: "https://pbs.example.com/a b.jpg"}, // 空白
		{Type: "photo", URL: "https://pbs.example.com/a).jpg"},  // 括弧
		{Type: "video", URL: "https://pbs.example.com/v.mp4"},   // 動画の本体は使わない
		{Type: "animated_gif", PreviewURL: "https://pbs.example.com/g.jpg"},
	}}
	if got := m.Body(); got != "![GIF のプレビュー](https://pbs.example.com/g.jpg)" {
		t.Errorf("%q", got)
	}
	if m.Thumbnail() != "https://pbs.example.com/g.jpg" {
		t.Error(m.Thumbnail())
	}
	if (&Material{ID: "3"}).Title() != "X の投稿 3" {
		t.Error("題が空になった")
	}
}

func TestOpenFenceDoesNotSwallowTheRestOfTheBody(t *testing.T) {
	m := &Material{ID: "1", Text: "コード\n```\n途中", Media: []MediaItem{{Type: "photo", URL: "https://pbs.example.com/a.jpg"}},
		Quoted: &Quoted{ID: "2", Username: "q", Text: "引用\n~~~\n途中"}}
	body := m.Body()
	// 本文の囲みはその場で閉じ、画像・引用が囲みの外に出る
	if !strings.Contains(body, "途中\n```\n\n![画像](https://pbs.example.com/a.jpg)") {
		t.Errorf("%s", body)
	}
	if !strings.Contains(body, "> 途中\n> ~~~\n>\n> https://x.com/q/status/2") {
		t.Errorf("%s", body)
	}
	if got := doc.CloseFence("```\na\n```\n~~~\nb\n~~~"); got != "```\na\n```\n~~~\nb\n~~~" {
		t.Errorf("閉じた囲みに足した: %q", got)
	}
}

func TestRepostShowsTheOriginalInFull(t *testing.T) {
	r, err := Parse([]byte(`{"data":[{"id":"20","text":"RT @other: 切れた…","author_id":"1","created_at":"2026-12-19T00:00:00Z",
	  "referenced_tweets":[{"type":"retweeted","id":"21"}]}],
	  "includes":{"users":[{"id":"1","name":"A","username":"a"},{"id":"2","name":"B","username":"other"}],
	  "tweets":[{"id":"21","text":"元の投稿の全文","author_id":"2","created_at":"2026-12-18T00:00:00Z"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := FromResponse(r, "20")
	if m.Text != "" || m.Quoted == nil || m.Quoted.Text != "元の投稿の全文" || m.Quoted.Username != "other" {
		t.Fatalf("%+v %+v", m, m.Quoted)
	}
	if m.Title() != "A (@a): 元の投稿の全文" || strings.Contains(m.Body(), "切れた") {
		t.Errorf("%q\n%s", m.Title(), m.Body())
	}
}

func TestLinkWithoutExpandedURLIsKept(t *testing.T) {
	got := tweetText(Tweet{ID: "1", Text: "見て https://t.co/p 面白い", Entities: Entities{URLs: []URLEntity{{URL: "https://t.co/p"}}}}, "1", "")
	if got != "見て https://t.co/p 面白い" {
		t.Errorf("%q", got)
	}
}

func TestExpandedURLKeepsItsQueryAfterUnescaping(t *testing.T) {
	got := tweetText(Tweet{ID: "1", Text: "A &amp; B https://t.co/p", Entities: Entities{URLs: []URLEntity{{URL: "https://t.co/p", ExpandedURL: "https://example.com/view?id=1&copy=2&lt=3"}}}}, "1", "")
	if got != "A & B https://example.com/view?id=1&copy=2&lt=3" {
		t.Errorf("%q", got)
	}
}

func TestQuotedDisplayNameCannotMakeALink(t *testing.T) {
	q := &Quoted{ID: "2", Username: "q", Name: "[無料](https://evil.example) *x*", Text: "t"}
	if got := q.markdown(); !strings.HasPrefix(got, "> **引用:** \\[無料\\](https://evil.example) \\*x\\* (@q)") {
		t.Errorf("%s", got)
	}
}

func TestAddressesWrittenInAreNotRewrittenAgain(t *testing.T) {
	got := tweetText(Tweet{ID: "1", Text: "a https://t.co/1 b https://t.co/2", Entities: Entities{URLs: []URLEntity{
		{URL: "https://t.co/1", ExpandedURL: "https://example.com/?next=https://t.co/2"},
		{URL: "https://t.co/2", ExpandedURL: "https://example.org/"}}}}, "1", "")
	if got != "a https://example.com/?next=https://t.co/2 b https://example.org/" {
		t.Errorf("%q", got)
	}
}

func TestVerdictsSaysGoneOnlyWhenXSaysSoPlainly(t *testing.T) {
	ids := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}
	nf := `"title":"Not Found Error","resource_type":"tweet","parameter":"ids","type":"https://api.twitter.com/2/problems/resource-not-found"`
	au := `"title":"Authorization Error","resource_type":"tweet","parameter":"ids","type":"https://api.twitter.com/2/problems/not-authorized-for-resource"`
	body := `{"data":[{"id":"1","text":"x"},{"id":"6","text":"x"}],"errors":[
	 {"value":"2","resource_id":"2",` + nf + `},
	 {"value":"3","resource_id":"3",` + au + `},
	 {"value":"4","resource_id":"4","title":"Forbidden","resource_type":"tweet","parameter":"ids","type":"https://api.twitter.com/2/problems/client-forbidden"},
	 {"value":"6","resource_id":"6",` + nf + `},
	 {"value":"7","resource_id":"7","title":"Not Found Error","resource_type":"user","parameter":"ids","type":"https://api.twitter.com/2/problems/resource-not-found"},
	 {"value":"8","resource_id":"8","title":"Not Found Error","resource_type":"tweet","parameter":"ids","type":"https://api.twitter.com/2/problems/not-authorized-for-resource"},
	 {"value":"9","resource_id":"9","title":"Authorization Error","resource_type":"tweet","parameter":"id","type":"https://api.twitter.com/2/problems/not-authorized-for-resource"},
	 {"value":"10","resource_id":"10","title":"Not Found Error","resource_type":"tweet","parameter":"other","type":"https://api.twitter.com/2/problems/resource-not-found"}]}`
	r, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	v := Verdicts(r, ids)
	want := map[string]Verdict{
		"1":  Exists,     // in data
		"2":  Gone,       // not found
		"3":  Unreadable, // not readable
		"4":  Unknown,    // another reason (forbidden)
		"5":  Unknown,    // not mentioned at all
		"6":  Exists,     // in data AND in errors: not plain, nothing is taken away
		"7":  Unknown,    // an error about a user, not a post
		"8":  Unknown,    // the title and the type disagree
		"9":  Unreadable, // not readable, with the parameter "id" that X sends for it
		"10": Unknown,    // another parameter
	}
	for id, w := range want {
		if v[id] != w {
			t.Errorf("%s: %v のはずが %v", id, w, v[id])
		}
	}
}

func TestVerdictsKeepsNotFoundAndNotReadableApart(t *testing.T) {
	nf := `"title":"Not Found Error","resource_type":"tweet","parameter":"ids","type":"https://api.twitter.com/2/problems/resource-not-found"`
	au := `"title":"Authorization Error","resource_type":"tweet","parameter":"ids","type":"https://api.twitter.com/2/problems/not-authorized-for-resource"`
	r, _ := Parse([]byte(`{"errors":[{"value":"1","resource_id":"1",` + nf + `},{"value":"2","resource_id":"2",` + au + `},
	 {"value":"3","resource_id":"3",` + nf + `},{"value":"3","resource_id":"3",` + au + `}]}`))
	v := Verdicts(r, []string{"1", "2", "3"})
	if v["1"] != Gone || v["2"] != Unreadable || v["3"] != Unknown { // named as both: not plain, nothing is done
		t.Errorf("%v", v)
	}
}

func TestVerdictsIgnoresAnErrorForAnIdThatWasNotAsked(t *testing.T) {
	r, _ := Parse([]byte(`{"errors":[{"value":"9","resource_id":"9","title":"Not Found Error","resource_type":"tweet","parameter":"ids","type":"https://api.twitter.com/2/problems/resource-not-found"}]}`))
	if v := Verdicts(r, []string{"1"}); v["1"] != Unknown || len(v) != 1 {
		t.Errorf("%v", v)
	}
}
