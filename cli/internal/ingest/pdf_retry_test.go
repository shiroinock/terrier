package ingest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
)

// PDF を保存できなかった旧バージョンが、PDF の URL に 4 回失敗して残した資料の取り直し。
//
// 旧バージョンは PDF を受け取ると capture.error に「HTML ではない(application/pdf)」と書き、
// 4 回目の失敗(attempts: 4)で自動の取り直しをやめた。いまのバージョンは PDF を保存できるが、
// その資料を自動では取り直さない。アプリが inbox/retry-pdf-<資料の id>-<attempts>.request
// (空のファイル)を置いたときだけ、次の Run が 1 回だけ取り直す。

const (
	retryPDFID      = "01hx2kq8w3e5r7t9y1v3j5m7pa"
	oldPDFError     = "HTML ではない(application/pdf)"
	oldPDFAttempts  = 4
	retryPDFMemo    = "人が書いたメモ"
	retryPDFOldFile = "person-notes.txt"
)

// pdfServer は PDF を返すサーバーを立て、URL と、取りに来た回数を返す。
func pdfServer(t *testing.T, serve http.HandlerFunc) (string, *atomic.Int32) {
	t.Helper()
	hits := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		serve(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/paper", hits
}

// writeOldClip は、旧バージョンが残した形の clip を items に直接書き、その .md のパスを返す。
// capture.at は e.now の 1 か月以上前なので、待ち時間が理由で取り直さない、ということは無い。
func writeOldClip(t *testing.T, e *env, url, state, captureErr string, attempts int) string {
	t.Helper()
	errLine := "null"
	if captureErr != "" {
		errLine = fmt.Sprintf("%q", captureErr)
	}
	src := "---\n" +
		"id: " + retryPDFID + "\n" +
		"type: clip\n" +
		"title: 旧バージョンで失敗した PDF\n" +
		fmt.Sprintf("url: %q\n", url) +
		"status: inbox\n" +
		"collections: []\n" +
		"tags: []\n" +
		"created: 2026-11-01T09:00:00+09:00\n" +
		"updated: 2026-11-02T09:10:00+09:00\n" +
		"capture:\n" +
		"  state: " + state + "\n" +
		"  at: 2026-11-02T09:10:00+09:00\n" +
		"  error: " + errLine + "\n" +
		fmt.Sprintf("  attempts: %d\n", attempts) +
		"---\n" +
		"## メモ\n\n" + retryPDFMemo + "\n"
	p := filepath.Join(e.root, "items", "clip", "2026", "11", retryPDFID+"-old-pdf.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// requestPDFRetry は、アプリが置く依頼のファイル inbox/retry-pdf-<id>-<attempts>.request を
// 空で置く(すでにあれば空で置き直す)。
func requestPDFRetry(t *testing.T, e *env, attempts int) string {
	t.Helper()
	p := filepath.Join(e.root, "inbox", fmt.Sprintf("retry-pdf-%s-%d.request", retryPDFID, attempts))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func runIngest(t *testing.T, e *env) {
	t.Helper()
	e.now = e.now.Add(time.Minute)
	if _, err := Run(t.Context(), e.opts()); err != nil {
		t.Fatal(err)
	}
}

func readRetryItem(t *testing.T, path string) *doc.Doc {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	d, err := doc.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// 依頼が無い Run では取り直さない。依頼を置いたあとの Run で 1 回だけ取り直し、PDF の添付・
// PDF から取り出した本文・人が書いたメモ・人が添付フォルダに置いたファイルが、すべて残る。
// そのあとは、依頼のファイルが残っていても、同じ依頼を置き直しても、取りに行かない。
func TestOldFailedPDFIsRetriedOnceOnRequest(t *testing.T) {
	e := setup(t)
	data := samplePDF("retried paper text")
	url, hits := pdfServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.Write(data)
	})
	path := writeOldClip(t, e, url, "failed", oldPDFError, oldPDFAttempts)
	dir := strings.TrimSuffix(path, ".md")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, retryPDFOldFile), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 依頼が無いうちは、何度 Run しても、どれだけ時間がたっても、取りに行かない
	runIngest(t, e)
	e.now = e.now.Add(100 * 24 * time.Hour)
	runIngest(t, e)
	if n := hits.Load(); n != 0 {
		t.Fatalf("依頼が無いのに取りに行った: 取得回数 %d", n)
	}
	if d := readRetryItem(t, path); captureDone(d) || captureAttempts(d) != oldPDFAttempts {
		t.Fatalf("依頼が無いのに資料が変わった: done=%v attempts=%d", captureDone(d), captureAttempts(d))
	}

	// 依頼を置くと、次の Run が 1 回だけ取り直す
	requestPDFRetry(t, e, oldPDFAttempts)
	runIngest(t, e)
	if n := hits.Load(); n != 1 {
		t.Fatalf("依頼のあとの Run の取得回数 %d(1 のはず)", n)
	}
	d := readRetryItem(t, path)
	if !captureDone(d) {
		t.Fatalf("取り直したのに capture.state が done でない: error=%q", d.Nested("capture", "error"))
	}
	if !hasPDF(t, dir, data) {
		t.Fatal("PDF が添付フォルダに保存されていない")
	}
	if !strings.Contains(d.Body, "retried paper text") {
		t.Fatalf("PDF から取り出した本文が無い: %s", d.Body)
	}
	if !strings.Contains(d.Body, retryPDFMemo) {
		t.Fatalf("メモが消えた: %s", d.Body)
	}
	if b, err := os.ReadFile(filepath.Join(dir, retryPDFOldFile)); err != nil || string(b) != "keep me" {
		t.Fatalf("人が添付フォルダに置いたファイルが残っていない: %q %v", b, err)
	}

	// 取り直しが済んだあとは、依頼のファイルが残っていても、置き直しても、取りに行かない
	runIngest(t, e)
	requestPDFRetry(t, e, oldPDFAttempts)
	runIngest(t, e)
	e.now = e.now.Add(100 * 24 * time.Hour)
	runIngest(t, e)
	if n := hits.Load(); n != 1 {
		t.Fatalf("取り直しが済んだあとも取りに行った: 取得回数 %d", n)
	}
	d = readRetryItem(t, path)
	if !captureDone(d) || !hasPDF(t, dir, data) || !strings.Contains(d.Body, "retried paper text") || !strings.Contains(d.Body, retryPDFMemo) {
		t.Fatalf("取り直した結果が、あとの Run で変わった: done=%v body=%s", captureDone(d), d.Body)
	}
}

// 依頼があっても取り直さない資料。取りに行けば PDF が返るサーバーを立てておき、取得回数が 0 のまま
// で、capture の state・error・attempts が変わらないことを見る。
func TestPDFRetryRequestIsIgnoredForOtherItems(t *testing.T) {
	cases := []struct {
		name       string
		state      string
		captureErr string
		attempts   int
		requested  int // 依頼のファイル名に書く回数
	}{
		{"timeout で失敗した資料", "failed", `Get "http://example.invalid/paper": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`, 4, 4},
		{"HTTP 404 で失敗した資料", "failed", "HTTP 404", 4, 4},
		{"PDF 以外の形式で失敗した資料", "failed", "HTML ではない(image/png)", 4, 4},
		{"依頼の回数が資料の attempts より古い", "failed", oldPDFError, 4, 3},
		{"取り直しが済んでいる資料", "done", "", 4, 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			url, hits := pdfServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/pdf")
				w.Write(samplePDF("must not be fetched"))
			})
			path := writeOldClip(t, e, url, c.state, c.captureErr, c.attempts)
			before := readRetryItem(t, path)

			requestPDFRetry(t, e, c.requested)
			runIngest(t, e)
			requestPDFRetry(t, e, c.requested)
			e.now = e.now.Add(100 * 24 * time.Hour)
			runIngest(t, e)

			if n := hits.Load(); n != 0 {
				t.Fatalf("取り直さないはずの資料を取りに行った: 取得回数 %d", n)
			}
			after := readRetryItem(t, path)
			for _, k := range []string{"state", "error", "attempts"} {
				if b, a := before.Nested("capture", k), after.Nested("capture", k); b != a {
					t.Fatalf("capture.%s が変わった: %q → %q", k, b, a)
				}
			}
			if strings.Contains(after.Body, "must not be fetched") || !strings.Contains(after.Body, retryPDFMemo) {
				t.Fatalf("本文が変わった: %s", after.Body)
			}
			if files, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(path, ".md"), "*.pdf")); len(files) != 0 {
				t.Fatalf("PDF が保存された: %v", files)
			}
		})
	}
}

