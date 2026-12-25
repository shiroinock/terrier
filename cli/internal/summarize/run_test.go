package summarize

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/testutil"
	"github.com/shiroinock/terrier/cli/internal/xpost"
	"github.com/shiroinock/terrier/cli/internal/xseen"
)

type fakeRunner struct {
	calls   []string
	answer  func(n int, prompt string) (*Answer, error)
	during  func(n int) // runs while the "model" works
	timeout bool
}

func (f *fakeRunner) Run(ctx context.Context, prompt string) (*Answer, error) {
	f.calls = append(f.calls, prompt)
	n := len(f.calls)
	if f.during != nil {
		f.during(n)
	}
	if f.answer != nil {
		return f.answer(n, prompt)
	}
	return &Answer{Points: []string{"要点 1", "要点 2"}, Model: "claude-sonnet-5-5"}, nil
}

type fixture struct {
	t                  *testing.T
	root, state, cache string
	now                time.Time
}

func newFixture(t *testing.T) *fixture {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "index"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "index", "manifest.json"), []byte(`{"version":1,"generation":1,"ingest":{"last_run":"x"}}`), 0o644)
	return &fixture{t: t, root: root, state: t.TempDir(), cache: t.TempDir(), now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.FixedZone("JST", 9*3600))}
}

func ulid(n int) string {
	return "01jfa2n4w8k3m5q7r9s1t2v6" + string(rune('a'+n/10)) + string(rune('0'+n%10))
}

// item writes an X post item; id numbers order them (a bigger n is newer).
func (f *fixture) item(n int, mutate func(string) string) string {
	src := strings.Replace(draftItem, "01jfa2n4w8k3m5q7r9s1t2v6xz", ulid(n), 1)
	if mutate != nil {
		src = mutate(src)
	}
	p := filepath.Join(f.root, "items", "clip", "2026", "12", ulid(n)+"-x.md")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) opts(r Runner) Options {
	return Options{Root: f.root, StateDir: f.state, CacheDir: f.cache, Runner: r, Now: func() time.Time { return f.now }, LockWait: time.Second}
}

