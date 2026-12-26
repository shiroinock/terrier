package xapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPKCEAndAuthorizeURL(t *testing.T) {
	v, ch, err := NewPKCE()
	if err != nil || len(v) < 43 || len(v) > 128 {
		t.Fatalf("%q %v", v, err)
	}
	sum := sha256.Sum256([]byte(v))
	if ch != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Error("challenge が S256 でない")
	}
	c := New("CID")
	u, _ := url.Parse(c.AuthorizeURL("http://127.0.0.1:8765/callback", "ST", ch))
	q := u.Query()
	if u.Host != "x.com" || u.Path != "/i/oauth2/authorize" || q.Get("response_type") != "code" || q.Get("client_id") != "CID" ||
		q.Get("redirect_uri") != "http://127.0.0.1:8765/callback" || q.Get("state") != "ST" || q.Get("code_challenge") != ch ||
		q.Get("code_challenge_method") != "S256" || q.Get("scope") != "tweet.read users.read bookmark.read offline.access" {
		t.Errorf("%v", q)
	}
	if strings.Contains(q.Get("scope"), "write") {
		t.Error("書き込みの scope を求めている")
	}
}

func fake(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &Client{HTTP: s.Client(), APIBase: s.URL, ClientID: "CID"}
}

func TestExchangeRefreshAndRevokeSendTheFormOfAPublicClient(t *testing.T) {
	var seen []url.Values
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if _, _, ok := r.BasicAuth(); ok || r.Header.Get("Authorization") != "" {
			t.Error("公開クライアントなのに認証の見出しがある")
		}
		seen = append(seen, r.PostForm)
		if r.URL.Path == "/2/oauth2/revoke" {
			_, _ = w.Write([]byte(`{"revoked":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"A","refresh_token":"R2","expires_in":7200,"scope":"x","token_type":"bearer"}`))
	})
	tok, err := c.Exchange(context.Background(), "CODE", "VER", "http://127.0.0.1:1/callback")
	if err != nil || tok.AccessToken != "A" || tok.RefreshToken != "R2" || tok.ExpiresIn != 7200 {
		t.Fatalf("%+v %v", tok, err)
	}
	f := seen[0]
	if f.Get("grant_type") != "authorization_code" || f.Get("code") != "CODE" || f.Get("code_verifier") != "VER" || f.Get("client_id") != "CID" ||
		f.Get("redirect_uri") != "http://127.0.0.1:1/callback" {
		t.Errorf("%v", f)
	}
	if _, err := c.Refresh(context.Background(), "R1"); err != nil {
		t.Fatal(err)
	}
	if f := seen[1]; f.Get("grant_type") != "refresh_token" || f.Get("refresh_token") != "R1" || f.Get("client_id") != "CID" {
		t.Errorf("%v", f)
	}
	if err := c.Revoke(context.Background(), "R2"); err != nil {
		t.Fatal(err)
	}
	if f := seen[2]; f.Get("token") != "R2" || f.Get("client_id") != "CID" {
		t.Errorf("%v", f)
	}
}

func TestErrorsAreClassified(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		body    string
		hdr     map[string]string
		check   func(*Error) bool
		wantMsg string
	}{
		"取り直しが拒まれた": {400, `{"error":"invalid_grant","error_description":"Value passed for the token was invalid."}`, nil, (*Error).Rejected, "invalid_grant"},
		"認証が拒まれた":   {401, `{"title":"Unauthorized","detail":"Unauthorized"}`, nil, (*Error).Rejected, "Unauthorized"},
		"クレジットが無い":  {402, `{"title":"CreditsDepleted","detail":"Your enrolled account does not have any credits"}`, nil, (*Error).Billing, "CreditsDepleted"},
		"使いすぎ":      {429, `{"title":"Too Many Requests"}`, map[string]string{"x-rate-limit-reset": "1766200000"}, (*Error).RateLimited, "429"},
		"続きの印が古い":   {400, `{"title":"Invalid Request","detail":"Invalid 'pagination_token' value"}`, nil, (*Error).BadPageToken, "pagination"},
	} {
		c := fake(t, func(w http.ResponseWriter, r *http.Request) {
			for k, v := range tc.hdr {
				w.Header().Set(k, v)
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		_, err := c.Bookmarks(context.Background(), "AT", "123", 20, "")
		var xe *Error
		if !errors.As(err, &xe) || !tc.check(xe) || !strings.Contains(xe.Error(), tc.wantMsg) {
			t.Errorf("%s: %v", name, err)
		}
		if tc.status == 429 && xe.RateResetAt.Unix() != 1766200000 {
			t.Errorf("%s: %v", name, xe.RateResetAt)
		}
	}
	// 一時の 500 は拒まれたのでも、お金の問題でもない
	c := fake(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	_, err := c.Me(context.Background(), "AT")
	var xe *Error
	if !errors.As(err, &xe) || xe.Rejected() || xe.Billing() || xe.RateLimited() {
		t.Errorf("%v", err)
	}
	// 届かない
	dead := &Client{APIBase: "http://127.0.0.1:1", ClientID: "CID"}
	if _, err := dead.Me(context.Background(), "AT"); !IsNetwork(err) {
		t.Errorf("%v", err)
	}
}

func TestBookmarksAndMe(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer AT" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/2/users/me":
			_, _ = w.Write([]byte(`{"data":{"id":"123","name":"某","username":"someone"}}`))
		case "/2/users/123/bookmarks":
			q := r.URL.Query()
			if q.Get("max_results") != "20" || q.Get("pagination_token") != "PT" || !strings.Contains(q.Get("expansions"), "referenced_tweets.id.author_id") ||
				!strings.Contains(q.Get("tweet.fields"), "note_tweet") || !strings.Contains(q.Get("media.fields"), "alt_text") {
				t.Errorf("%v", q)
			}
			_, _ = w.Write([]byte(`{"data":[],"meta":{"result_count":0}}`))
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	})
	u, err := c.Me(context.Background(), "AT")
	if err != nil || u.ID != "123" || u.Username != "someone" {
		t.Fatalf("%+v %v", u, err)
	}
	if _, err := c.Bookmarks(context.Background(), "AT", "123", 20, "PT"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Bookmarks(context.Background(), "AT", "me", 20, ""); err == nil {
		t.Error("me を id に使えた")
	}
	if _, err := c.Bookmarks(context.Background(), "AT", "123", 101, ""); err == nil {
		t.Error("101 件を頼めた")
	}
}

func TestLookupAsksForThePostsOnlyAndRefusesBadIds(t *testing.T) {
	var got url.Values
	var auth string
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		got, auth = r.URL.Query(), r.Header.Get("Authorization")
		if r.URL.Path != "/2/tweets" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	if _, err := c.Lookup(context.Background(), "ACC", []string{"1", "22"}); err != nil {
		t.Fatal(err)
	}
	if got.Get("ids") != "1,22" || got.Get("expansions") != "" || got.Get("user.fields") != "" || auth != "Bearer ACC" {
		t.Errorf("%v %q", got, auth)
	}
	if _, err := c.Lookup(context.Background(), "ACC", nil); err == nil {
		t.Error("空の ids が通った")
	}
	if _, err := c.Lookup(context.Background(), "ACC", make([]string, 101)); err == nil {
		t.Error("101 件が通った")
	}
	if _, err := c.Lookup(context.Background(), "ACC", []string{"1,2"}); err == nil {
		t.Error("数字でない id が通った")
	}
}
