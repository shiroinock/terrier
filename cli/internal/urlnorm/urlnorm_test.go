package urlnorm

import "testing"

func TestNormalize(t *testing.T) {
	same := [][2]string{
		{"https://Example.com/a/?utm_source=x&b=2&a=1#frag", "https://example.com/a?a=1&b=2"},
		{"https://example.com/", "https://example.com"},
		{"https://example.com:443/p", "https://example.com/p"},
		{"https://youtu.be/dQw4w9WgXcQ?t=10", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=x"},
		{"https://www.youtube.com/shorts/dQw4w9WgXcQ", "https://m.youtube.com/watch?v=dQw4w9WgXcQ"},
		{"https://twitter.com/a/status/123?s=20", "https://x.com/b/status/123"},
	}
	for _, c := range same {
		a, err1 := Normalize(c[0])
		b, err2 := Normalize(c[1])
		if err1 != nil || err2 != nil || a.Key != b.Key {
			t.Errorf("%s / %s: %v %v %v", c[0], c[1], a, b, err1)
		}
	}
	a, _ := Normalize("https://example.com/a?id=1")
	b, _ := Normalize("https://example.com/a?id=2")
	if a.Key == b.Key {
		t.Error("別のクエリが同じになった")
	}
	if r, _ := Normalize("https://youtu.be/dQw4w9WgXcQ"); r.Kind != YouTube || r.ID != "dQw4w9WgXcQ" {
		t.Errorf("%+v", r)
	}
	for _, bad := range []string{"ftp://example.com/a", "file:///etc/passwd", "javascript:alert(1)", "example.com", "http:///x"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("%q が通った", bad)
		}
	}
	if !IsShortsURL("https://www.youtube.com/shorts/dQw4w9WgXcQ") || IsShortsURL("https://example.com/shorts/x") {
		t.Error("IsShortsURL")
	}
}
