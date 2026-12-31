package capture

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/ledongthuc/pdf"
)

func readPDF(body io.Reader, resp *http.Response) (*Result, error) {
	if resp.StatusCode == http.StatusPartialContent {
		return nil, errors.New("PDF の一部しか届かなかった")
	}
	max := int64(50 << 20)
	if value := os.Getenv("TERRIER_MAX_PDF_BYTES"); value != "" {
		n, err := strconv.ParseInt(value, 10, 63)
		if err != nil || n <= 0 {
			return nil, errors.New("TERRIER_MAX_PDF_BYTES には正の整数を指定する")
		}
		max = n
	}
	if resp.ContentLength > max {
		return nil, errors.New("PDF が大きすぎる")
	}
	data, err := io.ReadAll(io.LimitReader(body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("PDF が大きすぎる")
	}
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("PDF を開けなかった: %w", err)
	}
	plain, err := r.GetPlainText()
	if err != nil {
		return nil, fmt.Errorf("PDF の本文が抜けなかった: %w", err)
	}
	var text strings.Builder
	if _, err := io.Copy(&text, plain); err != nil {
		return nil, err
	}
	result := &Result{PDF: data}
	if s := strings.TrimSpace(text.String()); s != "" {
		result.Sections = []Section{{Heading: "本文", Text: s}}
	}
	return result, nil
}
