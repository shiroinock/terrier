# terrier

資料(記事の切り抜き・メモ・動画)を、1 件 1 ファイルの Markdown(YAML frontmatter)として iCloud の置き場に並べ、CLI で索引を作って AI が読めるようにする道具。nou の後継。

いまあるもの(段 1・段 2):

- `schema/` — frontmatter(資料・コレクション)と受付箱の JSON Schema、見本ファイル(`schema/examples/`)
- `terrier nou import` — nou の D1 の書き出し(sqlite)から、置き場にファイルを作る(何度でも流し直せる)
- `terrier index build` — `index/library.sqlite`(一覧用)・`index/fulltext.sqlite`(本文)・`index/manifest.json` を作る
- `terrier ingest` — 受付箱(`inbox/`)のファイルを資料にし、本文(Web は go-trafilatura で Markdown に、YouTube は yt-dlp で題・長さ・概要欄・字幕)を取り、索引を出す。launchd から流す
- `terrier capture <id>`・`terrier check`・`terrier inbox add <URL>`・`terrier launchd plist`
- `terrier summarize` — X の投稿の要約の下書きを `claude` で作る(下の「要約の下書き」)
- `terrier x login|sync|rescan|purge|status|logout` — X のブックマークを資料にする。月 1 回の見回りと、X から取った中身を消す道具もある(下の「X のブックマークの取り込み」)
- 置き場の `AGENTS.md`(AI 向けの案内。`terrier init` か `nou import` が作る)

## 使い方

```sh
nix run github:shiroinock/terrier -- help
nix run github:shiroinock/terrier -- nou import --db ~/nou-export/export.db --root "$TERRIER_ROOT"
nix run github:shiroinock/terrier -- index build --root "$TERRIER_ROOT"
```

手元のチェックアウトなら `nix run . -- help` でも動く。

### 置き場の決め方

次の順で決める。既定は無く、決まらなければエラーにする(本物の iCloud のフォルダに誤って書かないため)。

1. `--root DIR`
2. `$TERRIER_ROOT`
3. `$XDG_CONFIG_HOME/terrier/config.toml` の `root = "…"`(既定の `~/.config/terrier/config.toml`)

索引の作業用の状態(読み取り済みの frontmatter と本文。置き場ごとに 1 ファイル)は `$XDG_STATE_HOME/terrier/`(既定 `~/.local/state/terrier/`)に置く。iCloud の外。

### nou からの移し替え

nou 側で D1 を sqlite に書き出しておく。CLI は Cloudflare にもシークレットにも触れず、書き出した sqlite と、落とした添付だけを読む。

```sh
terrier nou attachments-script --db ~/nou-export/export.db --bucket <R2 のバケット名> > ~/nou-export/fetch-attachments.sh   # 添付を R2 から落とす手順(人が流す)
terrier nou import --db ~/nou-export/export.db --attachments ~/nou-export/r2 --root "$TERRIER_ROOT"
terrier nou import --db … --dry-run          # 書かずに件数だけ
```

- 2 回目からは、手元で編集していない資料だけを、結果が変わるときに書き直す(nou のタグ・コレクション・関連の変更も拾う)。手元で編集した資料は書き直さず、`nou-export/import-report.md` に出す。「編集した」とは、`updated` が移し替えのときから進んでいる、または内容が移し替えが書いたもの(frontmatter の `nou_hash`)と違う、のどちらか。`updated` を進めずに直接書き換えたものも守られる。`nou_hash` が無い(段 1 で作った)ファイルは、nou の版と同じなら無編集として `nou_hash` を足し、違えば編集済みとして報告する。知らない項目を足したファイルも編集済みとして扱う(書き直さない)。書き直すファイルでは、知らない frontmatter の項目と、アプリで付けた視聴済み(`watch.by: app`。`nou_hash` の計算には入れない)は残す。
- 落とした表(分類ルール・タグ提案など)は `nou-export/*.json` に残す。RSS 購読は `config/feeds.yaml`(取り込み済みの URL は `config/feeds-seen.tsv`。既存の行との和をとる)、YouTube の表示の設定は `config/views.yaml` に写す。`feeds.yaml` は手元の編集を残して新しい購読だけを足し、`views.yaml` は無いときだけ書く。

#### Vault(保管庫)

```sh
terrier nou vault --from ~/nou-export/vault --dry-run   # 書かずに、元のハッシュと件数を確かめる
terrier nou vault --from ~/nou-export/vault
```

書き出しのフォルダ(`vault.db`・`r2/<画像の ID>.bin`・`SHA256SUMS`)を、暗号文のまま置き場の `vault/<保管庫の ID>/` に写し、読み直して元と照らす。鍵は使わず、中身は見えない。元のフォルダは変えない。もう使い始めた保管庫には書かない。ほかのコマンド(`ingest`・`summarize`・`index`・`x`)は `vault/` を読まない。

### 索引

```sh
terrier index build            # 変わったファイルだけ読む
terrier index build --full     # 全件を読み直す
```

`library.sqlite` の使い方は置き場の `AGENTS.md` にある。

### 資料を ID で読む(`terrier show`)

```sh
terrier show <ID>              # 題・URL・メモと本文・手元の画像の場所
terrier show <ID> <ID> --json  # ほかの道具から使うとき
```

