package ingest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/inbox"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/testutil"
	"github.com/shiroinock/terrier/cli/internal/urlnorm"
	"github.com/shiroinock/terrier/cli/internal/xpost"
	"github.com/shiroinock/terrier/cli/internal/xseen"
)

const (
	postA = "1869000000000000001" // 画像・引用つき
	postB = "1869000000000000003" // 長い投稿・返信
	collX = "01hx2kq8w3e5r7t9y1v3j5m7pa"
)

func materials(t *testing.T) map[string]*xpost.Material {
	t.Helper()
	b, err := os.ReadFile("../xpost/testdata/bookmarks.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := xpost.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*xpost.Material{}
	for _, m := range xpost.Materials(r) {
		out[m.ID] = m
	}
	return out
}

func (e *env) library(t *testing.T) *Library {
	t.Helper()
	r, err := index.Build(index.Options{Root: e.root, StateDir: e.state, SnapshotOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	return NewLibrary(r.Snapshot)
}

func (e *env) xopts() XOptions {
	e.now = e.now.Add(time.Second)
	return XOptions{Root: e.root, Collections: []string{collX}, Now: e.now, Bookmarked: e.now}
}

func readItem(t *testing.T, root, rel string) (*doc.Doc, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	d, err := doc.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return d, string(b)
}

func itemPath(t *testing.T, e *env, lib *Library, id string) string {
	t.Helper()
	ex, ok := lib.byKey["x:"+id]
	if !ok {
		t.Fatalf("x:%s が索引に無い", id)
	}
	return ex.Path
}

func TestPutXCreatesAnItemThatMatchesTheSchema(t *testing.T) {
	e := setup(t)
	ms := materials(t)
	seen, _ := xseen.Load(e.root)
	lib := e.library(t)
	out, id, err := PutX(e.xopts(), lib, seen, ms[postA])
	if err != nil || out != XCreated || id == "" {
		t.Fatalf("%v %v %v", out, id, err)
	}
	lib = e.library(t)
	rel := itemPath(t, e, lib, postA)
	d, text := readItem(t, e.root, rel)
	if err := testutil.ValidateFrontmatter(testutil.Schemas(t), []byte(text)); err != nil {
		t.Fatalf("schema に合わない: %v\n%s", err, text)
	}
	for k, want := range map[string]string{"type": "clip", "site": "x.com", "status": "inbox", "title": "某さん (@someone): 推論を速くする話 & 小技 https://example.com/post?a=1&b=2",
		"url": "https://x.com/someone/status/" + postA, "published": "2026-12-19T22:03:00+09:00", "thumbnail": "https://pbs.example.com/media/sample1.jpg"} {
		if got := d.String(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	for _, want := range []string{"x:\n  id: \"" + postA + "\"\n  author_id: \"100\"\n", "  quoted: \"1868000000000000002\"\n", "  reply_to: null\n", "  source: api\n", "  state: active\n", "capture:\n  state: done\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q が無い:\n%s", want, text)
		}
	}
	// X から取った本文は「## 本文」の 1 節だけ。ほかの節は作らない
	if heads := headings(d.Body); len(heads) != 1 || heads[0] != "本文" {
		t.Errorf("節: %v\n%s", heads, d.Body)
	}
	if !strings.Contains(d.Body, "> **引用:** 別の人 (@other)") {
		t.Error("引用が本文に無い")
	}
	if e, ok := seen.Get(postA); !ok || e.ItemID != id {
		t.Errorf("控え: %+v", e)
	}
	// もう一度は何も書かない
	before, _ := os.ReadFile(filepath.Join(e.root, rel))
	out, id2, err := PutX(e.xopts(), lib, seen, ms[postA])
	if err != nil || out != XSkipped || id2 != id {
		t.Fatalf("%v %v %v", out, id2, err)
	}
	after, _ := os.ReadFile(filepath.Join(e.root, rel))
	if string(before) != string(after) || len(e.items(t)) != 1 {
		t.Error("2 回目で書き換えた・増えた")
	}
}

func headings(body string) []string {
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "## ") {
			out = append(out, strings.TrimSpace(l[3:]))
		}
	}
	return out
}

func TestPutXTextCannotMakeSections(t *testing.T) {
	e := setup(t)
	seen, _ := xseen.Load(e.root)
	lib := e.library(t)
	if _, _, err := PutX(e.xopts(), lib, seen, materials(t)[postB]); err != nil {
		t.Fatal(err)
	}
	d, text := readItem(t, e.root, itemPath(t, e, e.library(t), postB))
	if heads := headings(d.Body); len(heads) != 1 || heads[0] != "本文" {
		t.Errorf("投稿の「## 見出し」が節になった: %v\n%s", heads, d.Body)
	}
	if !strings.Contains(d.Body, "### 長い投稿") || !strings.Contains(d.Body, "#### 見出しに見える行") || strings.Count(d.Body, "```")%2 != 0 {
		t.Errorf("見出しを下げる・開いたままの囲みを閉じる:\n%s", d.Body)
	}
	if !strings.Contains(text, "reply_to: \"1868990000000000009\"") {
		t.Error("reply_to が無い")
	}
}

func TestPutXDoesNotTakeInADeletedPostAgain(t *testing.T) {
	e := setup(t)
	ms := materials(t)
	seen, _ := xseen.Load(e.root)
	if _, _, err := PutX(e.xopts(), e.library(t), seen, ms[postA]); err != nil {
		t.Fatal(err)
	}
	if err := seen.Save(); err != nil {
		t.Fatal(err)
	}
	lib := e.library(t)
	if n := ReconcileSeen(lib, seen); n != 0 {
		t.Errorf("資料がある間は何も変えない: %d", n)
	}
	if err := os.Remove(filepath.Join(e.root, itemPath(t, e, lib, postA))); err != nil {
		t.Fatal(err)
	}
	lib = e.library(t)
	if n := ReconcileSeen(lib, seen); n != 1 {
		t.Fatalf("消えた資料を墓標にする: %d", n)
	}
	if ent, ok := seen.Get(postA); !ok || ent.ItemID != "" {
		t.Errorf("%+v", ent)
	}
	out, _, err := PutX(e.xopts(), lib, seen, ms[postA])
	if err != nil || out != XSkipped || len(e.items(t)) != 0 {
		t.Fatalf("墓標の投稿をまた作った: %v %v %d", out, err, len(e.items(t)))
	}
	if err := seen.Save(); err != nil {
		t.Fatal(err)
	}
	if again, _ := xseen.Load(e.root); !again.Has(postA) {
		t.Error("墓標が保存されていない")
	}
}

func TestReconcileDoesNothingWhileSomeFilesAreUnreadable(t *testing.T) {
	seen, _ := xseen.Load(t.TempDir())
	seen.Add(postA, time.Now(), "01jfa2n4w8k3m5q7r9s1t2v6xz")
	lib := NewLibrary(&index.Snapshot{Unreadable: 1})
	if n := ReconcileSeen(lib, seen); n != 0 {
		t.Errorf("読めない資料があるのに墓標にした: %d", n)
	}
}

// shared から入った同じ投稿の資料に、API の結果を足す。人のメモ・要約は消さず、順も変えない。
func TestPutXMergesIntoAnItemThatWasSharedBefore(t *testing.T) {
	e := setup(t)
	o := &Options{Root: e.root}
	shared := "https://twitter.com/someone/status/" + postA + "?s=20"
	key, _ := urlnorm.Normalize(shared)
	ref, err := o.create(&inbox.Entry{URL: shared, Note: "共有したときのメモ"}, key, nil, e.now)
	if err != nil {
		t.Fatal(err)
	}
	// 人(や別の道具)が要約の節を足した
	p := filepath.Join(e.root, ref.Path)
	d, _ := readItem(t, e.root, ref.Path)
	d.Body = strings.TrimRight(d.Body, "\n") + "\n\n## 要約\n\nあとから足された要約\n"
	out, _ := d.Render()
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
	seen, _ := xseen.Load(e.root)
	lib := e.library(t)
	res, id, err := PutX(e.xopts(), lib, seen, materials(t)[postA])
	if err != nil || res != XMerged || id != ref.ID {
		t.Fatalf("%v %v %v", res, id, err)
	}
	if len(e.items(t)) != 1 {
		t.Fatal("別の資料が増えた")
	}
	d, text := readItem(t, e.root, ref.Path)
	if err := testutil.ValidateFrontmatter(testutil.Schemas(t), []byte(text)); err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	if d.String("url") != shared {
		t.Errorf("url を書き換えた: %s", d.String("url"))
	}
	if !strings.Contains(text, "  - "+collX) || !strings.Contains(text, "x:\n  id: \""+postA+"\"") || !strings.Contains(text, "capture:\n  state: done") {
		t.Errorf("コレクション・x・capture:\n%s", text)
	}
	heads := headings(d.Body)
	if strings.Join(heads, ",") != "メモ,要約,本文" {
		t.Errorf("節の順は メモ・要約・本文 のまま: %v\n%s", heads, d.Body)
	}
	if !strings.Contains(d.Body, "共有したときのメモ") || !strings.Contains(d.Body, "あとから足された要約") {
		t.Errorf("人の節が消えた:\n%s", d.Body)
	}
	if d.String("published") != "2026-12-19T22:03:00+09:00" {
		t.Errorf("published = %s", d.String("published"))
	}
	// 控えに載り、もう一度は何も書かない
	lib = e.library(t)
	before, _ := os.ReadFile(p)
	if res, _, _ := PutX(e.xopts(), lib, seen, materials(t)[postA]); res != XSkipped {
		t.Errorf("%v", res)
	}
	// 控えが無くなっても、書くことが無ければ書かず、数えもしない
	lost, _ := xseen.Load(t.TempDir())
	if res, id, err := PutX(e.xopts(), lib, lost, materials(t)[postA]); err != nil || res != XSkipped || id != ref.ID || !lost.Has(postA) {
		t.Errorf("%v %v %v", res, id, err)
	}
	if _, _, err := PutX(XOptions{Root: e.root, Source: "API", Now: e.now}, lib, seen, materials(t)[postB]); err == nil {
		t.Error("知らない source を受けた")
	}
	if len(e.items(t)) != 1 {
		t.Error("source が違うのに資料を作った")
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Error("2 回目で書き換えた")
	}
}

// 取り込み済み(capture done)の同じ投稿には、x と置き場を足すだけで本文は触らない。
func TestPutXLeavesAFetchedBodyAlone(t *testing.T) {
	e := setup(t)
	o := &Options{Root: e.root}
	shared := "https://x.com/someone/status/" + postA
	key, _ := urlnorm.Normalize(shared)
	ref, _ := o.create(&inbox.Entry{URL: shared, Title: "自分で付けた題"}, key, nil, e.now)
	d, _ := readItem(t, e.root, ref.Path)
	d.SetFields("capture", "state", doc.Str("done"))
	d.Body = "## 本文\n\nページから取った本文\n"
	out, _ := d.Render()
	_ = os.WriteFile(filepath.Join(e.root, ref.Path), out, 0o644)
	seen, _ := xseen.Load(e.root)
	if res, _, err := PutX(e.xopts(), e.library(t), seen, materials(t)[postA]); err != nil || res != XMerged {
		t.Fatalf("%v %v", res, err)
	}
	d, text := readItem(t, e.root, ref.Path)
	if d.String("title") != "自分で付けた題" || !strings.Contains(d.Body, "ページから取った本文") || !strings.Contains(text, "x:\n  id:") {
		t.Errorf("%s", text)
	}
}

// 資料を消して墓標を残したあと、同じ投稿を自分で共有し直した資料には、同期は触らない。
func TestPutXLeavesAReSharedItemOfATombstoneAlone(t *testing.T) {
	e := setup(t)
	seen, _ := xseen.Load(e.root)
	seen.Add(postA, e.now, "01jfa2n4w8k3m5q7r9s1t2v6xz")
	seen.ForgetItem(postA)
	o := &Options{Root: e.root}
	shared := "https://x.com/someone/status/" + postA
	key, _ := urlnorm.Normalize(shared)
	ref, _ := o.create(&inbox.Entry{URL: shared, Note: "もう一度入れた"}, key, nil, e.now)
	before, _ := os.ReadFile(filepath.Join(e.root, ref.Path))
	res, id, err := PutX(e.xopts(), e.library(t), seen, materials(t)[postA])
	after, _ := os.ReadFile(filepath.Join(e.root, ref.Path))
	if err != nil || res != XSkipped || id != ref.ID || string(before) != string(after) {
		t.Fatalf("%v %v %v", res, id, err)
	}
	if ent, _ := seen.Get(postA); ent.ItemID != "" {
		t.Errorf("墓標を付け替えた: %+v", ent)
	}
}

// 人が題に URL を入れていても、題は書き換えない(空のときだけ補う)。
func TestPutXKeepsATitleThatIsTheURL(t *testing.T) {
	e := setup(t)
	o := &Options{Root: e.root}
	shared := "https://x.com/someone/status/" + postA
	key, _ := urlnorm.Normalize(shared)
	ref, _ := o.create(&inbox.Entry{URL: shared, Title: shared}, key, nil, e.now)
	seen, _ := xseen.Load(e.root)
	if _, _, err := PutX(e.xopts(), e.library(t), seen, materials(t)[postA]); err != nil {
		t.Fatal(err)
	}
	if d, _ := readItem(t, e.root, ref.Path); d.String("title") != shared {
		t.Errorf("題を書き換えた: %s", d.String("title"))
	}
}

func TestPutXRefusesAPostIDThatIsNotDigits(t *testing.T) {
	e := setup(t)
	seen, _ := xseen.Load(e.root)
	m := &xpost.Material{ID: "abc", Text: "x"}
	if _, _, err := PutX(e.xopts(), e.library(t), seen, m); err == nil || len(e.items(t)) != 0 {
		t.Errorf("%v %d", err, len(e.items(t)))
	}
}

// oEmbed で本文が入った資料に、あとから API の同期が同じ投稿を持ってきたら、API の結果に上げる。
// 人のもの(題・メモ・タグ・要約・コレクション)は残る。
func TestPutXRaisesAnOEmbedItemToTheAPIResult(t *testing.T) {
	e := setup(t)
	o := &Options{Root: e.root}
	shared := "https://x.com/someone/status/" + postA
	key, _ := urlnorm.Normalize(shared)
	ref, err := o.create(&inbox.Entry{URL: shared, Title: "自分で付けた題", Tags: []string{"あとで"}, Note: "共有のメモ"}, key, nil, e.now)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(e.root, ref.Path)
	oe := &xpost.Material{ID: postA, Username: "someone", Name: "誰か", Text: "oEmbed の短い本文", CreatedAt: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC), DateOnly: true, Inert: true}
	if ok, err := o.applyOEmbed(context.Background(), p, oe, shared, e.now, false); err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	// 要約の節と frontmatter の summary が付いている(hash の扱いは summarize の試験で見る)
	d, _ := readItem(t, e.root, ref.Path)
	d.Body = strings.Replace(d.Body, "## 本文", "## 要約\n\n- 下書きの点\n\n## 本文", 1)
	d.Set("summary", doc.Map("state", doc.Str("draft"), "by", doc.Str("claude"), "model", doc.Str("m"), "at", doc.TS(doc.Stamp(e.now)), "hash", doc.Str("sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")))
	out, _ := d.Render()
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := readItem(t, e.root, ref.Path)
	if before.Nested("x", "source") != "oembed" || before.String("published") != "" {
		t.Fatalf("前提: %s", before.Nested("x", "source"))
	}
	seen, _ := xseen.Load(e.root)
	res, id, err := PutX(e.xopts(), e.library(t), seen, materials(t)[postA])
	if err != nil || res != XMerged || id != ref.ID {
		t.Fatalf("%v %v %v", res, id, err)
	}
	d, text2 := readItem(t, e.root, ref.Path)
	if err := testutil.ValidateFrontmatter(testutil.Schemas(t), []byte(text2)); err != nil {
		t.Fatalf("%v\n%s", err, text2)
	}
	if d.Nested("x", "source") != "api" || d.Nested("x", "author_id") == "" || d.Nested("x", "bookmarked") == "" || d.Nested("x", "state") != "active" {
		t.Errorf("x が API の値になっていない:\n%s", text2)
	}
	if d.String("published") != "2026-12-19T22:03:00+09:00" || d.String("thumbnail") == "" {
		t.Errorf("published・thumbnail: %q %q", d.String("published"), d.String("thumbnail"))
	}
	if strings.Contains(d.Body, "oEmbed の短い本文") || !strings.Contains(d.Body, materials(t)[postA].Text[:10]) || !strings.Contains(d.Body, "引用") {
		t.Errorf("本文が API の本文になっていない:\n%s", d.Body)
	}
	if d.String("title") != "自分で付けた題" || !strings.Contains(d.Body, "共有のメモ") || !strings.Contains(text2, "あとで") || !strings.Contains(text2, "  - "+collX) {
		t.Errorf("人のものが変わった:\n%s", text2)
	}
	if strings.Join(headings(d.Body), ",") != "メモ,要約,本文" || !strings.Contains(d.Body, "下書きの点") {
		t.Errorf("節の順か要約: %v\n%s", headings(d.Body), d.Body)
	}
	if d.Nested("summary", "state") != "draft" || d.Nested("summary", "hash") != "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("要約の印が変わった")
	}
	// 2 回目は何も書かない
	lib := e.library(t)
	b1, _ := os.ReadFile(p)
	if res, _, err := PutX(e.xopts(), lib, seen, materials(t)[postA]); err != nil || res != XSkipped {
		t.Errorf("%v %v", res, err)
	}
	lost, _ := xseen.Load(t.TempDir())
	if res, _, err := PutX(e.xopts(), lib, lost, materials(t)[postA]); err != nil || res != XSkipped {
		t.Errorf("控えが無いとき: %v %v", res, err)
	}
	if b2, _ := os.ReadFile(p); string(b1) != string(b2) {
		t.Error("2 回目で書き換えた")
	}
}