// 依頼で取り直した 1 回が、また失敗したとき。失敗は資料に残り(done にならず、メモは残る)、
// そのあとは、依頼のファイルが残っていても、同じ依頼を置き直しても、取りに行かない。
func TestPDFRetryThatFailsAgainIsNotRepeated(t *testing.T) {
	e := setup(t)
	url, hits := pdfServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", 500)
	})
	path := writeOldClip(t, e, url, "failed", oldPDFError, oldPDFAttempts)

	requestPDFRetry(t, e, oldPDFAttempts)
	runIngest(t, e)
	if n := hits.Load(); n != 1 {
		t.Fatalf("依頼のあとの Run の取得回数 %d(1 のはず)", n)
	}
	d := readRetryItem(t, path)
	if captureDone(d) || !strings.Contains(d.Body, retryPDFMemo) {
		t.Fatalf("失敗した取り直しのあとの資料: done=%v body=%s", captureDone(d), d.Body)
	}

	// 依頼のファイルが残っていても(実装が消していれば無いまま)、取りに行かない
	runIngest(t, e)
	e.now = e.now.Add(100 * 24 * time.Hour)
	runIngest(t, e)
	if n := hits.Load(); n != 1 {
		t.Fatalf("失敗した取り直しを繰り返した: 取得回数 %d", n)
	}
	// 同じ依頼を置き直しても、取りに行かない
	requestPDFRetry(t, e, oldPDFAttempts)
	runIngest(t, e)
	e.now = e.now.Add(100 * 24 * time.Hour)
	runIngest(t, e)
	if n := hits.Load(); n != 1 {
		t.Fatalf("同じ依頼の置き直しで、失敗した取り直しを繰り返した: 取得回数 %d", n)
	}
	if d := readRetryItem(t, path); captureDone(d) || !strings.Contains(d.Body, retryPDFMemo) {
		t.Fatalf("繰り返さなかったあとの資料: done=%v body=%s", captureDone(d), d.Body)
	}
}
