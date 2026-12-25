package ingest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/capture"
	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/inbox"
	"github.com/shiroinock/terrier/cli/internal/testutil"
)

const fakeYtDlp = `#!/bin/sh
out=""
while [ $# -gt 0 ]; do
  case "$1" in -o) out="$2"; shift 2;; --) shift; url="$1"; shift;; *) shift;; esac
done
case "$url" in *failfail*) echo "ERROR: unavailable" >&2; exit 1;; esac
cat > "$out.info.json" <<'JSON'
{"id":"dQw4w9WgXcQ","title":"某動画","description":"概要欄","channel":"某チャンネル","channel_id":"UCxxxxxxxxxxxxxxxxxxxxxx","duration":512,"upload_date":"20261201"}
JSON
printf 'WEBVTT\n\n00:00:01.000 --> 00:00:03.000\nこんにちは\n' > "$out.ja.vtt"
`

type env struct {
	root, state, cache string
	srv                *httptest.Server
	hits               atomic.Int32
	now                time.Time
	fetcher            *capture.Fetcher
}

func setup(t *testing.T) *env {
	t.Helper()
	article, err := os.ReadFile("../capture/testdata/article.html")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{root: t.TempDir(), state: t.TempDir(), cache: t.TempDir(), now: time.Date(2026, 12, 7, 9, 0, 0, 0, time.FixedZone("JST", 9*3600))}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.hits.Add(1)
		if strings.HasPrefix(r.URL.Path, "/broken") {
			http.Error(w, "boom", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(article)
	}))
	t.Cleanup(e.srv.Close)
	yt := filepath.Join(t.TempDir(), "yt-dlp")
	if err := os.WriteFile(yt, []byte(fakeYtDlp), 0o755); err != nil {
		t.Fatal(err)
	}
	f2 := capture.New()
	f2.AllowPrivate = true
	f2.YtDlp = yt
	f2.TempDir = t.TempDir()
	f2.HTTP = capture.ClientFor(f2)
	e.fetcher = f2
	return e
}

func (e *env) opts() Options {
	return Options{Root: e.root, StateDir: e.state, CacheDir: e.cache, Fetcher: e.fetcher, Now: func() time.Time { return e.now }}
}

func (e *env) add(t *testing.T, en inbox.Entry) string {
	t.Helper()
	e.now = e.now.Add(time.Second)
	p, err := inbox.Write(e.root, en, "test", e.now)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *env) items(t *testing.T) map[string]*doc.Doc {
	t.Helper()
	out := map[string]*doc.Doc{}
	_ = filepath.WalkDir(filepath.Join(e.root, "items"), func(p string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() && strings.HasSuffix(p, ".md") {
			b, _ := os.ReadFile(p)
			d, err := doc.Parse(b)
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			rel, _ := filepath.Rel(e.root, p)
			out[rel] = d
		}
		return nil
	})
	return out
}

func find(items map[string]*doc.Doc, key, val string) (string, *doc.Doc) {
	for p, d := range items {
		if d.String(key) == val {
			return p, d
		}
	}
	return "", nil
}