// ページから取った本文(oEmbed でない)は、今までどおり触らない(TestPutXLeavesAFetchedBodyAlone)。
// oEmbed の資料でも、同期が来る前に消した墓標の資料は触らない。
func TestPutXLeavesAnOEmbedItemOfATombstoneAlone(t *testing.T) {
	e := setup(t)
	seen, _ := xseen.Load(e.root)
	seen.Add(postA, e.now, "01jfa2n4w8k3m5q7r9s1t2v6xz")
	seen.ForgetItem(postA)
	o := &Options{Root: e.root}
	shared := "https://x.com/someone/status/" + postA
	key, _ := urlnorm.Normalize(shared)
	ref, _ := o.create(&inbox.Entry{URL: shared}, key, nil, e.now)
	oe := &xpost.Material{ID: postA, Username: "someone", Text: "oEmbed の短い本文", Inert: true}
	if _, err := o.applyOEmbed(context.Background(), filepath.Join(e.root, ref.Path), oe, shared, e.now, false); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(e.root, ref.Path))
	res, _, err := PutX(e.xopts(), e.library(t), seen, materials(t)[postA])
	after, _ := os.ReadFile(filepath.Join(e.root, ref.Path))
	if err != nil || res != XSkipped || string(before) != string(after) {
		t.Errorf("%v %v", res, err)
	}
}

