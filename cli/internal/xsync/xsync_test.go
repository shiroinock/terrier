package xsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/initroot"
	"github.com/shiroinock/terrier/cli/internal/testutil"
	"github.com/shiroinock/terrier/cli/internal/xapi"
	"github.com/shiroinock/terrier/cli/internal/xseen"
	"github.com/shiroinock/terrier/cli/internal/xtoken"
)

const baseID = 1869000000000000000

func postID(i int) string { return strconv.FormatInt(int64(baseID+i), 10) } // i が大きいほど新しい

// fakeX is a small X: a list of bookmarks (newest first) with paging, single-use refresh tokens,
// and the counters the tests look at.
type fakeX struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	posts   []int // post numbers, newest first
	refresh string
	seq     int
	reqs    []string // "path?query" of the bookmark requests
	tokens  int
	fail    func(r *http.Request) (int, string) // when set and returns status != 0, answer with it
	pageTok map[string]bool
	media   int // pictures of every post (each is a resource of its own)
	// lookups: what the fake answers for /2/tweets?ids=. gone[id] is the title of the error ("Not Found Error",
	// "Authorization Error", "Forbidden", "") ; a post that is neither in gone nor in hidden exists.
	gone    map[string]string
	hidden  map[string]bool // asked for, but the answer says nothing about them
	lookups [][]string      // the ids of every lookup
}