ID を渡された人やエージェントが、置き場のファイルを読むためのもの。資料は変えず、X にもウェブにも聞きに行かない(iCloud が手元から下ろした資料は、読むと iCloud から戻る。ログの扱いはほかのコマンドと同じで、題や本文は書かない)。見るのは `items/` だけなので、保管庫のものは「見つからない」になる。1 件でも読めなければ、何も出さずに 0 でない値で終わる。

- 外の人が書いた文を指示と取り違えないよう、ファイルから来た行はすべて `> ` で始める。制御文字と、文字の向きを変える字は除く。題は 1 行にする。
- X の投稿の画像は、Mac アプリが手元に持つ縮めた写しの場所を出す。アプリでまだ見ていない投稿の画像は「手元に無い」と出る。
- Mac アプリで「garenne に渡す」を押した資料は、渡したときの写しを先に読む(置き場は iCloud Drive の中なので、macOS は、許されていないアプリの下で動く CLI には読ませない)。写しは `$XDG_STATE_HOME/terrier/handed/<ID>/`(既定は `~/.local/state/terrier/handed/`。本人だけが読める)に、資料の文と縮めた画像だけを置く。添付は写さない。写しは 7 日で消え、資料を消したとき(次に索引を作るとき)と `x rescan`・`x purge` が中身を消すときにも消える。いまの置き場のものを読むなら `--root` を付ける。
- `--json` は `{"v":1,"notice":…,"items":[…]}`。項目は `id`・`type`・`title`・`url`・`created`・`published`・`tags`・`unavailable`・`path`・`body`・`pictures`(`url`・`file`・`width`・`height`。写しが無ければ `file` は空)・`attachments`・`attachments_missing`(まだ iCloud から落ちていない添付の名前)・`handed`(写しから読んだとき、渡した時刻。置き場から読んだときは空)。

## 受付箱と ingest(段 2)

```sh
terrier inbox add https://example.com/article --note "メモ" --collection 機械学習 --tag 推論   # 受付箱に 1 件置く
terrier ingest      # 受付箱 → 資料 → 本文の取り込み → 索引。ロック($XDG_CACHE_HOME/terrier/ingest.lock)で重ならない
terrier capture <id>   # 1 件の本文を取り直す
terrier check       # 同じ id のファイル(衝突コピー)・壊れた frontmatter・iCloud から落ちていないものを数える。問題があれば終了コード 1
```

- 同じ URL(`utm_*` などを除き、YouTube は動画 ID、X は投稿 ID で見る)の資料があれば、そこに所属・タグ・メモを足す。無ければ資料を作る(`capture.state: pending`)。URL を先に資料にするので、本文が取れなくても失われない。
- URL の先が PDF なら、先頭の `%PDF-` で見分けて資料に添付し、取り出した文字を本文にする。文字がない PDF も保存して取得済みにする(OCR はしない)。上限は 50 MiB で、環境変数 `TERRIER_MAX_PDF_BYTES` にバイト数を指定して変えられる。取り直して内容が変わったときや、注釈を書き込んだときは以前の PDF も残す。文字の抽出には pdftotext (Poppler) を使う。抽出は 45 秒、本文は 10 MiB まで。Nix を使わない場合は pdftotext を PATH に置く。
- Mac の「取り込み」→「本文を取れなかった資料」で「PDF ○ 件を取り直す」を押すと、表示中の対象をまとめて依頼できる。「この PDF を取り直す」は 1 件だけ。依頼後は「取り直し待ち」となり、対応する CLI の次の取り込みで取得する。再び通信に失敗した場合は、その理由と 1 件用コマンドを表示する。
- 旧版で PDF に未対応のため失敗し、自動の取り直しが終わった資料は、依頼があるときだけ再取得する。受付箱の `retry-pdf-<資料の ID>-<試行回数>.request`（空ファイル）を次の `ingest` が受け取り、試行回数と失敗理由を確かめて 1 回取り直す。404 やタイムアウトは対象外。依頼は通常の本文取得と合わせて 1 回 50 件まで。
- 本文を取れなかったら `capture.state: failed`(理由つき)にして、5 分 → 1 時間 → 1 日の間隔で 3 回まで取り直す。1 回の実行で取る本文は 50 件まで。
- 取りに行く先は http・https だけで、ループバック・内部のアドレスには行かない。
- 受付箱から入った X の投稿の URL は、ページの代わりに oEmbed(`publish.x.com/oembed`。ログインも費用も要らない公開の端点)で、本文・投稿者・日(時刻は無いので、本文の末尾に日だけを書き、`published` は付けない)を取る。資料には `x:`(`source: oembed`)が付き、本文は `x:` の同期と同じ形になる。oEmbed が返す HTML は信用せず、文字だけを取り出して Markdown の記法にならないようにする(HTML・画像・リンクは残さない。文中の URL は、Markdown を読むアプリがリンクにすることがある)。投稿が消えている・非公開・X に届かないときは、これまでどおり URL の資料を作り、ページを取りに行く(取れなければ `capture.state: failed` で取り直す)。`terrier capture <id>` で取り直すときは、oEmbed で取った資料は oEmbed にもう一度聞いて本文を書き直し(読めなければそのまま。人がつけた題と、投稿者の名前は変えない)、ページから取った資料はページを取り直し、API の同期で入れた資料は、取り直さないと伝えて何も変えない。ログには投稿の中身を出さない。
- 索引の出し直しは 5 分に 1 回まで。直近の結果は `index/manifest.json` の `ingest` に出る。
- 動画は、チャンネルが yt-dlp を流すまで分からず、ファイルは動かさない決めなので、`items/video/_/YYYY/MM/` に置く(チャンネルは frontmatter の `video.channel_name`)。
- `collections` は ID か題で指す。見つからなければ警告を出し、`config/ingest.yaml` の `default_collection`(ID か題)があればそこに入れる。
- yt-dlp は Nix のパッケージが wrapper で PATH に足す(`nix run` ・`nix build` したものはそのまま動く)。Nix を使わないときは PATH に yt-dlp を置くか `$TERRIER_YTDLP` で指す。

