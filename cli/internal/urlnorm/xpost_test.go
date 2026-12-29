package urlnorm

import "testing"

func TestIsXPost(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://x.com/a/status/12": true, "https://mobile.twitter.com/a/statuses/12?s=20": true, "https://X.com/i/web/status/12": true,
		"https://x.com/a": false, "https://example.com/x.com/a/status/12": false, "": false,
		"https://x.com/intent/tweet?url=https://x.com/a/status/12": false,
	} {
		if IsXPost(raw) != want {
			t.Errorf("%q", raw)
		}
	}
}
