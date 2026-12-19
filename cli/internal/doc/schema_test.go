package doc_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/testutil"
)

func TestExamplesMatchSchema(t *testing.T) {
	s := testutil.Schemas(t)
	dir := filepath.Join(testutil.SchemaDir(), "examples")
	md, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	if len(md) < 4 {
		t.Fatalf("見本が足りない: %v", md)
	}
	for _, p := range md {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := testutil.ValidateFrontmatter(s, data); err != nil {
			t.Errorf("%s: %v", filepath.Base(p), err)
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, "inbox.json"))
	if err := testutil.ValidateJSON(s["inbox"], data); err != nil {
		t.Errorf("inbox.json: %v", err)
	}
}

func TestSchemaRejectsBadFrontmatter(t *testing.T) {
	s := testutil.Schemas(t)
	bad := map[string]string{
		"type が違う":          "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: memo\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\n---\n",
		"id が ULID でない":     "---\nid: ABC\ntype: note\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\n---\n",
		"video に watch が無い": "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: video\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\nvideo: {id: x}\n---\n",
		"x.id が数字でない":       "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: clip\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\nx: {id: abc}\n---\n",
		"x.source が違う":      "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: clip\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\nx: {id: \"1\", source: foo}\n---\n",
		"x.id が無い":          "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: clip\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\nx: {state: active}\n---\n",
		"x.state が違う":       "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: clip\ncreated: 2026-12-07T09:12:33+09:00\nupdated: 2026-12-07T09:12:33+09:00\nx: {id: \"1\", state: gone}\n---\n",
		"時差が無い":             "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: note\ncreated: 2026-12-07T09:12:33\nupdated: 2026-12-07T09:12:33+09:00\n---\n",
	}
	for name, src := range bad {
		if err := testutil.ValidateFrontmatter(s, []byte(src)); err == nil {
			t.Errorf("%s: 通ってしまった", name)
		}
	}
}

func TestRoundTripKeepsUnknownKeysAndBody(t *testing.T) {
	src := "---\nid: 01jeq3m7k2x9v4t8b6n0c1d5fh\ntype: note\nfuture_key:\n  a: 1\ncreated: 2026-12-07T09:12:33+09:00\n---\n本文\n\n二行目\n"
	d, err := doc.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	d.Set("updated", doc.TS("2026-12-08T00:00:00+09:00"))
	out, err := d.Render()
	if err != nil {
		t.Fatal(err)
	}
	d2, err := doc.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if d2.Body != d.Body || d2.Get("future_key") == nil || d2.String("updated") != "2026-12-08T00:00:00+09:00" {
		t.Fatalf("往復で壊れた:\n%s", out)
	}
	if want := "updated: 2026-12-08T00:00:00+09:00\n"; !strings.Contains(string(out), want) {
		t.Fatalf("日時が引用符つきで出た:\n%s", out)
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{"本文だけ", "---\nid: x\n本文", "---\n- a\n- b\n---\n"} {
		if _, err := doc.Parse([]byte(src)); err == nil {
			t.Errorf("%q が通った", src)
		}
	}
}

func TestParseCRLF(t *testing.T) {
	d, err := doc.Parse([]byte("---\r\nid: x\r\ntype: note\r\n---\r\n本文\r\n"))
	if err != nil || d.String("id") != "x" {
		t.Fatalf("CRLF: %v", err)
	}
}
