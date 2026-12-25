// Package xapi is the small part of the X API v2 that terrier uses: the OAuth 2.0 (PKCE) calls
// of a public client, the user lookup, and the bookmarks list. Every address can be replaced, so the
// tests talk to a local server; nothing here reads or writes the library.
package xapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/telemetry"
)

// The places of the real service.
const (
	DefaultAPIBase = "https://api.x.com"
	DefaultAuthURL = "https://x.com/i/oauth2/authorize"
)

// Scopes are what terrier asks for: reading, never writing. offline.access gives the refresh token.
const Scopes = "tweet.read users.read bookmark.read offline.access"

const maxBody = 16 << 20

// Client talks to X as a public client (no client secret).
type Client struct {
	HTTP     *http.Client
	APIBase  string // DefaultAPIBase
	AuthURL  string // DefaultAuthURL
	ClientID string
}

// New returns a client of the real service.
func New(clientID string) *Client {
	return &Client{HTTP: &http.Client{Timeout: 60 * time.Second}, APIBase: DefaultAPIBase, AuthURL: DefaultAuthURL, ClientID: clientID}
}

func (c *Client) httpc() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (c *Client) base() string {
	if c.APIBase != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return DefaultAPIBase
}

// ---- errors ----

// Error is an answer of X that is not a success.
type Error struct {
	Status      int
	Code        string    // "error" of an OAuth answer (invalid_grant), or "title" of an API answer (CreditsDepleted)
	Detail      string    // the text X gave (it never holds a token)
	RateResetAt time.Time // when the limit is lifted, for 429 (zero when X did not say)
}

