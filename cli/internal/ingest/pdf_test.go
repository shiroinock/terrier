package ingest

import (
	"bytes"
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
	"github.com/shiroinock/terrier/cli/internal/inbox"
)

func samplePDF(text string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	stream := "BT /F1 12 Tf 20 40 Td (" + text + ") Tj ET"
	if text == "" {
		stream = "0 0 10 10 re f"
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	var xref bytes.Buffer
	for i, obj := range objects {
		fmt.Fprintf(&xref, "%010d 00000 n \n", b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&b, "xref\n0 6\n0000000000 65535 f \n%strailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref.String(), b.Len())
	return b.Bytes()
}

func ingestPDF(t *testing.T, e *env, serve http.HandlerFunc) (string, *doc.Doc) {
	t.Helper()
	srv := httptest.NewServer(serve)
	t.Cleanup(srv.Close)
	url := srv.URL + "/paper"
	e.add(t, inbox.Entry{URL: url, Note: "残すメモ"})
	if _, err := Run(t.Context(), e.opts()); err != nil {
		t.Fatal(err)
	}
	p, d := find(e.items(t), "url", url)
	if d == nil {
		t.Fatal("資料がない")
	}
	return strings.TrimSuffix(filepath.Join(e.root, p), ".md"), d
}

func checkPDF(t *testing.T, dir string, d *doc.Doc, data []byte) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.pdf"))
	if err != nil || len(files) != 1 {
		t.Fatalf("添付 %v: %v", files, err)
	}
	got, err := os.ReadFile(files[0])
	if err != nil || !bytes.Equal(got, data) || !captureDone(d) || !strings.Contains(d.Body, "残すメモ") {
		t.Fatalf("添付・本文: %v %s", err, d.Body)
	}
}

func TestPDFIsSavedAsAttachmentAndTextExtracted(t *testing.T) {
	data := samplePDF("paper text")
	dir, d := ingestPDF(t, setup(t), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.Write(data)
	})
	checkPDF(t, dir, d, data)
	if !strings.Contains(d.Body, "paper text") {
		t.Fatal(d.Body)
	}
}

func TestPDFIsDetectedByContentNotByURLSuffix(t *testing.T) {
	e := setup(t)
	data := samplePDF("paper")
	dir, d := ingestPDF(t, e, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
	})
	checkPDF(t, dir, d, data)
	res, err := e.fetcher.Web(t.Context(), e.srv.URL+"/article.pdf")
	if err != nil || !strings.Contains(res.Title, "推論") {
		t.Fatalf("HTML: %v %v", res, err)
	}
}

func TestPDFWithoutTextIsSavedAndNotRetried(t *testing.T) {
	e := setup(t)
	var hits atomic.Int32
	data := samplePDF("")
	dir, d := ingestPDF(t, e, func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.Write(data) })
	checkPDF(t, dir, d, data)
	e.now = e.now.Add(48 * time.Hour)
	if _, err := Run(t.Context(), e.opts()); err != nil || hits.Load() != 1 {
		t.Fatalf("取得回数 %d: %v", hits.Load(), err)
	}
}

func checkNoPDF(t *testing.T, dir string, d *doc.Doc) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if (err != nil && !os.IsNotExist(err)) || len(files) != 0 || captureAttempts(d) != 1 || captureDone(d) {
		t.Fatalf("添付 %v: %v, attempts=%d", files, err, captureAttempts(d))
	}
}

func TestPDFOverTheSizeLimitIsNotSaved(t *testing.T) {
	t.Setenv("TERRIER_MAX_PDF_BYTES", "100")
	dir, d := ingestPDF(t, setup(t), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.(http.Flusher).Flush()
		w.Write(samplePDF("paper"))
	})
	checkNoPDF(t, dir, d)
}

func TestInterruptedPDFDownloadLeavesNoPartialFile(t *testing.T) {
	dir, d := ingestPDF(t, setup(t), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "5000")
		w.Write(samplePDF("partial"))
	})
	checkNoPDF(t, dir, d)
}

func TestFailedPDFItemIsFixedByCapture(t *testing.T) {
	e := setup(t)
	data := samplePDF("recovered")
	var hits atomic.Int32
	dir, d := ingestPDF(t, e, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			http.Error(w, "broken", 500)
			return
		}
		w.Write(data)
	})
	checkNoPDF(t, dir, d)
	id := d.String("id")
	if err := CaptureByID(t.Context(), e.opts(), id); err != nil {
		t.Fatal(err)
	}
	_, d = find(e.items(t), "id", id)
	checkPDF(t, dir, d, data)
	if !strings.Contains(d.Body, "recovered") {
		t.Fatal(d.Body)
	}
}

func TestPDFWithPaddingAfterEOF(t *testing.T) {
	data := append(samplePDF("padded"), 0, 0)
	dir, d := ingestPDF(t, setup(t), func(w http.ResponseWriter, r *http.Request) { w.Write(data) })
	checkPDF(t, dir, d, data)
	if !strings.Contains(d.Body, "padded") {
		t.Fatal(d.Body)
	}
}