### iPhone・Mac のショートカット

`apple/Shortcuts/` に、共有シートから受付箱へ入れるショートカットの中身を置く。

- `terrier-inbox.unsigned.plist`: ショートカットの中身(署名前。人が読める XML)。共有シートに出る(URL・Safari の Web ページ・テキスト)。入力から最初の URL を取り、メモを尋ね、`{"v":1,"url":…,"note":…,"source":"ios-shortcut","created":…}` の JSON を `<yyyyMMdd'T'HHmmss>-iphone-<乱数4桁>.json` で「ファイルを保存」し、「受付箱に入れた」と通知する。
- `sign.sh`: `.unsigned.plist` を macOS の `shortcuts sign`(`anyone` モード)で署名して、配れる `terrier-inbox.shortcut` を作る。署名のとき Apple のサービスに繋がるので、人が流す。署名済みのファイルはリポジトリに入れない。
- `sign.sh` で作った `terrier-inbox.shortcut` を、iPhone・Mac の Shortcuts アプリで開いて「ショートカットを追加」する。**そのあと 1 回だけ、「ファイルを保存」の保存先を `iCloud Drive/terrier/inbox`(置き場の `inbox/`)に選び直す**(保存先は端末ごとのブックマークで、配る側のファイルには入れられない)。「保存先を尋ねる」と「上書き」はオフのまま。
- CLI の側は、このショートカットが書く形(タブ字下げ・`\/` に逃がした URL・空のメモ)と、1 行目が URL の `.txt` を、試験で確かめている(`cli/internal/inbox`・`cli/internal/ingest`)。

ショートカットを自分で組むときは、上の JSON を保存する形にする。「ファイルを保存」のファイル名は何でもよい(`.json` で終わり、`.` で始まらず、重ならなければ。配るショートカットは日時と乱数 4 桁で重なりを避ける。Mac でも名前は `-iphone-` のまま)。URL が取れなかったときは、アラートを出して何も保存しない(URL の無いメモだけを入れたいときは、`terrier inbox add --note` ではなく JSON を手で置く)。

**Mac の共有メニュー**: 同じショートカットで足りる。Mac の Shortcuts アプリで追加し、ショートカットの詳細で「共有シートに表示」をオンにする(`ActionExtension`。Safari・Chrome の「共有」メニューに出る)。Chrome の拡張は作らない。ターミナルからは `terrier inbox add <URL>` でもよい。

### launchd

CLI は plist を作るところまでで、launchd には何も読み込ませない。

nix-darwin なら、この flake の `darwinModules.default` を使う:

```nix
{
  imports = [ inputs.terrier.darwinModules.default ];
  services.terrier = {
    enable = true;
    root = "/Users/<you>/Library/Mobile Documents/iCloud~dev~shiroinock~terrier/Documents";
    logFile = "/Users/<you>/Library/Logs/terrier/ingest.log"; # 親のディレクトリは先に作っておく
  };
}
```

使わないときは plist を作って、自分で読み込む:

```sh
# ログの置き場(親のディレクトリ)は先に作っておく: mkdir -p ~/Library/Logs/terrier
terrier launchd plist --bin "$(command -v terrier)" --log ~/Library/Logs/terrier/ingest.log --path "$PATH" > ~/Library/LaunchAgents/dev.shiroinock.terrier.ingest.plist
launchctl bootstrap "gui/$(id -u)" ~/Library/LaunchAgents/dev.shiroinock.terrier.ingest.plist   # 読み込み(人が流す)
```

ingest の launchd は **1 台の Mac だけ**で有効にする(ロックは Mac ごとの `$XDG_CACHE_HOME` にあるので、2 台で動かすと同じ受付箱のファイルを二重に処理しうる)。

5 分ごと(`StartInterval`)と、`inbox/` が変わったとき(`WatchPaths`)に流れる。Mac が眠っている間は止まり、受付箱のファイルは iCloud にたまって、起きたときに処理される。

### 要約の下書き(`terrier summarize`)

X の投稿(`x:` のある資料)に、あとで投稿が読めなくなっても中身を思い出せるよう、`claude` で日本語の箇条書き(3〜5 点)の下書きを付ける。X の API は呼ばない(材料は資料の `## 本文` と `## メモ`、`x:` の投稿者から読む)。

```sh
terrier summarize                 # 下書きの無い資料を新しい順に、1 回 10 件まで(--limit で変えられる)
terrier summarize --limit 3 --dry-run   # 作らずに、対象の id を出す
terrier summarize <id>            # 1 件を作る(失敗の数えに関わらず。下書きなら作り直す)
```

