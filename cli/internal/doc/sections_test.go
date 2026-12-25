package doc

import (
	"strings"
	"testing"
	"unicode"
)

func TestReplaceManaged(t *testing.T) {
	body := "前置き\n\n## メモ\n\n自分のメモ\n\n## 本文\n\n古い本文\n\n## 考察\n\n自分の考察\n\n## 字幕\n\n古い字幕\n"
	got := ReplaceManaged(body, []Section{{"本文", "# 見出し\n新しい本文\n\n## 小見出し\n```\n# コード\n```"}, {"字幕", "[00:01] a"}})
	for _, want := range []string{"前置き", "## メモ\n\n自分のメモ", "## 考察\n\n自分の考察", "## 本文\n\n### 見出し\n新しい本文\n\n#### 小見出し\n```\n# コード\n```", "## 字幕\n\n[00:01] a"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q が無い:\n%s", want, got)
		}
	}
	if strings.Contains(got, "古い") {
		t.Errorf("古い管理部分が残った:\n%s", got)
	}
	// 2 回流しても同じ(見出しが増えない)
	if again := ReplaceManaged(got, []Section{{"本文", "# 見出し\n新しい本文\n\n## 小見出し\n```\n# コード\n```"}, {"字幕", "[00:01] a"}}); again != got {
		t.Errorf("冪等でない:\n%s\n---\n%s", got, again)
	}
}

func TestAppendToSection(t *testing.T) {
	got := AppendToSection("## メモ\n\n一つ目\n\n## 本文\n\nx\n", "メモ", "二つ目")
	if !strings.Contains(got, "## メモ\n\n一つ目\n\n二つ目\n") || !strings.Contains(got, "## 本文\n\nx") {
		t.Errorf("%s", got)
	}
	got = AppendToSection("## 本文\n\nx\n", "メモ", "新規")
	if !strings.HasPrefix(got, "## メモ\n\n新規\n") {
		t.Errorf("%s", got)
	}
	if got := AppendToSection("", "メモ", "a"); got != "## メモ\n\na\n" {
		t.Errorf("%q", got)
	}
}

func TestDemoteClosesOpenFence(t *testing.T) {
	got := demote("# t\n```go\ncode\n")
	if !strings.HasSuffix(got, "\n```") || !strings.HasPrefix(got, "### t") {
		t.Fatalf("%q", got)
	}
}

