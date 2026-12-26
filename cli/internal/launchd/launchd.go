// Package launchd renders the launchd plists for `terrier ingest`, `terrier summarize`, `terrier x sync` and `terrier x rescan`.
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

// XSyncLabel is the label of the X sync agent.
const XSyncLabel = "dev.shiroinock.terrier.x-sync"

// XRescanLabel is the label of the X rescan agent.
const XRescanLabel = "dev.shiroinock.terrier.x-rescan"

// Jobs of Options.Job.
const (
	JobIngest    = "ingest"
	JobSummarize = "summarize"
	JobXSync     = "x-sync" // `terrier x sync`, every six hours (3:20, 9:20, 15:20, 21:20)
	// JobXRescan is `terrier x rescan`: it is started every day at 5:20, and does something only when a month
	// has passed since the last one (or one is still going on, for it reads a little each day).
	JobXRescan = "x-rescan"
)

// XRescanHour is the hour (at minute 20) the rescan is started every day.
const XRescanHour = 5

// XSyncTimes are the hours (at minute 20) the X sync runs. 9:20 in Japan is just after the day of X's
// count begins (00:00 UTC); a Mac that was asleep runs the missed turn once when it wakes.
var XSyncTimes = []int{3, 9, 15, 21}

// Options of Plist.
type Options struct {
	Job     string // JobIngest (default), JobSummarize (once an hour, at minute 40), JobXSync (every six hours) or JobXRescan (daily)
	Claude  string // JobSummarize: absolute path of claude, passed as TERRIER_CLAUDE; "" leaves it to PATH
	Binary  string // absolute path of terrier
	Root    string // the library folder (the iCloud container's Documents)
	LogFile string // absolute path; outside iCloud
	Path    string // PATH for the agent (where yt-dlp is); "" leaves it out
	// StateHome and CacheHome are XDG_STATE_HOME and XDG_CACHE_HOME of the agent: where the login, the state and
	// the library lock are. A launchd agent does not read the shell's settings; when the commands run by hand use
	// other places, the agent has to be told, or it works from its own and does not see the login or the lock.
	StateHome, CacheHome string // absolute paths; "" leaves them out
	// TokenStore is TERRIER_X_TOKEN_STORE (file or keychain): where `terrier x login` put the token, when the
	// commands run by hand choose it; "" leaves the default (the keychain on macOS).
	TokenStore string
	Interval   int // StartInterval seconds (300)
	Throttle   int // ThrottleInterval seconds (30)
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Plist returns the launchd property list.
func Plist(o Options) (string, error) {
	for _, p := range [][2]string{{"Binary", o.Binary}, {"Root", o.Root}, {"LogFile", o.LogFile}} {
		if !strings.HasPrefix(p[1], "/") {
			return "", fmt.Errorf("%s は絶対パスで指定する: %q", p[0], p[1])
		}
	}
	switch o.Job {
	case "", JobIngest:
		o.Job = JobIngest
	case JobSummarize:
		if o.Claude != "" && !strings.HasPrefix(o.Claude, "/") {
			return "", fmt.Errorf("Claude は絶対パスで指定する: %q", o.Claude)
		}
	case JobXSync, JobXRescan:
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
	args := []string{o.Job}
	if o.Job == JobXSync {
		label = XSyncLabel
		args = []string{"x", "sync"}
	}
	if o.Job == JobXRescan {
		label = XRescanLabel
		args = []string{"x", "rescan"}
	}
	if o.Job == JobSummarize {
		label = SummarizeLabel
		if o.Claude != "" {
			env += "    <key>TERRIER_CLAUDE</key>\n    <string>" + esc(o.Claude) + "</string>\n"
		}
	}
	for _, p := range [][2]string{{"StateHome", o.StateHome}, {"CacheHome", o.CacheHome}} {
		if p[1] != "" && !strings.HasPrefix(p[1], "/") {
			return "", fmt.Errorf("%s は絶対パスで指定する: %q", p[0], p[1])
		}
	}
	switch o.TokenStore {
	case "", "file", "keychain":
	default:
		return "", fmt.Errorf("TokenStore は file か keychain: %q", o.TokenStore)
	}
	if o.TokenStore != "" {
		env += "    <key>TERRIER_X_TOKEN_STORE</key>\n    <string>" + o.TokenStore + "</string>\n"
	}
	if o.StateHome != "" {
		env += "    <key>XDG_STATE_HOME</key>\n    <string>" + esc(o.StateHome) + "</string>\n"
	}
	if o.CacheHome != "" {
		env += "    <key>XDG_CACHE_HOME</key>\n    <string>" + esc(o.CacheHome) + "</string>\n"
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
	if o.Job == JobXSync {
		var sb strings.Builder
		sb.WriteString("  <key>StartCalendarInterval</key>\n  <array>\n")
		for _, h := range XSyncTimes {
			fmt.Fprintf(&sb, "    <dict>\n      <key>Hour</key>\n      <integer>%d</integer>\n      <key>Minute</key>\n      <integer>20</integer>\n    </dict>\n", h)
		}
		sb.WriteString("  </array>\n")
		schedule = sb.String()
	}
	if o.Job == JobXRescan {
		schedule = fmt.Sprintf("  <key>StartCalendarInterval</key>\n  <dict>\n    <key>Hour</key>\n    <integer>%d</integer>\n    <key>Minute</key>\n    <integer>20</integer>\n  </dict>\n", XRescanHour)
	}
	var argXML strings.Builder
	argXML.WriteString("    <string>" + esc(o.Binary) + "</string>\n")
	for _, a := range args {
		argXML.WriteString("    <string>" + a + "</string>\n")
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
` + argXML.String() + `  </array>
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
