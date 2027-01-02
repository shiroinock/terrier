// Package capture fetches the body of a page or the metadata and subtitles of
// a YouTube video.
package capture

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	nurl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/markusmobius/go-trafilatura"
	"github.com/shiroinock/terrier/cli/internal/doc"
)

// Result of a capture.
type Result struct {
	Title     string
	Published time.Time
	Thumbnail string
	// Sections are the CLI-owned body sections, in order: heading → text.
	Sections []Section
	Video    *Video
	PDF      []byte
}

// Section is "## <Heading>\n\n<Text>".
type Section = doc.Section

// Video is the video part of a YouTube capture.
type Video struct {
	ID, Channel, ChannelName string
	Duration                 int
	Shorts                   bool
}

// Fetcher does the fetching. The zero value is not usable; use New.
type Fetcher struct {
	HTTP         *http.Client
	YtDlp        string // command; "" means $TERRIER_YTDLP or "yt-dlp" from PATH
	TempDir      string // where yt-dlp works; "" means os.TempDir()
	MaxBody      int64
	AllowPrivate bool   // allow loopback / private addresses (tests only)
	OEmbedBase   string // the oEmbed endpoint for X posts; "" means the real one (tests only)
}

// New returns a Fetcher that refuses private addresses.
func New() *Fetcher {
	f := &Fetcher{MaxBody: 10 << 20}
	f.HTTP = f.client()
	return f
}

// ClientFor builds the HTTP client of f (call it again after changing AllowPrivate).
func ClientFor(f *Fetcher) *http.Client { return f.client() }

func (f *Fetcher) client() *http.Client {
	d := &net.Dialer{Timeout: 15 * time.Second, Control: func(network, address string, _ syscallConn) error {
		if f.AllowPrivate {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || reserved(ip) || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
			ip.IsUnspecified() || ip.IsMulticast() {
			return fmt.Errorf("内部のアドレスには取りに行かない: %s", address)
		}
		return nil
	}}
	return &http.Client{
		Timeout:   45 * time.Second,
		Transport: &http.Transport{DialContext: d.DialContext, Proxy: nil, TLSHandshakeTimeout: 15 * time.Second},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("転送が多すぎる")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("http・https 以外への転送")
			}
			return nil
		},
	}
}

var reservedNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "fc00::/7", "64:ff9b::/96"} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

func reserved(ip net.IP) bool {
	for _, n := range reservedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Web fetches a page and extracts the main content as Markdown.
func (f *Fetcher) Web(ctx context.Context, raw string) (*Result, error) {
	u, err := nurl.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("http・https の URL ではない")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; terrier/0.2)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	resp, err := f.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	bodyReader := bufio.NewReader(resp.Body)
	prefix, _ := bodyReader.Peek(5)
	if string(prefix) == "%PDF-" {
		return readPDF(ctx, bodyReader, resp)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		// 旧版の形式未対応と、PDF を名乗るが中身が違う応答を区別する。
		kind, _, _ := strings.Cut(ct, ";")
		if strings.EqualFold(strings.TrimSpace(kind), "application/pdf") {
			return nil, errors.New("PDF の先頭がない")
		}
		return nil, fmt.Errorf("HTML ではない(%s)", ct)
	}
	max := f.MaxBody
	if max <= 0 {
		max = 10 << 20
	}
	body, err := io.ReadAll(io.LimitReader(bodyReader, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > max {
		return nil, errors.New("ページが大きすぎる")
	}
	res, err := trafilatura.Extract(bytes.NewReader(body), trafilatura.Options{OriginalURL: resp.Request.URL, EnableFallback: true})
	if err != nil {
		return nil, fmt.Errorf("本文が抜けなかった: %w", err)
	}
	if res == nil || res.ContentNode == nil || strings.TrimSpace(res.ContentText) == "" {
		return nil, errors.New("本文が抜けなかった(空)")
	}
	md, err := htmltomarkdown.ConvertNode(res.ContentNode)
	if err != nil {
		return nil, fmt.Errorf("Markdown にできなかった: %w", err)
	}
	r := &Result{Title: strings.TrimSpace(res.Metadata.Title), Published: res.Metadata.Date, Thumbnail: res.Metadata.Image}
	if r.Thumbnail != "" {
		if tu, err := nurl.Parse(r.Thumbnail); err != nil || (tu.Scheme != "http" && tu.Scheme != "https") {
			r.Thumbnail = ""
		}
	}
	r.Sections = []Section{{Heading: "本文", Text: strings.TrimSpace(string(md))}}
	return r, nil
}

func (f *Fetcher) ytdlp() string {
	if f.YtDlp != "" {
		return f.YtDlp
	}
	if v := os.Getenv("TERRIER_YTDLP"); v != "" {
		return v
	}
	return "yt-dlp"
}

// YouTube runs yt-dlp for the title, channel, length, description and subtitles.
func (f *Fetcher) YouTube(ctx context.Context, raw string, shortsURL bool) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp(f.TempDir, "terrier-ytdlp-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, f.ytdlp(), "--skip-download", "--write-info-json", "--write-subs", "--write-auto-subs",
		"--sub-langs", "ja,en", "--sub-format", "vtt", "--no-playlist", "--no-warnings", "--ignore-errors",
		"-o", filepath.Join(dir, "video"), "--", raw)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Dir = dir
	if err := cmd.Run(); err != nil && (ctx.Err() != nil || !hasInfo(dir)) {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
			for len(msg) > 0 && !utf8.RuneStart(msg[0]) {
				msg = msg[1:] // do not start in the middle of a character
			}
		}
		return nil, fmt.Errorf("yt-dlp が失敗した: %v: %s", err, msg)
	}
	return parseYtDlp(dir, shortsURL)
}

// hasInfo reports whether yt-dlp wrote the info json before it failed (a missing
// subtitle alone makes the exit code non-zero but the title and length are fine).
func hasInfo(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, "video.info.json"))
	return len(m) > 0
}
