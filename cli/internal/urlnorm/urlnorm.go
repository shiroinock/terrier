// Package urlnorm decides when two URLs are "the same page".
package urlnorm

import (
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Kind of a normalised URL.
const (
	Web     = "web"
	YouTube = "youtube"
	X       = "x"
)

// Result of Normalize.
type Result struct {
	Key  string // equal keys mean the same page
	Kind string
	ID   string // video id / post id for youtube and x
}

var (
	ytID   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	xID    = regexp.MustCompile(`^[0-9]{1,20}$`)
	tracks = map[string]bool{"fbclid": true, "gclid": true, "dclid": true, "msclkid": true, "mc_cid": true,
		"mc_eid": true, "igshid": true, "yclid": true, "_hsenc": true, "_hsmi": true, "ref_src": true}
)

// Normalize returns the comparison key of raw. Only http and https are accepted.
func Normalize(raw string) (Result, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Result{}, err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return Result{}, errors.New("http か https の URL ではない: " + raw)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return Result{}, errors.New("host が無い: " + raw)
	}
	if id := youtubeID(host, u); id != "" {
		return Result{Key: "youtube:" + id, Kind: YouTube, ID: id}, nil
	}
	if id := xPostID(host, u); id != "" {
		return Result{Key: "x:" + id, Kind: X, ID: id}, nil
	}
	q := u.Query()
	for k := range q {
		if strings.HasPrefix(strings.ToLower(k), "utm_") || tracks[strings.ToLower(k)] {
			q.Del(k)
		}
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var qs []string
	for _, k := range keys {
		vs := q[k]
		sort.Strings(vs)
		for _, v := range vs {
			qs = append(qs, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	port := ""
	if p := u.Port(); p != "" && !(scheme == "http" && p == "80") && !(scheme == "https" && p == "443") {
		port = ":" + p
	}
	key := scheme + "://" + host + port + path
	if len(qs) > 0 {
		key += "?" + strings.Join(qs, "&")
	}
	return Result{Key: key, Kind: Web}, nil
}

func isYouTubeHost(h string) bool {
	return h == "youtube.com" || h == "www.youtube.com" || h == "m.youtube.com" || h == "music.youtube.com" ||
		h == "youtube-nocookie.com" || h == "www.youtube-nocookie.com"
}

func youtubeID(host string, u *url.URL) string {
	if host == "youtu.be" {
		if id := strings.Trim(strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 2)[0], " "); ytID.MatchString(id) {
			return id
		}
		return ""
	}
	if !isYouTubeHost(host) {
		return ""
	}
	if u.Path == "/watch" {
		if id := u.Query().Get("v"); ytID.MatchString(id) {
			return id
		}
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live" || parts[0] == "v") && ytID.MatchString(parts[1]) {
		return parts[1]
	}
	return ""
}

func xPostID(host string, u *url.URL) string {
	switch host {
	case "x.com", "www.x.com", "mobile.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com":
	default:
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	// /<user>/status/<id>、/<user>/statuses/<id>、/i/status/<id>、/i/web/status(es)/<id>(後ろの /photo/1 などは見ない)
	switch {
	case len(parts) >= 3 && (parts[1] == "status" || parts[1] == "statuses"):
		return matchXID(parts[2])
	case len(parts) >= 4 && parts[0] == "i" && parts[1] == "web" && (parts[2] == "status" || parts[2] == "statuses"):
		return matchXID(parts[3])
	}
	return ""
}

// IsXPost reports whether raw is the address of a post on X.
func IsXPost(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && xPostID(strings.ToLower(u.Hostname()), u) != ""
}

func matchXID(s string) string {
	if xID.MatchString(s) {
		return s
	}
	return ""
}

// IsShortsURL reports whether raw is a youtube.com/shorts/ URL.
func IsShortsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && isYouTubeHost(strings.ToLower(u.Hostname())) && strings.HasPrefix(u.Path, "/shorts/")
}
