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

	"context"
	"os/exec"
	"time"
)

func readPDF(ctx context.Context, body io.Reader, resp *http.Response) (*Result, error) {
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
	// pdftotext は途切れた PDF も修復して読めるため、終端を先に確認する。
	if !bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) {
		return nil, errors.New("PDF の終端がない")
	}
	// 圧縮データの展開は取り込み本体と別のプロセスで行う。
	// 受信と同じく長時間止まる資料に備え、抽出にも 45 秒の上限を設ける。
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pdftotext", "-enc", "UTF-8", "-nopgbrk", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("pdftotext を起動できなかった: %w", err)
	}
	const maxText = 10 << 20
	text, readErr := io.ReadAll(io.LimitReader(out, maxText+1))
	if readErr != nil || len(text) > maxText {
		cancel()
	}
	err = cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if len(text) > maxText {
		return nil, errors.New("PDF の本文が大きすぎる")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("PDF の本文が抜けなかった: %w", err)
	}
	result := &Result{PDF: data}
	if s := strings.TrimSpace(string(text)); s != "" {
		result.Sections = []Section{{Heading: "本文", Text: s}}
	}
	return result, nil
}
