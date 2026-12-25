package xgone

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/summarize"
	"github.com/shiroinock/terrier/cli/internal/testutil"
)

var now = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

const postID = "1869000000000000000"

// item builds the text of an X item. summaryKind: "" (no summary), "draft" (a draft whose hash is right),
// "edited" (a person's own), "stale" (state draft, but the text was changed: the hash is wrong).
func item(title, thumb, summaryKind string) string {
	fm := "id: 01jfa2n4w8k3m5q7r9s1t2v6y0\ntype: clip\ntitle: " + title + "\nurl: https://x.com/someone/status/" + postID + "\nsite: x.com\n" +
		"collections:\n  - 01hx2kq8w3e5r7t9y1v3j5m7pa\ntags:\n  - 読む\nstatus: inbox\narchived: null\ncreated: 2026-12-21T09:20:11+09:00\nupdated: 2026-12-21T09:20:11+09:00\n" +
		"published: 2026-12-19T22:03:00+09:00\nthumbnail: " + thumb + "\ncapture:\n  state: done\n  at: 2026-12-21T09:20:11+09:00\n  error: null\n  attempts: 0\nrelated: []\n" +
		"x:\n  id: \"" + postID + "\"\n  author_id: \"123456\"\n  username: someone\n  name: 某さん\n  conversation_id: \"1868990000000000000\"\n  quoted: \"1868000000000000000\"\n  reply_to: null\n  bookmarked: 2026-12-21T09:20:11+09:00\n  source: api\n  state: active\n  checked: 2026-12-21T09:20:11+09:00\n"
	body := "## メモ\n\n自分のメモ。\n\n"
	sum := "- 要約の点。"
	switch summaryKind {
	case "draft":
		text := summarize.DraftText([]string{"要約の点。"})
		fm += "summary:\n  state: draft\n  by: claude\n  model: claude-sonnet-5-5\n  at: 2026-12-21T10:20:11+09:00\n  hash: " + summarize.Hash(text) + "\n"
		body += "## 要約\n\n" + text + "\n\n"
	case "stale":
		text := summarize.DraftText([]string{"要約の点。"})
		fm += "summary:\n  state: draft\n  by: claude\n  at: 2026-12-21T10:20:11+09:00\n  hash: " + summarize.Hash(text) + "\n"
		body += "## 要約\n\n" + text + "\n- 自分で足した点。\n\n"
	case "edited":
		fm += "summary:\n  state: edited\n  by: claude\n"
		body += "## 要約\n\n" + sum + "\n\n"
	}
	body += "## 本文\n\n投稿の全文。\n\n![](https://pbs.twimg.com/media/a.jpg)\n"
	return "---\n" + fm + "---\n" + body
}

