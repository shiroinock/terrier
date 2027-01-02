package ingest

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// 添付のフォルダを開いてから同一性を確認し、以後はその中だけで作業する。
func savePDF(path string, data []byte) error {
	dir := strings.TrimSuffix(path, ".md")
	if err := os.Mkdir(dir, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("PDF の添付先がフォルダではない")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		return errors.New("PDF の添付先が変わった")
	}

	// 一時ファイルを閉じた後、未使用の名前にだけ公開する。rename では
	// 確認後に同期された利用者のファイルを上書きしてしまう。
	tmp := ".terrier-" + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}

	sum := sha256.Sum256(data)
	base := fmt.Sprintf("terrier-%x", sum)
	for n := 0; ; n++ {
		name := base + ".pdf"
		if n > 0 {
			name = fmt.Sprintf("%s-%d.pdf", base, n)
		}
		err := root.Link(tmp, name)
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		// 注釈などで中身が変わっていたら別名にする。同じ版は増やさない。
		fi, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() || fi.Size() != int64(len(data)) {
			continue
		}
		existing, err := root.Open(name)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, io.LimitReader(existing, int64(len(data))+1))
		existing.Close()
		if err != nil {
			return err
		}
		if bytes.Equal(h.Sum(nil), sum[:]) {
			return nil
		}
	}
}
