package xsync

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/xapi"
	"github.com/shiroinock/terrier/cli/internal/xtoken"
)

// DefaultPort is the port of the redirect address the X app is registered with.
const DefaultPort = 8765

// LoginOptions of Login.
type LoginOptions struct {
	Root, StateDir string
	CacheDir       string       // where the library lock is (the state is changed under it)
	Client         *xapi.Client // ClientID is the id of the person's X app
	Store          xtoken.Store
	Port           int           // 0 picks a free one (tests only: X wants the address registered)
	Wait           time.Duration // how long to wait for the person (5 minutes)
	Open           func(url string) error
	Out            io.Writer
	Now            func() time.Time
}

type callback struct {
	code string
	err  error
}

// Login runs the OAuth 2.0 flow with PKCE: it opens the page of X in the browser, receives the answer
// on 127.0.0.1, trades the code for tokens, and keeps them in the store.
func Login(ctx context.Context, o LoginOptions) (*xapi.User, error) {
	if o.Client == nil || o.Client.ClientID == "" {
		return nil, errors.New("client id が無い。環境変数 TERRIER_X_CLIENT_ID に X のアプリの Client ID を入れて流す")
	}
	if o.Wait <= 0 {
		o.Wait = 5 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	// a sync that is running is known before anything is asked of the person: the lock is taken and let go
	// at once. It is not held while the person is in the browser (ingest and the sync go on), and is taken
	// again, for a moment, to write the login.
	unlock0, err := lockWait(ctx, o.CacheDir, lockTimeout)
	if err != nil {
		return nil, err
	}
	unlock0()
	port := o.Port
	// only the loopback address: nothing else on the network can reach the receiver
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("受け口を開けない(%d 番がほかで使われている? --port で変えるなら X のアプリの Callback URL も合わせる): %w", port, err)
	}
	defer ln.Close()
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", ln.Addr().(*net.TCPAddr).Port)
	verifier, challenge, err := xapi.NewPKCE()
	if err != nil {
		return nil, err
	}
	state, err := xapi.NewState()
	if err != nil {
		return nil, err
	}

	got := make(chan callback, 1)
	var once sync.Once
	var srv *http.Server
	delivered := false
	var mu sync.Mutex
	// deliver takes the first valid answer; the receiver is shut down at once, whatever happens next
	deliver := func(c callback) bool {
		mu.Lock()
		defer mu.Unlock()
		if delivered {
			return false
		}
		delivered = true
		once.Do(func() { got <- c })
		go func() {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
		}()
		return true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "state が合わない", http.StatusBadRequest)
			return // somebody else's request: the real answer may still come
		}
		if e := q.Get("error"); e != "" {
			if deliver(callback{err: fmt.Errorf("X が許可を返さなかった: %s", e)}) {
				page(w, "許可されなかった。terrier に戻って、もう一度流す。")
			} else {
				http.Error(w, "もう受け取った", http.StatusGone)
			}
			return
		}
		code := q.Get("code")
		if code == "" {
			http.Error(w, "code が無い", http.StatusBadRequest)
			return
		}
		if !deliver(callback{code: code}) {
			http.Error(w, "もう受け取った", http.StatusGone)
			return
		}
		page(w, "許可を受け取った。このタブは閉じてよい。")
	})
	srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	u := o.Client.AuthorizeURL(redirect, state, challenge)
	if o.Out != nil {
		fmt.Fprintf(o.Out, "ブラウザで X の許可の画面を開く。開かなければ、次の URL を開く:\n%s\n", u)
	}
	if o.Open != nil {
		if err := o.Open(u); err != nil && o.Out != nil {
			fmt.Fprintf(o.Out, "ブラウザを開けなかった(%v)。上の URL を手で開く\n", err)
		}
	}
	var cb callback
	select {
	case cb = <-got:
	case <-time.After(o.Wait):
		return nil, errors.New("許可の返事が来ないまま時間が過ぎた。もう一度流す")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if cb.err != nil {
		return nil, cb.err
	}
	// the code lives 30 seconds: it is traded at once, before the lock is asked for
	xctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tok, err := o.Client.Exchange(xctx, cb.code, verifier, redirect)
	if err != nil {
		return nil, err
	}
	if tok.RefreshToken == "" {
		return nil, errors.New("リフレッシュトークンが返らなかった。X のアプリで offline.access を許しているか確かめる")
	}
	me, err := o.Client.Me(xctx, tok.AccessToken)
	if err != nil {
		return nil, err
	}
	if tok.ExpiresIn <= 0 {
		tok.ExpiresIn = 7200
	}
	rec := xtoken.Record{ClientID: o.Client.ClientID, Refresh: tok.RefreshToken, Access: tok.AccessToken,
		ExpiresAt: o.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)}
	// the state and the tokens change under the library lock, so that a sync that began meanwhile does not
	// write its older picture over them. The tokens are in hand and nothing is lost by waiting: a run of
	// the sync is waited out (the wait is long; it holds the lock for the length of a run).
	if o.Out != nil {
		fmt.Fprintln(o.Out, "許可を受け取った。ログインを書く")
	}
	unlock, err := lockWait(ctx, o.CacheDir, saveWait, func() {
		if o.Out != nil {
			fmt.Fprintln(o.Out, "terrier x sync か ingest が動いている。終わるのを待つ(最長 5 分。トークンは手元にあり、承認はやり直さずに済む)")
		}
	})
	if err != nil {
		// the tokens are not kept: they are made useless at X, so that no valid login is left unused
		rctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if rerr := o.Client.Revoke(rctx, tok.RefreshToken); rerr != nil {
			return nil, fmt.Errorf("%w(許可は受け取ったが、保存できなかった。X でも無効にできなかったので、X のアプリの設定から許可を外してから、もう一度 terrier x login を流す)", err)
		}
		return nil, fmt.Errorf("%w(許可は受け取ったが、保存できなかった。もう一度 terrier x login を流す)", err)
	}
	defer unlock()
	if err := o.Store.Save(me.ID, rec); err != nil {
		return nil, fmt.Errorf("トークンを %s に保存できない: %w", o.Store.Name(), err)
	}
	st, err := loadState(o.StateDir, o.Root)
	if err != nil {
		st = State{}
	}
	sameAccount := st.UserID == me.ID
	if st.UserID != "" && st.UserID != me.ID {
		_ = o.Store.Delete(st.UserID) // another account: the old login is not kept
		// what belongs to the account goes; what X billed today stays (a day is billed once, whoever logs in)
		st = State{Day: st.Day, Keys: st.Keys, PerPost: st.PerPost, RescanDay: st.RescanDay, RescanKeys: st.RescanKeys}
	}
	st.UserID, st.Username, st.ConnectedAt = me.ID, me.Username, stamp(o.Now())
	if !sameAccount {
		st.Walked, st.BackfillDone, st.BackfillToken, st.IncToken = false, false, "", ""
	}
	st.LoginRequired, st.LastError, st.LastErrorAt = false, "", ""
	if err := saveState(o.StateDir, o.Root, st); err != nil {
		return nil, err
	}
	budget := 0
	if cfg, _, cerr := LoadConfig(o.Root); cerr == nil {
		budget = cfg.DailyBudget
	}
	if merr := index.WriteXStatus(o.Root, st.manifest(o.Root, budget)); merr != nil {
		telemetry.Logger().WarnContext(ctx, "x manifest not written", telemetry.Err(merr))
	}
	telemetry.Logger().InfoContext(ctx, "x login done", "store", o.Store.Name())
	return me, nil
}

