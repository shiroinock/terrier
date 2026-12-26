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

func TestSummarizePlist(t *testing.T) {
	s, err := Plist(Options{Job: JobSummarize, Binary: "/nix/store/x-terrier/bin/terrier", Root: "/r", LogFile: "/l/summarize.log",
		Path: "/usr/bin:/bin", Claude: "/Users/me/.local/bin/claude"})
	if err != nil {
		t.Fatal(err)
	}
	dec := xml.NewDecoder(strings.NewReader(s))
	dec.Strict = true
	for {
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("XML が壊れている: %v\n%s", err, s)
		}
	}
	for _, want := range []string{"<string>dev.shiroinock.terrier.summarize</string>", "<string>summarize</string>", "<key>StartCalendarInterval</key>",
		"<key>Minute</key>\n    <integer>40</integer>", "<key>TERRIER_CLAUDE</key>\n    <string>/Users/me/.local/bin/claude</string>", "<key>PATH</key>"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q が無い:\n%s", want, s)
		}
	}
	for _, not := range []string{"WatchPaths", "StartInterval", "<string>ingest</string>"} {
		if strings.Contains(s, not) {
			t.Errorf("%q がある:\n%s", not, s)
		}
	}
	if _, err := Plist(Options{Job: JobSummarize, Binary: "/b", Root: "/r", LogFile: "/l", Claude: "claude"}); err == nil {
		t.Error("claude の相対パスが通った")
	}
	if _, err := Plist(Options{Job: "x", Binary: "/b", Root: "/r", LogFile: "/l"}); err == nil {
		t.Error("知らない仕事が通った")
	}
	if s, _ := Plist(Options{Job: JobSummarize, Binary: "/b", Root: "/r", LogFile: "/l"}); strings.Contains(s, "TERRIER_CLAUDE") {
		t.Error("claude を指さないのに環境変数がある")
	}
}

func TestXSyncPlist(t *testing.T) {
	s, err := Plist(Options{Job: JobXSync, Binary: "/nix/store/x-terrier/bin/terrier", Root: "/r", LogFile: "/l/x-sync.log", Path: "/usr/bin:/bin"})
	if err != nil {
		t.Fatal(err)
	}
	dec := xml.NewDecoder(strings.NewReader(s))
	dec.Strict = true
	for {
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("XML が壊れている: %v\n%s", err, s)
		}
	}
	for _, want := range []string{"<string>dev.shiroinock.terrier.x-sync</string>", "<string>/nix/store/x-terrier/bin/terrier</string>\n    <string>x</string>\n    <string>sync</string>",
		"<key>StartCalendarInterval</key>\n  <array>", "<integer>3</integer>", "<integer>9</integer>", "<integer>15</integer>", "<integer>21</integer>",
		"<key>Minute</key>\n      <integer>20</integer>", "<key>TERRIER_ROOT</key>", "<key>PATH</key>", "x-sync.log</string>", "<string>Background</string>"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q が無い:\n%s", want, s)
		}
	}
	if n := strings.Count(s, "<key>Hour</key>"); n != 4 {
		t.Errorf("時刻が %d 個", n)
	}
	for _, not := range []string{"WatchPaths", "StartInterval", "TERRIER_CLAUDE", "<string>ingest</string>"} {
		if strings.Contains(s, not) {
			t.Errorf("%q がある:\n%s", not, s)
		}
	}
	// ingest の plist は今までどおり(引数は 1 つ)
	ing, _ := Plist(Options{Binary: "/b", Root: "/r", LogFile: "/l"})
	if !strings.Contains(ing, "<string>/b</string>\n    <string>ingest</string>\n  </array>") {
		t.Errorf("ingest の引数が変わった:\n%s", ing)
	}
}

func TestXDGPlacesAreHandedToTheAgentOnlyWhenGiven(t *testing.T) {
	for _, job := range []string{JobIngest, JobSummarize, JobXSync} {
		s, err := Plist(Options{Job: job, Binary: "/b", Root: "/r", LogFile: "/l", StateHome: "/home/me/state", CacheHome: "/home/me/cache"})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"<key>XDG_STATE_HOME</key>\n    <string>/home/me/state</string>", "<key>XDG_CACHE_HOME</key>\n    <string>/home/me/cache</string>"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: %q が無い", job, want)
			}
		}
		plain, _ := Plist(Options{Job: job, Binary: "/b", Root: "/r", LogFile: "/l"})
		if strings.Contains(plain, "XDG_") {
			t.Errorf("%s: 指していないのに XDG がある", job)
		}
	}
	if _, err := Plist(Options{Binary: "/b", Root: "/r", LogFile: "/l", StateHome: "state"}); err == nil {
		t.Error("相対の StateHome が通った")
	}
}

func TestTokenStoreIsHandedToTheAgentOnlyWhenGiven(t *testing.T) {
	s, err := Plist(Options{Job: JobXSync, Binary: "/b", Root: "/r", LogFile: "/l", TokenStore: "file"})
	if err != nil || !strings.Contains(s, "<key>TERRIER_X_TOKEN_STORE</key>\n    <string>file</string>") {
		t.Fatalf("%v\n%s", err, s)
	}
	if plain, _ := Plist(Options{Job: JobXSync, Binary: "/b", Root: "/r", LogFile: "/l"}); strings.Contains(plain, "TOKEN_STORE") {
		t.Error("指していないのにある")
	}
	if _, err := Plist(Options{Job: JobXSync, Binary: "/b", Root: "/r", LogFile: "/l", TokenStore: "disk"}); err == nil {
		t.Error("知らない置き場が通った")
	}
}

func TestXRescanPlistIsStartedDailyAndRunsTheRescan(t *testing.T) {
	s, err := Plist(Options{Job: JobXRescan, Binary: "/nix/store/x-terrier/bin/terrier", Root: "/r", LogFile: "/l/x-rescan.log", StateHome: "/s", TokenStore: "file"})
	if err != nil {
		t.Fatal(err)
	}
	dec := xml.NewDecoder(strings.NewReader(s))
	dec.Strict = true
	for {
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("XML が壊れている: %v\n%s", err, s)
		}
	}
	for _, want := range []string{"<string>dev.shiroinock.terrier.x-rescan</string>", "<string>/nix/store/x-terrier/bin/terrier</string>\n    <string>x</string>\n    <string>rescan</string>",
		"<key>StartCalendarInterval</key>\n  <dict>\n    <key>Hour</key>\n    <integer>5</integer>\n    <key>Minute</key>\n    <integer>20</integer>",
		"<key>XDG_STATE_HOME</key>", "<key>TERRIER_X_TOKEN_STORE</key>", "<string>Background</string>"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q が無い:\n%s", want, s)
		}
	}
	for _, not := range []string{"WatchPaths", "StartInterval", "<string>sync</string>", "TERRIER_CLAUDE"} {
		if strings.Contains(s, not) {
			t.Errorf("%q がある:\n%s", not, s)
		}
	}
	if _, err := Plist(Options{Job: JobXRescan, Binary: "/b", Root: "/r", LogFile: "/l", Claude: "/c"}); err != nil {
		t.Errorf("Claude は summarize のときだけ使う(ここでは無視): %v", err)
	}
}