func (f *fixture) read(p string) *doc.Doc {
	f.t.Helper()
	d, err := readDoc(p)
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func TestRunWritesADraftBetweenMemoAndBody(t *testing.T) {
	f := newFixture(t)
	p := f.item(1, nil)
	r := &fakeRunner{}
	res, err := Run(context.Background(), f.opts(r))
	if err != nil || res.Written != 1 || res.Failed != 0 || len(r.calls) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	b, _ := os.ReadFile(p)
	if err := testutil.ValidateFrontmatter(testutil.Schemas(t), b); err != nil {
		t.Fatalf("schema に合わない: %v\n%s", err, b)
	}
	d := f.read(p)
	var heads []string
	for _, l := range strings.Split(d.Body, "\n") {
		if strings.HasPrefix(l, "## ") {
			heads = append(heads, l[3:])
		}
	}
	if strings.Join(heads, ",") != "メモ,要約,本文" || !IsDraft(d) {
		t.Errorf("%v\n%s", heads, d.Body)
	}
	if d.Nested("summary", "by") != "claude" || d.Nested("summary", "model") != "claude-sonnet-5-5" || d.Nested("summary", "at") != "2026-12-21T10:00:00+09:00" {
		t.Errorf("%v", d.Get("summary"))
	}
	if txt, _ := doc.SectionText(d.Body, "メモ"); txt != "自分のメモ" {
		t.Errorf("人のメモが変わった: %q", txt)
	}
	if txt, _ := doc.SectionText(d.Body, "本文"); txt != "X の本文" {
		t.Errorf("本文が変わった: %q", txt)
	}
	// 材料はファイルから読む: 投稿者・本文・メモが渡る
	for _, w := range []string{"某さん (@someone)", "X の本文", "自分のメモ"} {
		if !strings.Contains(r.calls[0], w) {
			t.Errorf("%q がプロンプトに無い", w)
		}
	}
	// manifest の summarize の欄(ingest の欄は残る)
	var m map[string]json.RawMessage
	mb, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	_ = json.Unmarshal(mb, &m)
	if string(m["ingest"]) == "" || !strings.Contains(string(m["summarize"]), `"written": 1`) {
		t.Errorf("%s", mb)
	}
	// もう一度流しても何も作らない
	r2 := &fakeRunner{}
	if res, _ := Run(context.Background(), f.opts(r2)); res.Written != 0 || len(r2.calls) != 0 {
		t.Errorf("2 回目: %+v", res)
	}
}

func TestRunLimitAndNewestFirst(t *testing.T) {
	f := newFixture(t)
	var paths []string
	for n := 1; n <= 12; n++ {
		paths = append(paths, f.item(n, nil))
	}
	r := &fakeRunner{}
	o := f.opts(r)
	res, err := Run(context.Background(), o)
	if err != nil || res.Written != 10 || res.Candidates != 12 {
		t.Fatalf("%+v %v", res, err)
	}
	// 新しい方から 10 件: 1・2 番が残る
	for i, p := range paths {
		has := f.read(p).Get("summary") != nil
		if want := i >= 2; has != want {
			t.Errorf("%d 番: summary あり=%v", i+1, has)
		}
	}
	o.Limit = 1
	if res, _ := Run(context.Background(), o); res.Written != 1 || f.read(paths[1]).Get("summary") == nil {
		t.Errorf("--limit: %+v", res)
	}
}

func TestRunDryRunWritesNothing(t *testing.T) {
	f := newFixture(t)
	p := f.item(1, nil)
	before, _ := os.ReadFile(p)
	r := &fakeRunner{}
	o := f.opts(r)
	o.DryRun = true
	res, err := Run(context.Background(), o)
	after, _ := os.ReadFile(p)
	if err != nil || len(r.calls) != 0 || string(before) != string(after) || len(res.WouldMake) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestFailuresAreRetriedThreeTimesWithGaps(t *testing.T) {
	f := newFixture(t)
	p := f.item(1, nil)
	bad := &fakeRunner{answer: func(int, string) (*Answer, error) { return nil, &Error{KindBadOutput, errors.New("形が違う")} }}
	o := f.opts(bad)
	run := func() *Result {
		res, err := Run(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := run(); res.Failed != 1 || res.LastError != "bad_output" || res.Written != 0 {
		t.Fatalf("1 回目: %+v", res)
	}
	if f.read(p).Get("summary") != nil || strings.Contains(f.read(p).Body, "## 要約") {
		t.Error("失敗したのに資料に書いた")
	}
	if run(); len(bad.calls) != 1 {
		t.Errorf("5 分たつ前に叩き直した: %d", len(bad.calls))
	}
	f.now = f.now.Add(6 * time.Minute)
	run() // 2 回目の失敗
	f.now = f.now.Add(30 * time.Minute)
	run()
	if len(bad.calls) != 2 {
		t.Errorf("1 時間たつ前に叩き直した: %d", len(bad.calls))
	}
	f.now = f.now.Add(2 * time.Hour)
	run() // 3 回目の失敗
	f.now = f.now.Add(23 * time.Hour)
	run()
	if len(bad.calls) != 3 {
		t.Errorf("1 日たつ前に叩き直した: %d", len(bad.calls))
	}
	f.now = f.now.Add(2 * time.Hour)
	run() // 4 回目の失敗(初回 + 再試行 3 回)
	f.now = f.now.Add(72 * time.Hour)
	if res := run(); len(bad.calls) != 4 || res.Candidates != 0 {
		t.Errorf("再試行 3 回でやめるはず: %d %+v", len(bad.calls), res)
	}
	// 手で id を指せば、あきらめたあとでも流せる
	good := &fakeRunner{}
	o2 := f.opts(good)
	o2.Only = ulid(1)
	if res, err := Run(context.Background(), o2); err != nil || res.Written != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	// 成功したら失敗の数えは消える
	if st := o.loadState(); len(st.Failures) != 0 {
		t.Errorf("%v", st.Failures)
	}
}

func TestRunStopsWhenTheToolIsNotUsable(t *testing.T) {
	f := newFixture(t)
	for n := 1; n <= 6; n++ {
		f.item(n, nil)
	}
	r := &fakeRunner{answer: func(int, string) (*Answer, error) {
		return nil, &Error{KindLogin, errors.New("ログインが切れている")}
	}}
	res, err := Run(context.Background(), f.opts(r))
	if err != nil || !res.Aborted || len(r.calls) != 3 || res.LastError != "login" {
		t.Fatalf("3 件続けて使えなければやめる: %+v %v calls=%d", res, err, len(r.calls))
	}
	if st := f.stateOf(f.opts(r)); len(st.Failures) != 0 {
		t.Errorf("使えない道具の失敗を資料の失敗に数えた: %v", st.Failures)
	}
	mb, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	if !strings.Contains(string(mb), `"aborted": true`) || !strings.Contains(string(mb), `"last_error": "login"`) {
		t.Errorf("%s", mb)
	}
	// 使えないのと、形の違いが交ざっても数えは途切れる
	f2 := newFixture(t)
	for n := 1; n <= 6; n++ {
		f2.item(n, nil)
	}
	seq := []error{&Error{KindLogin, errors.New("x")}, &Error{KindLogin, errors.New("x")}, &Error{KindBadOutput, errors.New("x")}}
	r2 := &fakeRunner{answer: func(n int, _ string) (*Answer, error) {
		if n <= len(seq) {
			return nil, seq[n-1]
		}
		return &Answer{Points: []string{"a"}, Model: "m"}, nil
	}}
	if res, _ := Run(context.Background(), f2.opts(r2)); res.Aborted || res.Written != 3 || res.Failed != 3 {
		t.Errorf("%+v", res)
	}
}

func TestADraftIsNotWrittenWhenTheFileChangedMeanwhile(t *testing.T) {
	f := newFixture(t)
	p := f.item(1, nil)
	// 本文が変わった(取り込みが書き直した)
	r := &fakeRunner{during: func(int) {
		b, _ := os.ReadFile(p)
		_ = os.WriteFile(p, []byte(strings.Replace(string(b), "X の本文", "書き直された本文", 1)), 0o644)
	}}
	res, err := Run(context.Background(), f.opts(r))
	if err != nil || res.Written != 0 || res.Failed != 0 || res.Skipped != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if f.read(p).Get("summary") != nil {
		t.Error("本文が変わったのに下書きを書いた")
	}
	// 人が先に自分の要約を書いた
	f2 := newFixture(t)
	p2 := f2.item(1, nil)
	r2 := &fakeRunner{during: func(int) {
		b, _ := os.ReadFile(p2)
		s := strings.Replace(string(b), "capture:", "summary:\n  state: edited\ncapture:", 1)
		_ = os.WriteFile(p2, []byte(s), 0o644)
	}}
	if res, _ := Run(context.Background(), f2.opts(r2)); res.Written != 0 || strings.Contains(f2.read(p2).Body, "## 要約") {
		t.Errorf("人の要約があるのに書いた: %+v", res)
	}
}

func TestRunTakesTheDraftMarkOffEditedSummaries(t *testing.T) {
	f := newFixture(t)
	p := f.item(1, nil)
	if _, err := Run(context.Background(), f.opts(&fakeRunner{})); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, []byte(strings.Replace(string(b), "要点 1", "要点 1(自分で直した)", 1)), 0o644)
	r := &fakeRunner{}
	res, err := Run(context.Background(), f.opts(r))
	if err != nil || res.Reconciled != 1 || len(r.calls) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	d := f.read(p)
	if d.Nested("summary", "state") != StateEdited || strings.Contains(d.Body, "terrier:") || d.Nested("summary", "hash") != "" {
		t.Errorf("%v\n%s", d.Get("summary"), d.Body)
	}
	if d.String("updated") == "" || d.String("updated") != "2026-12-21T10:00:00+09:00" {
		t.Errorf("updated: %s", d.String("updated"))
	}
	// 手直し済みは、指定しても作り直さない。下書きなら作り直せる
	o := f.opts(r)
	o.Only = ulid(1)
	if _, err := Run(context.Background(), o); err == nil || len(r.calls) != 0 {
		t.Errorf("手直し済みを作り直した: %v", err)
	}
	f2 := newFixture(t)
	p2 := f2.item(1, nil)
	_, _ = Run(context.Background(), f2.opts(&fakeRunner{}))
	r2 := &fakeRunner{answer: func(int, string) (*Answer, error) { return &Answer{Points: []string{"作り直し"}, Model: "m"}, nil }}
	o2 := f2.opts(r2)
	o2.Only = ulid(1)
	if res, err := Run(context.Background(), o2); err != nil || res.Written != 1 || !strings.Contains(f2.read(p2).Body, "作り直し") || !IsDraft(f2.read(p2)) {
		t.Errorf("下書きの作り直し: %+v %v", res, err)
	}
}

func TestRunSkipsWhatIsNotAnXPostThatIsReady(t *testing.T) {
	f := newFixture(t)
	f.item(1, func(s string) string { return strings.Replace(s, "state: done", "state: pending", 1) })
	f.item(2, func(s string) string { return strings.Replace(s, "state: active", "state: unavailable", 1) })
	f.item(3, func(s string) string {
		return strings.Replace(s, "x:\n  id: \"1\"\n  name: 某さん\n  username: someone\n  state: active\n", "", 1)
	})
	r := &fakeRunner{}
	if res, _ := Run(context.Background(), f.opts(r)); res.Written != 0 || len(r.calls) != 0 {
		t.Errorf("%+v", res)
	}
	if _, err := Run(context.Background(), Options{Root: filepath.Join(f.root, "nothing"), StateDir: f.state, CacheDir: f.cache, Runner: r}); err == nil {
		t.Error("置き場が無いのに流れた")
	}
}

func (f *fixture) stateOf(o Options) state { return o.loadState() }

// 読めない・本文が空の資料は、毎回の枠を取り続けない(失敗として数え、飛ばす)。
func TestItemsThatCannotBeReadAreCountedAndGivenUp(t *testing.T) {
	f := newFixture(t)
	for n := 1; n <= 10; n++ {
		f.item(n, func(s string) string { return strings.Replace(s, "X の本文", "", 1) })
	}
	good := f.item(0, nil) // 一番古い。本文のある資料
	r := &fakeRunner{}
	o := f.opts(r)
	for i := 0; i < maxFailures; i++ {
		res, err := Run(context.Background(), o)
		if err != nil || res.Failed != 10 || res.LastError != "write" || len(r.calls) != 0 {
			t.Fatalf("%d 回目: %+v %v", i+1, res, err)
		}
		f.now = f.now.Add(48 * time.Hour)
	}
	if f.read(good).Get("summary") != nil {
		t.Fatal("枠が埋まっている間は古い資料に届かない")
	}
	res, _ := Run(context.Background(), o)
	if res.Failed != 0 || res.Written != 1 || f.read(good).Get("summary") == nil {
		t.Errorf("あきらめたあとは、あとの資料に回る: %+v", res)
	}
}

func TestCancellationIsNotAFailure(t *testing.T) {
	f := newFixture(t)
	f.item(1, nil)
	ctx, cancel := context.WithCancel(context.Background())
	r := &fakeRunner{answer: func(int, string) (*Answer, error) { cancel(); return nil, ctx.Err() }}
	res, err := Run(ctx, f.opts(r))
	if err != nil || res.Failed != 0 || res.LastError != "" {
		t.Errorf("%+v %v", res, err)
	}
	if st := f.stateOf(f.opts(r)); len(st.Failures) != 0 {
		t.Errorf("%v", st.Failures)
	}
}

// 手で書いた「## 要約」(frontmatter なし)は、資料の初めからあっても、モデルを待つ間に足されても上書きしない。
func TestAHandWrittenSummarySectionIsNeverReplaced(t *testing.T) {
	f := newFixture(t)
	hand := func(s string) string {
		return strings.Replace(s, "## 本文", "## 要約\n\n- 自分で書いた\n\n## 本文", 1)
	}
	p := f.item(1, hand)
	r := &fakeRunner{}
	if res, err := Run(context.Background(), f.opts(r)); err != nil || res.Written != 0 || len(r.calls) != 0 {
		t.Fatalf("初めからある節に下書きを書いた: %+v %v", res, err)
	}
	q := f.item(2, nil)
	late := &fakeRunner{answer: func(int, string) (*Answer, error) {
		d := f.read(q)
		d.Body = strings.Replace(d.Body, "## 本文", "## 要約\n\n- あとから足した\n\n## 本文", 1)
		if err := writeDoc(q, d); err != nil {
			t.Error(err)
		}
		return &Answer{Points: []string{"要点"}, Model: "m"}, nil
	}}
	if res, err := Run(context.Background(), f.opts(late)); err != nil || res.Written != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if got, _ := doc.SectionText(f.read(q).Body, "要約"); !strings.Contains(got, "あとから足した") || f.read(q).Get("summary") != nil {
		t.Errorf("手で足した節が消えた: %q", got)
	}
	if got, _ := doc.SectionText(f.read(p).Body, "要約"); !strings.Contains(got, "自分で書いた") {
		t.Errorf("%q", got)
	}
}

// ingest が長くロックを持っていても、答えを捨てるだけで、資料の失敗には数えない。
func TestALockThatStaysTakenIsNotAnItemFailure(t *testing.T) {
	f := newFixture(t)
	f.item(1, nil)
	var release func()
	r := &fakeRunner{answer: func(int, string) (*Answer, error) {
		var err error
		if release, err = ingest.Lock(f.cache); err != nil {
			t.Error(err)
		}
		return &Answer{Points: []string{"要点"}, Model: "m"}, nil
	}}
	o := f.opts(r)
	o.LockWait = 300 * time.Millisecond
	res, err := Run(context.Background(), o)
	if release != nil {
		release()
	}
	if err != nil || res.Written != 0 || res.Failed != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if st := o.loadState(); len(st.Failures) != 0 {
		t.Errorf("ロックの待ち切れを失敗に数えた: %v", st.Failures)
	}
}

// 別の実行が控えた失敗は、この実行の保存で消えない。
func TestAnotherRunsFailuresSurviveTheSave(t *testing.T) {
	f := newFixture(t)
	f.item(1, nil)
	o := f.opts(nil)
	r := &fakeRunner{answer: func(int, string) (*Answer, error) {
		other := o.loadState()
		other.Failures[ulid(9)] = failure{Count: 2, Last: doc.Stamp(f.now), Kind: "timeout"}
		if err := o.saveState(other); err != nil {
			t.Error(err)
		}
		return &Answer{Points: []string{"要点"}, Model: "m"}, nil
	}}
	o.Runner = r
	if res, err := Run(context.Background(), o); err != nil || res.Written != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if st := o.loadState(); st.Failures[ulid(9)].Count != 2 {
		t.Errorf("別の実行の失敗が消えた: %v", st.Failures)
	}
}

// 手で「## 要約」を書いた資料は、毎回の枠を取らない(一覧の段で外す)。
func TestHandWrittenSummariesDoNotTakeTheSlots(t *testing.T) {
	f := newFixture(t)
	hand := func(s string) string {
		return strings.Replace(s, "## 本文", "## 要約\n\n- 自分で書いた\n\n## 本文", 1)
	}
	for n := 2; n <= 11; n++ {
		f.item(n, hand)
	}
	old := f.item(1, nil)
	res, err := Run(context.Background(), f.opts(&fakeRunner{}))
	if err != nil || res.Candidates != 1 || res.Written != 1 || f.read(old).Get("summary") == nil {
		t.Errorf("%+v %v", res, err)
	}
}

// 利用上限は資料の失敗ではない: 数えず、この回をやめる。
func TestALimitStopsTheRunWithoutCountingFailures(t *testing.T) {
	f := newFixture(t)
	for n := 1; n <= 5; n++ {
		f.item(n, nil)
	}
	r := &fakeRunner{answer: func(int, string) (*Answer, error) { return nil, &Error{KindLimit, errors.New("上限")} }}
	o := f.opts(r)
	res, err := Run(context.Background(), o)
	if err != nil || !res.Aborted || len(r.calls) != stopAfter {
		t.Fatalf("%+v %v %d", res, err, len(r.calls))
	}
	if st := o.loadState(); len(st.Failures) != 0 {
		t.Errorf("上限を資料の失敗に数えた: %v", st.Failures)
	}
}

// oEmbed で入った資料に、あとから API の同期が同じ投稿を持ってきて本文が書き直されても、要約の下書きは下書きのまま
// (hash は要約の節だけのものなので、本文の書き換えでは変わらない)。
func TestADraftSurvivesTheAPIRaisingAnOEmbedItem(t *testing.T) {
	f := newFixture(t)
	p := f.item(1, func(s string) string {
		s = strings.Replace(s, "x:\n  id: \"1\"", "x:\n  id: \"1869000000000000001\"\n  source: oembed", 1)
		return strings.Replace(s, "type: clip\n", "type: clip\nurl: https://x.com/someone/status/1869000000000000001\ntitle: 題\n", 1)
	})
	if res, err := Run(context.Background(), f.opts(&fakeRunner{})); err != nil || res.Written != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	before := f.read(p)
	hash := before.Nested("summary", "hash")
	b, err := os.ReadFile("../xpost/testdata/bookmarks.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := xpost.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	var m *xpost.Material
	for _, c := range xpost.Materials(r) {
		if c.ID == "1869000000000000001" {
			m = c
		}
	}
	snap, err := index.Build(index.Options{Root: f.root, StateDir: f.state, SnapshotOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	seen, _ := xseen.Load(f.root)
	res, _, err := ingest.PutX(ingest.XOptions{Root: f.root, Now: f.now, Bookmarked: f.now}, ingest.NewLibrary(snap.Snapshot), seen, m)
	if err != nil || res != ingest.XMerged {
		t.Fatalf("%v %v", res, err)
	}
	d := f.read(p)
	if d.Nested("x", "source") != "api" {
		t.Fatalf("API に上がっていない: %v", d.Get("x"))
	}
	if txt, _ := doc.SectionText(d.Body, "本文"); txt == "X の本文" {
		t.Error("本文が書き直されていない")
	}
	if !IsDraft(d) || Reconcile(d) || d.Nested("summary", "hash") != hash {
		t.Errorf("要約の下書きが壊れた: %v", d.Get("summary"))
	}
	if res, err := Run(context.Background(), f.opts(&fakeRunner{})); err != nil || res.Written != 0 {
		t.Errorf("もう一度流したら要約を書き直した: %+v %v", res, err)
	}
}