func writeCollection(t *testing.T, root, id, title string) {
	t.Helper()
	src := "---\nid: " + id + "\ntype: collection\ntitle: " + title + "\nkind: normal\nparents: []\norder: 1\nsort: added_desc\ncreated: 2026-11-01T09:00:00+09:00\nupdated: 2026-11-01T09:00:00+09:00\n---\n"
	p := filepath.Join(root, "collections", id+"-x.md")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIngestEndToEnd(t *testing.T) {
	e := setup(t)
	const mlID = "01hx2kq8w3e5r7t9y1v3j5m7pa"
	writeCollection(t, e.root, mlID, "機械学習")
	url1 := e.srv.URL + "/articles/fast?utm_source=x"
	e.add(t, inbox.Entry{URL: url1, Note: "最初のメモ", Collections: []string{"機械学習", "存在しない"}, Tags: []string{"推論"}})
	e.add(t, inbox.Entry{URL: "https://youtu.be/dQw4w9WgXcQ"})
	e.add(t, inbox.Entry{Note: "URL の無いメモ\n二行目"})
	badPath := filepath.Join(e.root, "inbox", "20000101T000000Z-bad-0000.json")
	_ = os.WriteFile(badPath, []byte("{not json"), 0o644)
	age(t, badPath)
	txt := filepath.Join(e.root, "inbox", "20000101T000001Z-txt-0000.txt")
	_ = os.WriteFile(txt, []byte(e.srv.URL+"/other\nテキストのメモ\n"), 0o644)

	res, err := Run(context.Background(), e.opts())
	if err != nil {
		t.Fatal(err)
	}
	if res.Locked || res.Seen != 5 || res.Created != 4 || res.Failed != 1 || res.Captured != 3 || res.CaptureFailed != 0 {
		t.Fatalf("結果: %+v", res)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "存在しない") {
		t.Errorf("警告: %v", res.Warnings)
	}
	// 受付箱は空、処理済みと失敗に分かれる
	if left, _ := inbox.List(e.root); len(left) != 0 {
		t.Errorf("受付箱に残った: %v", left)
	}
	if _, err := os.Stat(filepath.Join(e.root, "inbox", "failed", "20000101T000000Z-bad-0000.json.error")); err != nil {
		t.Error("failed に .error が無い")
	}
	if m, _ := filepath.Glob(filepath.Join(e.root, "inbox", "done", "2026-12", "*")); len(m) != 4 {
		t.Errorf("done: %v", m)
	}

	items := e.items(t)
	if len(items) != 4 {
		t.Fatalf("資料 %d 件", len(items))
	}
	// 全部 schema どおり
	s := testutil.Schemas(t)
	for p := range items {
		b, _ := os.ReadFile(filepath.Join(e.root, p))
		if err := testutil.ValidateFrontmatter(s, b); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	// clip
	p1, c1 := find(items, "url", url1)
	if !strings.HasPrefix(p1, filepath.Join("items", "clip", "2026", "12")) || c1.String("type") != "clip" {
		t.Errorf("clip の置き場: %s", p1)
	}
	if !strings.Contains(c1.String("title"), "推論を速くする") || c1.String("thumbnail") != "https://example.com/og-image.png" {
		t.Errorf("clip の題・サムネイル: %q %q", c1.String("title"), c1.String("thumbnail"))
	}
	if !strings.Contains(c1.Body, "## メモ\n\n最初のメモ") || !strings.Contains(c1.Body, "## 本文\n\n") || !strings.Contains(c1.Body, "KV キャッシュ") {
		t.Errorf("clip の本文:\n%s", c1.Body)
	}
	if c1.Get("capture").Content[1].Value != "done" {
		t.Error("capture が done でない")
	}
	var m struct {
		Collections []string `yaml:"collections"`
		Tags        []string `yaml:"tags"`
	}
	_ = c1.Decode(&m)
	if len(m.Collections) != 1 || m.Collections[0] != mlID || len(m.Tags) != 1 {
		t.Errorf("clip の所属: %+v", m)
	}
	// video
	pv, v := find(items, "type", "video")
	if !strings.HasPrefix(pv, filepath.Join("items", "video", "_", "2026", "12")) {
		t.Errorf("video の置き場: %s", pv)
	}
	var vm struct {
		Video struct {
			ID, Channel string
			ChannelName string `yaml:"channel_name"`
			Duration    int
		} `yaml:"video"`
		Watch struct{ State string } `yaml:"watch"`
	}
	_ = v.Decode(&vm)
	if vm.Video.ID != "dQw4w9WgXcQ" || vm.Video.ChannelName != "某チャンネル" || vm.Video.Duration != 512 || vm.Watch.State != "unwatched" {
		t.Errorf("video: %+v", vm)
	}
	if !strings.Contains(v.Body, "## 本文\n\n概要欄") || !strings.Contains(v.Body, "## 字幕\n\n[00:01] こんにちは") {
		t.Errorf("video の本文:\n%s", v.Body)
	}
	// note
	pn, n := find(items, "type", "note")
	if !strings.HasPrefix(pn, filepath.Join("items", "note")) || n.String("title") != "URL の無いメモ" || n.Body != "URL の無いメモ\n二行目\n" {
		t.Errorf("note: %s %q %q", pn, n.String("title"), n.Body)
	}
	if n.Get("capture") != nil {
		t.Error("note に capture がある")
	}

	// 索引が出ている(manifest に ingest の状態つき)
	mf, _ := os.ReadFile(filepath.Join(e.root, "index", "manifest.json"))
	if !strings.Contains(string(mf), `"ingest"`) || !strings.Contains(string(mf), `"created": 4`) {
		t.Errorf("manifest:\n%s", mf)
	}

	// 同じ URL をもう一度入れると、既存に足される(資料は増えず、本文も取り直さない)
	hits := e.hits.Load()
	e.add(t, inbox.Entry{URL: e.srv.URL + "/articles/fast/#top", Note: "二つ目のメモ", Tags: []string{"推論", "新タグ"}, Title: "無視される題"})
	res, err = Run(context.Background(), e.opts())
	if err != nil {
		t.Fatal(err)
	}
	if res.Merged != 1 || res.Created != 0 || e.hits.Load() != hits {
		t.Fatalf("重複: %+v hits %d→%d", res, hits, e.hits.Load())
	}
	items = e.items(t)
	if len(items) != 4 {
		t.Fatalf("資料が増えた: %d", len(items))
	}
	_, c1 = find(items, "url", url1)
	if !strings.Contains(c1.Body, "最初のメモ\n\n二つ目のメモ") || !strings.Contains(c1.Body, "## 本文") {
		t.Errorf("メモが足されていない:\n%s", c1.Body)
	}
	_ = c1.Decode(&m)
	if len(m.Tags) != 2 || strings.Contains(c1.String("title"), "無視される題") {
		t.Errorf("タグ・題: %+v %q", m, c1.String("title"))
	}

	// 何も無い回は何も変えない
	before := e.items(t)
	res, err = Run(context.Background(), e.opts())
	if err != nil || res.Seen != 0 || res.Captured != 0 {
		t.Fatalf("空の回: %+v %v", res, err)
	}
	for p, d := range e.items(t) {
		a, _ := d.Render()
		b, _ := before[p].Render()
		if string(a) != string(b) {
			t.Errorf("%s が変わった", p)
		}
	}
}

func TestCaptureRetryAndBackoff(t *testing.T) {
	e := setup(t)
	e.add(t, inbox.Entry{URL: e.srv.URL + "/broken/page"})
	run := func() *Result {
		t.Helper()
		r, err := Run(context.Background(), e.opts())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run(); r.CaptureFailed != 1 {
		t.Fatalf("1 回目: %+v", r)
	}
	state := func() (string, string) {
		_, d := find(e.items(t), "type", "clip")
		c := d.Get("capture")
		var st, att string
		for i := 0; i+1 < len(c.Content); i += 2 {
			switch c.Content[i].Value {
			case "state":
				st = c.Content[i+1].Value
			case "attempts":
				att = c.Content[i+1].Value
			}
		}
		return st, att
	}
	if st, att := state(); st != "failed" || att != "1" {
		t.Fatalf("失敗の記録: %s %s", st, att)
	}
	// 5 分たたないうちは取り直さない
	hits := e.hits.Load()
	e.now = e.now.Add(4 * time.Minute)
	run()
	if e.hits.Load() != hits {
		t.Fatal("間隔の前に取り直した")
	}
	// 5 分で 2 回目 → 1 時間 → 1 日で 4 回目、そこで止まる
	for i, wait := range []time.Duration{5 * time.Minute, time.Hour, 24 * time.Hour} {
		e.now = e.now.Add(wait + time.Second)
		before := e.hits.Load()
		run()
		if e.hits.Load() != before+1 {
			t.Fatalf("%d 回目の取り直しが走らない", i+2)
		}
	}
	if _, att := state(); att != "4" {
		t.Fatalf("attempts=%s", att)
	}
	hits = e.hits.Load()
	e.now = e.now.Add(100 * 24 * time.Hour)
	run()
	if e.hits.Load() != hits {
		t.Fatal("3 回の取り直しのあとも続けた")
	}
	// 手で取り直せる(同じ失敗なのでエラーになるが、取りには行く)
	id := ""
	for p := range e.items(t) {
		id = strings.SplitN(filepath.Base(p), "-", 2)[0]
		id = strings.TrimSuffix(id, ".md")
	}
	if err := CaptureByID(context.Background(), e.opts(), id); err == nil || e.hits.Load() != hits+1 {
		t.Fatalf("capture <id>: %v hits %d", err, e.hits.Load())
	}
}

func TestIngestRespectsMaxCaptures(t *testing.T) {
	e := setup(t)
	for i := 0; i < 5; i++ {
		e.add(t, inbox.Entry{URL: e.srv.URL + "/p" + string(rune('a'+i))})
	}
	o := e.opts()
	o.MaxCaptures = 2
	r, err := Run(context.Background(), o)
	if err != nil || r.Captured != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	r, _ = Run(context.Background(), o)
	if r.Captured != 2 {
		t.Fatalf("2 回目: %+v", r)
	}
}

func TestIngestLock(t *testing.T) {
	e := setup(t)
	// 別のプロセス(同じプロセスの別の fd でもよい)がロックを持っている
	unlock := holdLock(t, e.cache)
	r, err := Run(context.Background(), e.opts())
	if err != nil || !r.Locked {
		t.Fatalf("ロック中: %+v %v", r, err)
	}
	unlock()
	r, err = Run(context.Background(), e.opts())
	if err != nil || r.Locked {
		t.Fatalf("解放後: %+v %v", r, err)
	}
}

func TestUnreadableInboxFileGoesToFailed(t *testing.T) {
	e := setup(t)
	for name, src := range map[string]string{
		"20000101T000000Z-a-0000.json": `{"v":2,"url":"https://example.com"}`,
		"20000101T000001Z-b-0000.json": `{"v":1}`,
		"20000101T000002Z-c-0000.json": `{"v":1,"url":"ftp://example.com/x"}`,
		"20000101T000003Z-d-0000.txt":  "",
	} {
		_ = os.MkdirAll(filepath.Join(e.root, "inbox"), 0o755)
		_ = os.WriteFile(filepath.Join(e.root, "inbox", name), []byte(src), 0o644)
		age(t, filepath.Join(e.root, "inbox", name))
	}
	r, err := Run(context.Background(), e.opts())
	if err != nil || r.Failed != 4 || r.Created != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

// age makes a file look old enough that a parse error is final.
func age(t *testing.T, p string) {
	t.Helper()
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestFreshUnparseableInboxFileIsDeferred(t *testing.T) {
	e := setup(t)
	_ = os.MkdirAll(filepath.Join(e.root, "inbox"), 0o755)
	p := filepath.Join(e.root, "inbox", "20000101T000000Z-half-0000.json")
	_ = os.WriteFile(p, []byte(`{"v":1,"ur`), 0o644)
	o := e.opts()
	o.Now = func() time.Time { return time.Now() }
	r, err := Run(context.Background(), o)
	if err != nil || r.Failed != 0 || r.Deferred != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("受付箱に残るはず:", err)
	}
}

func TestInvalidURLCaptureIsRecordedAsFailed(t *testing.T) {
	e := setup(t)
	o := e.opts()
	p := filepath.Join(e.root, "items", "clip", "2026", "12", "01hx2kq8w3e5r7t9y1v3j5m7pa-x.md")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	src := "---\nid: 01hx2kq8w3e5r7t9y1v3j5m7pa\ntype: clip\ntitle: x\nurl: \"ftp://x/y\"\nstatus: inbox\ncollections: []\ntags: []\ncreated: 2026-12-01T09:00:00+09:00\nupdated: 2026-12-01T09:00:00+09:00\ncapture:\n  state: pending\n  at: null\n  error: null\n  attempts: 0\n---\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, err := o.captureFile(context.Background(), p, e.now)
	if err != nil || ok {
		t.Fatalf("%v %v", ok, err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "state: failed") || !strings.Contains(string(b), "attempts: 1") {
		t.Fatalf("%s", b)
	}
}

func TestCaptureByIDRefusesItemWithoutURL(t *testing.T) {
	e := setup(t)
	o := e.opts()
	const id = "01hx2kq8w3e5r7t9y1v3j5m7pb"
	p := filepath.Join(e.root, "items", "note", "2026", "12", id+"-n.md")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	src := "---\nid: " + id + "\ntype: note\ntitle: n\nstatus: inbox\ncollections: []\ntags: []\ncreated: 2026-12-01T09:00:00+09:00\nupdated: 2026-12-01T09:00:00+09:00\n---\nメモ\n"
	_ = os.WriteFile(p, []byte(src), 0o644)
	if err := CaptureByID(context.Background(), o, id); err == nil {
		t.Fatal("note に capture が通った")
	}
	if b, _ := os.ReadFile(p); string(b) != src {
		t.Fatalf("ファイルが変わった:\n%s", b)
	}
}

func TestLockExcludesOthers(t *testing.T) {
	dir := t.TempDir()
	u, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); err == nil {
		t.Fatal("二重に取れた")
	}
	u()
	if u2, err := Lock(dir); err != nil {
		t.Fatal(err)
	} else {
		u2()
	}
}

func TestMissingRootIsNotCreated(t *testing.T) {
	e := setup(t)
	o := e.opts()
	o.Root = filepath.Join(t.TempDir(), "no-such-icloud")
	if _, err := Run(context.Background(), o); err == nil {
		t.Fatal("ルートが無いのに通った")
	}
	if _, err := os.Stat(o.Root); err == nil {
		t.Fatal("ルートを作ってしまった")
	}
	if _, err := inbox.Write(o.Root, inbox.Entry{V: 1, URL: "https://example.com"}, "dev", e.now); err == nil {
		t.Fatal("inbox.Write がルートを作った")
	}
}

func TestShortcutFileIsIngested(t *testing.T) {
	e := setup(t)
	if err := os.MkdirAll(filepath.Join(e.root, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(e.root, "inbox", "20261207T091233-iphone-4821.json")
	url := e.srv.URL + "/articles/fast"
	src := "{\n\t\"v\" : 1,\n\t\"url\" : \"" + strings.ReplaceAll(url, "/", "\\/") + "\",\n\t\"note\" : \"電車の中で\",\n\t\"source\" : \"ios-shortcut\",\n\t\"created\" : \"2026-12-07T09:12:33+09:00\"\n}"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	age(t, p)
	r, err := Run(context.Background(), e.opts())
	if err != nil || r.Created != 1 || r.Failed != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	_, d := find(e.items(t), "url", url)
	if d == nil || !strings.Contains(d.Body, "電車の中で") {
		t.Fatalf("資料が作られていない: %+v", d)
	}
}

// rewrite sends every request to the test server, whatever its host: nothing leaves the machine.
type rewrite struct {
	to    *url.URL
	hosts *[]string
}

func (rw rewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	*rw.hosts = append(*rw.hosts, r.URL.Host+r.URL.Path)
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = rw.to.Scheme, rw.to.Host
	return http.DefaultTransport.RoundTrip(r2)
}

const oembedHTML = `<blockquote class="twitter-tweet"><p lang="ja" dir="ltr">共有した投稿の本文<br>二行目</p>&mdash; 作り物さん (@fake_user) <a href="https://twitter.com/fake_user/status/1869000000000000001?ref_src=twsrc%5Etfw">December 19, 2026</a></blockquote>`

// xEnv is an env whose HTTP client never leaves the machine: publish.x.com and x.com both land on the
// test server (/oembed answers for the post 1869000000000000001; the id ...2 is gone; the id ...3 breaks).
func xEnv(t *testing.T) (*env, *[]string) {
	t.Helper()
	e := setup(t)
	var hosts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oembed" {
			e.hits.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if strings.Contains(r.URL.Path, "1869000000000000002") {
				http.Error(w, "gone", 404)
				return
			}
			article, _ := os.ReadFile("../capture/testdata/article.html")
			_, _ = w.Write(article)
			return
		}
		u := r.URL.Query().Get("url")
		switch {
		case strings.HasSuffix(u, "1869000000000000001"):
			b, _ := json.Marshal(map[string]string{"author_name": "作り物さん", "author_url": "https://twitter.com/fake_user", "html": oembedHTML, "type": "rich"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(b)
		case strings.HasSuffix(u, "1869000000000000002"):
			http.Error(w, `{"error":"Not found"}`, 404)
		default:
			http.Error(w, "boom", 500)
		}
	}))
	t.Cleanup(srv.Close)
	to, _ := url.Parse(srv.URL)
	e.fetcher.HTTP = &http.Client{Transport: rewrite{to: to, hosts: &hosts}}
	return e, &hosts
}

func TestASharedXPostIsReadThroughOEmbed(t *testing.T) {
	e, hosts := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://twitter.com/fake_user/status/1869000000000000001?s=20", Note: "あとで読む", Tags: []string{"メモ"}})
	res, err := Run(context.Background(), e.opts())
	if err != nil {
		t.Fatal(err)
	}
	if res.Created != 1 || res.Captured != 1 || res.CaptureFailed != 0 {
		t.Fatalf("%+v", res)
	}
	_, d := find(e.items(t), "type", "clip")
	if d == nil {
		t.Fatal("資料が無い")
	}
	x := d.Get("x")
	if x == nil {
		t.Fatal("x のブロックが無い")
	}
	var xs struct {
		ID, Username, Name, Source, State string
	}
	if err := x.Decode(&xs); err != nil || xs.ID != "1869000000000000001" || xs.Username != "fake_user" || xs.Source != "oembed" || xs.State != "active" {
		t.Errorf("%+v %v", xs, err)
	}
	if !strings.Contains(d.Body, "共有した投稿の本文") || !strings.Contains(d.Body, "投稿: 2026-12-19") || !strings.Contains(d.Body, "あとで読む") {
		t.Errorf("本文: %q", d.Body)
	}
	if !strings.HasPrefix(d.String("title"), "作り物さん (@fake_user): 共有した投稿の本文") {
		t.Errorf("title %q", d.String("title"))
	}
	if d.String("published") != "" {
		t.Errorf("時刻の無い日付を published に書いた: %q", d.String("published"))
	}
	for _, h := range *hosts {
		if !strings.HasPrefix(h, "publish.x.com/oembed") {
			t.Errorf("oEmbed の端点以外に出た: %s", h)
		}
	}
	if e.hits.Load() != 0 {
		t.Errorf("ページを取りに行った: %d", e.hits.Load())
	}
	// 次の回は取り直さない
	n := len(*hosts)
	if _, err := Run(context.Background(), e.opts()); err != nil || len(*hosts) != n {
		t.Errorf("取り直した: %d → %d %v", n, len(*hosts), err)
	}
}

func TestAGonePostKeepsTheInboxURLAndFallsBackToThePage(t *testing.T) {
	e, hosts := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000002", Note: "消えた投稿のメモ"})
	res, err := Run(context.Background(), e.opts())
	if err != nil {
		t.Fatal(err)
	}
	// the item is made, as before; the page (404 here) is tried, and the failure is recorded as before
	if res.Created != 1 || res.Captured != 0 || res.CaptureFailed != 1 {
		t.Fatalf("%+v", res)
	}
	_, d := find(e.items(t), "type", "clip")
	if d == nil || d.String("url") != "https://x.com/fake_user/status/1869000000000000002" {
		t.Fatalf("資料が無いか URL が違う: %v", d)
	}
	if d.Get("x") != nil || !strings.Contains(d.Body, "消えた投稿のメモ") {
		t.Errorf("x ブロックを作った、またはメモが無い: %q", d.Body)
	}
	if e.hits.Load() != 1 {
		t.Errorf("今までどおりページを取りに行く: %d", e.hits.Load())
	}
	if len(*hosts) < 2 {
		t.Errorf("%v", *hosts)
	}
}

func TestWhenOEmbedBreaksThePageIsStillTried(t *testing.T) {
	e, _ := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000003"})
	res, err := Run(context.Background(), e.opts())
	if err != nil {
		t.Fatal(err)
	}
	// oEmbed answered 500; the page answers (the article), so the item is captured the way it was
	if res.Created != 1 || res.Captured != 1 {
		t.Fatalf("%+v", res)
	}
	_, d := find(e.items(t), "type", "clip")
	if d == nil || d.Get("x") != nil {
		t.Errorf("oEmbed が壊れたときに x ブロックを作った")
	}
}

func TestAPersonsTitleIsKeptWhenOEmbedFills(t *testing.T) {
	e, _ := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000001", Title: "自分でつけた題"})
	if _, err := Run(context.Background(), e.opts()); err != nil {
		t.Fatal(err)
	}
	_, d := find(e.items(t), "type", "clip")
	if d == nil || d.String("title") != "自分でつけた題" {
		t.Errorf("title %v", d)
	}
}

func TestCaptureByIDOfAnOEmbedItemAsksOEmbedAgainAndKeepsTheBodyWhenItCannot(t *testing.T) {
	e, hosts := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000001"})
	if _, err := Run(context.Background(), e.opts()); err != nil {
		t.Fatal(err)
	}
	p, d := find(e.items(t), "type", "clip")
	id := d.String("id")
	n := len(*hosts)
	if err := CaptureByID(context.Background(), e.opts(), id); err != nil {
		t.Fatal(err)
	}
	if len(*hosts) != n+1 || !strings.HasPrefix((*hosts)[n], "publish.x.com/oembed") || e.hits.Load() != 0 {
		t.Errorf("oEmbed をもう一度頼まない、またはページを取りに行った: %v hits %d", (*hosts)[n:], e.hits.Load())
	}
	// the post is gone now: the body stays, and the item is not marked as failed
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	gone := strings.ReplaceAll(string(b), "1869000000000000001", "1869000000000000002")
	if err := os.WriteFile(filepath.Join(e.root, p), []byte(gone), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CaptureByID(context.Background(), e.opts(), id); err == nil {
		t.Error("oEmbed が読めないのに成功した")
	}
	_, d = find(e.items(t), "type", "clip")
	if d.String("title") == "" || !strings.Contains(d.Body, "共有した投稿の本文") || captureStateOf(d) != "done" {
		t.Errorf("本文か状態が変わった: %q %q", d.Body, captureStateOf(d))
	}
}

func captureStateOf(d *doc.Doc) string {
	c := d.Get("capture")
	for i := 0; c != nil && i+1 < len(c.Content); i += 2 {
		if c.Content[i].Value == "state" {
			return c.Content[i+1].Value
		}
	}
	return ""
}

func TestCaptureByIDOfAnItemWhoseBodyCameFromThePageFetchesThePageAgain(t *testing.T) {
	e, _ := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000003"}) // oEmbed breaks: the page is used
	if _, err := Run(context.Background(), e.opts()); err != nil {
		t.Fatal(err)
	}
	_, d := find(e.items(t), "type", "clip")
	if err := CaptureByID(context.Background(), e.opts(), d.String("id")); err != nil {
		t.Fatal(err)
	}
	if e.hits.Load() < 2 {
		t.Errorf("ページを取り直していない: %d", e.hits.Load())
	}
}

func TestCaptureByIDOfAnItemTheSyncOwnsSaysSoAndChangesNothing(t *testing.T) {
	e, hosts := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000001"})
	if _, err := Run(context.Background(), e.opts()); err != nil {
		t.Fatal(err)
	}
	p, d := find(e.items(t), "type", "clip")
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	api := strings.Replace(string(b), "source: oembed", "source: api", 1)
	if api == string(b) {
		t.Fatal("source: oembed が無い")
	}
	if err := os.WriteFile(filepath.Join(e.root, p), []byte(api), 0o644); err != nil {
		t.Fatal(err)
	}
	n := len(*hosts)
	err := CaptureByID(context.Background(), e.opts(), d.String("id"))
	if err == nil || len(*hosts) != n {
		t.Errorf("言わずに成功したか、取りに行った: %v %v", err, (*hosts)[n:])
	}
}

func TestAnAPIItemWithoutABodyIsFetchedFromThePageAsBefore(t *testing.T) {
	e, hosts := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000001"})
	if _, err := Run(context.Background(), e.opts()); err != nil {
		t.Fatal(err)
	}
	p, d := find(e.items(t), "type", "clip")
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	s := strings.Replace(string(b), "source: oembed", "source: api", 1)
	s = strings.Replace(s, "state: done", "state: pending", 1)
	if err := os.WriteFile(filepath.Join(e.root, p), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	n := len(*hosts)
	if err := CaptureByID(context.Background(), e.opts(), d.String("id")); err != nil {
		t.Fatal(err)
	}
	for _, h := range (*hosts)[n:] {
		if strings.HasPrefix(h, "publish.x.com/oembed") {
			t.Errorf("同期の資料に oEmbed を頼んだ: %v", (*hosts)[n:])
		}
	}
	if e.hits.Load() == 0 {
		t.Error("ページを取りに行っていない")
	}
	_, d = find(e.items(t), "type", "clip")
	if captureStateOf(d) != "done" || xSourceOf(d) != XSourceAPI {
		t.Errorf("ページの結果が書かれていない: state %q source %q", captureStateOf(d), xSourceOf(d))
	}
}

func TestCaptureByIDDoesNotFetchWhatWasTakenOut(t *testing.T) {
	e, hosts := xEnv(t)
	e.add(t, inbox.Entry{URL: "https://x.com/fake_user/status/1869000000000000001"})
	if _, err := Run(context.Background(), e.opts()); err != nil {
		t.Fatal(err)
	}
	p, d := find(e.items(t), "type", "clip")
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	taken := strings.Replace(string(b), "state: active", "state: unavailable", 1)
	if taken == string(b) {
		t.Fatal("x.state: active が無い")
	}
	if err := os.WriteFile(filepath.Join(e.root, p), []byte(taken), 0o644); err != nil {
		t.Fatal(err)
	}
	n := len(*hosts)
	err := CaptureByID(context.Background(), e.opts(), d.String("id"))
	if err == nil || len(*hosts) != n {
		t.Errorf("取り直した・取りに行った: %v %v", err, (*hosts)[n:])
	}
	if cur, _ := os.ReadFile(filepath.Join(e.root, p)); string(cur) != taken {
		t.Error("資料を書き換えた")
	}
}
