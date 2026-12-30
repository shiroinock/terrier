# apple/ — Mac・iPhone のアプリ

- `TerrierKit/`: 2 つのアプリが共有する Swift Package(索引 `library.sqlite` の読み出し、manifest、置き場の解決、日時の整形)。外部の依存は無い(SQLite は OS のもの)。
- `Terrier/`: Mac アプリ(SwiftUI。作っている途中)。X のブックマークをカードで並べる壁と、気に入ったものを入れるスクラップブック(`Wall*.swift`・`PostPanel.swift`)、サイドバー(受信箱・すべて・未視聴・視聴済み・アーカイブ・コレクションのツリー・タグ)、一覧、検索、資料の表示。

  ![X のブックマークの壁(投稿と画像は作り物)](docs/wall-light.png)

  保管庫(`Vault*.swift`)は、nou の Vault の暗号文を置き場に置いたまま、この画面の中だけで開く。初めは Recovery Key、次からは Touch ID(Secure Enclave の鍵で包んで、この Mac の中に置く)。ほかの画面へ移る・画面のロック・スリープ・10 分触らない、のどれかで閉じ、鍵と中身を捨てる。開いた中身は、置き場・索引・ログ・一時ファイルに書かない。フォルダの木と並びは nou の画面に合わせる(印が無くても、中に資料を持っていればフォルダとして開ける)。`terrier nou vault` で写したものは、人が中身を確かめて「取り込みを確定する」を押すまで写したまま置き、そのあいだは眺めるだけ。確定は元に戻せない。足す・直す・消すは、1 回ごとに暗号化したファイルを 1 つ足す(前の版は「前の版と消したものを捨てる」まで残る)。書きかけは、閉じるときに保管庫の鍵で暗号化して、この Mac の控えに置く。「保管庫の外に出す」を選んだ資料だけは、暗号を外して普通の資料(`items/`)になる。
  壁の資料は garenne に渡せる(`HandOver.swift`)。開いた面かカードの右クリックの「garenne に渡す」、または ⌘ を押しながらカードを押して選び(10 件まで)、下の帯から渡す。渡すのは `garenne://quote?terrier=<ID>` のリンクだけで、題や本文は載せない。リンクを開く前に、その資料の文と縮めた画像を `$XDG_STATE_HOME/terrier/handed/<ID>/` に写し(`TerrierKit` の `HandedStore`。7 日で消える。写せなければ渡さない)、garenne が `terrier show` でその写しを読んで、入力欄に引用として入れる(送るのは人)。保管庫の資料は渡せない。
- `TerrierTests/`: アプリの試験(画面の書き出しを含む)。
- `Shortcuts/`: iPhone・Mac のショートカット。
- `project.yml`: xcodegen の定義。`Terrier.xcodeproj` はコミットしない。

## 入れる

```sh
nix run github:shiroinock/terrier#install-app      # 手元のチェックアウトなら nix run .#install-app
```

この Mac の Xcode で組み、`~/Applications/Terrier.app` に入れる(新しくするときも同じ)。署名は ad-hoc なので、組み直すと macOS からは別のアプリに見え、フォルダへの許可をもう一度聞かれることがある。

## 作る・試験する

Xcode(27.x)が要る。署名は ad-hoc(Sign to Run Locally)まで。Apple Developer のアカウントやプロビジョニングは使わない。

```sh
cd apple
nix develop -c xcodegen generate                       # Terrier.xcodeproj を作る
xcodebuild -project Terrier.xcodeproj -scheme Terrier -destination 'platform=macOS' build
xcodebuild -project Terrier.xcodeproj -scheme Terrier -destination 'platform=macOS' test
(cd TerrierKit && swift test)                          # Kit だけ。Nix の外(普通のシェル)で流す
```

- X の投稿の画像は、見えたものだけを X の画像サーバー(twimg.com)から取り、長い辺を 1200 ピクセルまでに縮めた写しを `~/Library/Caches/dev.shiroinock.terrier/images/` に持つ(上限 2GB。Cookie は送らない)。投稿が消えたら、写しも消す(アプリと、CLI の `x rescan`・`x purge`)。
- アプリの試験は、アプリの中で流れるが、本物の画面は立てない(窓を出さず、設定にある置き場も読まない。`TerrierApp.swift` の `Entry`)。
- 置き場は、`$TERRIER_ROOT`、`~/.config/terrier/config.toml` の `root`、アプリで選んだ場所(⇧⌘O)の順で決める。既定は無い(本物の iCloud のフォルダを、うっかり読まないため)。iCloud コンテナの権限は Developer 署名を使うときに足すので、いまはパスで指定する。
- 一覧と検索は、manifest の sha256 と合った `library.sqlite` を `~/Library/Caches/dev.shiroinock.terrier/` に写して開く(置き場の上の SQLite は直接開かない)。manifest の世代が変わると読み直す(5 秒ごとに見る)。
- 画面の書き出し: `TEST_RUNNER_TERRIER_SNAPSHOT_DIR=<フォルダ> xcodebuild … test` で、見本の置き場(`TerrierKit/Tests/TerrierKitTests/Fixtures/library`、一時フォルダに写して使う)を描いた PNG が出る。画面収録の権限は使わない。
- 見本の索引は、`sh TerrierKit/Tests/TerrierKitTests/Fixtures/make.sh`(CLI の `index build`)で作り直す。
- ログ・トレース: アプリの操作(置き場を開く・資料を選ぶ・保存する・索引を読み込む)を OTLP/JSON で `$XDG_STATE_HOME/terrier/logs/terrier-app-YYYY-MM-DD.jsonl` に書く(題・URL・本文・パスは既定で出さない)。部品は `TerrierKit/Sources/TerrierKit/Telemetry/`。使い方・環境変数・上限はルートの README の「ログ(デバッグ用)」。