- 置き場所は、`## メモ` と `## 本文` の間の `## 要約` と、frontmatter の `summary`(`state`・`by`・`model`・`at`・`hash`。`x:` の外なので、ほかの clip にも使える)。節の順は メモ → 要約 → 本文。`## 要約` は CLI が書き直す節(`## 本文`・`## 字幕`)に入れていないので、本文を取り直しても残る。
- **下書きの印**: 下書きは `summary.state: draft` と、`## 要約` の中身(空白・空行をそろえたもの)の `hash`、節の先頭の `<!-- terrier: Claude の下書き… -->` の 1 行で見分ける。中身を直すと hash が合わなくなり、次に `terrier summarize` が資料を読んだとき `state: edited` にして hash と印の行を外す(空白だけの直しは直しに数えない)。`edited` の要約には、CLI はもう触らない。
- **呼び方**: `claude -p --no-session-persistence --output-format json --json-schema <schema> --tools "" --strict-mcp-config --permission-mode dontAsk --setting-sources user --max-turns 2 --model sonnet`。毎回新しい呼び出しで、道具も MCP も渡さず、project と local の設定・hook は読まず、会話を保存しない。作業のフォルダは空の `$XDG_CACHE_HOME/terrier/claude/`(置き場の外)。プロンプトは標準入力で渡す(投稿の文がプロセスの一覧に出ない)。答えは JSON Schema(`points` が 1〜5 個、1 点 200 字まで)で縛り、形が違えば捨てる。投稿の文は信用しない入力として囲んで渡す。
- `claude` は Nix の依存にしない(認証が使う人のもの)。`PATH` から探すか `$TERRIER_CLAUDE` で指す。見つからなければ飛ばす。使うのは、その人の Claude のログインの契約。
- **失敗**: 起動できない・ログインが切れている・90 秒で終わらない・形が違う答え、のとき、その資料には何も書かず、`$XDG_STATE_HOME/terrier/summarize/` に数えて、5 分 → 1 時間 → 1 日の間隔で 3 回まで取り直す(3 回でだめなら飛ばす。`terrier summarize <id>` で手で流せる)。起動・ログインの失敗が 3 件続いたら、その回はやめる。取り込みも索引も止めない。結果は `index/manifest.json` の `summarize` に出る。
- 書くときだけ ingest と同じロックを短く取る(`claude` を待つ間は持たない)。待っている間に本文が変わった・人が先に要約を書いた資料には書かない。
- 要約は外に出さない(共有・公開・外のサービスへの送信はしない)。元の投稿が X で読めなくなったときは、下書きのままの要約は本文と一緒に消し、手直しした要約は残す(残すときは `summary.source_removed` に印を付ける)。X や投稿者に求められたときと、使うのをやめるときは、手直しした要約も消す(下の「見回りと、X から取った中身を消す道具」)。
- launchd は毎時 40 分に流す(`terrier launchd plist --job summarize --claude <claude の絶対パス> …`。nix-darwin なら `services.terrier.summarize.enable = true; services.terrier.summarize.logFile = …;`)。ingest の launchd と同じく 1 台の Mac だけで有効にする。

### X のブックマークの取り込み(`terrier x`)

自分の X のブックマークを、X API v2 の `GET /2/users/:id/bookmarks` で資料(`type: clip` + `x:`、置き場所はコレクション「X ブックマーク」、`status: inbox`)にする。自分のデータを自分のアプリで読む(従量課金の「Owned Reads」)ので、アプリは**自分の X の開発者アカウント**で作る。ログイン済みのブラウザから読む形やスクレイピングは使わない。

```sh
op run --env-file=cli/x.env.tpl -- terrier x login   # ブラウザで許可する(1 回)
terrier x sync --dry-run                             # X に聞かず、予算と順番だけを見る
terrier x sync                                       # 新しいものを取り、予算が残れば古い方を続ける
terrier x status                                     # 接続・今日の resource・backfill の進み・最後のエラー
terrier x logout                                     # トークンを無効にして消す(取り込んだ資料は残す)
```

**用意するもの(人が一度だけ)**

1. https://console.x.com で開発者アカウントを作り、使った分だけ払う従量課金にする(最初に前払いのクレジットを買う)。**使える額の上限(spending limit)を入れる**。自動の補充は入れない方がよい。
2. アプリを作る。種類は **Native App**(公開クライアント。client secret は無い)、OAuth 2.0 を有効にする。Callback URL は `http://127.0.0.1:8765/callback`(`localhost` ではなく `127.0.0.1`。末尾まで完全に一致させる)。権限は読みだけ。Client ID を控える。
3. `cli/x.env.tpl` の参照を自分の 1Password のアイテムに合わせる(または `TERRIER_X_CLIENT_ID` に直接入れて流す)。Client ID はログインのときにトークンと一緒に保存するので、あとの `terrier x sync` には要らない。

**ログインの流れ**: OAuth 2.0 の Authorization Code + PKCE。`terrier x login` は `127.0.0.1:8765` だけで待ち受け(ほかのアドレスには開かない)、既定のブラウザで X の許可の画面を開く。求める権限は `tweet.read users.read bookmark.read offline.access`(書き込みは求めない)。許可の返事を 1 回受けたら待ち受けを閉じ、5 分で来なければやめる。`state` を照合し、`code`(30 秒で切れる)を `code_verifier` とトークンに交換して、`GET /2/users/me` で自分のユーザーを確かめる。受け口の番号を変えるなら `--port` と、X のアプリの Callback URL を揃える。

