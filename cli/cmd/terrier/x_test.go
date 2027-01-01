package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shiroinock/terrier/cli/internal/xapi"
)

// fakeX answers the few calls of the X commands, with tokens that must never reach a log.
func fakeX(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"ACCESS-SECRET-1","refresh_token":"REFRESH-SECRET-1","expires_in":7200}`))
		case "/2/users/me":
			_, _ = w.Write([]byte(`{"data":{"id":"777","name":"作り物の名前","username":"fake_account"}}`))
		case "/2/oauth2/revoke":
			_, _ = w.Write([]byte(`{"revoked":true}`))
		case "/2/users/777/bookmarks":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"1869000000000000001","text":"架空の投稿の本文 SECRET-POST-TEXT","author_id":"100","created_at":"2026-12-19T13:03:00.000Z"}],`+
				`"includes":{"users":[{"id":"100","name":"架空の投稿者","username":"fake_author"}]},"meta":{"result_count":1}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestXCommandsEndToEnd(t *testing.T) {
	tmp, state := telemetryEnv(t)
	t.Setenv("TERRIER_LOG_LEVEL", "debug")
	t.Setenv("TERRIER_LOG_CONTENT", "1") // even with the content switched on, no token is logged
	t.Setenv("TERRIER_X_TOKEN_STORE", "file")
	t.Setenv("TERRIER_X_CLIENT_ID", "CLIENT-ID-VALUE")
	srv := fakeX(t)
	oldClient, oldOpen := newXClient, openBrowser
	t.Cleanup(func() { newXClient, openBrowser = oldClient, oldOpen })
	newXClient = func(id string) *xapi.Client {
		return &xapi.Client{HTTP: srv.Client(), APIBase: srv.URL, AuthURL: srv.URL + "/authorize", ClientID: id}
	}
	openBrowser = func(u string) error {
		p, _ := url.Parse(u)
		cb := p.Query().Get("redirect_uri") + "?" + url.Values{"code": {"CODE"}, "state": {p.Query().Get("state")}}.Encode()
		go func() {
			if resp, err := http.Get(cb); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	root := filepath.Join(tmp, "terrier")
	for _, args := range [][]string{
		{"init", "--root", root},
		{"x", "login", "--root", root, "--port", "0"},
		{"x", "status", "--root", root},
		{"x", "sync", "--root", root, "--dry-run"},
		{"x", "sync", "--root", root},
		{"x", "status", "--root", root},
		{"x", "logout", "--root", root},
	} {
		if code := realMain(args); code != 0 {
			t.Fatalf("%v → %d", args, code)
		}
	}
	n, _ := filepath.Glob(filepath.Join(root, "items", "clip", "*", "*", "*.md"))
	if len(n) != 1 {
		t.Fatalf("資料 %v", n)
	}
	// the token store is empty after logout
	if f, _ := filepath.Glob(filepath.Join(state, "terrier", "x-token-*.json")); len(f) != 0 {
		t.Errorf("logout のあとにトークンが残った: %v", f)
	}
	log := cliLog(t, state)
	for _, secret := range []string{"ACCESS-SECRET", "REFRESH-SECRET", "CLIENT-ID-VALUE", "code_verifier", "code_challenge"} {
		if strings.Contains(log, secret) {
			t.Errorf("ログに %q が出ている", secret)
		}
	}
	for _, want := range []string{"x sync finished", "x login done", `"stringValue":"x sync"`} {
		if !strings.Contains(log, want) {
			t.Errorf("ログに %q が無い", want)
		}
	}
}

// without the content switch, the log holds numbers and states only: no account, no text, no path.
func TestXLogsHideContentByDefault(t *testing.T) {
	tmp, state := telemetryEnv(t)
	t.Setenv("TERRIER_X_TOKEN_STORE", "file")
	t.Setenv("TERRIER_X_CLIENT_ID", "CLIENT-ID-VALUE")
	srv := fakeX(t)
	oldClient, oldOpen := newXClient, openBrowser
	t.Cleanup(func() { newXClient, openBrowser = oldClient, oldOpen })
	newXClient = func(id string) *xapi.Client {
		return &xapi.Client{HTTP: srv.Client(), APIBase: srv.URL, ClientID: id}
	}
	openBrowser = func(u string) error {
		p, _ := url.Parse(u)
		cb := p.Query().Get("redirect_uri") + "?" + url.Values{"code": {"CODE"}, "state": {p.Query().Get("state")}}.Encode()
		go func() {
			if resp, err := http.Get(cb); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	root := filepath.Join(tmp, "架空の置き場")
	for _, args := range [][]string{{"init", "--root", root}, {"x", "login", "--root", root, "--port", "0"}, {"x", "sync", "--root", root}} {
		if code := realMain(args); code != 0 {
			t.Fatalf("%v → %d", args, code)
		}
	}
	seen := filepath.Join(root, "config", "x-seen.tsv")
	if err := os.Rename(seen, seen+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(seen, 0700); err != nil {
		t.Fatal(err)
	}
	if err := runXSync([]string{"--root", root}); err == nil {
		t.Fatal("台帳を読めた")
	}
	out, err := output(t, "x", "status", "--root", root)
	if err == nil {
		t.Fatal("読めない件数を成功扱いした")
	}
	for _, want := range []string{"取り込み済み: 不明", "連続失敗: 1 回", "最後に成功した同期:", "最後のエラー: x-seen.tsv を読めない"} {
		if !strings.Contains(out, want) {
			t.Errorf("%s がない: %s", want, out)
		}
	}
	log := cliLog(t, state)
	for _, secret := range []string{"SECRET-POST-TEXT", "fake_account", "fake_author", "架空の", "作り物の名前", "ACCESS-SECRET", "REFRESH-SECRET", tmp} {
		if strings.Contains(log, secret) {
			t.Errorf("ログに %q が出ている", secret)
		}
	}
}

func TestXCommandsRefuseWhatTheyDoNotKnow(t *testing.T) {
	telemetryEnv(t) // a state directory of its own
	if err := run([]string{"x"}); err == nil {
		t.Error("引数なしの x が通った")
	}
	if err := run([]string{"x", "fly"}); err == nil {
		t.Error("知らないサブコマンドが通った")
	}
	missing := filepath.Join(t.TempDir(), "無い")
	if err := run([]string{"x", "sync", "--root", missing}); err == nil {
		t.Error("置き場が無いのに通った")
	} else if _, serr := os.Stat(missing); serr == nil {
		t.Error("置き場を作った")
	}
}

// rescan and purge as commands: purge --all is refused without --yes, a dry run changes nothing, purge takes
// the text of one post and keeps the URL, and a rescan that has nothing to do is quiet and not repeated for a month.
func TestXRescanAndPurgeCommands(t *testing.T) {
	tmp, _ := telemetryEnv(t)
	t.Setenv("TERRIER_X_TOKEN_STORE", "file")
	t.Setenv("TERRIER_X_CLIENT_ID", "CLIENT-ID-VALUE")
	srv := fakeX(t)
	oldClient, oldOpen := newXClient, openBrowser
	t.Cleanup(func() { newXClient, openBrowser = oldClient, oldOpen })
	newXClient = func(id string) *xapi.Client {
		return &xapi.Client{HTTP: srv.Client(), APIBase: srv.URL, AuthURL: srv.URL + "/authorize", ClientID: id}
	}
	openBrowser = func(u string) error {
		p, _ := url.Parse(u)
		cb := p.Query().Get("redirect_uri") + "?" + url.Values{"code": {"CODE"}, "state": {p.Query().Get("state")}}.Encode()
		go func() {
			if resp, err := http.Get(cb); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	root := filepath.Join(tmp, "terrier")
	for _, args := range [][]string{{"init", "--root", root}, {"x", "login", "--root", root, "--port", "0"}, {"x", "sync", "--root", root}} {
		if code := realMain(args); code != 0 {
			t.Fatalf("%v → %d", args, code)
		}
	}
	files, _ := filepath.Glob(filepath.Join(root, "items", "clip", "*", "*", "*.md"))
	if len(files) != 1 {
		t.Fatalf("資料 %v", files)
	}
	before, _ := os.ReadFile(files[0])
	const post = "1869000000000000001"
	for _, args := range [][]string{
		{"x", "purge", "--root", root},
		{"x", "purge", post, "--all", "--root", root},
		{"x", "purge", "--all", "--root", root},
		{"x", "purge", "abc", "--root", root},
		{"x", "purge", "--list", "--all", "--root", root},
		{"x", "purge", "--list", post, "--root", root},
		{"x", "purge", "--list", "--dry-run", "--root", root},
		{"x", "rescan", "--max-gone", "-1", "--root", root},
	} {
		if err := run(args); err == nil {
			t.Errorf("通った: %v", args)
		}
	}
	if after, _ := os.ReadFile(files[0]); string(after) != string(before) {
		t.Fatal("断ったのに資料が変わった")
	}
	for _, args := range [][]string{{"x", "purge", post, "--dry-run", "--root", root}, {"x", "purge", "--all", "--dry-run", "--root", root}} {
		if err := run(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if after, _ := os.ReadFile(files[0]); string(after) != string(before) {
		t.Fatal("--dry-run で資料が変わった")
	}
	// the list of what a rescan only marked: it reads files of this Mac and changes nothing
	if err := run([]string{"x", "purge", "--list", "--root", root}); err != nil {
		t.Fatalf("--list (印なし): %v", err)
	}
	marked := strings.Replace(string(before), "state: active", "state: unreadable", 1)
	if marked == string(before) {
		t.Fatal("資料に x.state が無い")
	}
	if err := os.WriteFile(files[0], []byte(marked), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"x", "purge", "--list", "--root", root}); err != nil {
		t.Fatalf("--list: %v", err)
	}
	if got, _ := os.ReadFile(files[0]); string(got) != marked {
		t.Fatal("--list が資料を変えた")
	}
	if err := os.WriteFile(files[0], before, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"x", "rescan", "--root", root}); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if err := run([]string{"x", "rescan", "--root", root}); err != nil { // not due: quiet
		t.Fatalf("2 回目の rescan: %v", err)
	}
	if err := run([]string{"x", "purge", post, "--root", root}); err != nil {
		t.Fatalf("purge: %v", err)
	}
	after, _ := os.ReadFile(files[0])
	if strings.Contains(string(after), "SECRET-POST-TEXT") || !strings.Contains(string(after), "x.com/fake_author/status/"+post) || !strings.Contains(string(after), "state: unavailable") {
		t.Errorf("purge のあとの資料:\n%s", after)
	}
}
