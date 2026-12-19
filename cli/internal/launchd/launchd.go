// Package launchd renders the launchd plists for `terrier ingest` and `terrier summarize`.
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

// SummarizeLabel is the label of the summarize agent.
const SummarizeLabel = "dev.shiroinock.terrier.summarize"

// Jobs of Options.Job.
const (
	JobIngest    = "ingest"
	JobSummarize = "summarize"
)

// Options of Plist.
type Options struct {
	Job      string // JobIngest (default) or JobSummarize: once an hour, at minute 40
	Claude   string // JobSummarize: absolute path of claude, passed as TERRIER_CLAUDE; "" leaves it to PATH
	Binary   string // absolute path of terrier
	Root     string // the library folder (the iCloud container's Documents)
	LogFile  string // absolute path; outside iCloud
	Path     string // PATH for the agent (where yt-dlp is); "" leaves it out
	Interval int    // StartInterval seconds (300)
	Throttle int    // ThrottleInterval seconds (30)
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
	switch o.Job {
	case "", JobIngest:
		o.Job = JobIngest
	case JobSummarize:
		if o.Claude != "" && !strings.HasPrefix(o.Claude, "/") {
			return "", fmt.Errorf("Claude は絶対パスで指定する: %q", o.Claude)
		}
	default:
		return "", fmt.Errorf("知らない仕事: %q", o.Job)
	}
	if o.Interval <= 0 {
		o.Interval = 300
	}
	if o.Throttle <= 0 {
		o.Throttle = 30
	}
	label, env := Label, ""
	if o.Job == JobSummarize {
		label = SummarizeLabel
		if o.Claude != "" {
			env += "    <key>TERRIER_CLAUDE</key>\n    <string>" + esc(o.Claude) + "</string>\n"
		}
	}
	if o.Path != "" {
		env += "    <key>PATH</key>\n    <string>" + esc(o.Path) + "</string>\n"
	}
	// ingest: every few minutes and when the inbox changes. summarize: once an hour, at minute 40, so it
	// runs apart from ingest and takes few items at a time.
	schedule := fmt.Sprintf(`  <key>StartInterval</key>
  <integer>%d</integer>
  <key>WatchPaths</key>
  <array>
    <string>%s</string>
  </array>
`, o.Interval, esc(strings.TrimRight(o.Root, "/")+"/inbox"))
	if o.Job == JobSummarize {
		schedule = `  <key>StartCalendarInterval</key>
  <dict>
    <key>Minute</key>
    <integer>40</integer>
  </dict>
`
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + label + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>` + esc(o.Binary) + `</string>
    <string>` + o.Job + `</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>TERRIER_ROOT</key>
    <string>` + esc(o.Root) + `</string>
` + env + `  </dict>
` + schedule)
	fmt.Fprintf(&b, `  <key>ThrottleInterval</key>
  <integer>%d</integer>
  <key>ProcessType</key>
  <string>Background</string>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, o.Throttle, esc(o.LogFile), esc(o.LogFile))
	return b.String(), nil
}
