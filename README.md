# terrier

資料(記事の切り抜き・メモ・動画)を、1 件 1 ファイルの Markdown(YAML frontmatter)として iCloud の置き場に並べ、CLI で索引を作って AI が読めるようにする道具。nou の後継。

いまあるもの(段 1・段 2):

- `schema/` — frontmatter(資料・コレクション)と受付箱の JSON Schema、見本ファイル(`schema/examples/`)
- `terrier nou import` — nou の D1 の書き出し(sqlite)から、置き場にファイルを作る(何度でも流し直せる)
- `terrier index build` — `index/library.sqlite`(一覧用)・`index/fulltext.sqlite`(本文)・`index/manifest.json` を作る
- `terrier ingest` — 受付箱(`inbox/`)のファイルを資料にし、本文(Web は go-trafilatura で Markdown に、YouTube は yt-dlp で題・長さ・概要欄・字幕)を取り、索引を出す。launchd から流す
- `terrier capture <id>`・`terrier check`・`terrier inbox add <URL>`・`terrier launchd plist`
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

## 開発

```sh
nix develop         # go・gopls・sqlite・yt-dlp
cd cli && go test ./...
nix build           # テストも流れる
nix flake check
nix fmt
```

- CLI は Go(`cli/`、SQLite は cgo の要らない `modernc.org/sqlite`)。依存は `cli/go.sum` と `flake.lock` で固定する。依存を変えたら `flake.nix` の `vendorHash` を `lib.fakeHash` にして一度ビルドし、出た値に直す。
- `schema/` が frontmatter の正。CLI の試験が見本ファイルと import の出力を schema で検証する。