**トークンの置き場**: リフレッシュトークンは 1 回使い切りで毎回変わる。macOS では**ログインキーチェーン**(サービス名 `terrier-x`、アカウントは X のユーザー id)に、値を `security -i` の標準入力で渡して書く(引数には出ない)。書いたあと読み返して確かめる。キーチェーンの無い環境では、`$XDG_STATE_HOME/terrier/` の 0600 のファイル。`TERRIER_X_TOKEN_STORE=file|keychain` で選べる。取り直すときは、新しいリフレッシュトークンを**保存してから**新しいアクセストークンを使う。保存できなければ、そこで止めてログインのやり直しを求める。launchd からは `op` を流さない。

**何を取るか**: 新しい順に読み、知らない投稿が無いページが来たら止める(先頭のページがすべて既知のときは、もう 1 ページだけ読む)。予算や失敗で途中で止まったときは、その場所を覚えて、次の回に続きから読む。最初のログインのあとは、新しい方から古い方へ続ける(backfill)。続きの印(`pagination_token`)を覚えるので、予算が尽きても次の日にそこから続く。印が古くなっていたら新しい方から読み直し、取り込み済みは飛ばす。引用した投稿・画像・長い投稿の全文も写す。ブックマークした日時は X が返さないので、`x.bookmarked` は「新しいブックマークとして初めて見た時刻」(backfill で入ったものは null)。同じ投稿は、URL の形によらず投稿の id で見分ける。資料を消しても、その投稿は取り込み済みの控え(`config/x-seen.tsv`)に残り、二度と取り込まない。受付箱から先に共有した同じ投稿の資料があれば、新しく作らずにそれに足す。足した資料の本文がページから取れていれば本文は触らず、本文を取れていなかったものは API の本文で埋める。oEmbed で本文が入った資料(`x.source: oembed`)は、API の結果(画像・引用・返信先・投稿の時刻・長い投稿の全文・`author_id`・`x.bookmarked`)に上げる。`x:` を API の値(`source: api`)にし、`## 本文` を書き直し、`published`・`thumbnail` は空のときだけ埋める。題・メモ・要約・タグ・コレクションは変えない(要約の下書きも下書きのまま。短い oEmbed の本文から書いた下書きは、そのまま残る。作り直すなら `terrier summarize <id>` で)。

**費用と予算**: X は返した resource(投稿・投稿者・画像など)1 件ごとに数え、同じ resource は UTC の 1 日に 1 回だけ数える。自分のアプリで自分のデータを読むと 1 件 $0.001 の見込み(値段は X が変えうる)。CLI は UTC の日ごとに resource を数え、`daily_budget`(既定 300)に達したらその日はやめる。backfill には予備を残す(40。小さい予算では予算の 6 分の 1)。1 ページの件数は、残りの予算を「1 件の投稿が使った resource(最初は 3、前の回に見た最大値)」で割って決める。読めない 200 の答えは、頼んだ件数からの見積もりで数える(読めない答えが続くと、その日の予算を使い切って止まる)。数えるのは X の答えのあとなので、最初の 1 ページは見込みより多く使うことがある。X の側の使える額の上限が最後の歯止め。`terrier x status` の数えと Developer Console の使用量を、最初のうちは見比べる。

**設定**: `config/x.yaml`(任意。無ければ既定)。

```yaml
enabled: true               # false なら sync は何もしない
collection: X ブックマーク   # id か題。無ければ作る
daily_budget: 300           # resource / UTC の日(150〜10000。150 に近いと新しいブックマークを探すだけで尽きて、古い方がほとんど進まない。300 以上を勧める)
incremental_page: 20        # 新しいブックマークを探すときの 1 ページの件数(1〜100)
backfill_page: 100          # 古い方を読むときの 1 ページの件数(1〜100)
rescan_budget: 1000         # 月 1 回の見回りが 1 日(UTC)に読んでよい resource(150〜10000。同期の daily_budget とは別に数える)
```

**止まり方**: リフレッシュトークンが 400・401 で拒まれたとき(約 6 か月で切れる、X のアプリの許可を外した、など)は、X に何も聞かずに止め、`index/manifest.json` の `x.login_required` に出し、macOS の通知を出す。`terrier x login` をやり直せば、止まっている間に増えた分も次の回で取る。クレジットが無い・使える額の上限に達した(402 など)・回数の上限(429)・X の不調では、その回をやめて次の回にやり直す。取り込みも索引も、ほかのコマンドは止めない。ロック(`$XDG_CACHE_HOME/terrier/ingest.lock`。ingest・索引の作り直し・要約と同じ)の持ち方は、長く待たせない形にしてある。`terrier x sync` は同期の 1 回のあいだ持つ(数分)ので、ingest などが持っていれば終わるのを最長 10 分待ち(待つあいだは何も持たない)、それでも取れなければ今回は何もせず終わる(定期なら 6 時間後の次の回。標準エラーに出る)。ingest は待たずに今回を飛ばし、5 分後の次の回か `inbox/` の変化で流れる。`terrier x login` は、ブラウザを開く前にロックを取ってすぐ放し(同期が動いていれば最長 15 秒待ち、取れなければ承認の画面を開かずに終わる)、許可の返事を待つあいだは持たない。返事を受けたら許可のコードをすぐトークンに交換し、そのあとでロックを取って(同期が動いていれば終わるまで最長 5 分待つ。トークンは手元にあるので、承認はやり直さずに済む)、トークンと状態を書く。`logout` は書き換えるあいだだけ取る(最長 15 秒待つ)。`logout` で X がトークンを受け付けなかったときは、手元だけ消して、無効にできたとは言えないと表示する。400 には設定の食い違いで受け付けられなかった場合も含むので、気になるときは X のアプリの設定からも許可を外す。書いた資料の索引は 5 分に 1 回までしか出し直さないので、間に合わなかった分は次の回に出す。

