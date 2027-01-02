package capture

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/article.html")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWeb(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(fixture(t))
	}))
	defer srv.Close()
	f := New()
	f.AllowPrivate = true
	f.HTTP = f.client()
	r, err := f.Web(context.Background(), srv.URL+"/a")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Title, "推論を速くする") {
		t.Errorf("title=%q", r.Title)
	}
	if r.Thumbnail != "https://example.com/og-image.png" {
		t.Errorf("thumbnail=%q", r.Thumbnail)
	}
	if r.Published.IsZero() {
		t.Error("published が取れていない")
	}
	if len(r.Sections) != 1 || r.Sections[0].Heading != "本文" {
		t.Fatalf("sections=%+v", r.Sections)
	}
	body := r.Sections[0].Text
	if !strings.Contains(body, "KV キャッシュ") || !strings.Contains(body, "量子化") {
		t.Errorf("本文が抜けていない:\n%s", body)
	}
	if strings.Contains(body, "ホーム") || strings.Contains(body, "© サンプルブログ") {
		t.Errorf("ナビやフッターが混ざった:\n%s", body)
	}
}

func TestWebErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/404":
			http.NotFound(w, r)
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			w.Write([]byte("%PDF"))
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html><body></body></html>"))
		}
	}))
	defer srv.Close()
	f := New()
	f.AllowPrivate = true
	f.HTTP = f.client()
	for _, p := range []string{"/404", "/pdf", "/empty"} {
		if _, err := f.Web(context.Background(), srv.URL+p); err == nil {
			t.Errorf("%s が通った", p)
		}
	}
	if _, err := f.Web(context.Background(), "file:///etc/passwd"); err == nil {
		t.Error("file: が通った")
	}
}

func TestPrivateAddressesAreRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write(fixture(t))
	}))
	defer srv.Close()
	if _, err := New().Web(context.Background(), srv.URL); err == nil {
		t.Fatal("ループバックに取りに行った")
	}
}

func TestTranscript(t *testing.T) {
	vtt := "WEBVTT\nKind: captions\nLanguage: ja\n\n00:00:01.000 --> 00:00:03.000 align:start position:0%\nこんにちは<00:00:02.000><c>、みなさん</c>\n\n00:00:03.000 --> 00:00:05.000\nこんにちは、みなさん\n\n00:00:05.000 --> 00:00:08.000\n今日は&amp;推論の話\n\n00:00:35.000 --> 00:00:38.000\n二つ目の段落\n\n01:02:03.000 --> 01:02:05.000\n一時間後\n"
	got := Transcript(vtt, 30*time.Second)
	want := "[00:01] こんにちは、みなさん 今日は&推論の話\n\n[00:35] 二つ目の段落\n\n[1:02:03] 一時間後"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

const fakeYtDlp = `#!/bin/sh
# 偽の yt-dlp: -o の接頭辞に info.json と vtt を書く
out=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2;;
    --) shift; url="$1"; shift;;
    *) shift;;
  esac
done
case "$url" in
  *fail*) echo "ERROR: Video unavailable" >&2; exit 1;;
esac
subonly=0
case "$url" in *subonly*) subonly=1;; esac
cat > "$out.info.json" <<'JSON'
{"id":"dQw4w9WgXcQ","title":"某動画","description":"概要欄の1行目\n# 概要欄の見出し\n2行目","channel":"某チャンネル","channel_id":"UCxxxxxxxxxxxxxxxxxxxxxx","duration":512.2,"upload_date":"20261201","thumbnail":"https://i.ytimg.com/vi/dQw4w9WgXcQ/maxresdefault.jpg"}
JSON
printf 'WEBVTT\n\n00:00:01.000 --> 00:00:03.000\nこんにちは\n' > "$out.ja.vtt"
printf 'WEBVTT\n\n00:00:01.000 --> 00:00:03.000\nhello\n' > "$out.en.vtt"
if [ "$subonly" = 1 ]; then echo "ERROR: HTTP Error 429" >&2; rm -f "$out".*.vtt; exit 1; fi
`

func writeFake(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "yt-dlp")
	if err := os.WriteFile(p, []byte(fakeYtDlp), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestYouTube(t *testing.T) {
	f := New()
	f.YtDlp = writeFake(t)
	f.TempDir = t.TempDir()
	r, err := f.YouTube(context.Background(), "https://www.youtube.com/watch?v=dQw4w9WgXcQ", false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "某動画" || r.Video == nil || r.Video.ID != "dQw4w9WgXcQ" || r.Video.ChannelName != "某チャンネル" ||
		r.Video.Channel != "UCxxxxxxxxxxxxxxxxxxxxxx" || r.Video.Duration != 512 || r.Video.Shorts {
		t.Errorf("%+v %+v", r, r.Video)
	}
	if r.Published.Format("2006-01-02") != "2026-12-01" {
		t.Errorf("published=%v", r.Published)
	}
	if len(r.Sections) != 2 || r.Sections[1].Heading != "字幕" || r.Sections[1].Text != "[00:01] こんにちは" {
		t.Errorf("sections=%+v", r.Sections)
	}
	if r2, _ := f.YouTube(context.Background(), "https://www.youtube.com/shorts/dQw4w9WgXcQ", true); r2 == nil || !r2.Video.Shorts {
		t.Error("Shorts の URL")
	}
	if _, err := f.YouTube(context.Background(), "https://www.youtube.com/watch?v=fail", false); err == nil || !strings.Contains(err.Error(), "Video unavailable") {
		t.Errorf("失敗が伝わらない: %v", err)
	}
	if r3, err := f.YouTube(context.Background(), "https://www.youtube.com/watch?v=subonly", false); err != nil || r3.Title != "某動画" {
		t.Errorf("字幕だけ失敗しても題は取れるはず: %v %+v", err, r3)
	}
	if left, _ := filepath.Glob(filepath.Join(f.TempDir, "terrier-ytdlp-*")); len(left) > 0 {
		t.Errorf("作業ディレクトリが残った: %v", left)
	}
	g := New()
	g.YtDlp = "/nonexistent/yt-dlp"
	if _, err := g.YouTube(context.Background(), "https://youtu.be/dQw4w9WgXcQ", false); err == nil {
		t.Error("yt-dlp が無いのに通った")
	}
}

func TestReservedRanges(t *testing.T) {
	for _, s := range []string{"100.64.0.1", "198.18.0.1", "0.0.0.0", "240.0.0.1", "fc00::1"} {
		if !reserved(net.ParseIP(s)) {
			t.Errorf("%s は予約済みのはず", s)
		}
	}
	if reserved(net.ParseIP("93.184.216.34")) {
		t.Error("公開アドレスを弾いた")
	}
}

func TestPDFRedirectToInternalAddressIsRefused(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("内部へ転送された") }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL+"/paper.pdf", 302) }))
	defer srv.Close()
	f := New()
	// Only the initial test server may use loopback.
	tr := f.HTTP.Transport.(*http.Transport)
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == srv.Listener.Addr().String() {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		return dial(ctx, network, addr)
	}
	if _, err := f.Web(t.Context(), srv.URL); err == nil || !strings.Contains(err.Error(), "内部のアドレス") {
		t.Fatalf("転送: %v", err)
	}
}
