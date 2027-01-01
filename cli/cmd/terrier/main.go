// Command terrier is the CLI of the terrier library.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/check"
	"github.com/shiroinock/terrier/cli/internal/config"
	"github.com/shiroinock/terrier/cli/internal/handed"
	"github.com/shiroinock/terrier/cli/internal/inbox"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/initroot"
	"github.com/shiroinock/terrier/cli/internal/launchd"
	"github.com/shiroinock/terrier/cli/internal/nou"
	"github.com/shiroinock/terrier/cli/internal/show"
	"github.com/shiroinock/terrier/cli/internal/summarize"
	"github.com/shiroinock/terrier/cli/internal/telemetry"
	"github.com/shiroinock/terrier/cli/internal/vaultimport"
)

const usage = `terrier — 資料の置き場の CLI

使い方:
  terrier init [--root DIR]                     AGENTS.md と土台のフォルダを作る
  terrier index build [--root DIR] [--full]     索引(library.sqlite・fulltext.sqlite・manifest.json)を作る
  terrier ingest [--root DIR]                   受付箱を資料にし、本文を取り、索引を出す
  terrier capture ID [--root DIR]               1 件の本文を取り直す
  terrier show ID... [--root DIR] [--json]      資料を ID で読む(題・URL・本文・手元の画像の場所。garenne に渡した写しがあれば、それを読む。X には聞かない)
  terrier summarize [ID] [--root DIR] [--limit N] [--dry-run]   X の投稿の要約の下書きを claude で作る(1 回 10 件まで。--limit で変えられる)
  terrier x login [--port N]                    X にログインする(TERRIER_X_CLIENT_ID に X のアプリの Client ID を入れて流す)
  terrier x sync [--dry-run] [--backfill-only]  X のブックマークを資料にする(予算の範囲で)
  terrier x rescan [--dry-run] [--force] [--max-gone N] 月 1 回の見回り(X で消えた投稿の中身を消す。多すぎるときは止める)
  terrier x purge <投稿の id> | --all [--dry-run] [--yes] X から取った中身を消す(求められたとき / 契約を終えるとき)
  terrier x status | logout                     接続と今日の resource を見る / トークンを無効にして消す
  terrier check [--root DIR]                    衝突コピー・壊れた frontmatter・iCloud から落ちていないものを数える
  terrier inbox add URL [--note TEXT] [--title T] [--collection C]... [--tag T]... [--root DIR]
  terrier launchd plist --bin PATH --log FILE [--root DIR] [--path PATH] [--job ingest|summarize|x-sync|x-rescan] [--state-home DIR] [--cache-home DIR] [--token-store file|keychain] [--claude PATH]   launchd の plist を出す(読み込みはしない)
  terrier nou import --db FILE [--attachments DIR] [--root DIR] [--dry-run]
  terrier nou attachments-script --db FILE --bucket NAME [--out DIR]
  terrier nou vault --from DIR [--root DIR] [--dry-run]   nou の Vault の書き出しを、暗号文のまま保管庫に写す(鍵は使わない)

置き場は --root、$TERRIER_ROOT、$XDG_CONFIG_HOME/terrier/config.toml の root の順で決める。
`

// version is set by the Nix build (-X main.version=…).
var version = "dev"

func main() {
	os.Exit(realMain(os.Args[1:]))
}

func realMain(args []string) int {
	tel := telemetry.Setup(context.Background(), telemetry.Options{Version: version, StateDir: config.StateDir()})
	defer tel.Shutdown()
	var err error
	if name := commandName(args); name == "" {
		err = run(args)
	} else {
		_, end := tel.Start(context.Background(), name)
		err = run(args)
		if errors.Is(err, flag.ErrHelp) {
			end(nil) // -h は失敗ではない
		} else {
			end(err)
		}
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(os.Stderr, "terrier:", err)
		return 1
	}
	return 0
}