func page(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><title>terrier</title><p>%s</p>", html.EscapeString(msg))
}

// OpenBrowser opens a page in the default browser (`open` on macOS, `xdg-open` elsewhere).
func OpenBrowser(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("%s が見つからない", name)
	}
	return exec.Command(bin, url).Start()
}

// lockTimeout is how long login and logout wait for the library lock.
var lockTimeout = 15 * time.Second

// errLockBusy: ingest, the sync or another writer still holds the library lock after the wait.
var errLockBusy = errors.New("terrier x sync か ingest が動いている。終わってから流し直す")

// saveWait is how long login waits for the lock to write what it was given: the sync may be in the middle of a run.
var saveWait = 5 * time.Minute

// lockWait takes the library lock (the sync holds it for the whole run), waiting for it up to wait.
// onWait, when given, is called once, when the lock is found taken.
func lockWait(ctx context.Context, cacheDir string, wait time.Duration, onWait ...func()) (func(), error) {
	deadline := time.Now().Add(wait)
	told := false
	for {
		unlock, ok, err := ingest.TryLock(cacheDir)
		if err != nil {
			return nil, err
		}
		if ok {
			return unlock, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, errLockBusy
		}
		if !told {
			told = true
			for _, f := range onWait {
				f()
			}
		}
		if left > 200*time.Millisecond {
			left = 200 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(left):
		}
	}
}

