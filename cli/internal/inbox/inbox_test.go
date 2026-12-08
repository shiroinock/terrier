package inbox

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWriteParseList(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 7, 0, 12, 33, 0, time.UTC)
	p, err := Write(root, Entry{URL: "https://example.com/a", Note: "メモ", Collections: []string{"機械学習"}, Tags: []string{"x"}, Source: "cli"}, "my mac!", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(p), "20261207T001233Z-my-mac--") {
		t.Errorf("名前: %s", p)
	}
	e, err := Parse(p)
	if err != nil || e.URL != "https://example.com/a" || e.Note != "メモ" || e.Collections[0] != "機械学習" {
		t.Fatalf("%+v %v", e, err)
	}
	txt := filepath.Join(root, "inbox", "20261207T000000Z-sc-aaaa.txt")
	_ = os.WriteFile(txt, []byte("https://example.com/b\r\nメモ1\r\nメモ2\r\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "inbox", ".hidden.json"), []byte("{}"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "inbox", "done"), 0o755)
	l, _ := List(root)
	if len(l) != 2 || l[0] != txt {
		t.Fatalf("List=%v", l)
	}
	if e, err := Parse(txt); err != nil || e.URL != "https://example.com/b" || e.Note != "メモ1\nメモ2" {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := Write(root, Entry{}, "x", now); err == nil {
		t.Error("空の項目が通った")
	}
	if _, err := Write(root, Entry{URL: "ftp://x"}, "x", now); err == nil {
		t.Error("ftp が通った")
	}
	if l, err := List(t.TempDir()); err != nil || len(l) != 0 {
		t.Errorf("受付箱が無い: %v %v", l, err)
	}
}

// iPhone のショートカットが書く形(辞書→テキスト: タブ字下げ・/ を \/ に逃がす・空のメモ)。
func TestParseShortcutOutput(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "inbox")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "20261207T091233-iphone-4821.json")
	src := "{\n\t\"v\" : 1,\n\t\"url\" : \"https:\\/\\/example.com\\/articles\\/fast?utm_source=x\",\n\t\"note\" : \"\",\n\t\"source\" : \"ios-shortcut\",\n\t\"created\" : \"2026-12-07T09:12:33+09:00\"\n}"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := Parse(p)
	if err != nil {
		t.Fatal(err)
	}
	if e.URL != "https://example.com/articles/fast?utm_source=x" || e.Source != "ios-shortcut" || e.Note != "" || e.Created != "2026-12-07T09:12:33+09:00" {
		t.Fatalf("%+v", e)
	}
	list, _ := List(root)
	if len(list) != 1 {
		t.Fatalf("List: %v", list)
	}
	// メモが空で URL も無ければ受け付けない(ショートカットが URL を取れなかったとき)
	bad := filepath.Join(dir, "20261207T091234-iphone-0000.json")
	if err := os.WriteFile(bad, []byte("{\"v\":1,\"url\":\"\",\"note\":\"\"}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(bad); err == nil {
		t.Fatal("URL もメモも無いのに通った")
	}
}

func TestParseAcceptsNumberFormsOfV(t *testing.T) {
	dir := t.TempDir()
	for i, v := range []string{`1`, `1.0`, `"1"`} {
		p := filepath.Join(dir, "a"+strconv.Itoa(i)+".json")
		if err := os.WriteFile(p, []byte(`{"v":`+v+`,"url":"https://example.com/"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if e, err := Parse(p); err != nil || e.V != 1 {
			t.Errorf("v=%s: %v %+v", v, err, e)
		}
	}
	p := filepath.Join(dir, "b.json")
	if err := os.WriteFile(p, []byte(`{"v":2,"url":"https://example.com/"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(p); err == nil {
		t.Error("v=2 が通った")
	}
}