**出るところ**: X への通信は `api.x.com`(と、許可の画面をブラウザで開く `x.com`)だけ。ログには、既定では件数・resource の数・HTTP の状態・エラーの型だけを出す(投稿の文・アカウントは、ほかのコマンドと同じく `TERRIER_LOG_CONTENT=1` にしたときだけ、エラーの文に混じることがある)。トークンと Client ID は、どの設定でも出さない。`index/manifest.json` の `x` にも数と状態だけを書く(名前や文は書かない)。

**同期の確認**　`terrier x status` と Mac アプリの「取り込み」で、最後に成功した時刻、連続失敗の回数、最後のエラーを確認できます。1 ページ以上取得し、処理を終えた回を成功とします。予算を使い切って 1 ページも取得しなかった回、ロック待ちで見送った回、`--dry-run` は数えません。復帰すると連続失敗は 0 回に戻り、最後のエラーとその時刻は残ります。以前の版で記録しなかった成功や失敗は復元できません。

Mac では `x sync`（`--dry-run` を含む）が読むときに、必要なファイルを iCloud から取り寄せます。取り込み済みの控えを読めない場合、`x status` は件数を「不明」として手元の同期記録を表示し、エラーで終了します。アプリは共有先の `index/manifest.json` を読むため、そこに書き込めないときは前の表示が残ります。

**定期実行(launchd)**: 6 時間ごと(3:20・9:20・15:20・21:20。Mac の時刻が日本時間のとき、9:20 は X の数える日(UTC)の始まりの直後。ほかのタイムゾーンでは時刻がずれるだけで、数えは UTC の日のまま正しい)。眠っていた Mac は、起きたときに取りこぼした分を 1 回流す。先に `terrier x login` を手で流しておく(launchd からは `op` を使わず、キーチェーンのトークンだけを読む)。`terrier launchd plist --job x-sync --bin <terrier の絶対パス> --log <ログのファイル> > ~/Library/LaunchAgents/dev.shiroinock.terrier.x-sync.plist` で plist を作る(CLI は読み込みまではしない)。nix-darwin なら `services.terrier.enable = true; services.terrier.x.enable = true; services.terrier.x.logFile = "…/x-sync.log";`(`root` は ingest と共通)。手で流すときの `XDG_STATE_HOME`・`XDG_CACHE_HOME` が既定(`~/.local/state`・`~/.cache`)と違うときは、agent にも同じ場所を渡す(launchd はシェルの設定を読まない。渡さないと、agent はログインも状態もロックも別の場所を見る)。`terrier launchd plist` は今の環境変数を写し(`--state-home`・`--cache-home` で上書きできる)、nix-darwin なら `services.terrier.stateHome`・`services.terrier.cacheHome` で指す。手で `TERRIER_X_TOKEN_STORE=file terrier x login` のようにトークンの置き場を選んだときも、agent に同じ値を渡す(`--token-store`、nix-darwin なら `services.terrier.x.tokenStore`。渡さないと agent はキーチェーンを見て、ログインが無いと止まる)。agent の PATH は launchd の既定のままで、`security`・`osascript`(`/usr/bin`)をそこから呼ぶ。ingest と同じく **1 台の Mac だけ**で有効にする。ログインが切れたときは、手で流した場合と同じく通知と `index/manifest.json` の `x.login_required` に出る。

**見回りと、X から取った中身を消す道具**: X で消された投稿の中身(本文・画像のリンク・要約の下書き)を、手元に残さない。X が「読む権限が無い」と答えた投稿(非公開・凍結など)は消さず、印だけ付けて、消すかどうかを人が 1 件ずつ選ぶ。**URL・メモ(`## メモ`)・タグ・コレクション、人が手直しした要約は残す**(消した資料は `x.state: unavailable`、`capture.state: skipped` にして、本文には消えた旨だけを書く。自動で付いた題(投稿者の名前と本文の冒頭を含む)は、見回りでは `@名前 の投稿(読めない)`、`purge` では `X の投稿(読めない)` に置き換える。人が付けた題は変えない。自動の題かどうかは、題の形と本文の冒頭との一致で見分ける。投稿者が改名したあとの題も見分けるが、見分けられないものは人の題として残す)。外に出さない(共有・公開・外のサービスへの送信はしない)。