func TestSetFieldsKeepsUnknownKeys(t *testing.T) {
	d, err := Parse([]byte("---\nid: a\ncapture:\n  state: pending\n  source: x\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	d.SetFields("capture", "state", Str("done"), "attempts", Int(1))
	out, _ := d.Render()
	for _, w := range []string{"state: done", "source: x", "attempts: 1"} {
		if !strings.Contains(string(out), w) {
			t.Errorf("%q が無い:\n%s", w, out)
		}
	}
}

func TestReplaceManagedKeepsSectionsFreshLacks(t *testing.T) {
	body := "## 本文\n\n古い\n\n## 字幕\n\n[00:01] 前回の字幕\n\n## メモ\n\nm\n"
	got := ReplaceManaged(body, []Section{{Heading: "本文", Text: "新しい"}})
	if !strings.Contains(got, "前回の字幕") || !strings.Contains(got, "新しい") || strings.Contains(got, "古い") {
		t.Fatalf("%s", got)
	}
}

// 「## 要約」は人や別の道具が書く節。管理する節(本文・字幕)を書き直しても、消さず、順も変えない。
func TestReplaceManagedKeepsASummarySectionAndTheOrder(t *testing.T) {
	body := "## メモ\n\n自分のメモ\n\n## 要約\n\n下書きの要約\n\n## 本文\n\n古い本文\n"
	got := ReplaceManaged(body, []Section{{Heading: "本文", Text: "新しい本文"}})
	want := "## メモ\n\n自分のメモ\n\n## 要約\n\n下書きの要約\n\n## 本文\n\n新しい本文\n"
	if got != want {
		t.Errorf("%q", got)
	}
	// 本文がまだ無い資料でも、メモと要約のあとに本文が付く
	got = ReplaceManaged("## メモ\n\nm\n\n## 要約\n\ns\n", []Section{{Heading: "本文", Text: "b"}})
	if got != "## メモ\n\nm\n\n## 要約\n\ns\n\n## 本文\n\nb\n" {
		t.Errorf("%q", got)
	}
	if managedHeadings["要約"] {
		t.Error("要約は管理する節に入れない")
	}
}

func TestDemoteIndentedHeadings(t *testing.T) {
	got := demote("文\n\n  ## 要約\n   # 見出し\n\t    ## 4 字下げ・タブでも見出し\n##なし")
	want := "文\n\n#### 要約\n### 見出し\n#### 4 字下げ・タブでも見出し\n##なし"
	if got != want {
		t.Errorf("%q", got)
	}
	if _, secs := split(ReplaceManaged("", []Section{{Heading: "本文", Text: got}})); len(secs) != 1 {
		t.Errorf("節が増えた: %v", secs)
	}
}

// 囲みは Mac アプリの読み方に合わせる(行頭が ``` か ~~~ で開き、同じ記号で始まる次の行で閉じる)。
func TestFencesFollowTheAppsReader(t *testing.T) {
	if got := CloseFence("a\n~~~\n```\nb"); got != "a\n~~~\n```\nb\n~~~" {
		t.Errorf("同じ記号でないと閉じない: %q", got)
	}
	if got := CloseFence("```ls -la``` のように\n本文"); got != "```ls -la``` のように\n本文\n```" {
		t.Errorf("アプリは行頭の ``` で囲みを開く: %q", got)
	}
	if got := CloseFence("文 ```ls``` です\n``` で始まらない行は囲みでない"); strings.HasSuffix(got, "\n```") && !strings.HasPrefix(strings.Split(got, "\n")[1], "```") {
		t.Errorf("%q", got)
	}
	if got := CloseFence("```\nx\n```"); got != "```\nx\n```" {
		t.Errorf("閉じた囲みに足した: %q", got)
	}
	if got := demote("~~~\n# a"); got != "~~~\n# a\n~~~" {
		t.Errorf("%q", got)
	}
	// 囲みの中の「## 本文」は節ではない
	body := "## メモ\n\n```md\n## 本文\n```\n\n## 続き\n\nx\n"
	if _, secs := split(body); len(secs) != 2 {
		t.Errorf("%+v", secs)
	}
}

func TestDemoteHeadingsIndentedWithWideSpaces(t *testing.T) {
	got := demote("文\n\n\u3000## 要約\n\u00a0# 見出し\n\u3000\u3000##\u3000x")
	for _, l := range strings.Split(got, "\n") {
		// アプリは前後の空白(全角・NBSP を含む)を取ってから、# 1〜2 個と半角空白の行を見出しにする
		if t2 := strings.TrimFunc(l, unicode.IsSpace); strings.HasPrefix(t2, "# ") || strings.HasPrefix(t2, "## ") {
			t.Errorf("1〜2 段の見出しが残った: %q in %q", l, got)
		}
	}
}

func TestSetSectionPlacesANewSectionBeforeTheGivenOne(t *testing.T) {
	body := "前置き\n\n## メモ\n\nm\n\n## 本文\n\nb\n\n## 考察\n\nc\n"
	got := SetSection(body, "要約", "- s", "本文")
	if got != "前置き\n\n## メモ\n\nm\n\n## 要約\n\n- s\n\n## 本文\n\nb\n\n## 考察\n\nc\n" {
		t.Errorf("%q", got)
	}
	// 本文が無ければ最後に、ある節は同じ場所で書き換える
	short := SetSection("## メモ\n\nm\n", "要約", "s", "本文")
	if short != "## メモ\n\nm\n\n## 要約\n\ns\n" {
		t.Errorf("%q", short)
	}
	short = SetSection(short, "要約", "新しい", "本文")
	if short != "## メモ\n\nm\n\n## 要約\n\n新しい\n" {
		t.Errorf("%q", short)
	}
	if txt, ok := SectionText(short, "要約"); !ok || txt != "新しい" {
		t.Errorf("%q %v", txt, ok)
	}
	if _, ok := SectionText(short, "本文"); ok {
		t.Error("無い節が見つかった")
	}
	if got := RemoveSection("## メモ\n\nm\n\n## 要約\n\ns\n\n## 本文\n\nb\n", "要約"); got != "## メモ\n\nm\n\n## 本文\n\nb\n" {
		t.Errorf("%q", got)
	}
	// 囲みの中の「## 要約」は節ではない
	if _, ok := SectionText("## 本文\n\n```\n## 要約\n```\n", "要約"); ok {
		t.Error("囲みの中を節と読んだ")
	}
}

func TestDeleteFieldsAndNested(t *testing.T) {
	d, _ := Parse([]byte("---\nsummary:\n  state: draft\n  hash: sha256:x\n  by: null\n---\n"))
	if d.Nested("summary", "state") != "draft" || d.Nested("summary", "by") != "" || d.Nested("summary", "nope") != "" || d.Nested("nope", "x") != "" {
		t.Error("Nested")
	}
	d.DeleteFields("summary", "hash", "nope")
	out, _ := d.Render()
	if !strings.Contains(string(out), "state: draft") || strings.Contains(string(out), "hash") || !strings.Contains(string(out), "by: null") {
		t.Errorf("%s", out)
	}
	d.DeleteFields("absent", "x") // 何も起きない
}