func (e *Error) Error() string {
	s := "X が " + strconv.Itoa(e.Status) + " を返した"
	if e.Code != "" {
		s += " (" + e.Code + ")"
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

// Rejected says the credentials were refused: the person has to log in again.
func (e *Error) Rejected() bool {
	return e.Status == http.StatusUnauthorized || (e.Status == http.StatusBadRequest && (e.Code == "invalid_grant" || e.Code == "invalid_token"))
}

// Billing says the account has no credit (or its spending limit is reached).
func (e *Error) Billing() bool {
	return e.Status == http.StatusPaymentRequired || strings.EqualFold(e.Code, "CreditsDepleted") || strings.EqualFold(e.Code, "UsageCapExceeded")
}

// RateLimited says the request was refused for coming too often.
func (e *Error) RateLimited() bool { return e.Status == http.StatusTooManyRequests }

// BadPageToken says the pagination token was not accepted (it expired).
func (e *Error) BadPageToken() bool {
	return e.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(e.Detail), "pagination")
}

func decodeError(resp *http.Response, body []byte) *Error {
	e := &Error{Status: resp.StatusCode}
	var v struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Title            string `json:"title"`
		Detail           string `json:"detail"`
		Errors           []struct {
			Message string `json:"message"`
			Title   string `json:"title"`
			Detail  string `json:"detail"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &v) == nil {
		e.Code = firstNonEmpty(v.Error, v.Title)
		e.Detail = firstNonEmpty(v.ErrorDescription, v.Detail)
		if e.Detail == "" && len(v.Errors) > 0 {
			e.Detail = firstNonEmpty(v.Errors[0].Message, v.Errors[0].Detail)
			if e.Code == "" {
				e.Code = v.Errors[0].Title
			}
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		if n, err := strconv.ParseInt(resp.Header.Get("x-rate-limit-reset"), 10, 64); err == nil && n > 0 {
			e.RateResetAt = time.Unix(n, 0).UTC()
		}
	}
	if r := []rune(e.Detail); len(r) > 300 {
		e.Detail = string(r[:300])
	}
	return e
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---- PKCE ----

// NewPKCE returns a code verifier (43 characters) and its S256 challenge.
func NewPKCE() (verifier, challenge string, err error) {
	verifier, err = randomToken(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// NewState returns a random value for the "state" of one login.
func NewState() (string, error) { return randomToken(16) }

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// AuthorizeURL is the address the person opens to allow terrier.
func (c *Client) AuthorizeURL(redirect, state, challenge string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.ClientID},
		"redirect_uri":          {redirect},
		"scope":                 {Scopes},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	base := c.AuthURL
	if base == "" {
		base = DefaultAuthURL
	}
	return base + "?" + q.Encode()
}

// ---- calls ----

// Token is the answer of the token endpoint.
type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	TokenType    string `json:"token_type"`
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, form url.Values, bearer string) ([]byte, *http.Response, error) {
	u := c.base() + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "terrier")
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.httpc().Do(req)
	if err != nil {
		// the address holds no secret, but the error text of net/http may echo the request: keep only the kind
		return nil, nil, &netError{err}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, nil, &netError{err}
	}
	telemetry.Logger().DebugContext(ctx, "x api answered", "http.method", method, "http.route", route(path), "http.status", resp.StatusCode, "bytes", len(b))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, resp, decodeError(resp, b)
	}
	return b, resp, nil
}

// netError is a failure to talk to X at all (no network, a timeout).
type netError struct{ err error }

func (e *netError) Error() string { return "X に届かない: " + shortNet(e.err) }
func (e *netError) Unwrap() error { return e.err }

func shortNet(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "時間切れ"
	case errors.Is(err, context.Canceled):
		return "中断"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

func (c *Client) token(ctx context.Context, form url.Values) (*Token, error) {
	b, _, err := c.do(ctx, http.MethodPost, "/2/oauth2/token", nil, form, "")
	if err != nil {
		return nil, err
	}
	var t Token
	if err := json.Unmarshal(b, &t); err != nil || t.AccessToken == "" {
		return nil, errors.New("X のトークンの答えが読めない")
	}
	return &t, nil
}

// Exchange trades the code of the redirect for tokens. The code lives 30 seconds.
func (c *Client) Exchange(ctx context.Context, code, verifier, redirect string) (*Token, error) {
	return c.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"code_verifier": {verifier}, "client_id": {c.ClientID}})
}

// Refresh trades a refresh token for new tokens. The refresh token is single-use: the answer holds the next one.
func (c *Client) Refresh(ctx context.Context, refresh string) (*Token, error) {
	return c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.ClientID}})
}

// Revoke makes the refresh token useless.
func (c *Client) Revoke(ctx context.Context, token string) error {
	_, _, err := c.do(ctx, http.MethodPost, "/2/oauth2/revoke", nil,
		url.Values{"token": {token}, "token_type_hint": {"refresh_token"}, "client_id": {c.ClientID}}, "")
	return err
}

// User is the person who logged in.
type User struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

// Me reads the account the access token belongs to.
func (c *Client) Me(ctx context.Context, access string) (*User, error) {
	b, _, err := c.do(ctx, http.MethodGet, "/2/users/me", nil, nil, access)
	if err != nil {
		return nil, err
	}
	var v struct {
		Data User `json:"data"`
	}
	if err := json.Unmarshal(b, &v); err != nil || v.Data.ID == "" {
		return nil, errors.New("X のユーザーの答えが読めない")
	}
	return &v.Data, nil
}

// Fields asked for with every page of bookmarks: the text of the post (long ones too), its author,
// the quoted post and its author, and the pictures.
var bookmarkQuery = url.Values{
	"expansions":   {"author_id,attachments.media_keys,referenced_tweets.id,referenced_tweets.id.author_id"},
	"tweet.fields": {"created_at,entities,note_tweet,referenced_tweets,attachments,conversation_id,lang"},
	"user.fields":  {"name,username"},
	"media.fields": {"type,url,preview_image_url,alt_text,width,height"},
}

// Bookmarks reads one page of the bookmarks of the user, newest first. It returns the body as X sent
// it (xpost.Parse reads it). max is 1 to 100.
func (c *Client) Bookmarks(ctx context.Context, access, userID string, max int, pageToken string) ([]byte, error) {
	if userID == "" || strings.Trim(userID, "0123456789") != "" {
		return nil, errors.New("ユーザーの id が数字でない")
	}
	if max < 1 || max > 100 {
		return nil, fmt.Errorf("max_results は 1〜100: %d", max)
	}
	q := url.Values{}
	for k, v := range bookmarkQuery {
		q[k] = v
	}
	q.Set("max_results", strconv.Itoa(max))
	if pageToken != "" {
		q.Set("pagination_token", pageToken)
	}
	b, _, err := c.do(ctx, http.MethodGet, "/2/users/"+userID+"/bookmarks", q, nil, access)
	return b, err
}

// BookmarkIDs reads one page of the bookmarks of the user as bare posts (no authors, no pictures), newest first:
// what the rescan needs is which posts are bookmarks, and each thing X sends is counted. It returns the body as X
// sent it (xpost.Parse reads it). max is 1 to 100.
func (c *Client) BookmarkIDs(ctx context.Context, access, userID string, max int, pageToken string) ([]byte, error) {
	if userID == "" || strings.Trim(userID, "0123456789") != "" {
		return nil, errors.New("ユーザーの id が数字でない")
	}
	if max < 1 || max > 100 {
		return nil, fmt.Errorf("max_results は 1〜100: %d", max)
	}
	q := url.Values{"tweet.fields": {"created_at"}, "max_results": {strconv.Itoa(max)}}
	if pageToken != "" {
		q.Set("pagination_token", pageToken)
	}
	b, _, err := c.do(ctx, http.MethodGet, "/2/users/"+userID+"/bookmarks", q, nil, access)
	return b, err
}

// MaxLookup is how many posts one lookup may ask for.
const MaxLookup = 100

// Lookup asks for posts by id (at most 100). Only the posts themselves are asked for (no authors, no
// pictures), so that a lookup counts as little as it can. It returns the body as X sent it
// (xpost.ParseLookup reads it). A post that is gone is not an error of the call: X answers 200 and
// names it in "errors".
func (c *Client) Lookup(ctx context.Context, access string, ids []string) ([]byte, error) {
	if len(ids) < 1 || len(ids) > MaxLookup {
		return nil, fmt.Errorf("ids は 1〜%d 件: %d", MaxLookup, len(ids))
	}
	for _, id := range ids {
		if id == "" || strings.Trim(id, "0123456789") != "" || len(id) > 20 {
			return nil, errors.New("投稿の id が数字でない")
		}
	}
	q := url.Values{"ids": {strings.Join(ids, ",")}, "tweet.fields": {"created_at"}}
	b, _, err := c.do(ctx, http.MethodGet, "/2/tweets", q, nil, access)
	return b, err
}

// IsNetwork reports whether err is a failure to reach X (not an answer of X).
func IsNetwork(err error) bool {
	var ne *netError
	return errors.As(err, &ne)
}

// route is the path without the account in it: the log keeps the kind of call, not whose it was.
func route(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if p != "" && strings.Trim(p, "0123456789") == "" {
			parts[i] = ":id"
		}
	}
	return strings.Join(parts, "/")
}
