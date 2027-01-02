# terrier(資料の置き場)

このフォルダは、ユーザーの資料(記事の切り抜き・メモ・動画)の置き場。1 件 1 ファイルの Markdown(YAML frontmatter)で、`terrier` の CLI が作る。AI はここを読み、既存の資料を編集してよい。

## 構成

```text
items/clip/2026/12/<ID>-<題>.md         記事の切り抜き(本文を Markdown にしたもの)
items/note/2026/12/<ID>-<題>.md         メモ
items/video/<チャンネル>/<ID>-<題>.md    動画(URL・メモ・概要欄・字幕)
items/<種類>/…/<ID>-<題>/               添付(資料と同じ名前のフォルダ)
collections/<ID>-<題>.md                コレクション(資料は複数のコレクションに入れる)
inbox/                                  受付箱(資料の追加とアプリからの PDF 取り直し依頼)
index/library.sqlite                    一覧用の索引(読むだけ)
index/fulltext.sqlite                   本文の全文索引(読むだけ)
index/manifest.json                     索引の世代と sha256
vault/                                  暗号化した保管庫(アプリだけが開ける。読んでも暗号文)
nou-export/                             nou から移したときの報告と、写さなかったものの書き出し
```

フォルダはコレクションではない。所属は資料の frontmatter の `collections`(コレクションの ID)で持つ。

## ファイルと ID

- ID は小文字の ULID(26 字)。ファイル名は `<ID>-<題の slug>.md`。作ったあとに名前を変えず、動かさない(題を変えても名前はそのまま)。
- ID からファイルを探す:`find items collections -name '<ID>*.md'`、または索引で `sqlite3 index/library.sqlite "select path from items where id='<ID>'"`(`path` はこのフォルダからの相対パス)。

## frontmatter(資料)

| 項目 | 意味 |
| --- | --- |
| `id` | ULID |
| `type` | `clip` / `note` / `video` |
| `title`・`url`・`site` | 題・元の URL・URL の host |
| `collections` | 所属コレクションの ID の配列 |
| `tags` | タグの名前の配列 |
| `status` | `inbox` / `archived` |
| `archived`・`created`・`updated`・`published` | 日時(ISO 8601、時差つき) |
| `thumbnail` | 外の URL か、添付フォルダの中の相対パス |
| `capture` | 本文の取り込みの状態(`state`: `pending` / `done` / `failed` / `skipped`) |
| `related` | 関連する資料の ID |
| `video` | 動画だけ:`id`(YouTube の動画 ID)・`channel`・`channel_name`・`duration`(秒)・`shorts` |
| `watch` | 動画だけ:`state`(`unwatched` / `watched`)・`at`・`by`(`app` / `nou`) |
| `nou_id`・`nou_updated`・`nou_hash` | nou から移した資料だけ。移し替えの控え。`nou_hash` は移し替えが書いた内容の sha256(`nou_hash` の行を除く)で、あとで内容が変わっていれば「手元で編集した」と見なして `nou import` は書き直さない。消さない・書き換えない |

- `## メモ` は人が書いた部分、`## 本文`・`## 字幕` は CLI が取り込んだ部分(取り込みのたびに書き直す。ここは編集しない)。取り込んだ本文の中の `#`・`##` の見出しは、`###`・`####` に下げて入れてある。
- `capture.state`:`pending`(これから取る)/ `done` / `failed`(`capture.error` に理由。間隔を空けて 3 回まで自動で取り直す。`attempts` は失敗の回数)/ `skipped`(取らない)。
- 知らない項目は消さずに残す。`updated` は、資料を編集したら現在の日時(時差つき)に書き換える。

## frontmatter(コレクション)

`type: collection`、`kind`(`normal` / `youtube_playlist` / `youtube_channel` / `scrapbook`。`scrapbook` は、人がアプリで気に入った資料を貼るスクラップブック。資料の入れ方はほかのコレクションと同じで、資料の `collections` に ID を足す。1 件を複数に入れてよい)、`parents`(親コレクションの ID)、`order`、`sort`、`url`。

## 索引の使い方

```sh
sqlite3 index/library.sqlite "select id, title, path from items where status='inbox' order by created desc limit 20"
sqlite3 index/library.sqlite "select i.title from items i join item_tags t on t.item_id=i.id where t.tag='機械学習'"
sqlite3 index/library.sqlite "select rowid, title from items_fts where items_fts match '推論'"   # 3 字以上
sqlite3 index/fulltext.sqlite "select id from fts where fts match 'Transformer'"                # 本文
```

- `cards` は、X の投稿の「## 本文」から取り出した、アプリのカード用の中身(`text` は先頭 600 字・`images` は画像の URL の JSON の並び・`quote_author`・`quote_text`)。
- 全文索引の `fts` は trigram なので、3 字未満の語は効かない。2 字以下は `library.sqlite` の題・タグへの `LIKE` を使う。
- 索引は CLI が作る。ファイルを編集したあとの反映は `terrier index build`。

## してよいこと

- 既存の資料・コレクションの本文と frontmatter の編集(上の決まりを守る)。
- 受付箱への追加:`inbox/<UTC 時刻>-<端末>-<乱数>.json` に `{"v":1,"url":"…"}` を 1 件 1 ファイルで置く(`terrier inbox add <URL>` でも置ける)。自分で書くときは、`.` で始まる名前に書いてから改名する(書きかけを読ませない。`terrier inbox add` はそうしている)。`url` か `note` のどちらかが要る。使える項目は `url`・`title`・`note`・`collections`(ID か名前)・`tags`・`source`・`created`。1 行目が URL のテキストファイル(`.txt`)でもよい(2 行目以降はメモ)。CLI(`terrier ingest`)が数分のうちに資料にし、同じ URL の資料があれば、そこに所属・タグ・メモを足す。処理したファイルは `inbox/done/YYYY-MM/` へ、読めないものは `inbox/failed/`(理由は `.error`)へ動く。
- アプリが置く `inbox/retry-pdf-<ID>-<試行回数>.request` は、旧版で PDF 未対応だった資料の取り直し依頼。CLI が次の取り込みで処理するので、編集しない。

## してはいけないこと

- ファイルの名前の変更・移動・削除。
- `index/` への書き込み(CLI だけが書く)。
- `vault/` の中を変えること・消すこと(1 つでも欠けると、保管庫の中身が失われる)。
- 新しい資料のファイルを直接作ること(受付箱に置く)。
- ファイルの中身を、知らない項目ごと書き直して消すこと。