// x の中に人や別の道具が足した鍵は、API に上げても残る。x.state が active でない資料は、上げずに今までどおり。
func TestRaisingKeepsOtherKeysAndSkipsAnItemThatIsNotActive(t *testing.T) {
	e := setup(t)
	o := &Options{Root: e.root}
	shared := "https://x.com/someone/status/" + postA
	key, _ := urlnorm.Normalize(shared)
	ref, _ := o.create(&inbox.Entry{URL: shared}, key, nil, e.now)
	p := filepath.Join(e.root, ref.Path)
	oe := &xpost.Material{ID: postA, Username: "someone", Text: "oEmbed の短い本文", Inert: true}
	if _, err := o.applyOEmbed(context.Background(), p, oe, shared, e.now, false); err != nil {
		t.Fatal(err)
	}
	d, _ := readItem(t, e.root, ref.Path)
	d.SetFields("x", "custom", doc.Str("人が足した"), "state", doc.Str("unavailable"))
	out, _ := d.Render()
	_ = os.WriteFile(p, out, 0o644)
	seen, _ := xseen.Load(e.root)
	if _, _, err := PutX(e.xopts(), e.library(t), seen, materials(t)[postA]); err != nil {
		t.Fatal(err)
	}
	d, _ = readItem(t, e.root, ref.Path)
	if d.Nested("x", "source") != "oembed" || d.Nested("x", "state") != "unavailable" || !strings.Contains(d.Body, "oEmbed の短い本文") {
		t.Errorf("active でない資料を上げた: %v", d.Get("x"))
	}
	// active に戻すと上がり、足した鍵は残る
	d.SetFields("x", "state", doc.Str("active"))
	out, _ = d.Render()
	_ = os.WriteFile(p, out, 0o644)
	seen2, _ := xseen.Load(t.TempDir())
	if _, _, err := PutX(e.xopts(), e.library(t), seen2, materials(t)[postA]); err != nil {
		t.Fatal(err)
	}
	d, _ = readItem(t, e.root, ref.Path)
	if d.Nested("x", "source") != "api" || d.Nested("x", "custom") != "人が足した" {
		t.Errorf("上がっていないか、足した鍵が消えた: %v", d.Get("x"))
	}
}

