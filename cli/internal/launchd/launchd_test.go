package launchd

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestPlist(t *testing.T) {
	s, err := Plist(Options{Binary: "/nix/store/x-terrier/bin/terrier", Root: "/Users/me/Library/Mobile Documents/iCloud~dev~shiroinock~terrier/Documents",
		LogFile: "/Users/me/Library/Logs/terrier/ingest.log", Path: "/usr/bin:/bin"})
	if err != nil {
		t.Fatal(err)
	}
	dec := xml.NewDecoder(strings.NewReader(s))
	dec.Strict = true
	dec.Entity = xml.HTMLEntity
	for {
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("XML が壊れている: %v\n%s", err, s)
		}
	}
	for _, want := range []string{"<string>dev.shiroinock.terrier.ingest</string>", "<string>ingest</string>", "<integer>300</integer>",
		"<integer>30</integer>", "Documents/inbox</string>", "<key>TERRIER_ROOT</key>", "<string>Background</string>", "ingest.log</string>"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q が無い:\n%s", want, s)
		}
	}
	if _, err := Plist(Options{Binary: "terrier", Root: "/r", LogFile: "/l"}); err == nil {
		t.Error("相対パスが通った")
	}
	s, _ = Plist(Options{Binary: "/b&b", Root: "/r<>", LogFile: "/l"})
	if strings.Contains(s, "b&b") || strings.Contains(s, "r<>") {
		t.Error("エスケープされていない")
	}
}
