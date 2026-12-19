package xseen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMissingFileIsEmptyAndNothingIsWrittenForIt(t *testing.T) {
	root := t.TempDir()
	s, err := Load(root)
	if err != nil || s.Len() != 0 || s.Has("1") {
		t.Fatalf("%v %v", s, err)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(Path(root)); !os.IsNotExist(err) {
		t.Error("空の控えのファイルを作った")
	}
}

func TestRoundTripTombstoneAndUnknownLines(t *testing.T) {
	root := t.TempDir()
	p := Path(root)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	src := "# 控え\n1869000000000000001\t2026-12-21T09:20:11+09:00\t01jfa2n4w8k3m5q7r9s1t2v6xz\n" +
		"1869000000000000002\t2026-12-21T09:20:12+09:00\t\n" + // 墓標
		"1869000000000000001\t2030-01-01T00:00:00+09:00\tother\n" + // 重複: 先の行が勝つ
		"abc\tx\ty\n" + // 読めない行は残す
		"\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if s.Len() != 2 || s.Skipped != 1 || !s.Has("1869000000000000002") {
		t.Fatalf("%d %d", s.Len(), s.Skipped)
	}
	if e, _ := s.Get("1869000000000000001"); e.ItemID != "01jfa2n4w8k3m5q7r9s1t2v6xz" || e.At != "2026-12-21T09:20:11+09:00" {
		t.Errorf("%+v", e)
	}
	if e, _ := s.Get("1869000000000000002"); e.ItemID != "" {
		t.Errorf("墓標に資料の id が付いた: %+v", e)
	}
	s.Add("1869000000000000003", time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), "item3")
	s.Add("1869000000000000001", time.Now(), "")   // 空の id では変えない
	s.Add("1869000000000000002", time.Now(), "n2") // 墓標に資料が戻る
	s.Add("not-a-number", time.Now(), "x")         // 数字でない id は入れない
	s.ForgetItem("1869000000000000003")
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	want := "# 控え\nabc\tx\ty\n" +
		"1869000000000000001\t2026-12-21T09:20:11+09:00\t01jfa2n4w8k3m5q7r9s1t2v6xz\n" +
		"1869000000000000002\t2026-12-21T09:20:12+09:00\tn2\n" +
		"1869000000000000003\t2026-12-22T09:00:00+09:00\t\n" +
		"1869000000000000001\t2030-01-01T00:00:00+09:00\tother\n" // 重複の行は、あとに残す(先の行が勝つまま)
	if string(b) != want {
		t.Errorf("書き戻し:\n%s\n--- want\n%s", b, want)
	}
	again, _ := Load(root)
	if strings.Count(string(b), "\n") != 6 || again.Len() != 3 {
		t.Errorf("読み直し: %d", again.Len())
	}
}