// makeUnavailable does by hand what `terrier x purge` leaves: the state, the note instead of the post, capture skipped.
func makeUnavailable(t *testing.T, e *env, rel string) string {
	t.Helper()
	d, _ := readItem(t, e.root, rel)
	d.SetFields("x", "state", doc.Str("unavailable"))
	d.SetFields("capture", "state", doc.Str("skipped"))
	d.Body = doc.ReplaceManaged(d.Body, []doc.Section{{Heading: "本文", Text: "X から取った内容を消した(2026-12-28)。"}})
	d.Set("thumbnail", doc.Null())
	out, _ := d.Render()
	if err := os.WriteFile(filepath.Join(e.root, rel), out, 0o644); err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestWhatWasTakenOutIsNotPutBackWhenThePostComesAgain(t *testing.T) {
	e := setup(t)
	ms := materials(t)
	seen, _ := xseen.Load(e.root)
	if _, _, err := PutX(e.xopts(), e.library(t), seen, ms[postA]); err != nil {
		t.Fatal(err)
	}
	rel := itemPath(t, e, e.library(t), postA)
	want := makeUnavailable(t, e, rel)
	// the same post comes in again (a list of taken-in posts that was lost, or an item shared by hand)
	seen2, _ := xseen.Load(t.TempDir())
	if _, _, err := PutX(e.xopts(), e.library(t), seen2, ms[postA]); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(e.root, rel))
	d, _ := doc.Parse(b)
	if strings.Contains(d.Body, ms[postA].Text) || d.Nested("x", "state") != "unavailable" || d.Nested("capture", "state") != "skipped" || d.String("thumbnail") != "" {
		t.Errorf("消した中身が書き戻った:\n%s\n--- 消した直後:\n%s", b, want)
	}
}

