# terrier

資料(記事の切り抜き・メモ・動画)を、1 件 1 ファイルの Markdown(YAML frontmatter)として iCloud の置き場に並べ、CLI で索引を作って AI が読めるようにする道具。nou の後継。

いまあるもの(段 1・段 2):

- `schema/` — frontmatter(資料・コレクション)と受付箱の JSON Schema、見本ファイル(`schema/examples/`)
- `terrier nou import` — nou の D1 の書き出し(sqlite)から、置き場にファイルを作る(何度でも流し直せる)
- `terrier index build` — `index/library.sqlite`(一覧用)・`index/fulltext.sqlite`(本文)・`index/manifest.json` を作る
- `terrier ingest` — 受付箱(`inbox/`)のファイルを資料にし、本文(Web は go-trafilatura で Markdown に、YouTube は yt-dlp で題・長さ・概要欄・字幕)を取り、索引を出す。launchd から流す
- `terrier capture <id>`・`terrier check`・`terrier inbox add <URL>`・`terrier launchd plist`
- `terrier summarize` — X の投稿の要約の下書きを `claude` で作る(下の「要約の下書き」)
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

### 索引

```sh
terrier index build            # 変わったファイルだけ読む
terrier index build --full     # 全件を読み直す
```

`library.sqlite` の使い方は置き場の `AGENTS.md` にある。

## 受付箱と ingest(段 2)

```sh
terrier inbox add https://example.com/article --note "メモ" --collection 機械学習 --tag 推論   # 受付箱に 1 件置く
terrier ingest      # 受付箱 → 資料 → 本文の取り込み → 索引。ロック($XDG_CACHE_HOME/terrier/ingest.lock)で重ならない
terrier capture <id>   # 1 件の本文を取り直す
terrier check       # 同じ id のファイル(衝突コピー)・壊れた frontmatter・iCloud から落ちていないものを数える。問題があれば終了コード 1
```

- 同じ URL(`utm_*` などを除き、YouTube は動画 ID、X は投稿 ID で見る)の資料があれば、そこに所属・タグ・メモを足す。無ければ資料を作る(`capture.state: pending`)。URL を先に資料にするので、本文が取れなくても失われない。
- 本文を取れなかったら `capture.state: failed`(理由つき)にして、5 分 → 1 時間 → 1 日の間隔で 3 回まで取り直す。1 回の実行で取る本文は 50 件まで。
- 取りに行く先は http・https だけで、ループバック・内部のアドレスには行かない。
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
- 要約は外に出さない(共有・公開・外のサービスへの送信はしない)。元の投稿が X で読めなくなったときは、下書きのままの要約は本文と一緒に消し、手直しした要約は残す(この処理は、X の見回りと一緒に入る)。
- launchd は毎時 40 分に流す(`terrier launchd plist --job summarize --claude <claude の絶対パス> …`。nix-darwin なら `services.terrier.summarize.enable = true; services.terrier.summarize.logFile = …;`)。ingest の launchd と同じく 1 台の Mac だけで有効にする。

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
nix develop         # go・gopls・sqlite・yt-dlp・otel-desktop-viewer
cd cli && go test ./...
nix build           # テストも流れる
nix flake check
nix fmt
```

- CLI は Go(`cli/`、SQLite は cgo の要らない `modernc.org/sqlite`)。依存は `cli/go.sum` と `flake.lock` で固定する。依存を変えたら `flake.nix` の `vendorHash` を `lib.fakeHash` にして一度ビルドし、出た値に直す。
- ログ・トレースは `cli/internal/telemetry`(`log/slog` + 公式の `otelslog` ブリッジ。ファイルへの書き手は OTLP/JSON を 1 行ずつ出す自前のもの)。依存を変えたら `vendorHash` を直す(上と同じ)。アプリ側は `apple/TerrierKit/Sources/TerrierKit/Telemetry/`(`opentelemetry-swift` は入れない)。
- `schema/` が frontmatter の正。CLI の試験が見本ファイルと import の出力を schema で検証する。
