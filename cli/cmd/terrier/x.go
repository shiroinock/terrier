package main

import (
	"bufio"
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
		return errors.New("使い方: terrier x login | sync | rescan | purge | status | logout")
	}
	switch args[0] {
	case "login":
		return runXLogin(args[1:])
	case "sync":
		return runXSync(args[1:])
	case "rescan":
		return runXRescan(args[1:])
	case "purge":
		return runXPurge(args[1:])
	case "status":
		return runXStatus(args[1:])
	case "logout":
		return runXLogout(args[1:])
	}
	return fmt.Errorf("知らないコマンド: terrier x %s(login | sync | rescan | purge | status | logout)", args[0])
}

func xOptions(root string) (xsync.Options, error) {
	store, err := xtoken.Open(config.StateDir())
	if err != nil {
		return xsync.Options{}, err
	}
	return xsync.Options{Root: root, StateDir: config.StateDir(), CacheDir: config.CacheDir(), PicturesDir: config.PicturesDir(), Client: newXClient(""),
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
	if err := allowMaterialization(); err != nil {
		return fmt.Errorf("iCloud のファイルの取り寄せを有効にできない: %w", err)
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

// runXRescan is the monthly look at whether the posts are still on X. It takes the content of a post
// away only when X says the post is not found (a post that is only not readable gets a mark), and not at all when many are gone at once.
func runXRescan(args []string) error {
	fs := flag.NewFlagSet("x rescan", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	dry := fs.Bool("dry-run", false, "何も消さずに、消える資料と印だけを付ける資料の一覧を出す(X には聞く。読んだ分は覚えるので、あとの本番では聞き直さない)")
	force := fs.Bool("force", false, "前の見回りから 4 週間たっていなくても始める")
	maxGone := fs.Int("max-gone", 0, "一度に消してよい投稿の数の上限を、この回だけこの数にする(--dry-run で対象を見たあとに)")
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
	o.DryRun = *dry
	o.LockWait = xSyncLockWait
	res, err := xsync.Rescan(context.Background(), xsync.RescanOptions{Options: o, Force: *force, MaxGone: *maxGone})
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
		fmt.Fprintf(os.Stderr, "ingest か別の書き込みが %d 分たっても終わらなかったので、今回は何もしなかった\n", int(xSyncLockWait.Minutes()))
		return nil
	case res.NotDue:
		fmt.Printf("前の見回りから 4 週間たっていない。次は %s 以降(今すぐなら --force)\n", res.Next.Local().Format("2006-01-02"))
		return nil
	}
	for _, l := range res.Plan {
		fmt.Println(l)
	}
	fmt.Printf("見回り: ブックマーク %d ページ・聞いた投稿 %d 件(在る %d・見つからない %d・読めない %d)・消した %d・「読めない」の印 %d・印を付けた %d", res.Pages, res.Looked, res.Exists, res.Gone, res.Unreadable, res.Removed, res.Flagged, res.Marked)
	if res.Failed > 0 {
		fmt.Printf("・書けなかった %d", res.Failed)
	}
	fmt.Println()
	if res.FlaggedTotal > 0 {
		fmt.Printf("「読めない」の印が付いた資料: %d 件(本文は残してある。terrier x purge --list で一覧を見て、消すものを 1 件ずつ選ぶ)\n", res.FlaggedTotal)
	}
	switch {
	case res.Held && res.StaleHeld:
		fmt.Println("止めた見回りの答えが古くなった。何も消さない。--force で最初から聞き直す")
	case res.Held && *dry:
		fmt.Printf("(--dry-run: 消してよい数(%d 件)を超えている。上の一覧を見て、よければ --max-gone を付けて流す)\n", res.Limit)
	case res.Held && res.HeldAgain:
		fmt.Printf("止めたままの見回りがある(消してよい数 %d 件を超えている)。--dry-run で対象を見て、よければ --max-gone を付けて流す。捨てるなら --force\n", res.Limit)
	case res.Held:
		return fmt.Errorf("何も消さずに止めた(%d 件を超えた)。上の一覧を見て、よければ --max-gone を付けて流し直す", res.Limit)
	case res.Stopped == xsync.StopBudget:
		fmt.Println("見回り用の今日の予算を使い切った。続きは次の UTC の日に(途中の状態は覚えている)")
	case res.Stopped == xsync.StopRateLimited:
		fmt.Println("X の回数の上限に当たった。続きは次の回に")
	case res.Stopped == xsync.StopCredits:
		return errors.New("X のクレジットが無いか、使える額の上限に達した(Developer Console を見る)")
	case res.Stopped == xsync.StopLoginRequired:
		return errors.New("X のログインが切れている。terrier x login をやり直す")
	case res.Stopped != "":
		return errors.New("X の読み込みが途中で止まった(次の回に続きから。細かくは標準エラーを見る)")
	case *dry && res.Phase == "ready":
		fmt.Println("(--dry-run: 資料は変えていない。本番は --dry-run を外して流す。X には聞き直さない)")
	}
	if res.Failed > 0 {
		return fmt.Errorf("書けなかった資料が %d 件ある(消えた投稿の中身が残っているかもしれない。次の回にやり直す)", res.Failed)
	}
	return nil
}

// runXPurge takes what came from X out of the items of one post (X or the author asked) or of all
// posts (the end of the contract). It never talks to X.
func runXPurge(args []string) error {
	fs := flag.NewFlagSet("x purge", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	all := fs.Bool("all", false, "X から取ったものを全部消す(契約を終えるとき)。件数を見せて確かめる")
	yes := fs.Bool("yes", false, "--all の確かめを省く(端末でなければ、これが要る)")
	dry := fs.Bool("dry-run", false, "何も消さずに、消える資料と中身の一覧を出す")
	list := fs.Bool("list", false, "見回りで「読めない」の印が付いた資料の一覧を出す(何も消さない。消すなら、選んだ投稿の id を terrier x purge <id> に渡す)")
	pos, err := parseN(fs, args, 0, 1)
	if err != nil {
		return err
	}
	if *list {
		if *all || *yes || *dry || len(pos) > 0 {
			return errors.New("--list は単独で使う(terrier x purge --list)")
		}
		return runXUnreadableList(*root)
	}
	if *all == (len(pos) == 1) {
		return errors.New("使い方: terrier x purge <投稿の id> [--dry-run] | terrier x purge --all [--dry-run | --yes] | terrier x purge --list")
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	o, err := xOptions(r)
	if err != nil {
		return err
	}
	if *all && !*dry && !*yes {
		// say how many items it would be, and ask: a terminal is asked, anything else must say --yes
		o.DryRun = true
		preview, perr := xsync.Purge(context.Background(), xsync.PurgeOptions{Options: o, All: true})
		if perr != nil {
			return perr
		}
		fmt.Printf("X から取ったものを全部消す: 資料 %d 件(うち衝突コピー %d 件)の中身・取り込み済みの控え・同期の状態・トークン・manifest の X の欄・手元の写し(画像・garenne に渡したもの)。URL・メモ・タグ・コレクションは残る\n", len(preview.Items), copyCount(preview.Items))
		if preview.Unreadable > 0 {
			fmt.Printf("読めないファイルが %d 件ある(その中の X の資料は消せない)\n", preview.Unreadable)
		}
		if !askYes(os.Stdin, "本当に消すなら yes と打つ: ") {
			return errors.New("消さなかった。terrier x purge --all --dry-run で一覧を見て、よければ --yes を付けて(または端末で yes と答えて)流す")
		}
	}
	o.DryRun = *dry
	o.LockWait = xSyncLockWait
	po := xsync.PurgeOptions{Options: o, All: *all}
	if len(pos) == 1 {
		po.PostID = pos[0]
	}
	res, err := xsync.Purge(context.Background(), po)
	if err != nil {
		return err
	}
	if res.Locked {
		fmt.Fprintf(os.Stderr, "ingest か別の書き込みが %d 分たっても終わらなかったので、何も消さなかった\n", int(xSyncLockWait.Minutes()))
		return errors.New("ロックが取れなかった")
	}
	changed := 0
	for _, it := range res.Items {
		verb := "消す"
		if !*dry {
			verb = "消した"
			if !it.Changed && it.Pictures {
				verb = "手元の写しだけ消した"
			} else if !it.Changed {
				verb = "変えるものは無かった"
			}
			if it.Err != nil {
				verb = "書けなかった(" + it.Err.Error() + ")"
			}
		}
		if it.Changed {
			changed++
		}
		fmt.Printf("%s: 資料 %s(投稿 %s): %s\n", verb, it.ItemID, it.PostID, it.Effects)
	}
	for _, id := range res.Quoting {
		fmt.Printf("引用か返信: 資料 %s はこの投稿を引用している(その本文の引用部分は消えない。その資料の投稿も消すなら、その投稿も purge する)\n", id)
	}
	if *dry {
		fmt.Printf("%d 件の資料が対象(--dry-run: 何も変えていない)。URL・メモ・タグ・コレクションは残る\n", len(res.Items))
	} else {
		fmt.Printf("%d 件の資料(消した %d)。URL・メモ・タグ・コレクションは残してある\n", len(res.Items), changed)
	}
	if res.Unreadable > 0 {
		fmt.Fprintf(os.Stderr, "警告: 読めないファイルが %d 件ある(iCloud から落ちていない・壊れた frontmatter)。その中の X の資料は消えていない\n", res.Unreadable)
	}
	for _, c := range res.Cleared {
		fmt.Println("消した:", c)
	}
	switch {
	case *dry:
		if *all {
			fmt.Println("(--dry-run: 何も消していない。--all は、資料のあとに取り込み済みの控え・同期の状態・トークン・manifest の X の欄も消す)")
		}
	case *all && !res.Done:
		return errors.New("全部は消せていない。取り込み済みの控え・同期の状態・トークンは消していない(上の警告を直して、もう一度流す)")
	case *all:
		fmt.Println("X の側でも許可を外すなら、アプリの設定から外す(terrier x logout はトークンを無効にしたい人が、purge の前に流す)")
	case !res.Done:
		return errors.New("書けなかった資料がある(上を見て、もう一度流す)")
	case res.Unreadable > 0:
		fmt.Println("読めないファイルの中に、この投稿の資料が残っているかもしれない。読めるようにして(iCloud から落とす・壊れた資料を直す)、もう一度流す")
	}
	return nil
}

// runXUnreadableList says which items the rescan marked "unreadable". It takes nothing away and never talks to X.
func runXUnreadableList(rootFlag string) error {
	r, err := config.Root(rootFlag)
	if err != nil {
		return err
	}
	list, bad, err := xsync.ListUnreadable(r)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("「読めない」の印が付いた資料は無い")
	}
	for _, it := range list {
		fmt.Printf("投稿 %s: 資料 %s: %s(%s に X が読めないと答えた) %s\n", it.PostID, it.ItemID, it.Title, it.Checked, it.URL)
	}
	if len(list) > 0 {
		fmt.Printf("%d 件。本文・画像・メモは残っている。消すものを選んで terrier x purge <投稿の id> を流す(--dry-run で先に見られる)。また読めるようになれば、次の見回りが印を外す\n", len(list))
	}
	if bad > 0 {
		fmt.Fprintf(os.Stderr, "警告: 読めないファイルが %d 件ある(iCloud から落ちていない・壊れた frontmatter)。その中の資料は一覧に出ない\n", bad)
	}
	return nil
}

func copyCount(items []xsync.PurgeItem) int {
	n := 0
	for _, it := range items {
		if it.Copy {
			n++
		}
	}
	return n
}

// askYes asks on a terminal and reads "yes". Anything else (a pipe, a file, no answer) is no.
func askYes(in *os.File, prompt string) bool {
	if fi, err := in.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	fmt.Print(prompt)
	line, _ := bufio.NewReader(in).ReadString('\n') // the whole line: "yes please" is not yes
	return strings.TrimSpace(line) == "yes"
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
	if in == nil {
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
	if in.ConfigUnavailable {
		fmt.Println("同期: config/x.yaml を読めない")
	} else if !in.Enabled {
		fmt.Println("同期: config/x.yaml で止めている")
	}
	if in.SeenUnavailable {
		fmt.Println("取り込み済み: 不明(x-seen.tsv を読めない)")
	} else {
		fmt.Printf("取り込み済み: %d 件\n", in.TakenIn)
	}
	if !in.ConfigUnavailable {
		fmt.Printf("今日(UTC)の resource: %d / %d\n", in.Used, in.Budget)
	}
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
	switch {
	case in.RescanPhase == "held":
		fmt.Println("見回り: 消えた投稿が多すぎて止めている。terrier x rescan --dry-run で対象を見て、よければ --max-gone N を付けて流す(捨てるなら --force)")
	case in.RescanPhase != "":
		fmt.Printf("見回り: 途中(%s)。terrier x rescan で続ける\n", in.RescanPhase)
	case in.LastRescan != "":
		fmt.Printf("見回り: %s に終えた\n", in.LastRescan)
	}
	if in.Connected {
		success := in.LastSuccess
		if success == "" {
			success = "記録なし"
		}
		fmt.Printf("最後に成功した同期: %s\n", success)
		if in.ConsecutiveFailures == nil {
			fmt.Println("連続失敗: 記録なし")
		} else {
			fmt.Printf("連続失敗: %d 回\n", *in.ConsecutiveFailures)
		}
		reason, at := in.LastFailure, in.LastFailureAt
		if reason == "" {
			reason, at = in.LastError, in.LastErrorAt
		}
		if reason == "" {
			fmt.Println("最後のエラー: 記録なし")
		} else {
			fmt.Printf("最後のエラー: %s(%s)\n", syncErrorText(reason), at)
		}
	}
	return err
}

func syncErrorText(reason string) string {
	switch reason {
	case "seen_dataless":
		return "iCloud から x-seen.tsv を取り寄せられない (EDEADLK)"
	case "seen_write":
		return "x-seen.tsv を保存できない"
	case "seen_read":
		return "x-seen.tsv を読めない"
	case "config_read":
		return "config/x.yaml を読めない"
	case "post_write":
		return "投稿を保存できない"
	case "index_write":
		return "索引を作れない"
	case "state_write":
		return "同期の状態を保存できない"
	case xsync.StopLoginRequired:
		return "再ログインが必要"
	case xsync.StopCredits:
		return "X の利用残高不足または支出上限"
	case xsync.StopRateLimited:
		return "X の回数上限"
	default:
		return "同期を完了できない"
	}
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
