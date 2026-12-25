package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/config"
	"github.com/shiroinock/terrier/cli/internal/xapi"
	"github.com/shiroinock/terrier/cli/internal/xsync"
	"github.com/shiroinock/terrier/cli/internal/xtoken"
)

// newXClient makes the client of X. The tests replace it with one that talks to a local server.
var newXClient = func(clientID string) *xapi.Client { return xapi.New(clientID) }

// openBrowser opens the page of X; the tests replace it.
var openBrowser = xsync.OpenBrowser

// notifyUser tells the person something without a terminal (the sync runs from launchd).
var notifyUser = func(text string) {
	if bin, err := exec.LookPath("osascript"); err == nil {
		// the text is fixed by the program: nothing of a post or an account goes into it
		_ = exec.Command(bin, "-e", `display notification "`+strings.ReplaceAll(text, `"`, "'")+`" with title "terrier"`).Run()
	}
}

func runX(args []string) error {
	if len(args) == 0 {
		return errors.New("使い方: terrier x login | sync | status | logout")
	}
	switch args[0] {
	case "login":
		return runXLogin(args[1:])
	case "sync":
		return runXSync(args[1:])
	case "status":
		return runXStatus(args[1:])
	case "logout":
		return runXLogout(args[1:])
	}
	return fmt.Errorf("知らないコマンド: terrier x %s(login | sync | status | logout)", args[0])
}

func xOptions(root string) (xsync.Options, error) {
	store, err := xtoken.Open(config.StateDir())
	if err != nil {
		return xsync.Options{}, err
	}
	return xsync.Options{Root: root, StateDir: config.StateDir(), CacheDir: config.CacheDir(), Client: newXClient(""),
		Store: store, Log: os.Stderr, Notify: notifyUser}, nil
}

func runXLogin(args []string) error {
	fs := flag.NewFlagSet("x login", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	port := fs.Int("port", xsync.DefaultPort, "受け口の番号(X のアプリの Callback URL と同じにする)")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	o, err := xOptions(r)
	if err != nil {
		return err
	}
	o.Client = newXClient(strings.TrimSpace(os.Getenv("TERRIER_X_CLIENT_ID")))
	me, err := xsync.Login(context.Background(), xsync.LoginOptions{Root: r, StateDir: o.StateDir, CacheDir: o.CacheDir, Client: o.Client, Store: o.Store,
		Port: *port, Open: openBrowser, Out: os.Stderr})
	if err != nil {
		return err
	}
	fmt.Printf("X にログインした(@%s)。トークンは %s に入れた。次は terrier x sync --dry-run\n", me.Username, o.Store.Name())
	return nil
}

// xSyncLockWait is how long `terrier x sync` waits for the library lock.
const xSyncLockWait = 10 * time.Minute

func runXSync(args []string) error {
	fs := flag.NewFlagSet("x sync", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	dry := fs.Bool("dry-run", false, "X に聞かず、何をするかだけを出す")
	backfill := fs.Bool("backfill-only", false, "新しいブックマークを見ずに、古い方の続きだけを読む")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	o, err := xOptions(r)
	if err != nil {
		return err
	}
	o.DryRun, o.BackfillOnly = *dry, *backfill
	o.LockWait = xSyncLockWait // waiting holds nothing: a scheduled run waits for a long ingest rather than lose its turn (six hours)
	res, err := xsync.Sync(context.Background(), o)
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "警告:", w)
	}
	switch {
	case res.Disabled:
		fmt.Println("config/x.yaml で enabled: false になっているので、何もしない")
		return nil
	case res.Locked:
		fmt.Fprintf(os.Stderr, "ingest か別の書き込みが %d 分たっても終わらなかったので、今回は何もしなかった(定期なら次の回、6 時間後に流れる)\n", int(xSyncLockWait.Minutes()))
		return nil
	case *dry && res.Stopped == xsync.StopLoginRequired:
		return errors.New("X のログインが切れている。terrier x login をやり直す")
	case *dry:
		for _, l := range res.Plan {
			fmt.Println(l)
		}
		return nil
	}
	fmt.Printf("X: 作った %d・足した %d・取り込み済み %d・書けなかった %d / ページ %d / 今日の resource %d / %d\n",
		res.Created, res.Merged, res.Known, res.Failed, res.Pages, res.Used, res.Budget)
	switch res.Stopped {
	case "":
	case xsync.StopBudget:
		fmt.Println("今日の予算は、古い方に回す分を除いて使い切った(新しいブックマークのために少し残す)。続きは次の UTC の日に")
	case xsync.StopRateLimited:
		fmt.Println("X の回数の上限に当たった。次の回に回す")
	case xsync.StopCredits:
		return errors.New("X のクレジットが無いか、使える額の上限に達した(Developer Console を見る)")
	case xsync.StopLoginRequired:
		return errors.New("X のログインが切れている。terrier x login をやり直す")
	default:
		return errors.New("X の読み込みが途中で止まった(次の回にやり直す。細かくは標準エラーを見る)")
	}
	return nil
}

func runXStatus(args []string) error {
	fs := flag.NewFlagSet("x status", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	o, err := xOptions(r)
	if err != nil {
		return err
	}
	in, err := xsync.Status(o)
	if err != nil {
		return err
	}
	switch {
	case !in.Connected:
		fmt.Println("接続: していない(terrier x login)")
	case in.LoginRequired:
		fmt.Printf("接続: @%s(ログインが切れている。terrier x login をやり直す)\n", in.Username)
	default:
		fmt.Printf("接続: @%s(%s から。トークンは %s)\n", in.Username, in.ConnectedAt, in.Store)
	}
	if !in.Enabled {
		fmt.Println("同期: config/x.yaml で止めている")
	}
	fmt.Printf("取り込み済み: %d 件\n", in.TakenIn)
	fmt.Printf("今日(UTC)の resource: %d / %d\n", in.Used, in.Budget)
	switch {
	case in.BackfillDone:
		fmt.Println("古いブックマーク: 読み終えた")
	case in.BackfillOpen:
		fmt.Println("古いブックマーク: 途中(続きを覚えている)")
	default:
		fmt.Println("古いブックマーク: まだ読んでいない")
	}
	if in.LastRun != "" {
		fmt.Printf("最後の回: %s(作った %d・足した %d)\n", in.LastRun, in.LastCreated, in.LastMerged)
	}
	if in.LastError != "" {
		fmt.Printf("最後のエラー: %s(%s)\n", in.LastError, in.LastErrorAt)
	}
	return nil
}

func runXLogout(args []string) error {
	fs := flag.NewFlagSet("x logout", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	o, err := xOptions(r)
	if err != nil {
		return err
	}
	revoked, err := xsync.Logout(context.Background(), o)
	if err != nil {
		return err
	}
	if revoked {
		fmt.Println("X のトークンを無効にして、手元の分も消した。取り込んだ資料はそのまま")
	} else {
		fmt.Println("手元のログインを消した。X で無効にできたとは言えない(保存したトークンが無いか、X が受け付けなかった。X のアプリの設定からも許可を外せる)。取り込んだ資料はそのまま")
	}
	return nil
}