// commandName names the trace of one run ("ingest", "index build", "nou import");
// help and unknown commands get none.
func commandName(args []string) string {
	if len(args) == 0 {
		return ""
	}
	// 固定の名前だけ(知らない引数が URL やパスでも、スパン名・属性に入れない)
	switch args[0] {
	case "init", "ingest", "capture", "check", "summarize", "show":
		return args[0]
	}
	if len(args) > 1 {
		switch name := args[0] + " " + args[1]; name {
		case "index build", "nou import", "nou attachments-script", "nou vault", "inbox add", "launchd plist", "x login", "x sync", "x status", "x logout":
			return name
		}
	}
	return ""
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(usage)
		return nil
	}
	switch args[0] {
	case "init":
		fs := flag.NewFlagSet("init", flag.ContinueOnError)
		root := fs.String("root", "", "置き場")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			if err == nil {
				err = fmt.Errorf("余計な引数: %v", fs.Args())
			}
			return err
		}
		r, err := config.Root(*root)
		if err != nil {
			return err
		}
		return initroot.Ensure(r)
	case "index":
		if len(args) < 2 || args[1] != "build" {
			return fmt.Errorf("使い方: terrier index build")
		}
		fs := flag.NewFlagSet("index build", flag.ContinueOnError)
		root := fs.String("root", "", "置き場")
		full := fs.Bool("full", false, "全件を読み直す")
		if err := fs.Parse(args[2:]); err != nil || fs.NArg() > 0 {
			if err == nil {
				err = fmt.Errorf("余計な引数: %v", fs.Args())
			}
			return err
		}
		r, err := config.Root(*root)
		if err != nil {
			return err
		}
		unlock, err := ingest.Lock(config.CacheDir())
		if err != nil {
			return err
		}
		defer unlock()
		res, err := index.Build(index.Options{Root: r, StateDir: config.StateDir(), Full: *full})
		if err != nil {
			return err
		}
		fmt.Printf("資料 %d 件・コレクション %d 件・衝突 %d 件(読み直し %d 件、除外 %d 件)。世代 %d%s\n",
			res.Items, res.Collections, res.Conflicts, res.Reread, res.Removed, res.Generation,
			map[bool]string{true: "", false: "(変わりが無いので出し直さなかった)"}[res.Published])
		return nil
	case "nou":
		return runNou(args[1:])
	case "ingest":
		return runIngest(args[1:])
	case "capture":
		return runCapture(args[1:])
	case "check":
		return runCheck(args[1:])
	case "show":
		return runShow(args[1:])
	case "summarize":
		return runSummarize(args[1:])
	case "x":
		return runX(args[1:])
	case "inbox":
		return runInbox(args[1:])
	case "launchd":
		return runLaunchd(args[1:])
	}
	return fmt.Errorf("知らないコマンド: %s\n\n%s", args[0], usage)
}