// Logout makes the login useless at X (when it can), and forgets it here. The items stay.
func Logout(ctx context.Context, o Options) (revoked bool, err error) {
	unlock, err := lockWait(ctx, o.CacheDir, lockTimeout)
	if err != nil {
		return false, err
	}
	defer unlock()
	st, err := loadState(o.StateDir, o.Root)
	if err != nil {
		return false, err
	}
	if st.UserID == "" {
		return false, errors.New("ログインしていない")
	}
	rec, lerr := o.Store.Load(st.UserID)
	if lerr != nil && !errors.Is(lerr, xtoken.ErrNotFound) && !errors.Is(lerr, xtoken.ErrCorrupt) {
		// the login is neither revoked nor forgotten: say so, and let the person try again
		return false, fmt.Errorf("%s からトークンを読めない(ロックされている?): %w", o.Store.Name(), lerr)
	}
	var rerr error
	if lerr == nil && o.Client != nil {
		c := *o.Client
		c.ClientID = rec.ClientID
		rerr = c.Revoke(ctx, rec.Refresh)
		revoked = rerr == nil
	}
	if derr := o.Store.Delete(st.UserID); derr != nil {
		return revoked, fmt.Errorf("%s から消せない: %w", o.Store.Name(), derr)
	}
	st = State{Day: st.Day, Keys: st.Keys, PerPost: st.PerPost, RescanDay: st.RescanDay, RescanKeys: st.RescanKeys} // the next login may be another account; what X billed today stays
	if err := saveState(o.StateDir, o.Root, st); err != nil {
		return revoked, err
	}
	if merr := index.WriteXStatus(o.Root, ManifestStatus{Connected: false}); merr != nil {
		o.logf("manifest に書けない: %v", merr)
	}
	var xe *xapi.Error
	if errors.As(rerr, &xe) && (xe.Status == http.StatusBadRequest || xe.Status == http.StatusUnauthorized) {
		// X no longer accepts this token (it ran out, or the app was removed): nothing is left to make useless
		o.logf("X はトークンを受け付けなかった(%d)。無効にできたとは言えない", xe.Status)
		return false, nil
	}
	if rerr != nil {
		return false, fmt.Errorf("X でトークンを無効にできなかった(手元からは消した): %w", rerr)
	}
	return revoked, nil
}

// Info is what `terrier x status` shows.
type Info struct {
	Health
	SeenUnavailable   bool
	ConfigUnavailable bool
	Connected         bool
	Username          string
	ConnectedAt       string
	LoginRequired     bool
	Store             string
	LastRun           string
	LastCreated       int
	LastMerged        int
	LastError         string
	LastErrorAt       string
	LastRescan        string
	RescanPhase       string // "" when no rescan is going on
	Used, Budget      int
	BackfillDone      bool
	BackfillOpen      bool // a place to go on from is kept
	TakenIn           int
	Enabled           bool
}

// Status reads the state; it asks nothing of X.
func Status(o Options) (*Info, error) {
	cfg, _, configErr := LoadConfig(o.Root)
	st, err := loadState(o.StateDir, o.Root)
	if err != nil {
		return nil, err
	}
	now := o.now()
	st.rollover(now)
	seen, seenErr := loadSeenCount(o.Root)
	return &Info{Health: st.Health, SeenUnavailable: seenErr != nil, ConfigUnavailable: configErr != nil, Connected: st.UserID != "", Username: st.Username, ConnectedAt: st.ConnectedAt, LoginRequired: st.LoginRequired,
		Store: o.Store.Name(), LastRun: st.LastRun, LastCreated: st.LastCreated, LastMerged: st.LastMerged, LastError: st.LastError,
		LastErrorAt: st.LastErrorAt, LastRescan: st.LastRescan, RescanPhase: rescanPhase(st), Used: st.Used(), Budget: cfg.DailyBudget, BackfillDone: st.BackfillDone,
		BackfillOpen: st.BackfillToken != "", TakenIn: seen, Enabled: cfg.On()}, errors.Join(configErr, seenErr)
}

func rescanPhase(st State) string {
	if st.Rescan == nil {
		return ""
	}
	return st.Rescan.Phase
}