// `purge --all` takes the whole x block away: what says the content was taken out is left in capture.
func TestAWipedItemIsNotFilledAgainByTheSamePostOrACapture(t *testing.T) {
	e := setup(t)
	ms := materials(t)
	seen, _ := xseen.Load(e.root)
	if _, _, err := PutX(e.xopts(), e.library(t), seen, ms[postA]); err != nil {
		t.Fatal(err)
	}
	rel := itemPath(t, e, e.library(t), postA)
	d, _ := readItem(t, e.root, rel)
	d.Meta.Content = dropXForTest(d.Meta.Content)
	d.SetFields("capture", "state", doc.Str("skipped"), "error", doc.Str(TakenOutMark))
	d.Body = doc.ReplaceManaged(d.Body, []doc.Section{{Heading: "本文", Text: "X から取った内容を消した(2026-12-28)。"}})
	d.Set("thumbnail", doc.Null())
	out, _ := d.Render()
	if err := os.WriteFile(filepath.Join(e.root, rel), out, 0o644); err != nil {
		t.Fatal(err)
	}
	seen2, _ := xseen.Load(t.TempDir())
	if _, _, err := PutX(e.xopts(), e.library(t), seen2, ms[postA]); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(e.root, rel))
	got, _ := doc.Parse(b)
	if strings.Contains(got.Body, ms[postA].Text) || got.Get("x") != nil || got.Nested("capture", "state") != "skipped" {
		t.Errorf("消した中身が書き戻った:\n%s", b)
	}
}

func dropXForTest(c []*yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	for i := 0; i+1 < len(c); i += 2 {
		if c[i].Value != "x" {
			out = append(out, c[i], c[i+1])
		}
	}
	return out
}