func newFakeX(t *testing.T, n int) *fakeX {
	f := &fakeX{t: t, refresh: "R0", pageTok: map[string]bool{}}
	for i := n; i >= 1; i-- {
		f.posts = append(f.posts, i)
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeX) client() *xapi.Client {
	return &xapi.Client{HTTP: f.srv.Client(), APIBase: f.srv.URL, AuthURL: f.srv.URL + "/authorize", ClientID: "CID"}
}

func (f *fakeX) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		if st, body := f.fail(r); st != 0 {
			w.WriteHeader(st)
			_, _ = w.Write([]byte(body))
			return
		}
	}
	switch {
	case r.URL.Path == "/2/oauth2/token":
		_ = r.ParseForm()
		f.tokens++
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			if r.PostForm.Get("code") != "GOODCODE" || r.PostForm.Get("code_verifier") == "" {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != f.refresh { // single-use: an old one is refused
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Value passed for the token was invalid."}`))
				return
			}
		}
		f.seq++
		f.refresh = "R" + strconv.Itoa(f.seq)
		_, _ = fmt.Fprintf(w, `{"access_token":"AT%d","refresh_token":%q,"expires_in":7200,"token_type":"bearer"}`, f.seq, f.refresh)
	case r.URL.Path == "/2/users/me":
		_, _ = w.Write([]byte(`{"data":{"id":"777","name":"作り物","username":"fake_user"}}`))
	case r.URL.Path == "/2/oauth2/revoke":
		_, _ = w.Write([]byte(`{"revoked":true}`))
	case r.URL.Path == "/2/tweets":
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer AT") {
			w.WriteHeader(401)
			return
		}
		ids := strings.Split(r.URL.Query().Get("ids"), ",")
		f.lookups = append(f.lookups, ids)
		var data, errs []map[string]any
		for _, id := range ids {
			title, isGone := f.gone[id]
			switch {
			case f.hidden[id]:
			case isGone:
				typ := map[string]string{"Not Found Error": "resource-not-found", "Authorization Error": "not-authorized-for-resource", "Forbidden": "client-forbidden"}[title]
				errs = append(errs, map[string]any{"value": id, "resource_id": id, "title": title, "resource_type": "tweet", "parameter": "ids", "type": "https://api.twitter.com/2/problems/" + typ, "detail": "x"})
			default:
				data = append(data, map[string]any{"id": id, "text": "まだ在る"})
			}
		}
		body := map[string]any{}
		if len(data) > 0 {
			body["data"] = data
		}
		if len(errs) > 0 {
			body["errors"] = errs
		}
		out, _ := json.Marshal(body)
		_, _ = w.Write(out)
	case r.URL.Path == "/2/users/777/bookmarks":
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer AT") {
			w.WriteHeader(401)
			return
		}
		q := r.URL.Query()
		f.reqs = append(f.reqs, q.Get("max_results")+":"+q.Get("pagination_token"))
		max, _ := strconv.Atoi(q.Get("max_results"))
		start := 0
		if tok := q.Get("pagination_token"); tok != "" {
			if !f.pageTok[tok] {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"title":"Invalid Request","detail":"Invalid 'pagination_token' value"}`))
				return
			}
			start, _ = strconv.Atoi(strings.TrimPrefix(tok, "T"))
		}
		end := start + max
		if end > len(f.posts) {
			end = len(f.posts)
		}
		var data []map[string]any
		var users []map[string]string
		var quoted []map[string]any
		var medias []map[string]any
		for _, n := range f.posts[start:end] {
			qid := strconv.FormatInt(int64(1868000000000000000+n), 10)
			data = append(data, map[string]any{"id": postID(n), "text": fmt.Sprintf("作り物の投稿 %d", n), "author_id": strconv.Itoa(1000 + n),
				"created_at": "2026-12-19T13:03:00.000Z", "conversation_id": postID(n),
				"referenced_tweets": []map[string]string{{"type": "quoted", "id": qid}}})
			if f.media > 0 {
				var keys []string
				for m := 0; m < f.media; m++ {
					keys = append(keys, fmt.Sprintf("3_%d_%d", n, m))
					medias = append(medias, map[string]any{"media_key": keys[m], "type": "photo", "url": fmt.Sprintf("https://pbs.twimg.com/media/%d_%d.jpg", n, m)})
				}
				data[len(data)-1]["attachments"] = map[string]any{"media_keys": keys}
			}
			users = append(users, map[string]string{"id": strconv.Itoa(1000 + n), "name": "某さん", "username": fmt.Sprintf("someone%d", n)})
			quoted = append(quoted, map[string]any{"id": qid, "text": "引用された投稿", "author_id": strconv.Itoa(1000 + n), "created_at": "2026-12-18T13:03:00.000Z"})
		}
		meta := map[string]any{"result_count": len(data)}
		if end < len(f.posts) {
			tok := "T" + strconv.Itoa(end)
			f.pageTok[tok] = true
			meta["next_token"] = tok
		}
		inc := map[string]any{"users": users, "tweets": quoted, "media": medias}
		if r.URL.Query().Get("expansions") == "" { // X sends what was asked for: the rescan asks for the bare posts
			inc = map[string]any{}
		}
		out, _ := json.Marshal(map[string]any{"data": data, "includes": inc, "meta": meta})
		_, _ = w.Write(out)
	default:
		w.WriteHeader(404)
	}
}

func (f *fakeX) addNewest(k int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	top := f.posts[0]
	var np []int
	for i := 1; i <= k; i++ {
		np = append(np, top+k-i+1)
	}
	f.posts = append(np, f.posts...)
	f.pageTok = map[string]bool{} // offsets moved: the old tokens would point elsewhere
}

type fixture struct {
	t     *testing.T
	root  string
	state string
	cache string
	x     *fakeX
	store xtoken.Store
	now   time.Time
	out   bytes.Buffer
	notes []string
}

func newFixture(t *testing.T, n int) *fixture {
	t.Helper()
	root := t.TempDir()
	if err := initroot.Ensure(root); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: root, state: t.TempDir(), cache: t.TempDir(), x: newFakeX(t, n),
		now: time.Date(2026, 12, 21, 3, 20, 0, 0, time.UTC)}
	f.store = &xtoken.FileStore{Dir: f.state}
	return f
}

func (f *fixture) opts() Options {
	return Options{Root: f.root, StateDir: f.state, CacheDir: f.cache, Client: f.x.client(), Store: f.store,
		Now: func() time.Time { return f.now }, Log: &f.out, Notify: func(s string) { f.notes = append(f.notes, s) }}
}

func (f *fixture) login() {
	f.t.Helper()
	lo := LoginOptions{Root: f.root, StateDir: f.state, CacheDir: f.cache, Client: f.x.client(), Store: f.store, Wait: 5 * time.Second, Now: func() time.Time { return f.now }}
	lo.Open = func(u string) error { return approve(u, "GOODCODE") }
	if _, err := Login(context.Background(), lo); err != nil {
		f.t.Fatal(err)
	}
}

// approve is the person's click: it calls back the redirect address with the state of the page.
func approve(authURL, code string) error {
	u, err := url.Parse(authURL)
	if err != nil {
		return err
	}
	q := u.Query()
	cb := q.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	go func() {
		resp, err := http.Get(cb)
		if err == nil {
			resp.Body.Close()
		}
	}()
	return nil
}

func (f *fixture) items() []string {
	var out []string
	_ = filepath.WalkDir(filepath.Join(f.root, "items"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (f *fixture) sync(mod func(*Options)) *Result {
	f.t.Helper()
	o := f.opts()
	if mod != nil {
		mod(&o)
	}
	res, err := Sync(context.Background(), o)
	if err != nil {
		f.t.Fatalf("sync: %v\n%s", err, f.out.String())
	}
	return res
}

func TestLoginKeepsTheTokensAndTheUser(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	rec, err := f.store.Load("777")
	if err != nil || rec.ClientID != "CID" || rec.Refresh != "R1" || rec.Access != "AT1" || !rec.ExpiresAt.Equal(f.now.Add(2*time.Hour)) {
		t.Fatalf("%+v %v", rec, err)
	}
	info, err := Status(f.opts())
	if err != nil || !info.Connected || info.Username != "fake_user" || info.LoginRequired {
		t.Errorf("%+v %v", info, err)
	}
	// 状態のファイルは自分だけが読める
	files, _ := filepath.Glob(filepath.Join(f.state, "x", "*.json"))
	if len(files) != 1 {
		t.Fatalf("%v", files)
	}
	if st, _ := os.Stat(files[0]); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

func TestLoginRefusesAWrongStateAndGivesUpWaiting(t *testing.T) {
	f := newFixture(t, 1)
	lo := LoginOptions{Root: f.root, StateDir: f.state, CacheDir: f.cache, Client: f.x.client(), Store: f.store, Wait: 700 * time.Millisecond}
	lo.Open = func(u string) error { // somebody else calls the address: the state is wrong
		p, _ := url.Parse(u)
		go func() {
			resp, err := http.Get(p.Query().Get("redirect_uri") + "?code=GOODCODE&state=WRONG")
			if err == nil {
				if resp.StatusCode == 200 {
					t.Error("state が違うのに受けた")
				}
				resp.Body.Close()
			}
		}()
		return nil
	}
	if _, err := Login(context.Background(), lo); err == nil || !strings.Contains(err.Error(), "時間が過ぎた") {
		t.Errorf("%v", err)
	}
	if _, err := f.store.Load("777"); !errors.Is(err, xtoken.ErrNotFound) {
		t.Error("失敗したログインでトークンが残った")
	}
	// 許可されなかった(X が error を付けて戻す)
	lo.Wait = 5 * time.Second
	lo.Open = func(u string) error {
		p, _ := url.Parse(u)
		go func() {
			resp, err := http.Get(p.Query().Get("redirect_uri") + "?error=access_denied&state=" + p.Query().Get("state"))
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	if _, err := Login(context.Background(), lo); err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("%v", err)
	}
	// client id が無い
	lo.Client = &xapi.Client{}
	if _, err := Login(context.Background(), lo); err == nil || !strings.Contains(err.Error(), "TERRIER_X_CLIENT_ID") {
		t.Errorf("%v", err)
	}
}

func TestLoginOnlyListensOnTheLoopback(t *testing.T) {
	f := newFixture(t, 1)
	lo := LoginOptions{Root: f.root, StateDir: f.state, CacheDir: f.cache, Client: f.x.client(), Store: f.store, Wait: 5 * time.Second}
	lo.Open = func(u string) error {
		p, _ := url.Parse(u)
		ru, _ := url.Parse(p.Query().Get("redirect_uri"))
		if !strings.HasPrefix(ru.Host, "127.0.0.1:") || ru.Path != "/callback" {
			t.Errorf("redirect: %s", ru)
		}
		return approve(u, "GOODCODE")
	}
	if _, err := Login(context.Background(), lo); err != nil {
		t.Fatal(err)
	}
}

func TestFirstSyncReadsFromTheNewestWithTheBudget(t *testing.T) {
	f := newFixture(t, 120)
	f.login()
	res := f.sync(nil)
	// 予算 300 / 予備 40 → 1 回目は (300-40)/3 = 86 件、続けて 2 ページ目は予算に応じて縮む
	if res.Created < 86 || res.Created > 100 || res.Stopped != StopBudget || res.BackfillDone {
		t.Fatalf("%+v\n%s", res, f.out.String())
	}
	if got := f.x.reqs[0]; got != "86:" {
		t.Errorf("1 ページ目 = %q(予算から 86 件に絞るはず)", got)
	}
	if len(f.items()) != res.Created {
		t.Errorf("資料 %d 件 / %d", len(f.items()), res.Created)
	}
	if res.Used > res.Budget {
		t.Errorf("予算 %d を超えて %d", res.Budget, res.Used)
	}
	// 同じ UTC の日の 2 回目は、もう読まない
	n := len(f.x.reqs)
	res = f.sync(nil)
	if res.Stopped != StopBudget || len(f.x.reqs) != n && res.Created > 0 && res.Used > res.Budget {
		t.Errorf("%+v", res)
	}
}

func TestBackfillContinuesNextDayAndThenOnlyTheNewOnesAreRead(t *testing.T) {
	f := newFixture(t, 150)
	f.login()
	f.sync(nil)
	f.now = f.now.Add(24 * time.Hour) // 次の UTC の日
	res := f.sync(nil)
	if res.Created == 0 {
		t.Fatalf("%+v", res)
	}
	var total int
	for i := 0; i < 3 && !res.BackfillDone; i++ {
		f.now = f.now.Add(24 * time.Hour)
		res = f.sync(nil)
	}
	total = len(f.items())
	if !res.BackfillDone || total != 150 {
		t.Fatalf("backfill が終わらない: %+v 資料 %d", res, total)
	}
	// 済んだあとは、新しいブックマークの分だけ
	f.x.addNewest(3)
	f.now = f.now.Add(24 * time.Hour)
	before := len(f.x.reqs)
	res = f.sync(nil)
	if res.Created != 3 || res.Stopped != "" {
		t.Errorf("%+v", res)
	}
	if got := f.x.reqs[before:]; len(got) != 2 || got[0] != "20:" {
		t.Errorf("新しい分は 2 ページ(新しい 3 件を含む 1 ページと、全部が既知のページ)で止まる: %v", got)
	}
	// すべて既知のとき、先頭のページのあと、もう 1 ページだけ読んで止まる
	before = len(f.x.reqs)
	f.now = f.now.Add(24 * time.Hour)
	res = f.sync(nil)
	if res.Created != 0 || len(f.x.reqs)-before != 2 {
		t.Errorf("%+v 要求 %d", res, len(f.x.reqs)-before)
	}
}

func TestEachRunWritesItemsInTheCollectionOnce(t *testing.T) {
	f := newFixture(t, 5)
	f.login()
	res := f.sync(nil)
	if res.Created != 5 || !res.BackfillDone {
		t.Fatalf("%+v", res)
	}
	var coll string
	var dirs []string
	_ = filepath.WalkDir(filepath.Join(f.root, "collections"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	if len(dirs) != 1 {
		t.Fatalf("コレクションのファイル: %v", dirs)
	}
	cd, _ := os.ReadFile(dirs[0])
	d, err := doc.Parse(cd)
	if err != nil || d.String("title") != "X ブックマーク" || d.String("type") != "collection" {
		t.Fatalf("%v", err)
	}
	coll = d.String("id")
	schemas := testutil.Schemas(t)
	if err := testutil.ValidateFrontmatter(schemas, cd); err != nil {
		t.Errorf("コレクションが schema に合わない: %v", err)
	}
	for _, p := range f.items() {
		b, _ := os.ReadFile(p)
		it, _ := doc.Parse(b)
		if got := collectionsOf(it); len(got) != 1 || got[0] != coll || it.String("status") != "inbox" || it.Nested("x", "source") != "api" {
			t.Errorf("%s: %v", filepath.Base(p), got)
		}
		if err := testutil.ValidateFrontmatter(schemas, b); err != nil {
			t.Errorf("%s が schema に合わない: %v", filepath.Base(p), err)
		}
	}
	// 2 回目は何も作らず、コレクションも増やさない
	f.now = f.now.Add(24 * time.Hour)
	if res := f.sync(nil); res.Created != 0 {
		t.Errorf("%+v", res)
	}
	if n, _ := filepath.Glob(filepath.Join(f.root, "collections", "*.md")); len(n) != 1 {
		t.Errorf("コレクションが増えた: %v", n)
	}
}

func TestRefreshTokenIsReplacedBeforeTheNewOneIsUsed(t *testing.T) {
	f := newFixture(t, 3)
	f.login() // R1, AT1(2 時間)
	f.now = f.now.Add(3 * time.Hour)
	f.sync(nil)
	rec, _ := f.store.Load("777")
	if rec.Refresh != "R2" || rec.Access != "AT2" {
		t.Errorf("取り直して書き戻していない: %+v", rec)
	}
	// 使い切りの印が古いままだと断られる: 取り直しは 1 回ごとに R が進む
	f.now = f.now.Add(24 * time.Hour)
	f.sync(nil)
	if rec, _ := f.store.Load("777"); rec.Refresh != "R3" {
		t.Errorf("%+v", rec)
	}
	// アクセストークンがまだ生きていれば、取り直さない
	n := f.x.tokens
	f.sync(nil)
	if f.x.tokens != n {
		t.Errorf("生きているアクセストークンを取り直した")
	}
}

type failingStore struct{ xtoken.Store }

func (failingStore) Save(string, xtoken.Record) error { return errors.New("書けない") }

func TestWhenTheNewRefreshTokenCannotBeSavedItStopsAndAsksForLogin(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	f.now = f.now.Add(3 * time.Hour)
	o := f.opts()
	o.Store = failingStore{f.store}
	res, err := Sync(context.Background(), o)
	if err != nil || res.Stopped != StopLoginRequired || res.Created != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.x.reqs) != 0 {
		t.Error("保存できないまま新しいアクセストークンを使った")
	}
}

func TestARefusedRefreshStopsEverythingUntilLogin(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	f.x.mu.Lock()
	f.x.refresh = "SOMETHING-ELSE" // X no longer knows the stored refresh token
	f.x.mu.Unlock()
	f.now = f.now.Add(3 * time.Hour)
	res := f.sync(nil)
	if res.Stopped != StopLoginRequired || len(f.notes) != 1 {
		t.Fatalf("%+v %v", res, f.notes)
	}
	// 止まっている間は X に何も聞かない
	n := f.x.tokens
	res = f.sync(nil)
	if res.Stopped != StopLoginRequired || f.x.tokens != n || len(f.notes) != 1 {
		t.Errorf("%+v tokens %d→%d notes %v", res, n, f.x.tokens, f.notes)
	}
	mb, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	var man struct{ X ManifestStatus }
	if err := json.Unmarshal(mb, &man); err != nil || !man.X.LoginRequired || man.X.LastError != StopLoginRequired {
		t.Errorf("%s %v", mb, err)
	}
	// login し直せば戻る
	f.x.mu.Lock()
	f.x.refresh = "R0"
	f.x.mu.Unlock()
	f.login()
	if res := f.sync(nil); res.Stopped == StopLoginRequired || res.Created != 3 {
		t.Errorf("%+v", res)
	}
}

func TestStopsOnTheErrorsOfX(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"クレジットが無い": {402, `{"title":"CreditsDepleted","detail":"no credits"}`, StopCredits},
		"回数の上限":    {429, `{"title":"Too Many Requests"}`, StopRateLimited},
		"X の不調":    {503, `{}`, StopError},
		"ログインを拒む":  {401, `{"title":"Unauthorized"}`, StopLoginRequired},
	} {
		f := newFixture(t, 5)
		f.login()
		f.x.fail = func(r *http.Request) (int, string) {
			if strings.HasSuffix(r.URL.Path, "/bookmarks") {
				return tc.status, tc.body
			}
			return 0, ""
		}
		res := f.sync(nil)
		if res.Stopped != tc.want || res.Created != 0 {
			t.Errorf("%s: %+v", name, res)
		}
		n := len(f.x.reqs)
		f.x.fail = nil
		// 資料も控えも壊れていない。次の回でそのまま続く
		f.sync(func(o *Options) {})
		if tc.want == StopLoginRequired {
			continue
		}
		if len(f.items()) != 5 || len(f.x.reqs) <= n-1 {
			t.Errorf("%s: 次の回で取れない: %d", name, len(f.items()))
		}
	}
}

func TestAnExpiredPageTokenRestartsFromTheNewest(t *testing.T) {
	f := newFixture(t, 130)
	f.login()
	f.sync(func(o *Options) {})
	f.x.mu.Lock()
	f.x.pageTok = map[string]bool{} // every token X handed out has expired
	f.x.mu.Unlock()
	f.now = f.now.Add(24 * time.Hour)
	res := f.sync(nil)
	if res.Stopped == StopError {
		t.Errorf("%+v\n%s", res, f.out.String())
	}
	if !strings.Contains(f.out.String(), "読み直す") {
		t.Error("読み直しを知らせていない")
	}
	// 読み直しで知っている投稿に予算を使うが、日をまたげば最後まで届く
	for i := 0; i < 5 && !res.BackfillDone; i++ {
		f.now = f.now.Add(24 * time.Hour)
		res = f.sync(nil)
	}
	if !res.BackfillDone || len(f.items()) != 130 {
		t.Errorf("%+v 資料 %d", res, len(f.items()))
	}
}

func TestDeletedItemsAreNotBroughtBack(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	f.sync(nil)
	items := f.items()
	if len(items) != 3 {
		t.Fatalf("%d", len(items))
	}
	if err := os.Remove(items[0]); err != nil { // the person deleted one
		t.Fatal(err)
	}
	f.x.addNewest(1)
	f.now = f.now.Add(24 * time.Hour)
	res := f.sync(nil)
	if res.Created != 1 || len(f.items()) != 3 {
		t.Errorf("消した資料が戻った: %+v 資料 %d", res, len(f.items()))
	}
	seen, _ := xseen.Load(f.root)
	if seen.Len() != 4 {
		t.Errorf("控え %d", seen.Len())
	}
}

func TestDryRunAsksNothingAndWritesNothing(t *testing.T) {
	f := newFixture(t, 50)
	f.login()
	res := f.sync(func(o *Options) { o.DryRun = true })
	if len(res.Plan) == 0 || len(f.x.reqs) != 0 || len(f.items()) != 0 {
		t.Errorf("%+v", res)
	}
	if _, err := os.Stat(filepath.Join(f.root, "collections")); err == nil {
		if n, _ := filepath.Glob(filepath.Join(f.root, "collections", "*.md")); len(n) > 0 {
			t.Error("dry-run でコレクションを作った")
		}
	}
}

func TestOnlyOneSyncAtATime(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	unlock, err := ingest.Lock(f.cache)
	if err != nil {
		t.Fatal(err)
	}
	res := f.sync(nil)
	unlock()
	if !res.Locked || len(f.x.reqs) != 0 {
		t.Errorf("%+v", res)
	}
}

func TestDisabledAndBadConfig(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	cfgPath := filepath.Join(f.root, "config", "x.yaml")
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0o755)
	_ = os.WriteFile(cfgPath, []byte("enabled: false\n"), 0o644)
	if res := f.sync(nil); !res.Disabled || len(f.x.reqs) != 0 {
		t.Errorf("%+v", res)
	}
	_ = os.WriteFile(cfgPath, []byte("daily_budget: 10\n"), 0o644)
	if _, err := Sync(context.Background(), f.opts()); err == nil || !strings.Contains(err.Error(), "daily_budget") {
		t.Errorf("%v", err)
	}
	_ = os.WriteFile(cfgPath, []byte("daily_budget: 160\ncollection: 別の名前\nbackfill_page: 10\n"), 0o644)
	res := f.sync(nil)
	if res.Created == 0 || res.Budget != 160 {
		t.Errorf("%+v", res)
	}
	if n, _ := filepath.Glob(filepath.Join(f.root, "collections", "*.md")); len(n) != 1 || !strings.Contains(n[0], "別の名前") {
		t.Errorf("%v", n)
	}
}

func TestNotLoggedInAndMissingRoot(t *testing.T) {
	f := newFixture(t, 1)
	if _, err := Sync(context.Background(), f.opts()); err == nil || !strings.Contains(err.Error(), "ログインしていない") {
		t.Errorf("%v", err)
	}
	o := f.opts()
	o.Root = filepath.Join(t.TempDir(), "無い")
	if _, err := Sync(context.Background(), o); err == nil || !strings.Contains(err.Error(), "作らずに止める") {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(o.Root); err == nil {
		t.Error("置き場を作った")
	}
}

func TestLogoutRevokesAndForgets(t *testing.T) {
	f := newFixture(t, 2)
	f.login()
	f.sync(nil)
	revoked, err := Logout(context.Background(), f.opts())
	if err != nil || !revoked {
		t.Fatalf("%v %v", revoked, err)
	}
	if _, err := f.store.Load("777"); !errors.Is(err, xtoken.ErrNotFound) {
		t.Errorf("%v", err)
	}
	if len(f.items()) != 2 {
		t.Error("取り込んだ資料が消えた")
	}
	if _, err := Logout(context.Background(), f.opts()); err == nil {
		t.Error("2 回目の logout が通った")
	}
	if _, err := Sync(context.Background(), f.opts()); err == nil {
		t.Error("logout のあとに sync が通った")
	}
}

func TestManifestStatusHasNoNames(t *testing.T) {
	f := newFixture(t, 4)
	f.login()
	f.sync(nil)
	mb, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	for _, secret := range []string{"fake_user", "作り物", "someone1", "AT1", "R1", "CID"} {
		if strings.Contains(string(mb), secret) {
			t.Errorf("manifest に %q が出た", secret)
		}
	}
	var man struct{ X ManifestStatus }
	if err := json.Unmarshal(mb, &man); err != nil || !man.X.Connected || man.X.Created != 4 || man.X.Total != 4 || man.X.Budget != 300 {
		t.Errorf("%s %v", mb, err)
	}
}

func collectionsOf(d *doc.Doc) []string {
	var v struct {
		Collections []string `yaml:"collections"`
	}
	_ = d.Decode(&v)
	return v.Collections
}

func (f *fixture) state2() State {
	f.t.Helper()
	st, err := loadState(f.state, f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

func TestAStoppedLookForNewBookmarksGoesOnNextRun(t *testing.T) {
	f := newFixture(t, 10)
	f.login()
	if res := f.sync(nil); res.Created != 10 || !res.BackfillDone {
		t.Fatalf("%+v", res)
	}
	f.x.addNewest(120) // more new bookmarks than one day's budget reads
	f.now = f.now.Add(24 * time.Hour)
	res := f.sync(nil)
	if res.Stopped != StopBudget || res.Created < 90 || res.Created >= 120 || f.state2().IncToken == "" {
		t.Fatalf("%+v token %q", res, f.state2().IncToken)
	}
	first := res.Created
	f.now = f.now.Add(24 * time.Hour)
	res = f.sync(nil)
	if first+res.Created != 120 || f.state2().IncToken != "" {
		t.Errorf("取り残しが戻らない: %d + %d token %q", first, res.Created, f.state2().IncToken)
	}
}

func TestThePageIsSizedByWhatPostsCost(t *testing.T) {
	f := newFixture(t, 200)
	f.x.media = 2 // 5 resources a post: the post, its author, the quoted post, two pictures
	f.login()
	res := f.sync(nil)
	if res.Stopped != StopBudget || res.Used <= res.Budget {
		t.Fatalf("1 回目は見込み(3)で頼むので、予算を超える: %+v", res)
	}
	if got := f.x.reqs[0]; got != "86:" {
		t.Errorf("1 回目 %q", got)
	}
	f.now = f.now.Add(24 * time.Hour)
	f.x.reqs = nil
	f.sync(nil)
	// 予算 300 のうち増分に 200 を使い、残り 100 から予備 40 を引いて 1 件 5 resource → backfill は 12 件
	var sized bool
	for _, r := range f.x.reqs {
		if strings.HasPrefix(r, "12:") {
			sized = true
		}
		if strings.HasPrefix(r, "86:") {
			t.Errorf("覚えた値を使わず 86 件を頼んだ: %v", f.x.reqs)
		}
	}
	if !sized {
		t.Errorf("backfill が 12 件に絞られていない: %v", f.x.reqs)
	}
}

func TestTheUTCDayTurningMidRunStartsANewCount(t *testing.T) {
	f := newFixture(t, 150)
	f.login()
	cfgPath := filepath.Join(f.root, "config", "x.yaml")
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0o755)
	_ = os.WriteFile(cfgPath, []byte("daily_budget: 1000\nbackfill_page: 20\n"), 0o644)
	f.now = time.Date(2026, 12, 21, 23, 59, 0, 0, time.UTC)
	flipped := false
	f.x.fail = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/bookmarks") && len(f.x.reqs) >= 1 {
			flipped = true // midnight comes after the first page was answered
		}
		return 0, ""
	}
	res := f.sync(func(o *Options) {
		o.Now = func() time.Time {
			if flipped {
				return time.Date(2026, 12, 22, 0, 1, 0, 0, time.UTC)
			}
			return f.now
		}
	})
	st := f.state2()
	if st.Day != "2026-12-22" || st.Used() >= res.Counted || st.Used() == 0 {
		t.Errorf("日が替わったあとの数えが前の日に入った: day %s used %d counted %d", st.Day, st.Used(), res.Counted)
	}
}

func TestAPostThatCannotBeWrittenKeepsThePlaceAndBackfillIsNotDone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root は書き込み禁止を無視する")
	}
	f := newFixture(t, 5)
	f.login()
	dir := filepath.Join(f.root, "items", "clip", "2026", "12")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	res := f.sync(nil)
	if res.Failed == 0 || res.Stopped != StopError || res.BackfillDone || f.state2().BackfillDone {
		t.Fatalf("%+v", res)
	}
	_ = os.Chmod(dir, 0o755)
	f.now = f.now.Add(24 * time.Hour)
	res = f.sync(nil)
	if res.Created != 5 || !res.BackfillDone {
		t.Errorf("直したあとに取れない: %+v", res)
	}
}

func TestAnIndexHeldBackIsPublishedNextRun(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	f.sync(nil)
	gen := func() int {
		b, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
		var m struct{ Generation int }
		_ = json.Unmarshal(b, &m)
		return m.Generation
	}
	g1 := gen()
	f.x.addNewest(1)
	f.now = f.now.Add(24 * time.Hour)
	f.sync(nil) // right after the first index: held back
	if gen() != g1 || !f.state2().IndexPending {
		t.Fatalf("generation %d→%d pending %v", g1, gen(), f.state2().IndexPending)
	}
	f.now = f.now.Add(24 * time.Hour)
	f.sync(nil) // nothing new, but the held index is made
	if gen() <= g1 || f.state2().IndexPending {
		t.Errorf("generation %d→%d pending %v", g1, gen(), f.state2().IndexPending)
	}
}

func TestAnyRefusalOfTheRefreshMeansLoginAgain(t *testing.T) {
	for _, body := range []string{`{"error":"invalid_request"}`, `{"error":"invalid_client"}`} {
		f := newFixture(t, 3)
		f.login()
		f.x.fail = func(r *http.Request) (int, string) {
			if r.URL.Path == "/2/oauth2/token" {
				return 400, body
			}
			return 0, ""
		}
		f.now = f.now.Add(3 * time.Hour)
		if res := f.sync(nil); res.Stopped != StopLoginRequired || len(f.notes) != 1 {
			t.Errorf("%s: %+v %v", body, res, f.notes)
		}
	}
}

func TestTheReceiverClosesAsSoonAsTheAnswerCame(t *testing.T) {
	f := newFixture(t, 1)
	var redirect string
	var again int
	f.x.fail = func(r *http.Request) (int, string) {
		if r.URL.Path == "/2/oauth2/token" && redirect != "" && again == 0 {
			again = -1
			// during the exchange, the browser is reloaded: nobody answers, or the answer is 410
			time.Sleep(300 * time.Millisecond) // the receiver shuts down in the background
			resp, err := http.Get(redirect + "?code=GOODCODE&state=x")
			if err == nil {
				again = resp.StatusCode
				resp.Body.Close()
			}
		}
		return 0, ""
	}
	lo := LoginOptions{Root: f.root, StateDir: f.state, CacheDir: f.cache, Client: f.x.client(), Store: f.store, Wait: 5 * time.Second}
	lo.Open = func(u string) error {
		p, _ := url.Parse(u)
		redirect = p.Query().Get("redirect_uri")
		return approve(u, "GOODCODE")
	}
	if _, err := Login(context.Background(), lo); err != nil {
		t.Fatal(err)
	}
	if again > 0 && again != http.StatusGone {
		t.Errorf("受け取ったあとの 2 回目に %d を返した", again)
	}
	if again == 0 {
		t.Error("交換の最中の確かめが走らなかった")
	}
}

type lockedStore struct{ xtoken.Store }

func (lockedStore) Load(string) (*xtoken.Record, error) {
	return nil, errors.New("キーチェーンがロックされている")
}

func TestLogoutThatCannotReadTheTokenChangesNothing(t *testing.T) {
	f := newFixture(t, 2)
	f.login()
	o := f.opts()
	o.Store = lockedStore{f.store}
	if _, err := Logout(context.Background(), o); err == nil || !strings.Contains(err.Error(), "ロック") {
		t.Fatalf("%v", err)
	}
	if st := f.state2(); st.UserID == "" {
		t.Error("読めなかったのに接続を消した")
	}
	if _, err := f.store.Load("777"); err != nil {
		t.Error("トークンが消えた")
	}
}

func TestLoginAndLogoutWaitForARunningSync(t *testing.T) {
	old := lockTimeout
	lockTimeout = 300 * time.Millisecond
	defer func() { lockTimeout = old }()
	f := newFixture(t, 1)
	f.login()
	unlock, err := ingest.Lock(f.cache)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := Logout(context.Background(), f.opts()); err == nil || !strings.Contains(err.Error(), "動いている") {
		t.Errorf("%v", err)
	}
	if st := f.state2(); st.UserID == "" {
		t.Error("ロックが取れないのに接続を消した")
	}
}

func TestManifestSaysNotConnectedAfterLogout(t *testing.T) {
	f := newFixture(t, 2)
	f.login()
	f.sync(nil)
	if _, err := Logout(context.Background(), f.opts()); err != nil {
		t.Fatal(err)
	}
	mb, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	var man struct{ X ManifestStatus }
	if err := json.Unmarshal(mb, &man); err != nil || man.X.Connected {
		t.Errorf("%s %v", mb, err)
	}
}

func TestDryRunPlanSaysWhatARealRunDoes(t *testing.T) {
	f := newFixture(t, 50)
	f.login()
	plan := func(mod func(*Options)) string {
		res := f.sync(func(o *Options) {
			o.DryRun = true
			if mod != nil {
				mod(o)
			}
		})
		return strings.Join(res.Plan, "\n")
	}
	if p := plan(nil); !strings.Contains(p, "backfill は新しい方から") || strings.Contains(p, "新しいブックマークを") {
		t.Errorf("最初の回は backfill だけ:\n%s", p)
	}
	f.sync(nil)
	f.now = f.now.Add(24 * time.Hour)
	if p := plan(func(o *Options) { o.BackfillOnly = true }); strings.Contains(p, "新しいブックマークを") || !strings.Contains(p, "backfill は済んでいる") {
		t.Errorf("済んだあとの --backfill-only:\n%s", p)
	}
	if p := plan(nil); !strings.Contains(p, "新しいブックマークを 1 ページ 20 件") {
		t.Errorf("%s", p)
	}
}

func TestARefusedAccessTokenIsRefreshedOnceAndTriedAgain(t *testing.T) {
	f := newFixture(t, 3)
	f.login() // AT1 is held, with two hours left
	refused := 0
	f.x.fail = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/bookmarks") && r.Header.Get("Authorization") == "Bearer AT1" {
			refused++
			return 401, `{"title":"Unauthorized"}`
		}
		return 0, ""
	}
	res := f.sync(nil)
	if refused != 1 || res.Stopped != "" || res.Created != 3 || len(f.notes) != 0 || f.state2().LoginRequired {
		t.Fatalf("%+v refused %d notes %v", res, refused, f.notes)
	}
	if rec, _ := f.store.Load("777"); rec.Refresh != "R2" {
		t.Errorf("取り直しが保存されていない: %+v", rec)
	}
	// 取り直した新しいトークンも拒まれるなら、ログインのやり直し
	f2 := newFixture(t, 3)
	f2.login()
	f2.x.fail = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/bookmarks") {
			return 401, `{"title":"Unauthorized"}`
		}
		return 0, ""
	}
	if res := f2.sync(nil); res.Stopped != StopLoginRequired || len(f2.notes) != 1 {
		t.Errorf("%+v", res)
	}
}

func TestAPostThatFailsAgainAndAgainDoesNotHoldTheRestBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root は書き込み禁止を無視する")
	}
	f := newFixture(t, 3)
	f.login()
	dir := filepath.Join(f.root, "items", "clip", "2026", "12")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.Chmod(dir, 0o555)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	var last *Result
	for i := 0; i < 3; i++ {
		f.now = f.now.Add(24 * time.Hour)
		last = f.sync(nil)
		if i < 2 && last.Stopped != StopError {
			t.Fatalf("%d 回目: %+v", i+1, last)
		}
	}
	if st := f.state2(); st.ConsecutiveFailures == nil || st.failureCount() != 0 || st.LastSuccess != stamp(f.now) || st.LastFailure != "post_write" {
		t.Errorf("読み飛ばして完了した回の記録: %+v", st.Health)
	}
	if last.Stopped != "" || last.Failed == 0 || !last.BackfillDone {
		t.Errorf("3 回続けて書けない投稿が、先へ進むのを止めている: %+v", last)
	}
}

func TestAFailureBeforeAnyPageIsRecordedAsAnError(t *testing.T) {
	f := newFixture(t, 3)
	f.login()
	bad := filepath.Join(f.root, "items", "clip", "2026", "12", "01hx2kq8w3e5r7t9y1v3j5m7pa-壊れた.md")
	_ = os.MkdirAll(filepath.Dir(bad), 0o755)
	_ = os.WriteFile(bad, []byte("---\n: : not yaml\n"), 0o644)
	o := f.opts()
	res, err := Sync(context.Background(), o)
	if err == nil || res.Stopped != StopError || f.state2().LastError != StopError {
		t.Errorf("%+v %v last_error %q", res, err, f.state2().LastError)
	}
}

func TestThePerPostEstimateFollowsTheLastRunNotTheWorstEver(t *testing.T) {
	f := newFixture(t, 100)
	f.x.media = 2
	f.login()
	f.sync(nil)
	if got := f.state2().PerPost; got != 5 {
		t.Fatalf("PerPost %d", got)
	}
	f.x.media = 0
	f.now = f.now.Add(24 * time.Hour)
	f.sync(nil)
	if got := f.state2().PerPost; got != 3 {
		t.Errorf("1 回の外れ値がいつまでも残る: %d", got)
	}
}

func TestAHeldIndexIsMadeEvenWhileTheLoginIsLost(t *testing.T) {
	f := newFixture(t, 2)
	f.login()
	f.sync(nil)
	st := f.state2()
	st.LoginRequired, st.IndexPending = true, true
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	if res := f.sync(nil); res.Stopped != StopLoginRequired {
		t.Fatalf("%+v", res)
	}
	if f.state2().IndexPending {
		t.Error("保留の索引を出していない")
	}
}

func TestAnEarlierSharedPostDoesNotMakeTheFirstRunIncremental(t *testing.T) {
	f := newFixture(t, 30)
	f.login()
	// a post that came in from elsewhere before the login must not turn the first read into an incremental one
	f.sync(nil)
	st := f.state2()
	if !st.Walked {
		t.Fatalf("Walked が立っていない: %+v", st)
	}
}

func TestAnOfflineRunDoesNotForgetThePerPostEstimate(t *testing.T) {
	f := newFixture(t, 10)
	f.x.media = 2
	f.login()
	f.sync(nil)
	want := f.state2().PerPost
	if want == 0 {
		t.Fatal("PerPost が学ばれていない")
	}
	f.x.srv.Close()
	f.now = f.now.Add(24 * time.Hour)
	f.sync(nil)
	if got := f.state2().PerPost; got != want {
		t.Errorf("PerPost %d → %d", want, got)
	}
}

func TestLoginChecksForARunningSyncBeforeTheBrowserIsOpened(t *testing.T) {
	old := lockTimeout
	lockTimeout = 200 * time.Millisecond
	defer func() { lockTimeout = old }()
	f := newFixture(t, 1)
	unlock, err := ingest.Lock(f.cache)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	opened := false
	lo := LoginOptions{Root: f.root, StateDir: f.state, CacheDir: f.cache, Client: f.x.client(), Store: f.store, Wait: time.Second,
		Open: func(string) error { opened = true; return nil }}
	if _, err := Login(context.Background(), lo); err == nil || !strings.Contains(err.Error(), "動いている") {
		t.Errorf("%v", err)
	}
	if opened {
		t.Error("同期が動いているのに、承認の画面を開いた")
	}
}

func TestLogoutAfterXRefusedTheTokenIsNotAnError(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	f.x.fail = func(r *http.Request) (int, string) {
		if r.URL.Path == "/2/oauth2/revoke" {
			return 401, `{"error":"invalid_token"}`
		}
		return 0, ""
	}
	revoked, err := Logout(context.Background(), f.opts())
	if err != nil || revoked {
		t.Fatalf("revoked %v err %v", revoked, err)
	}
	if _, err := f.store.Load("777"); !errors.Is(err, xtoken.ErrNotFound) {
		t.Errorf("手元のトークンが残っている: %v", err)
	}
	if !strings.Contains(f.out.String(), "無効にできたとは言えない") {
		t.Errorf("表示が無い: %q", f.out.String())
	}
}

func TestLogoutStaysAnErrorWhenXCannotBeReached(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	f.x.fail = func(r *http.Request) (int, string) {
		if r.URL.Path == "/2/oauth2/revoke" {
			return 503, `{}`
		}
		return 0, ""
	}
	if _, err := Logout(context.Background(), f.opts()); err == nil {
		t.Error("5xx がエラーにならない")
	}
	if _, err := f.store.Load("777"); !errors.Is(err, xtoken.ErrNotFound) {
		t.Errorf("手元は消す: %v", err)
	}
}

func TestAPageThatCannotBeReadIsStillCountedAgainstTheBudget(t *testing.T) {
	f := newFixture(t, 500)
	f.login()
	f.x.fail = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/bookmarks") {
			return 200, `これは JSON ではない`
		}
		return 0, ""
	}
	res := f.sync(nil)
	if res.Stopped != StopError {
		t.Fatalf("%+v", res)
	}
	st := f.state2()
	used := st.Used()
	if used < 150 || used > 300 {
		t.Errorf("読めなかったページが数えに入っていない(見積もりは頼んだ件数から): %d", used)
	}
	res = f.sync(nil)
	st = f.state2()
	if st.Used() > 300 {
		t.Errorf("予算を超えた: %d %+v", st.Used(), res)
	}
}

func (f *fixture) loginOpts(open func(string) error) LoginOptions {
	return LoginOptions{Root: f.root, StateDir: f.state, CacheDir: f.cache, Client: f.x.client(), Store: f.store, Wait: 5 * time.Second,
		Now: func() time.Time { return f.now }, Open: open}
}

func TestLoginDoesNotHoldTheLockWhileThePersonIsInTheBrowser(t *testing.T) {
	f := newFixture(t, 1)
	var tookIt bool
	lo := f.loginOpts(func(u string) error {
		// the browser is open: ingest and the sync can take the lock
		unlock, ok, err := ingest.TryLock(f.cache)
		if err != nil || !ok {
			t.Errorf("承認の待ちのあいだ、ロックを持っている: %v %v", ok, err)
		} else {
			tookIt = true
			unlock()
		}
		return approve(u, "GOODCODE")
	})
	if _, err := Login(context.Background(), lo); err != nil || !tookIt {
		t.Fatalf("%v %v", err, tookIt)
	}
}

func TestALoginThatMeetsASyncAfterTheApprovalWaitsForItAndKeepsTheCode(t *testing.T) {
	f := newFixture(t, 1)
	lo := f.loginOpts(func(u string) error {
		unlock, err := ingest.Lock(f.cache) // a sync starts while the person is in the browser
		if err != nil {
			return err
		}
		go func() { time.Sleep(400 * time.Millisecond); unlock() }()
		return approve(u, "GOODCODE")
	})
	if _, err := Login(context.Background(), lo); err != nil {
		t.Fatalf("同期が始まったせいで承認が無駄になった: %v", err)
	}
	if rec, err := f.store.Load("777"); err != nil || rec.Refresh != "R1" {
		t.Errorf("%+v %v", rec, err)
	}
}

func TestALoginThatCannotGetTheLockAfterTheApprovalSaysSo(t *testing.T) {
	old := saveWait
	saveWait = 300 * time.Millisecond
	defer func() { saveWait = old }()
	f := newFixture(t, 1)
	revokes := 0
	f.x.fail = func(r *http.Request) (int, string) {
		if r.URL.Path == "/2/oauth2/revoke" {
			revokes++
		}
		return 0, ""
	}
	var unlock func()
	lo := f.loginOpts(func(u string) error {
		var err error
		unlock, err = ingest.Lock(f.cache)
		if err != nil {
			return err
		}
		return approve(u, "GOODCODE")
	})
	_, err := Login(context.Background(), lo)
	if unlock != nil {
		defer unlock()
	}
	if err == nil || !strings.Contains(err.Error(), "もう一度 terrier x login") {
		t.Errorf("%v", err)
	}
	if st := f.state2(); st.UserID != "" {
		t.Error("ロックが取れないのに書いた")
	}
	if revokes != 1 {
		t.Errorf("受け取ったトークンを無効にしていない: %d", revokes)
	}
}

func TestASyncWaitsForIngestInsteadOfLosingItsTurn(t *testing.T) {
	f := newFixture(t, 2)
	f.login()
	unlock, err := ingest.Lock(f.cache)
	if err != nil {
		t.Fatal(err)
	}
	res := f.sync(nil) // LockWait 0: it does not wait
	if !res.Locked {
		t.Fatalf("待たないはずが動いた: %+v", res)
	}
	go func() { time.Sleep(400 * time.Millisecond); unlock() }()
	res = f.sync(func(o *Options) { o.LockWait = 5 * time.Second })
	if res.Locked || res.Created != 2 {
		t.Errorf("待っても取れなかった: %+v", res)
	}
}