func parse(t *testing.T, s string) *doc.Doc {
	t.Helper()
	d, err := doc.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func render(t *testing.T, d *doc.Doc) string {
	t.Helper()
	b, err := d.Render()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const generated = `"某さん (@someone): 投稿の全文"`

func TestUnavailableTakesTheXContentAndAnUnTouchedDraftButKeepsWhatIsThePersons(t *testing.T) {
	d := parse(t, item(generated, "https://pbs.twimg.com/media/a.jpg", "draft"))
	if !Apply(d, Unavailable, now) {
		t.Fatal("変わらなかった")
	}
	out := render(t, d)
	for _, gone := range []string{"投稿の全文", "要約の点", "summary:", "## 要約", "pbs.twimg.com", "某さん (@someone)"} {
		if strings.Contains(out, gone) {
			t.Errorf("%q が残っている:\n%s", gone, out)
		}
	}
	for _, kept := range []string{"自分のメモ。", "url: https://x.com/someone/status/" + postID, "01hx2kq8w3e5r7t9y1v3j5m7pa", "- 読む", "X で消されたか非公開になった(2026-12-28 に確かめた)。",
		"title: '@someone の投稿(読めない)'", "state: unavailable", "state: skipped", "thumbnail: null", "published: 2026-12-19T22:03:00+09:00"} {
		if !strings.Contains(out, kept) {
			t.Errorf("%q が無い:\n%s", kept, out)
		}
	}
}

func TestUnavailableKeepsAnEditedSummaryAndMarksIt(t *testing.T) {
	for _, kind := range []string{"edited", "stale"} {
		d := parse(t, item(generated, "null", kind))
		Apply(d, Unavailable, now)
		out := render(t, d)
		if !strings.Contains(out, "## 要約") || !strings.Contains(out, "source_removed: 2026-12-28T19:00:00+09:00") || strings.Contains(out, "state: draft") {
			t.Errorf("%s: 手直し済みの要約が残っていない・印が無い:\n%s", kind, out)
		}
		if strings.Contains(out, "投稿の全文") {
			t.Errorf("%s: 本文が残っている", kind)
		}
	}
	d := parse(t, item(generated, "null", "stale"))
	Apply(d, Unavailable, now)
	if s, _ := doc.SectionText(d.Body, "要約"); !strings.Contains(s, "自分で足した点。") || strings.Contains(s, "<!-- terrier:") {
		t.Errorf("人が足した点が消えた・印が残った: %q", s)
	}
}

func TestPurgeTakesTheEditedSummaryToo(t *testing.T) {
	d := parse(t, item(generated, "null", "edited"))
	Apply(d, Purge, now)
	out := render(t, d)
	if strings.Contains(out, "要約") || strings.Contains(out, "summary:") || strings.Contains(out, "投稿の全文") {
		t.Errorf("残っている:\n%s", out)
	}
	if !strings.Contains(out, "自分のメモ。") || !strings.Contains(out, "X から取った内容を消した(2026-12-28)。") {
		t.Errorf("メモが消えた・注意書きが無い:\n%s", out)
	}
}

func TestWipeTakesTheWholeXBlockButKeepsTheURL(t *testing.T) {
	d := parse(t, item(generated, "null", "draft"))
	Apply(d, Wipe, now)
	out := render(t, d)
	for _, gone := range []string{"某さん", "author_id: \"123456\"", "1868990000000000000", "1868000000000000000"} {
		if strings.Contains(out, gone) {
			t.Errorf("%q が残っている:\n%s", gone, out)
		}
	}
	if !strings.Contains(out, "title: X の投稿(読めない)") || !strings.Contains(out, "url: https://x.com/someone/status/"+postID) {
		t.Errorf("題・URL:\n%s", out)
	}
	if d.Get("x") != nil || strings.Contains(out, "\nx:") || strings.Contains(out, "username") {
		t.Errorf("x の欄が残っている:\n%s", out)
	}
	if d.Nested("capture", "error") != ingest.TakenOutMark || d.Nested("capture", "state") != "skipped" {
		t.Errorf("消した印が無い:\n%s", out)
	}
}

// What a person or X asked to be taken away is not named in the title either; what X said is gone is.
func TestAskedForTitleDoesNotNameTheAuthor(t *testing.T) {
	d := parse(t, item(generated, "null", "draft"))
	Apply(d, Purge, now)
	if d.String("title") != "X の投稿(読めない)" || d.Nested("x", "id") != postID {
		t.Errorf("題 %q・x.id %q", d.String("title"), d.Nested("x", "id"))
	}
}

func TestAPersonsTitleAndThumbnailStay(t *testing.T) {
	d := parse(t, item("私の言葉の題", "https://example.com/mine.png", "draft"))
	Apply(d, Unavailable, now)
	if d.String("title") != "私の言葉の題" || d.String("thumbnail") != "https://example.com/mine.png" {
		t.Errorf("人が決めた題かサムネイルを消した: %q %q", d.String("title"), d.String("thumbnail"))
	}
	d = parse(t, item("私の言葉の題", "https://example.com/mine.png", "draft"))
	Apply(d, Wipe, now)
	if d.String("title") != "私の言葉の題" {
		t.Errorf("Wipe が人の題を消した: %q", d.String("title"))
	}
}

func TestApplyIsQuietTheSecondTime(t *testing.T) {
	for _, m := range []Mode{Unavailable, Purge, Wipe} {
		d := parse(t, item(generated, "https://pbs.twimg.com/media/a.jpg", "edited"))
		if !Apply(d, m, now) {
			t.Fatalf("mode %d: 1 回目で変わらなかった", m)
		}
		first := render(t, d)
		later := now.Add(48 * time.Hour)
		if Apply(d, m, later) || render(t, d) != first {
			t.Errorf("mode %d: 2 回目で変わった:\n%s", m, render(t, d))
		}
	}
}

func TestNotAnXItemIsNotTouched(t *testing.T) {
	d := parse(t, "---\nid: 01jfa2n4w8k3m5q7r9s1t2v6y0\ntype: clip\ntitle: 普通\nurl: https://example.com/\n---\n## 本文\n\nそのまま。\n")
	if Apply(d, Wipe, now) || !strings.Contains(d.Body, "そのまま。") {
		t.Error("X でない資料を変えた")
	}
}

func TestEffectsNameWhatWouldGoWithoutChangingTheItem(t *testing.T) {
	d := parse(t, item(generated, "https://pbs.twimg.com/media/a.jpg", "edited"))
	before := render(t, d)
	if e := EffectsOf(d, Unavailable); !e.Body || !e.Thumbnail || !e.Title || e.DraftSummary || e.EditedSummary != "keep" {
		t.Errorf("%+v", e)
	}
	if e := EffectsOf(d, Purge); e.EditedSummary != "remove" {
		t.Errorf("%+v", e)
	}
	if render(t, d) != before {
		t.Error("EffectsOf が資料を変えた")
	}
	if got := (Effects{Body: true, DraftSummary: true}).String(); got != "本文を消す・要約の下書きを消す" {
		t.Error(got)
	}
}

func write(t *testing.T, root, name, text string) string {
	t.Helper()
	p := filepath.Join(root, "items", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestApplyFileChecksThePostAndTheState(t *testing.T) {
	root := t.TempDir()
	p := write(t, root, "2026/a.md", item(generated, "null", "draft"))
	orig, _ := os.ReadFile(p)
	if _, err := ApplyFile(p, "999", Purge, now); err == nil {
		t.Error("別の投稿の id が通った")
	}
	if cur, _ := os.ReadFile(p); string(cur) != string(orig) {
		t.Error("別の投稿の id で資料を書き換えた")
	}
	if r, err := ApplyFile(p, postID, Unavailable, now, "unavailable"); err != nil || r.Changed {
		t.Errorf("状態の条件に合わないのに書いた: %+v %v", r, err)
	}
	if cur, _ := os.ReadFile(p); string(cur) != string(orig) {
		t.Error("条件に合わないのに書き換えた")
	}
	r, err := ApplyFile(p, postID, Unavailable, now, "active", "removed")
	if err != nil || !r.Changed || !r.Effects.DraftSummary {
		t.Fatalf("%+v %v", r, err)
	}
	cur, _ := os.ReadFile(p)
	if strings.Contains(string(cur), "投稿の全文") {
		t.Error("書いたあとにも本文が残っている")
	}
	if r2, err := ApplyFile(p, postID, Unavailable, now.Add(time.Hour)); err != nil || r2.Changed {
		t.Errorf("2 回目で書いた: %+v %v", r2, err)
	}
}

func TestScanFindsXItemsAndCountsWhatItCannotRead(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026/a.md", item(generated, "null", ""))
	write(t, root, "2026/b.md", "---\nid: 01jfa2n4w8k3m5q7r9s1t2v6y1\ntype: clip\ntitle: x\nurl: https://example.com/\n---\n本文\n")
	write(t, root, "2026/broken.md", "---\n: : :\n")
	write(t, root, "2026/.hidden.md", item(generated, "null", ""))
	got, bad, err := Scan(root)
	if err != nil || len(got) != 1 || got[0].PostID != postID || got[0].State != "active" || !got[0].Bookmarked || bad != 1 {
		t.Errorf("%+v %d %v", got, bad, err)
	}
	if got, bad, err := Scan(t.TempDir()); err != nil || len(got) != 0 || bad != 0 {
		t.Errorf("items が無い置き場: %+v %d %v", got, bad, err)
	}
}

// What the modes write fits the schema of an item (the files are read by the app too).
func TestWhatTheModesWriteFitsTheSchema(t *testing.T) {
	for _, kind := range []string{"", "draft", "edited"} {
		for _, m := range []Mode{Unavailable, Purge, Wipe} {
			d := parse(t, item(generated, "https://pbs.twimg.com/media/a.jpg", kind))
			Apply(d, m, now)
			if err := testutil.ValidateFrontmatter(testutil.Schemas(t), []byte(render(t, d))); err != nil {
				t.Errorf("summary %q mode %d: %v", kind, m, err)
			}
		}
	}
}

// The example of an item whose post is gone is what Unavailable leaves of an edited summary.
func TestTheUnavailableExampleIsWhatUnavailableLeaves(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(testutil.SchemaDir(), "examples", "x-post-unavailable.md"))
	if err != nil {
		t.Fatal(err)
	}
	d := parse(t, string(b))
	if Apply(d, Unavailable, now.Add(24*time.Hour)) {
		t.Errorf("見本にもう一度 Unavailable を流したら変わった:\n%s", render(t, d))
	}
	if err := testutil.ValidateFrontmatter(testutil.Schemas(t), b); err != nil {
		t.Error(err)
	}
	if got := d.Nested("summary", "source_removed"); got == "" {
		t.Error("見本に source_removed が無い")
	}
}

func TestATitleAPersonEditedStaysEvenWhenItBeginsLikeTheMachineOne(t *testing.T) {
	for _, mode := range []Mode{Unavailable, Purge, Wipe} {
		d := parse(t, item(`"某さん (@someone): 設計案の出典"`, "null", ""))
		Apply(d, mode, now)
		if d.String("title") != "某さん (@someone): 設計案の出典" {
			t.Errorf("mode %d: 人が直した題を書き換えた: %q", mode, d.String("title"))
		}
	}
}

func TestATitleMadeFromThePostWithoutAnAuthorGoesAndAPersonsDoesNot(t *testing.T) {
	noAuthor := func(title string) *doc.Doc {
		s := item(title, "null", "")
		for _, k := range []string{"  author_id: \"123456\"\n", "  username: someone\n", "  name: 某さん\n"} {
			s = strings.Replace(s, k, "", 1)
		}
		return parse(t, s)
	}
	d := noAuthor("投稿の全文。")
	Apply(d, Wipe, now)
	if d.String("title") != "X の投稿(読めない)" {
		t.Errorf("投稿の文から作った題が残った: %q", d.String("title"))
	}
	d = noAuthor("私の題")
	Apply(d, Wipe, now)
	if d.String("title") != "私の題" {
		t.Errorf("人の題を消した: %q", d.String("title"))
	}
}

func TestAPostThatBeginsLikeTheNoteIsStillReplaced(t *testing.T) {
	s := strings.Replace(item(generated, "null", ""), "投稿の全文。", "X で消されたか非公開になった(理由は下記)。長い話。", 1)
	d := parse(t, s)
	Apply(d, Unavailable, now)
	if body, _ := doc.SectionText(d.Body, "本文"); strings.Contains(body, "理由は下記") || !strings.Contains(body, "2026-12-28 に確かめた") {
		t.Errorf("投稿の文が残った: %q", body)
	}
}

func TestPurgeAndWipeTakeThePostDate(t *testing.T) {
	d := parse(t, item(generated, "null", ""))
	Apply(d, Wipe, now)
	if d.String("published") != "" {
		t.Errorf("published が残った: %q", d.String("published"))
	}
	d = parse(t, item(generated, "null", ""))
	Apply(d, Purge, now)
	if d.String("published") != "" || d.Nested("x", "username") != "" || d.Nested("x", "author_id") != "" || d.Nested("x", "id") != postID {
		t.Errorf("purge は投稿者と日付を外し、id だけ残す: %q %q", d.String("published"), d.Nested("x", "username"))
	}
	d = parse(t, item(generated, "null", ""))
	Apply(d, Unavailable, now)
	if d.String("published") == "" || d.Nested("x", "username") != "someone" {
		t.Error("X が読めないと答えただけのときは、投稿者と日付は残す(題に使う)")
	}
}

func TestScanCountsAPlaceholderAndReadsTheConflictCopies(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026/a.md", item(generated, "null", ""))
	write(t, root, "2026/.01jfa2n4w8k3m5q7r9s1t2v6y0.md.icloud", "placeholder")
	got, bad, err := Scan(root)
	if err != nil || len(got) != 1 || bad != 1 {
		t.Errorf("プレースホルダを数えていない: %+v %d %v", got, bad, err)
	}
	cp := filepath.Join(root, "conflicts", "resolved")
	_ = os.MkdirAll(cp, 0o755)
	_ = os.WriteFile(filepath.Join(root, "conflicts", "a-2.md"), []byte(item(generated, "null", "draft")), 0o644)
	_ = os.WriteFile(filepath.Join(cp, "a-3.md"), []byte(item(generated, "null", "")), 0o644)
	copies, bad, err := ScanCopies(root)
	if err != nil || len(copies) != 2 || bad != 0 || copies[0].PostID != postID {
		t.Errorf("衝突コピー: %+v %d %v", copies, bad, err)
	}
	if got, _, _ := ScanCopies(t.TempDir()); len(got) != 0 {
		t.Error("conflicts が無い置き場")
	}
}

// The author changed the name or the username after the title was made: the title is still the CLI's.
func TestATitleMadeBeforeTheAuthorWasRenamedStillGoes(t *testing.T) {
	for _, title := range []string{`"旧名さん (@oldname): 投稿の全文"`, `"某さん (@oldname): 投稿の全文"`, `"旧名さん (@someone): 投稿の全文"`, `"某さん (@oldname)"`} {
		d := parse(t, item(title, "null", ""))
		Apply(d, Purge, now)
		if d.String("title") != "X の投稿(読めない)" {
			t.Errorf("%s: 改名前の自動の題が残った: %q", title, d.String("title"))
		}
	}
	// what is not the CLI's form, or not from this post, stays: that cannot be told from the person's own
	for _, title := range []string{`"旧名さん (@oldname): 別の話"`, `"旧名さん: 投稿の全文"`, `"メモ (@oldname)の話"`, `"旧名さん (@oldname)"`, `"某さんのスレッド (@someone)"`} {
		d := parse(t, item(title, "null", ""))
		Apply(d, Purge, now)
		if d.String("title") == "X の投稿(読めない)" {
			t.Errorf("%s: 人の題かもしれないものを書き換えた", title)
		}
	}
}

// A file that is empty or cut short may be an item that has not come down from iCloud yet: it is counted, not skipped.
func TestAnEmptyOrCutShortFileIsCountedAsUnreadableAndANoteIsNot(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "items", "2026")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "empty.md"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "cut.md"), []byte("---"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "note.md"), []byte("# メモだけ\n"), 0o644)
	_, unreadable, err := Scan(root)
	if err != nil || unreadable != 2 {
		t.Fatalf("unreadable %d err %v", unreadable, err)
	}
}

func TestATitleThatIsOnlyAPartOfALineIsNotMadeFromAPostWithoutAnAuthor(t *testing.T) {
	s := item(`"投稿"`, "null", "")
	for _, k := range []string{"  author_id: \"123456\"\n", "  username: someone\n", "  name: 某さん\n"} {
		s = strings.Replace(s, k, "", 1)
	}
	d := parse(t, s)
	Apply(d, Wipe, now)
	if d.String("title") != "投稿" {
		t.Errorf("人の短い題を書き換えた: %q", d.String("title"))
	}
}
