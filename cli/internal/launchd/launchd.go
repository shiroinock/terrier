// Package launchd renders the launchd plist for `terrier ingest` (design §4.3).
// It only makes text: nothing here loads anything into launchd.
package launchd

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
)

// Label of the ingest agent.
const Label = "dev.shiroinock.terrier.ingest"

// Options of Plist.
type Options struct {
	Binary   string // absolute path of terrier
	Root     string // the library folder (the iCloud container's Documents)
	LogFile  string // absolute path; outside iCloud
	Path     string // PATH for the agent (where yt-dlp is); "" leaves it out
	Interval int    // StartInterval seconds (design: 300)
	Throttle int    // ThrottleInterval seconds (design: 30)
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Plist returns the launchd property list.
func Plist(o Options) (string, error) {
	for name, v := range map[string]string{"Binary": o.Binary, "Root": o.Root, "LogFile": o.LogFile} {
		if !strings.HasPrefix(v, "/") {
			return "", fmt.Errorf("%s は絶対パスで指定する: %q", name, v)
		}
	}
	if o.Interval <= 0 {
		o.Interval = 300
	}
	if o.Throttle <= 0 {
		o.Throttle = 30
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + Label + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>` + esc(o.Binary) + `</string>
    <string>ingest</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>TERRIER_ROOT</key>
    <string>` + esc(o.Root) + `</string>
`)
	if o.Path != "" {
		b.WriteString("    <key>PATH</key>\n    <string>" + esc(o.Path) + "</string>\n")
	}
	fmt.Fprintf(&b, `  </dict>
  <key>StartInterval</key>
  <integer>%d</integer>
  <key>WatchPaths</key>
  <array>
    <string>%s</string>
  </array>
  <key>ThrottleInterval</key>
  <integer>%d</integer>
  <key>ProcessType</key>
  <string>Background</string>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, o.Interval, esc(strings.TrimRight(o.Root, "/")+"/inbox"), o.Throttle, esc(o.LogFile), esc(o.LogFile))
	return b.String(), nil
}