func runNou(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("使い方: terrier nou import | attachments-script | vault")
	}
	switch args[0] {
	case "import":
		fs := flag.NewFlagSet("nou import", flag.ContinueOnError)
		root := fs.String("root", "", "置き場")
		db := fs.String("db", "", "nou の書き出しの sqlite")
		att := fs.String("attachments", "", "R2 から落とした添付のフォルダ")
		dry := fs.Bool("dry-run", false, "書かずに件数だけ出す")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			if err == nil {
				err = fmt.Errorf("余計な引数: %v", fs.Args())
			}
			return err
		}
		if *db == "" {
			return fmt.Errorf("--db が要る")
		}
		r, err := config.Root(*root)
		if err != nil {
			return err
		}
		if _, err := os.Stat(*db); err != nil {
			return fmt.Errorf("nou の DB が開けない: %w", err)
		}
		if !*dry {
			unlock, err := ingest.Lock(config.CacheDir())
			if err != nil {
				return err
			}
			defer unlock()
			if err := initroot.Ensure(r); err != nil {
				return err
			}
		}
		rep, err := nou.Import(nou.Options{DB: *db, Root: r, Attachments: *att, DryRun: *dry})
		if err != nil {
			return err
		}
		telemetry.Logger().Info("nou import finished", "dry_run", *dry, "created.clip", rep.Created["clip"], "created.note", rep.Created["note"],
			"created.video", rep.Created["video"], "created.collection", rep.Created["collection"], "updated", rep.Updated,
			"unchanged", rep.Unchanged, "edited_locally", len(rep.EditedLocal))
		fmt.Printf("作った: clip %d・note %d・video %d・collection %d / 書き直し %d / 変わりなし %d / 手元の編集で見送り %d\n",
			rep.Created["clip"], rep.Created["note"], rep.Created["video"], rep.Created["collection"],
			rep.Updated, rep.Unchanged, len(rep.EditedLocal))
		if !*dry {
			fmt.Println("報告: nou-export/import-report.md")
		}
		return nil
	case "attachments-script":
		fs := flag.NewFlagSet("nou attachments-script", flag.ContinueOnError)
		db := fs.String("db", "", "nou の書き出しの sqlite")
		out := fs.String("out", "", "落とし先(既定 ~/nou-export/r2)")
		bucket := fs.String("bucket", "", "添付を入れた R2 のバケット名")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			if err == nil {
				err = fmt.Errorf("余計な引数: %v", fs.Args())
			}
			return err
		}
		if *db == "" {
			return fmt.Errorf("--db が要る")
		}
		if *bucket == "" {
			return fmt.Errorf("--bucket が要る")
		}
		dir := *out
		if dir == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			dir = filepath.Join(h, "nou-export", "r2")
		}
		return nou.AttachmentsScript(*db, dir, *bucket, os.Stdout)
	case "vault":
		fs := flag.NewFlagSet("nou vault", flag.ContinueOnError)
		root := fs.String("root", "", "置き場")
		from := fs.String("from", "", "書き出しのフォルダ(vault.db・r2/・SHA256SUMS)")
		dry := fs.Bool("dry-run", false, "書かずに、元のハッシュと件数だけ確かめる")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			if err == nil {
				err = fmt.Errorf("余計な引数: %v", fs.Args())
			}
			return err
		}
		if *from == "" {
			return fmt.Errorf("--from が要る")
		}
		r, err := config.Root(*root)
		if err != nil {
			return err
		}
		if st, err := os.Stat(r); err != nil || !st.IsDir() {
			return fmt.Errorf("置き場が開けない: %s", r)
		}
		rep, err := vaultimport.Run(vaultimport.Options{From: *from, Root: r, DryRun: *dry})
		if err != nil {
			return err
		}
		fmt.Printf("記録 %d 件(うち消した印 %d 件)・画像 %d 枚(%d バイト)\n", rep.Records, rep.Tombstones, rep.Blobs, rep.Bytes)
		switch {
		case rep.Already:
			fmt.Println("もう写してある。写しは元と合っている")
		case *dry:
			fmt.Println("元のハッシュは合っている(--dry-run なので、書いていない)")
		default:
			fmt.Println("写した。読み直して、元と合うことを確かめた")
		}
		return nil
	}
	return fmt.Errorf("知らないコマンド: nou %s", args[0])
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func parse(fs *flag.FlagSet, args []string, positional int) ([]string, error) {
	return parseN(fs, args, positional, positional)
}

// parseN is parse for a command that takes min to max positional arguments.
func parseN(fs *flag.FlagSet, args []string, min, max int) ([]string, error) {
	// allow the positional arguments before or after the flags
	var pos, rest []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			rest = append(rest, args[i])
			name := strings.TrimLeft(args[i], "-")
			if !strings.Contains(name, "=") {
				if f := fs.Lookup(name); f != nil {
					if _, isBool := f.Value.(interface{ IsBoolFlag() bool }); !isBool && i+1 < len(args) {
						i++
						rest = append(rest, args[i])
					}
				}
			}
		} else {
			pos = append(pos, args[i])
		}
	}
	if err := fs.Parse(rest); err != nil {
		return nil, err
	}
	if len(pos) < min || len(pos) > max {
		if min == max {
			return nil, fmt.Errorf("引数の数が違う(%d 個のはず): %v", min, pos)
		}
		return nil, fmt.Errorf("引数の数が違う(%d〜%d 個のはず): %v", min, max, pos)
	}
	return pos, nil
}

// launchd の定期ジョブは未取得の資料も読む。未取得のまま数える check には使わない。
func jobRoot(root string) (string, error) {
	if err := allowMaterialization(); err != nil {
		return "", fmt.Errorf("iCloud のファイルの取り寄せを有効にできない: %w", err)
	}
	return config.Root(root)
}

