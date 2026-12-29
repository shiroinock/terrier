package xpost

import (
	"reflect"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
)

func TestParseBodyReadsBackWhatBodyWrote(t *testing.T) {
	at := time.Date(2026, 12, 20, 3, 4, 0, 0, time.UTC)
	img := func(n string) MediaItem {
		return MediaItem{Type: "photo", URL: "https://pbs.twimg.com/media/" + n + ".jpg"}
	}
	cases := map[string]struct {
		m    Material
		want Card
	}{
		"文だけ": {Material{Text: "一行目\n\n1. 二行目", CreatedAt: at}, Card{Text: "一行目\n\n1. 二行目"}},
		"画像が 2 枚と返信先": {Material{Text: "見て", Media: []MediaItem{img("a"), img("b")}, ReplyTo: "12", CreatedAt: at},
			Card{Text: "見て", Images: []string{"https://pbs.twimg.com/media/a.jpg", "https://pbs.twimg.com/media/b.jpg"}}},
		"画像だけ": {Material{Media: []MediaItem{img("a")}}, Card{Images: []string{"https://pbs.twimg.com/media/a.jpg"}}},
		"引用": {Material{Text: "賛成", CreatedAt: at, Quoted: &Quoted{ID: "9", Username: "mihon", Name: "見本*はなこ", Text: "元の\n\n投稿", CreatedAt: at}},
			Card{Text: "賛成", QuoteAuthor: "見本*はなこ (@mihon)", QuoteText: "元の\n\n投稿"}},
		"名前の無い引用": {Material{Text: "賛成", Quoted: &Quoted{ID: "9", Text: "元", CreatedAt: at}}, Card{Text: "賛成", QuoteText: "元"}},
		"oEmbed(記号を無害にした文)": {Material{Text: "a_b *強い* <x> [y]\n# 見出しでない\n1. 番号", Inert: true, DateOnly: true, CreatedAt: at},
			Card{Text: "a_b *強い* <x> [y]\n# 見出しでない\n1. 番号"}},
		"API の文の \\ は残す": {Material{Text: `C:\*`, CreatedAt: at}, Card{Text: `C:\*`}},
		"文の終わりが日付の行に見える": {Material{Text: "記録\n投稿: 2026-12-29", ReplyTo: "12", CreatedAt: at}, Card{Text: "記録\n投稿: 2026-12-29"}},
		"# で始まる行":        {Material{Text: "# 今日のまとめ\n## 二つ目\n楽しかった", CreatedAt: at}, Card{Text: "# 今日のまとめ\n## 二つ目\n楽しかった"}},
	}
	for name, c := range cases {
		// as the item keeps it: the headings of the post are pushed down there
		body := doc.ReplaceManaged("", []doc.Section{{Heading: "本文", Text: c.m.Body()}})
		section, _ := doc.SectionText(body, "本文")
		if got := ParseBody(section, ""); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %#v\nwant %#v", name, got, c.want)
		}
	}
}

func TestParseBodyOfOtherText(t *testing.T) {
	// X でない所の画像は、取りに行く一覧に入れない
	if got := ParseBody("文\n\n![x](https://example.com/a.jpg)\n\n![y](https://twimg.com.example.com/b.jpg)", ""); len(got.Images) != 0 || got.Text != "文" {
		t.Errorf("%#v", got)
	}
	// 人の引用(> だけ)は文のまま
	if got := ParseBody("文\n\n> 引いた文", ""); got.Text != "文\n\n> 引いた文" || got.QuoteText != "" {
		t.Errorf("%#v", got)
	}
	// ページから取った資料は、画像が文の途中にもある
	if got := ParseBody("前\n\n![画像](https://pbs.twimg.com/media/a.jpg)\n\n後ろ", ""); got.Text != "前\n\n後ろ" || len(got.Images) != 1 {
		t.Errorf("%#v", got)
	}
	// 日付を読めなかった oEmbed の文も、記号を戻す。API の文は、日付だけの行があっても戻さない
	if got := ParseBody(`\*強い\*`, "oembed"); got.Text != "*強い*" {
		t.Errorf("%#v", got)
	}
	if got := ParseBody("C:\\*\n\n投稿: 2026-12-01", "api"); got.Text != `C:\*` {
		t.Errorf("%#v", got)
	}
	if got := ParseBody("", ""); !reflect.DeepEqual(got, Card{}) {
		t.Errorf("%#v", got)
	}
}
