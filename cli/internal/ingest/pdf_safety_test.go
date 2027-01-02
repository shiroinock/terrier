package ingest

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// hasPDF reports whether some *.pdf directly under dir holds exactly data.
func hasPDF(t *testing.T, dir string, data []byte) bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		got, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(got, data) {
			return true
		}
	}
	return false
}

// 添付フォルダ(資料の .md と同じ名前のフォルダ)が、ライブラリの外を指す symlink のとき、
// PDF も書きかけのファイルも、その先には置かない。
func TestPDFIsNotSavedThroughASymlinkedAttachmentDir(t *testing.T) {
	e := setup(t)
	var hits atomic.Int32
	dir, d := ingestPDF(t, e, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			http.Error(w, "broken", 500)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Write(samplePDF("paper text"))
	})
	checkNoPDF(t, dir, d)
	outside := t.TempDir()
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	// 取得を失敗にするか、別の場所に保存するかは実装が決める。ここで見るのは symlink の先だけ。
	_ = CaptureByID(t.Context(), e.opts(), d.String("id"))
	if hits.Load() < 2 {
		t.Fatalf("PDF を取りに行っていない: 取得回数 %d", hits.Load())
	}
	left, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		var names []string
		for _, f := range left {
			names = append(names, f.Name())
		}
		t.Fatalf("symlink の先(ライブラリの外)に書いた: %v", names)
	}
}

// 保存済みの PDF を、人が同じファイル名のまま編集(注釈を追加)したあとで、同じ PDF をもう一度
// 取得しても、編集した内容と、配信元の PDF の両方が添付フォルダに残る。
func TestRecaptureKeepsAnEditedPDFAndTheOriginal(t *testing.T) {
	e := setup(t)
	data := samplePDF("paper text")
	dir, d := ingestPDF(t, e, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.Write(data)
	})
	checkPDF(t, dir, d, data)
	files, err := filepath.Glob(filepath.Join(dir, "*.pdf"))
	if err != nil || len(files) != 1 {
		t.Fatalf("添付 %v: %v", files, err)
	}
	// PDF の注釈は、ファイルの末尾への追記(incremental update)で保存される。
	edited := append(append([]byte{}, data...), []byte("\n% annotated by a person\n")...)
	if err := os.WriteFile(files[0], edited, 0o644); err != nil {
		t.Fatal(err)
	}
	id := d.String("id")
	if err := CaptureByID(t.Context(), e.opts(), id); err != nil {
		t.Fatal(err)
	}
	if !hasPDF(t, dir, edited) {
		t.Fatal("人が編集した PDF の内容が残っていない")
	}
	if !hasPDF(t, dir, data) {
		t.Fatal("配信元の PDF が残っていない")
	}
	_, d = find(e.items(t), "id", id)
	if d == nil || !captureDone(d) || !strings.Contains(d.Body, "残すメモ") || !strings.Contains(d.Body, "paper text") {
		t.Fatalf("資料: %v", d)
	}
}

// 文字のある PDF を取得したあとで、同じ URL が文字の無い PDF を返すようになったとき、もう一度
// 取得すると、前の PDF から取り出した本文だけが消え、人が書いたメモは残る。
func TestRecaptureOfAPDFThatLostItsTextDropsOnlyTheOldBody(t *testing.T) {
	e := setup(t)
	withText, withoutText := samplePDF("stale text"), samplePDF("")
	var hits atomic.Int32
	dir, d := ingestPDF(t, e, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		if hits.Add(1) == 1 {
			w.Write(withText)
			return
		}
		w.Write(withoutText)
	})
	checkPDF(t, dir, d, withText)
	if !strings.Contains(d.Body, "stale text") {
		t.Fatal(d.Body)
	}
	id := d.String("id")
	if err := CaptureByID(t.Context(), e.opts(), id); err != nil {
		t.Fatal(err)
	}
	_, d = find(e.items(t), "id", id)
	if d == nil || !captureDone(d) {
		t.Fatalf("資料: %v", d)
	}
	if strings.Contains(d.Body, "stale text") {
		t.Fatalf("前の PDF の本文が残っている: %s", d.Body)
	}
	if !strings.Contains(d.Body, "残すメモ") {
		t.Fatalf("メモが消えた: %s", d.Body)
	}
	if !hasPDF(t, dir, withoutText) {
		t.Fatal("新しい PDF が添付されていない")
	}
}
