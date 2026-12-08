package slug

import (
	"strings"
	"testing"
)

func TestMake(t *testing.T) {
	cases := map[string]string{
		"Transformer/推論: 速くする": "Transformer-推論-速くする",
		"  a  b  ":             "a-b",
		"":                     "",
		"???":                  "",
		"ガ":                    "ガ", // NFD の「ガ」は NFC にそろう
	}
	for in, want := range cases {
		if got := Make(in); got != want {
			t.Errorf("Make(%q)=%q want %q", in, got, want)
		}
	}
	if n := len([]rune(Make(strings.Repeat("あ", 100)))); n != Max {
		t.Errorf("長さ %d", n)
	}
	if got := FileName("id1", ""); got != "id1.md" {
		t.Errorf("FileName=%s", got)
	}
}
