package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func output(t *testing.T, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	rerr := run(args)
	os.Stdout = old
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b), rerr
}

// garenne に渡した写しがあれば、置き場が読めなくても読める(投稿・名前・画像は作り物)
func TestShowReadsTheHandedCopyFirst(t *testing.T) {
	const one, two = "01jfa2n4w8k3m5q7r9s1000001", "01jfa2n4w8k3m5q7r9s1000002"
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("TERRIER_ROOT", "")
	put := func(p, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	text := func(id, title string) string {
		return "---\nid: " + id + "\ntype: clip\ntitle: " + title + "\nurl: https://x.com/mihon/status/1\nx:\n  source: api\n  state: active\n---\n" +
			"## 本文\n\n作り物\n\n![画像](https://pbs.twimg.com/media/fake-1-0.jpg)\n\n投稿: 2026-12-01 09:00(JST)\n"
	}
	dir := filepath.Join(tmp, "state/terrier/handed", one)
	item := put(filepath.Join(dir, "item.md"), text(one, "写し"))
	picture := put(filepath.Join(dir, "27d405c9abbaafe9c85e-900x600.jpg"), "x")

	type shown struct {
		Items []struct {
			ID, Title, Path, Handed string
			Pictures                []struct{ File string }
		}
	}
	show := func(args ...string) shown {
		t.Helper()
		s, err := output(t, append([]string{"show", "--json"}, args...)...)
		var v shown
		if err != nil || json.Unmarshal([]byte(s), &v) != nil {
			t.Fatalf("%v: %v %s", args, err, s)
		}
		return v
	}
	// 置き場の場所が分からなくても読める
	got := show(one).Items[0]
	if got.Title != "写し" || got.Path != item || got.Handed == "" || len(got.Pictures) != 1 || got.Pictures[0].File != picture {
		t.Errorf("%+v", got)
	}
	if _, err := output(t, "show", two); err == nil {
		t.Error("写しも置き場も無いのに通った")
	}
	// 写しの無いものは置き場から。並びは頼んだ順。--root は、置き場のものを読む
	root := filepath.Join(tmp, "library")
	put(filepath.Join(root, "items", one+"-a.md"), text(one, "置き場"))
	put(filepath.Join(root, "items", two+"-b.md"), text(two, "二つめ"))
	t.Setenv("TERRIER_ROOT", root)
	if v := show(two, one, two); len(v.Items) != 3 || v.Items[0].Title != "二つめ" || v.Items[0].Handed != "" || v.Items[1].Title != "写し" || v.Items[2].ID != two {
		t.Errorf("%+v", v)
	}
	if v := show(one, "--root", root); v.Items[0].Title != "置き場" || v.Items[0].Handed != "" {
		t.Errorf("%+v", v)
	}
	// 壊れた写しは使わず、置き場を読む
	put(item, "こわれた")
	if v := show(one); v.Items[0].Title != "置き場" {
		t.Errorf("%+v", v)
	}
	// 7日たった写しは消える
	put(item, text(one, "写し"))
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(item, old, old); err != nil {
		t.Fatal(err)
	}
	if v := show(one); v.Items[0].Title != "置き場" {
		t.Errorf("%+v", v)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("7日たった写しが残った")
	}
}