func runIngest(args []string) error {
	fs := flag.NewFlagSet("ingest", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	r, err := jobRoot(*root)
	if err != nil {
		return err
	}
	res, err := ingest.Run(context.Background(), ingest.Options{Root: r, StateDir: config.StateDir(), CacheDir: config.CacheDir(),
		PublishInterval: 5 * time.Minute, Log: os.Stderr})
	if err != nil {
		return err
	}
	if res.Locked {
		fmt.Println("別の ingest が動いているので何もしない")
		return nil
	}
	fmt.Printf("受付箱 %d 件: 作った %d・既存に足した %d・読めない %d・次回に回す %d / 本文: 取れた %d・取れない %d\n",
		res.Seen, res.Created, res.Merged, res.Failed, res.Deferred, res.Captured, res.CaptureFailed)
	for _, w := range res.Warnings {
		fmt.Println("注意:", w)
	}
	if res.Index != nil && !res.Index.Published {
		fmt.Println("索引は出し直さなかった(変わりが無いか、前に出してから 5 分たっていない)")
	}
	return nil
}

func runCapture(args []string) error {
	fs := flag.NewFlagSet("capture", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	return ingest.CaptureByID(context.Background(), ingest.Options{Root: r, StateDir: config.StateDir(), CacheDir: config.CacheDir()}, pos[0])
}

func runShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	asJSON := fs.Bool("json", false, "JSON で出す")
	ids, err := parseN(fs, args, 1, 100)
	if err != nil {
		return err
	}
	// a copy that was handed over comes first: the library may be closed to this program. --root asks for the library
	var copies map[string]show.Item
	if *root == "" {
		dir, now := handed.Dir(config.StateDir()), time.Now()
		if herr := handed.Expire(dir, now); herr != nil {
			fmt.Fprintln(os.Stderr, "警告: 古い写しを消せない:", herr)
		}
		copies = show.LoadHanded(dir, ids, now)
	}
	var rest []string
	for _, id := range ids {
		if _, ok := copies[id]; !ok {
			rest = append(rest, id)
		}
	}
	var read []show.Item
	if len(rest) > 0 {
		r, err := config.Root(*root)
		if err != nil {
			return err
		}
		if read, err = show.Load(r, config.PicturesDir(), rest); err != nil {
			return err
		}
	}
	items := make([]show.Item, 0, len(ids))
	for _, id := range ids {
		if it, ok := copies[id]; ok {
			items = append(items, it)
		} else {
			items, read = append(items, read[0]), read[1:]
		}
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(map[string]any{"v": 1, "notice": show.Notice, "items": items})
	}
	return show.Text(os.Stdout, items)
}

func runSummarize(args []string) error {
	fs := flag.NewFlagSet("summarize", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	limit := fs.Int("limit", 10, "1 回に作る下書きの数")
	dry := fs.Bool("dry-run", false, "作らずに、対象の資料の id を出す")
	pos, err := parseN(fs, args, 0, 1)
	if err != nil {
		return err
	}
	r, err := jobRoot(*root)
	if err != nil {
		return err
	}
	o := summarize.Options{Root: r, StateDir: config.StateDir(), CacheDir: config.CacheDir(), Limit: *limit, DryRun: *dry, Log: os.Stderr}
	if len(pos) == 1 {
		o.Only = pos[0]
	}
	res, err := summarize.Run(context.Background(), o)
	if err != nil {
		return err
	}
	if *dry {
		fmt.Printf("下書きを作る対象 %d 件(この回は %d 件まで)\n", res.Candidates, len(res.WouldMake))
		for _, id := range res.WouldMake {
			fmt.Println(id)
		}
		return nil
	}
	fmt.Printf("下書き: 作った %d・失敗 %d・見送り %d・待ち %d / 手直しで印が外れた %d\n",
		res.Written, res.Failed, res.Skipped, max(res.Candidates-res.Written, 0), res.Reconciled)
	if res.Aborted {
		// the status is already written; a non-zero exit shows in the log of the launchd job
		return fmt.Errorf("claude が使えない(起動できない・ログインが切れている)ので、この回は途中でやめた: %s", res.LastError)
	}
	return nil
}

func runCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	rep, err := check.Run(r)
	if err != nil {
		return err
	}
	fmt.Print(rep.Summary())
	telemetry.Logger().Info("check finished", "files", rep.Files, "problems", rep.Problems(), "duplicates", len(rep.Duplicates),
		"broken", len(rep.Broken), "not_downloaded", len(rep.NotDownloaded), "dataless", len(rep.Dataless), "unreadable", len(rep.Unreadable))
	if rep.Problems() > 0 {
		return fmt.Errorf("問題が %d 件ある", rep.Problems())
	}
	return nil
}

func runInbox(args []string) error {
	if len(args) == 0 || args[0] != "add" {
		return fmt.Errorf("使い方: terrier inbox add URL")
	}
	fs := flag.NewFlagSet("inbox add", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	note := fs.String("note", "", "メモ")
	title := fs.String("title", "", "題")
	var colls, tags listFlag
	fs.Var(&colls, "collection", "コレクションの ID か名前(複数可)")
	fs.Var(&tags, "tag", "タグ(複数可)")
	pos, err := parse(fs, args[1:], 1)
	if err != nil {
		return err
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	p, err := inbox.Write(r, inbox.Entry{URL: pos[0], Title: *title, Note: *note, Collections: colls, Tags: tags, Source: "cli"}, "cli", time.Now())
	if err != nil {
		return err
	}
	telemetry.Logger().Info("inbox entry added", "source", "cli", "collections", len(colls), "tags", len(tags),
		telemetry.Content("url", pos[0]), telemetry.Content("note", *note))
	fmt.Println(p)
	return nil
}

func runLaunchd(args []string) error {
	if len(args) == 0 || args[0] != "plist" {
		return fmt.Errorf("使い方: terrier launchd plist --bin PATH --log FILE")
	}
	fs := flag.NewFlagSet("launchd plist", flag.ContinueOnError)
	root := fs.String("root", "", "置き場")
	bin := fs.String("bin", "", "terrier の絶対パス")
	logf := fs.String("log", "", "ログのファイル(iCloud の外。例 ~/Library/Logs/terrier/ingest.log を絶対パスで)")
	path := fs.String("path", "", "agent の PATH(yt-dlp のある場所)")
	job := fs.String("job", "ingest", "ingest・summarize(毎時 40 分に要約の下書きを作る)・x-sync(6 時間ごとに X のブックマークを取る)・x-rescan(毎日 5:20 に起動し、前から 4 週間たっているときだけ見回る)")
	stateHome := fs.String("state-home", absEnv("XDG_STATE_HOME"), "agent の XDG_STATE_HOME(既定は今の環境変数。ログインと状態の置き場を手で流すときと揃える)")
	cacheHome := fs.String("cache-home", absEnv("XDG_CACHE_HOME"), "agent の XDG_CACHE_HOME(既定は今の環境変数。ロックの置き場を手で流すときと揃える)")
	tokenStore := fs.String("token-store", os.Getenv("TERRIER_X_TOKEN_STORE"), "agent の TERRIER_X_TOKEN_STORE(file か keychain。既定は今の環境変数。手で login したときの置き場と揃える)")
	claude := fs.String("claude", "", "summarize: claude の絶対パス(TERRIER_CLAUDE に入れる。空なら PATH から探す)")
	if _, err := parse(fs, args[1:], 0); err != nil {
		return err
	}
	if *claude != "" && *job != "summarize" {
		return errors.New("--claude は --job summarize のときだけ使える")
	}
	// The token store only matters to the X job: a shell value is not copied into the other jobs' plists.
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == "token-store" })
	if *job != launchd.JobXSync && *job != launchd.JobXRescan && !given {
		*tokenStore = ""
	}
	r, err := config.Root(*root)
	if err != nil {
		return err
	}
	out, err := launchd.Plist(launchd.Options{Job: *job, Claude: *claude, Binary: *bin, Root: r, LogFile: *logf, Path: *path, StateHome: *stateHome, CacheHome: *cacheHome, TokenStore: *tokenStore})
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}

// absEnv is the value of an environment variable when it is an absolute path ("" otherwise: the XDG
// rules ignore a relative one).
func absEnv(name string) string {
	if v := os.Getenv(name); strings.HasPrefix(v, "/") {
		return v
	}
	return ""
}
