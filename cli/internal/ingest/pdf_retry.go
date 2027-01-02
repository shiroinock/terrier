package ingest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/ulid"
	"github.com/shiroinock/terrier/cli/internal/urlnorm"
)

var pdfRequestName = regexp.MustCompile(`^retry-pdf-([a-z0-9]{26})-([1-9][0-9]*)\.request$`)

// 依頼には URL やファイルのパスを持たせない。同期された依頼が古い場合に
// 備えて、索引だけでなく資料の現在の失敗理由と回数を確かめる。
func (o *Options) requestedPDFs(lib *Library) ([]index.ItemRef, error) {
	dir := filepath.Join(o.Root, "inbox")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var refs map[string]index.ItemRef
	var pending []index.ItemRef
	for _, entry := range entries {
		m := pdfRequestName.FindStringSubmatch(entry.Name())
		if m == nil || !ulid.Valid(m[1]) || !entry.Type().IsRegular() {
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() != 0 {
			continue
		}
		if refs == nil {
			refs = make(map[string]index.ItemRef, len(lib.items))
			for _, ref := range lib.items {
				refs[ref.ID] = ref
			}
		}
		ref, ok := refs[m[1]]
		if !ok {
			continue
		} // 資料がまだ同期されていない
		request := filepath.Join(dir, entry.Name())
		if n > maxRetries && ref.Type == "clip" && ref.CaptureState == "failed" && ref.Attempts == n {
			pending = append(pending, ref)
		} else if ref.Attempts >= n || ref.CaptureState == "done" {
			if err := o.done(request, o.now()); err != nil {
				o.logf("古い PDF 依頼を移せない: %v", err)
			}
		}
	}
	return pending, nil
}

func (o *Options) takePDFRequest(ref index.ItemRef, d *doc.Doc) (bool, error) {
	name := fmt.Sprintf("retry-pdf-%s-%d.request", ref.ID, ref.Attempts)
	if err := o.done(filepath.Join(o.Root, "inbox", name), o.now()); err != nil {
		return false, err
	}
	key, err := urlnorm.Normalize(d.String("url"))
	return err == nil && key.Kind == urlnorm.Web && d.String("id") == ref.ID && d.String("type") == "clip" &&
		d.Nested("capture", "state") == "failed" && captureAttempts(d) == ref.Attempts &&
		legacyPDFError(d.Nested("capture", "error")), nil
}

func legacyPDFError(msg string) bool {
	ct, ok := strings.CutPrefix(msg, "HTML ではない(")
	if !ok || !strings.HasSuffix(ct, ")") {
		return false
	}
	kind, _, _ := strings.Cut(strings.TrimSuffix(ct, ")"), ";")
	return strings.EqualFold(strings.TrimSpace(kind), "application/pdf")
}
