package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type infoJSON struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Channel     string  `json:"channel"`
	Uploader    string  `json:"uploader"`
	ChannelID   string  `json:"channel_id"`
	Duration    float64 `json:"duration"`
	UploadDate  string  `json:"upload_date"`
	Thumbnail   string  `json:"thumbnail"`
	WebpageURL  string  `json:"webpage_url"`
}

func parseYtDlp(dir string, shortsURL bool) (*Result, error) {
	b, err := os.ReadFile(filepath.Join(dir, "video.info.json"))
	if err != nil {
		return nil, errors.New("yt-dlp の info.json が無い")
	}
	var info infoJSON
	if err := json.Unmarshal(b, &info); err != nil {
		return nil, fmt.Errorf("info.json が読めない: %w", err)
	}
	if info.ID == "" {
		return nil, errors.New("info.json に id が無い")
	}
	r := &Result{Title: strings.TrimSpace(info.Title), Thumbnail: httpOnly(info.Thumbnail)}
	if len(info.UploadDate) == 8 {
		if t, err := time.ParseInLocation("20060102", info.UploadDate, time.FixedZone("JST", 9*3600)); err == nil {
			r.Published = t
		}
	}
	name := info.Channel
	if name == "" {
		name = info.Uploader
	}
	dur := int(info.Duration + 0.5)
	r.Video = &Video{ID: info.ID, Channel: info.ChannelID, ChannelName: name, Duration: dur,
		Shorts: shortsURL || (dur > 0 && dur <= 60)}
	if d := strings.TrimSpace(info.Description); d != "" {
		r.Sections = append(r.Sections, Section{Heading: "本文", Text: d})
	}
	if vtt := findSubtitle(dir); vtt != "" {
		if data, err := os.ReadFile(vtt); err == nil {
			if tr := Transcript(string(data), 30*time.Second); tr != "" {
				r.Sections = append(r.Sections, Section{Heading: "字幕", Text: tr})
			}
		}
	}
	return r, nil
}

func httpOnly(s string) string {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return s
	}
	return ""
}

// findSubtitle prefers ja, then en (a language with a region too, e.g. ja-JP).
func findSubtitle(dir string) string {
	for _, lang := range []string{"ja", "en"} {
		if p := filepath.Join(dir, "video."+lang+".vtt"); fileOK(p) {
			return p
		}
		m, _ := filepath.Glob(filepath.Join(dir, "video."+lang+"-*.vtt"))
		if len(m) > 0 {
			return m[0]
		}
	}
	return ""
}

func fileOK(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

var (
	cueTime = regexp.MustCompile(`^((?:\d+:)?\d{2}:\d{2})\.\d{3}\s+-->\s+`)
	tagRe   = regexp.MustCompile(`<[^>]*>`)
)

// Transcript turns WebVTT into paragraphs of about span, each starting with
// "[mm:ss]" (or "[h:mm:ss]"). Repeated lines (auto captions roll over) are dropped.
func Transcript(vtt string, span time.Duration) string {
	var paras []string
	var cur []string
	var curStart time.Duration = -1
	var last string
	var at time.Duration
	flush := func() {
		if len(cur) > 0 {
			paras = append(paras, "["+stamp(curStart)+"] "+strings.Join(cur, " "))
		}
		cur, curStart = nil, -1
	}
	inCue := false
	for _, line := range strings.Split(strings.ReplaceAll(vtt, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if m := cueTime.FindStringSubmatch(line); m != nil {
			at = parseClock(m[1])
			inCue = true
			continue
		}
		if line == "" {
			inCue = false
			continue
		}
		if !inCue {
			continue // header, NOTE, STYLE, cue identifiers
		}
		text := strings.TrimSpace(tagRe.ReplaceAllString(line, ""))
		text = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&nbsp;", " ").Replace(text)
		if text == "" || text == last {
			continue
		}
		last = text
		if curStart >= 0 && at-curStart >= span {
			flush()
		}
		if curStart < 0 {
			curStart = at
		}
		cur = append(cur, text)
	}
	flush()
	return strings.Join(paras, "\n\n")
}

func parseClock(s string) time.Duration {
	var h, m, sec int
	parts := strings.Split(s, ":")
	if len(parts) == 3 {
		fmt.Sscanf(parts[0], "%d", &h)
		fmt.Sscanf(parts[1], "%d", &m)
		fmt.Sscanf(parts[2], "%d", &sec)
	} else if len(parts) == 2 {
		fmt.Sscanf(parts[0], "%d", &m)
		fmt.Sscanf(parts[1], "%d", &sec)
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec)*time.Second
}

func stamp(d time.Duration) string {
	s := int(d.Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}