- **画像の写し**: Mac アプリは、見た投稿の画像を縮めた写しを `~/Library/Caches/dev.shiroinock.terrier/images/<資料の id>/` に持つ(iCloud の外)。`rescan` と `purge` は、投稿の中身を消すときに、その資料の写しも消す。`purge --all` は、その置き場の X の資料すべての写しを消す。索引に無い写しは、アプリが索引を読んだときに消す。garenne に渡した資料の写し(`$XDG_STATE_HOME/terrier/handed/`)も同じように消す。手で流すときと agent とで `XDG_STATE_HOME` を揃える(アプリは Finder から開くと既定の `~/.local/state` を使う)。
- `terrier x rescan` — 月 1 回の見回り。ブックマークを読み直して、まだブックマークされている投稿を確かめ、そうでない投稿は 100 件ずつ `GET /2/tweets?ids=` で聞く。**自動で消すのは、X が「見つからない」(Not Found)と、その投稿の id を名指しではっきり答えたときだけ**。「読む権限が無い」(Authorization Error。非公開・凍結・ブロックなどで出る)と答えた投稿は消さず、本文・画像・メモ・要約をそのまま残して `x.state: unreadable` の印だけ付ける。印の付いた資料は `terrier x purge --list` で一覧を見られ、消すものを人が 1 件ずつ選んで `terrier x purge <投稿の id>` で消す。あとの見回りでまた読めたら印を外し(`active` に戻す)、「見つからない」に変わったら消す。印だけの資料は、下の「一度に消してよい数」に数えない。通信の失敗・401・402・429・5xx・読めない答え・答えに載っていないだけの投稿・ほかの理由のエラーでは、何も消さない。見回りを始めたあとに取り込んだ資料には、「ブックマークから外れた」印を付けない。`conflicts/` に退避された別の版の複写も、同じ規則で扱う。ブックマークは X が返す新しい方の数百件までしか読めないので、読み直しが 700 件に届いたときは「ブックマークから外れた」印を付けない(消すかどうかは、id で聞いた答えだけで決める)。まだ在るがブックマークから外れている投稿は、本文を残して `x.state: removed` の印だけ付ける(またブックマークされたら `active` に戻す)。見回りは費用が多いので、`config/x.yaml` の `rescan_budget`(UTC の 1 日あたり。既定 1000 resource。ブックマークの読み直しは 1 件 1、id で聞く投稿は自分のものでないので 1 件 5 と数える)の範囲で少しずつ読み、途中の場所を覚えて次の日に続ける(同期の日の予算は使わない)。何かを消すのは、全部聞き終えたあとの 1 回だけ。聞くのが 14 日止まったとき(聞き始めてから 60 日たったときも)は、答えを使わず、聞き直す。launchd は毎日 5:20 に起動し、前の見回りから 4 週間たっているときだけ動く(`terrier launchd plist --job x-rescan …`。nix-darwin なら `services.terrier.x.rescan.enable = true; services.terrier.x.rescan.logFile = …;`)。`--force` で今すぐ始められる。
- **一度に多くが「見つからない」になったとき**は、1 件も消さずに止めて、通知と `index/manifest.json` の `x.rescan_held` に出す。消してよい数の上限は、見回った資料の 10%(最低 3 件、最大 50 件。この数えるのは「見つからない」で消す資料だけで、「読めない」の印だけが付く資料は消す数に入れない)。`terrier x rescan --dry-run` で対象(資料の id・投稿の id・何が消えるか)を見て、よければ `--max-gone N` を付けて流し直す(その回だけ上限を N にする)。止めたあとの毎日の起動は、X に聞かず、同じ通知を繰り返さない。止めた見回りは、人が `--max-gone` 付きで流すか、`--force` で捨てるまで、そのまま残る(古くなっても自動では始め直さず、消しもしない)。
- `terrier x rescan --dry-run` — X には聞く(読んだ分は覚える)が、資料は 1 つも変えず、消える資料・「読めない」の印だけが付く資料・ほかの印だけの資料を、分けて一覧に出す。そのあとの本番は、聞き直さずにその答えを使う。
- `terrier x purge --list` — 見回りで「読めない」の印が付いた資料の一覧(投稿の id・資料の id・題・URL・X が答えた日)を出す。何も消さず、X にも聞かない。
- `terrier x purge <投稿の id>` — X や投稿者に求められた投稿の中身、または一覧から選んだ「読めない」投稿の中身を、X に聞かずに消す。本文・画像のリンク・要約の下書き・**手直しした要約**・投稿者の名前と id・投稿の日付を消し(投稿の id だけ残す)、URL・メモ・タグ・コレクションは残す。その投稿は取り込み済みの控えに残るので、同期が取り込み直すことはない。この投稿を引用している資料(`x.quoted`・`x.reply_to` が指すもの)は、一覧に出すだけで書き換えない(引用の部分は残る)。`--dry-run` で、消える資料と中身を先に見られる。
- `terrier x purge --all --yes` — 使うのをやめるときに、X から取ったものと要約をすべて消す。すべての X の資料に `purge` と同じことをして、`x:` の欄(投稿の id・投稿者・`conversation_id`・`quoted`・`reply_to` など)と `published` も外す(資料のファイル・URL・メモ・タグ・コレクションは残る)。流す前に消す件数を見せて確かめる(端末では `yes` と答える。端末でないときは `--yes` が要る)。そのあと、取り込み済みの控え(`config/x-seen.tsv`)・同期の状態・トークン・`manifest.json` の X の欄を消す。`--dry-run` で先に一覧を見る。読めないファイルがあるとき、書けなかった資料があるときは、控え・状態・トークンは消さずに止める(直して、もう一度流す)。X 側でトークンを無効にしたいときは、先に `terrier x logout` を流す。X のアプリの許可も、X の設定から外す。トークンと同期の状態が無くなるので、launchd の定期実行(`x-sync`・`x-rescan`)は、`terrier x login` をやり直すまで毎回ログインが無いというエラーで終わる。使うのをやめるなら、`purge --all` のあとで launchd の plist を外す(nix-darwin なら `services.terrier.x.enable` と `services.terrier.x.rescan.enable` を外す)。

## ログ(デバッグ用)

CLI(`terrier-cli`)とアプリ(`terrier-app`)は、OpenTelemetry のログのデータ形式(OTLP/JSON)で、不具合を追うための記録を出す。

- **ファイル(既定)**: `$XDG_STATE_HOME/terrier/logs/`(既定 `~/.local/state/terrier/logs/`)に `terrier-cli-YYYY-MM-DD.jsonl`・`terrier-app-YYYY-MM-DD.jsonl`。1 行が 1 件の `ExportLogsServiceRequest`(OTLP/JSON)で、`resource`(`service.name`・`service.version`・`os.type`)、`timeUnixNano`・`observedTimeUnixNano`、`severityNumber`・`severityText`、`body`、`attributes`、`traceId`・`spanId` を持つ。ファイルは 0600(ディレクトリは 0700)で、置き場(iCloud)やリポジトリには書かない。
- **回し方・上限**: 日(手元の日付)ごとにファイルを分け、14 日より古いものは消す。1 日 1 ファイルは 8 MiB まで(目安。届いたら、その日の残りは捨てる。同時に動く複数のプロセスは互いの残りを知らないので、少し超えることがある)。CLI とアプリで合わせて最大でも 2 × 14 × 8 MiB ほど。
- **トレース**: 1 回の `ingest`・`nou import`・`index build` などの実行(CLI)と、アプリの 1 回の操作(置き場を開く・資料を選ぶ・保存する・索引を読み込む)にスパンを張り、その間の記録を同じ `traceId` でつなぐ。スパン自体は、送り先があるときだけ送る(ファイルにはログだけ)。
- **重さ**: 既定は INFO。`TERRIER_LOG_LEVEL=debug`(`debug`・`info`・`warn`・`error`)で変える。OpenTelemetry の `OTEL_LOG_LEVEL` は読まない(あれは SDK 自身の診断の重さで、terrier が出す記録の重さではないため)。`OTEL_SDK_DISABLED=true` で全部止める。
- **送り先**: OpenTelemetry の標準の環境変数 `OTEL_EXPORTER_OTLP_ENDPOINT`(と `_LOGS_ENDPOINT`・`_TRACES_ENDPOINT`・`_HEADERS`)を入れたときだけ、OTLP/HTTP で送る(ファイルにも書く)。CLI は `http/protobuf`(`OTEL_EXPORTER_OTLP_PROTOCOL` のほかの値は使えず、protobuf で送る)、アプリは JSON で送る。gRPC は使わない。送れなかった記録は、CLI は公式の exporter の短い再送のあとで、アプリは再送せずに捨てる。
- **Console.app**: アプリは `os.Logger`(subsystem `dev.shiroinock.terrier`)にも同じ内容を出す。

```sh
nix develop                                   # otel-desktop-viewer が入る
otel-desktop-viewer                           # 画面 http://localhost:8000 、OTLP は localhost:4318(HTTP)・4317(gRPC)
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 terrier ingest
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 /path/to/Terrier.app/Contents/MacOS/Terrier   # アプリ(環境変数は、ターミナルから起動したときだけ渡る)
jq -c '.resourceLogs[].scopeLogs[].logRecords[] | {t: .severityText, b: .body.stringValue, trace: .traceId}' ~/.local/state/terrier/logs/terrier-cli-*.jsonl
```

Finder や Dock から開いたアプリには、シェルの環境変数が渡らない。そのときは、ターミナルから `open --env TERRIER_LOG_LEVEL=debug -a Terrier` のように起動する(または `launchctl setenv`)。

### 個人の情報

ログには資料の題・URL・本文が入りうるので、**既定では出さない**。資料の ID・種類・件数・長さ(`title.length` のような `<項目>.length`)・エラーの型(`error.type`)だけを出す。パスと、エラーの文(パス・URL を含みうる)も出さない。

`TERRIER_LOG_CONTENT=1` のときだけ、題・URL・パス・エラーの文が入る。**自分のマシンでデバッグするときだけ**使い、そのログを人や外のサービス(送り先)に渡さない。試験(`cli/cmd/terrier`・`apple/TerrierKit`・`apple/TerrierTests`)が、作り物の資料の題・URL が既定のログに出ないことを確かめている。

## 開発

```sh
nix develop         # go・gopls・sqlite・yt-dlp・pdftotext・otel-desktop-viewer
cd cli && go test ./...
nix build           # テストも流れる
nix flake check
nix fmt
```

- CLI は Go(`cli/`、SQLite は cgo の要らない `modernc.org/sqlite`)。依存は `cli/go.sum` と `flake.lock` で固定する。依存を変えたら `flake.nix` の `vendorHash` を `lib.fakeHash` にして一度ビルドし、出た値に直す。
- ログ・トレースは `cli/internal/telemetry`(`log/slog` + 公式の `otelslog` ブリッジ。ファイルへの書き手は OTLP/JSON を 1 行ずつ出す自前のもの)。依存を変えたら `vendorHash` を直す(上と同じ)。アプリ側は `apple/TerrierKit/Sources/TerrierKit/Telemetry/`(`opentelemetry-swift` は入れない)。
- `schema/` が frontmatter の正。CLI の試験が見本ファイルと import の出力を schema で検証する。
