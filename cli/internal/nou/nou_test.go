package nou

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/testutil"
	_ "modernc.org/sqlite"
)

func makeDB(t *testing.T) string {
	t.Helper()
	sqlText, err := os.ReadFile("testdata/nou-fixture.sql")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "nou.db")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(sqlText)); err != nil {
		t.Fatal(err)
	}
	return p
}

func walk(t *testing.T, root string) map[string]*doc.Doc {
	t.Helper()
	out := map[string]*doc.Doc{}
	for _, sub := range []string{"items", "collections"} {
		_ = filepath.WalkDir(filepath.Join(root, sub), func(p string, de os.DirEntry, err error) error {
			if err != nil || de.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			data, _ := os.ReadFile(p)
			d, err := doc.Parse(data)
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			rel, _ := filepath.Rel(root, p)
			out[rel] = d
			return nil
		})
	}
	return out
}

func byNou(files map[string]*doc.Doc, nid string) (string, *doc.Doc) {
	for p, d := range files {
		if d.String("nou_id") == nid {
			return p, d
		}
	}
	return "", nil
}

func TestImport(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	att := t.TempDir()
	_ = os.MkdirAll(filepath.Join(att, "attachments/c1"), 0o755)
	_ = os.WriteFile(filepath.Join(att, "attachments/c1/figure-1.png"), []byte("png!"), 0o644)

	rep, err := Import(Options{DB: dbp, Root: root, Attachments: att})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Created["clip"] != 3 || rep.Created["note"] != 1 || rep.Created["video"] != 3 || rep.Created["collection"] != 3 {
		t.Fatalf("件数: %+v", rep.Created)
	}
	files := walk(t, root)
	if len(files) != 10 {
		t.Fatalf("ファイル数 %d", len(files))
	}

	// すべて schema どおり
	s := testutil.Schemas(t)
	for p := range files {
		data, _ := os.ReadFile(filepath.Join(root, p))
		if err := testutil.ValidateFrontmatter(s, data); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}

	// clip
	p1, c1 := byNou(files, "c1")
	if !strings.HasPrefix(p1, filepath.Join("items", "clip", "2026", "12")) || !strings.Contains(p1, "Transformer-推論-速くする") {
		t.Errorf("clip の置き場: %s", p1)
	}
	if c1.String("site") != "example.com" || c1.String("created") != "2026-12-07T09:12:33+09:00" {
		t.Errorf("clip の項目: site=%s created=%s", c1.String("site"), c1.String("created"))
	}
	if !strings.HasPrefix(c1.Body, "## メモ\n\n本文です。") {
		t.Errorf("本文: %q", c1.Body)
	}
	var m struct {
		Tags        []string `yaml:"tags"`
		Collections []string `yaml:"collections"`
		Related     []string `yaml:"related"`
	}
	_ = c1.Decode(&m)
	if len(m.Tags) != 2 || m.Tags[0] != "Rust" || len(m.Collections) != 2 || len(m.Related) != 1 {
		t.Errorf("c1: %+v", m)
	}
	// 添付
	attDir := filepath.Join(root, strings.TrimSuffix(p1, ".md"))
	if b, err := os.ReadFile(filepath.Join(attDir, "figure-1.png")); err != nil || string(b) != "png!" {
		t.Errorf("添付が写っていない: %v", err)
	}
	if rep.Attachments.Copied != 1 || rep.Attachments.Missing != 1 {
		t.Errorf("添付の数: %+v", rep.Attachments)
	}

	// 同名タグのまとめ(c2 の rust は Rust に)
	_, c2 := byNou(files, "c2")
	_ = c2.Decode(&m)
	if len(m.Tags) != 1 || m.Tags[0] != "Rust" || len(rep.MergedTags) != 1 {
		t.Errorf("タグのまとめ: %v %v", m.Tags, rep.MergedTags)
	}
	if c2.String("status") != "archived" || c2.String("archived") == "" {
		t.Errorf("archived: %s", c2.String("status"))
	}
	if len(rep.MixedStatus) != 1 {
		t.Errorf("混ざった状態: %v", rep.MixedStatus)
	}

	// note・本文なしの clip
	pn, n1 := byNou(files, "n1")
	if n1.String("type") != "note" || n1.Body != "メモだけ\n" || !strings.Contains(pn, "items/note/2026/12/") {
		t.Errorf("note: %s %q", pn, n1.Body)
	}
	if n1.Get("capture") != nil {
		t.Error("note に capture がある")
	}
	_, c3 := byNou(files, "c3")
	if c3.Get("capture").Content[1].Value != "skipped" {
		t.Error("本文の無い clip の capture は skipped")
	}

	// 動画:チャンネルのフォルダ・Shorts・視聴の状態
	pv1, v1 := byNou(files, "v1")
	if !strings.HasPrefix(pv1, filepath.Join("items", "video", "某チャンネル")) || v1.String("type") != "video" {
		t.Errorf("video の置き場: %s", pv1)
	}
	var v struct {
		Video struct {
			ID       string `yaml:"id"`
			Name     string `yaml:"channel_name"`
			Duration int    `yaml:"duration"`
			Shorts   bool   `yaml:"shorts"`
		} `yaml:"video"`
		Watch struct {
			State string `yaml:"state"`
			By    string `yaml:"by"`
			At    string `yaml:"at"`
		} `yaml:"watch"`
		Collections []string `yaml:"collections"`
	}
	_ = v1.Decode(&v)
	v0 := struct {
		Video struct {
			ID       string `yaml:"id"`
			Name     string `yaml:"channel_name"`
			Duration int    `yaml:"duration"`
			Shorts   bool   `yaml:"shorts"`
		} `yaml:"video"`
		Watch struct {
			State string `yaml:"state"`
			By    string `yaml:"by"`
			At    string `yaml:"at"`
		} `yaml:"watch"`
		Collections []string `yaml:"collections"`
	}{}
	if v.Video.ID != "aaaaaaaaaaa" || v.Video.Name != "某チャンネル" || v.Video.Duration != 512 || v.Video.Shorts ||
		v.Watch.State != "watched" || v.Watch.By != "nou" || v.Watch.At != "2026-12-03T14:00:00+09:00" || len(v.Collections) != 1 {
		t.Errorf("v1: %+v", v)
	}
	_, v2 := byNou(files, "v2")
	v = v0
	_ = v2.Decode(&v)
	if !v.Video.Shorts || v.Watch.State != "unwatched" || v.Watch.By != "" {
		t.Errorf("v2: %+v", v)
	}
	pv3, _ := byNou(files, "v3")
	if !strings.Contains(pv3, filepath.Join("items", "video", "_", "2026", "12")) {
		t.Errorf("チャンネル不明の置き場: %s", pv3)
	}

	// コレクション:チャンネルは 1 つにまとまり、通常動画・Shorts は作られない
	_, ch := byNou(files, "col-ch")
	if ch.String("kind") != "youtube_channel" || ch.String("url") != "https://www.youtube.com/@mou" {
		t.Errorf("channel: %s", ch.String("kind"))
	}
	if p, _ := byNou(files, "col-chv"); p != "" {
		t.Error("通常動画のコレクションが作られた")
	}
	_, sub := byNou(files, "col-sub")
	_, ml := byNou(files, "col-ml")
	var cm struct {
		Parents []string `yaml:"parents"`
		Order   int      `yaml:"order"`
	}
	_ = sub.Decode(&cm)
	if len(cm.Parents) != 1 || cm.Parents[0] != ml.String("id") {
		t.Errorf("parents: %+v", cm)
	}
	_ = ml.Decode(&cm)
	if cm.Order != 3 || ml.Body != "機械学習の資料。\n" {
		t.Errorf("ml: %+v %q", cm, ml.Body)
	}
	if len(rep.NoParent) != 2 { // col-ml と col-ch
		t.Errorf("親無し: %v", rep.NoParent)
	}

	// 書き出しと設定
	for _, f := range []string{"nou-export/import-report.md", "nou-export/classification-rules.json", "nou-export/tag-suggestions.json", "config/feeds.yaml", "config/feeds-seen.tsv", "config/views.yaml"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("%s が無い", f)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "nou-export/tag-suggestions.json")); strings.Contains(string(b), "済み") || !strings.Contains(string(b), "提案") {
		t.Errorf("tag-suggestions は未処理だけ:\n%s", b)
	}
}

func TestImportRerun(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	before := walk(t, root)

	rep, err := Import(Options{DB: dbp, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if n := rep.Created["clip"] + rep.Created["note"] + rep.Created["video"] + rep.Created["collection"]; n != 0 || rep.Unchanged != 10 || rep.Updated != 0 {
		t.Fatalf("2 回目で変わった: %+v", rep)
	}

	// nou の側が更新された: c1(手元は無編集)と c2(手元で編集)
	p2, c2 := byNou(before, "c2")
	c2.Body += "手元の追記\n"
	c2.Set("updated", doc.TS("2026-12-09T00:00:00+09:00"))
	data, _ := c2.Render()
	if err := os.WriteFile(filepath.Join(root, p2), data, 0o644); err != nil {
		t.Fatal(err)
	}
	db, _ := sql.Open("sqlite", dbp)
	_, err = db.Exec(`UPDATE items SET title='新しい題', markdown='nou で直した', updated_at='2026-12-10T00:00:00.000Z' WHERE id IN ('c1','c2')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	rep, err = Import(Options{DB: dbp, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Updated != 1 || len(rep.EditedLocal) != 1 || !strings.Contains(rep.EditedLocal[0], c2.String("id")) {
		t.Fatalf("書き直しの判定: %+v", rep)
	}
	after := walk(t, root)
	pc1, c1 := byNou(after, "c1")
	if c1.String("title") != "新しい題" || !strings.Contains(c1.Body, "nou で直した") {
		t.Errorf("c1 が書き直されていない: %q", c1.Body)
	}
	if pc1 != func() string { p, _ := byNou(before, "c1"); return p }() {
		t.Error("題が変わってもファイルは動かさない")
	}
	if _, c2n := byNou(after, "c2"); !strings.Contains(c2n.Body, "手元の追記") || c2n.String("title") != "アーカイブ済みの記事" {
		t.Error("手元で編集したものを上書きした")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	root := t.TempDir()
	if _, err := Import(Options{DB: makeDB(t), Root: root, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(root); len(es) != 0 {
		t.Fatalf("dry-run が書いた: %v", es)
	}
}

func TestAttachmentsScript(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	if err := AttachmentsScript(makeDB(t), "/x/it's", "example-bucket", f); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f.Name())
	if !strings.Contains(string(b), `wrangler r2 object get 'example-bucket/attachments/c1/figure-1.png' --remote --file '/x/it'\''s/attachments/c1/figure-1.png'`) {
		t.Errorf("script:\n%s", b)
	}
}

func TestMissingItemsTable(t *testing.T) {
	p := filepath.Join(t.TempDir(), "e.db")
	db, _ := sql.Open("sqlite", p)
	_, _ = db.Exec(`CREATE TABLE x(a)`)
	db.Close()
	if _, err := Import(Options{DB: p, Root: t.TempDir()}); err == nil {
		t.Fatal("items 表が無いのに通った")
	}
}

func TestRerunPicksUpRelationChanges(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	// 手元で app が視聴済みにした動画は、nou の更新で戻らない
	files := walk(t, root)
	pv2, v2 := byNou(files, "v2")
	v2.Set("watch", doc.Map("state", doc.Str("watched"), "at", doc.TS("2026-12-09T00:00:00+09:00"), "by", doc.Str("app")))
	data, _ := v2.Render()
	_ = os.WriteFile(filepath.Join(root, pv2), data, 0o644)

	db, _ := sql.Open("sqlite", dbp)
	_, err := db.Exec(`INSERT INTO tags VALUES ('t9','新タグ','x','x',1); INSERT INTO item_tags VALUES ('c3','t9','x');
		UPDATE item_playback_progress SET completed=1 WHERE item_id='v2'`) // items.updated_at は動かさない
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Import(Options{DB: dbp, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Updated != 1 {
		t.Fatalf("タグの追加だけで書き直されるはず: %+v", rep)
	}
	after := walk(t, root)
	if _, c3 := byNou(after, "c3"); !strings.Contains(string(mustRender(c3)), "新タグ") {
		t.Error("c3 にタグが入っていない")
	}
	if _, v := byNou(after, "v2"); !strings.Contains(string(mustRender(v)), "by: app") {
		t.Error("app が付けた視聴済みが戻った")
	}
}

func mustRender(d *doc.Doc) []byte { b, _ := d.Render(); return b }

func TestUnreadableTimeFails(t *testing.T) {
	dbp := makeDB(t)
	db, _ := sql.Open("sqlite", dbp)
	_, _ = db.Exec(`UPDATE items SET created_at='1700000000000' WHERE id='c1'`)
	db.Close()
	if _, err := Import(Options{DB: dbp, Root: t.TempDir()}); err == nil {
		t.Fatal("読めない日時が通った")
	}
}

func TestOddDBPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a#b?c%d")
	_ = os.MkdirAll(dir, 0o755)
	src := makeDB(t)
	b, _ := os.ReadFile(src)
	p := filepath.Join(dir, "n.db")
	_ = os.WriteFile(p, b, 0o644)
	if _, err := Import(Options{DB: p, Root: t.TempDir(), DryRun: true}); err != nil {
		t.Fatal(err)
	}
}

func TestBrokenFrontmatterIsNeverOverwritten(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	p, _ := byNou(walk(t, root), "c1")
	broken := "---\nid: [\nnou_id: c1\n---\n手元の大事な編集\n"
	if err := os.WriteFile(filepath.Join(root, p), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := Import(Options{DB: dbp, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, p)); string(b) != broken {
		t.Fatal("壊れた frontmatter のファイルを上書きした")
	}
	if len(rep.EditedLocal) != 1 || rep.Created["clip"] != 0 {
		t.Fatalf("報告: %+v", rep)
	}
}

func TestAttachmentMdNames(t *testing.T) {
	dir := t.TempDir()
	attDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(attDir, "k"), 0o755)
	for _, k := range []string{"k/1", "k/2"} {
		_ = os.WriteFile(filepath.Join(attDir, k), []byte("x"), 0o644)
	}
	rep := &Report{}
	copyAttachments(Options{Attachments: attDir}, rep, filepath.Join(dir, "item.md"),
		[]att{{"k/1", "notes.md", 1}, {"k/2", "notes.md", 2}})
	ents, _ := os.ReadDir(filepath.Join(dir, "item"))
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".md") {
			t.Errorf(".md の添付が残った: %s", e.Name())
		}
	}
	if len(ents) != 2 {
		t.Errorf("添付の数 %d", len(ents))
	}
}

func TestFeedsYamlKeepsLocalEdits(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "config", "feeds.yaml")
	b, _ := os.ReadFile(p)
	edited := "# 手元のコメント\ndefaults:\n  interval: 24h\n" + strings.Replace(string(b), "enabled: true", "enabled: false", 1)
	if err := os.WriteFile(p, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config", "feeds-seen.tsv"), []byte("s2\thttps://local.example/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != edited {
		t.Fatalf("追加が無いのに feeds.yaml を書き換えた:\n%s", got)
	}
	db, _ := sql.Open("sqlite", dbp)
	_, err := db.Exec(`INSERT INTO feed_subscriptions(id,source_url,feed_url,source_kind,name,folder_id,created_at,updated_at) VALUES ('s3','https://n.example','https://n.example/f','note','新','col-ml','x','x')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if !strings.Contains(string(got), "# 手元のコメント") || !strings.Contains(string(got), "defaults:") || !strings.Contains(string(got), "id: s3") || !strings.Contains(string(got), "enabled: false") {
		t.Fatalf("追記後:\n%s", got)
	}
	if seen, _ := os.ReadFile(filepath.Join(root, "config", "feeds-seen.tsv")); !strings.Contains(string(seen), "local.example") || !strings.Contains(string(seen), "blog.example.com/p1") {
		t.Fatalf("feeds-seen は和をとる:\n%s", seen)
	}
}

func TestMergeFeedsShapes(t *testing.T) {
	feeds := []map[string]any{{"id": "new", "name": "x"}}
	for name, in := range map[string]string{"空の値": "subscriptions:\n", "ファイル無し": ""} {
		p := filepath.Join(t.TempDir(), "feeds.yaml")
		if in != "" {
			_ = os.WriteFile(p, []byte(in), 0o644)
		}
		if err := mergeFeeds(p, feeds); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(p); !strings.Contains(string(b), "id: new") {
			t.Errorf("%s: 追記されない:\n%s", name, b)
		}
	}
	p := filepath.Join(t.TempDir(), "feeds.yaml")
	_ = os.WriteFile(p, []byte("subscriptions:\n  - id: a\n    name: x\n"), 0o644)
	if err := mergeFeeds(p, feeds); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), "subscriptions:\n  - id: a\n    name: x\n  - id: new") {
		t.Errorf("インデントが変わった:\n%s", b)
	}
	_ = os.WriteFile(p, []byte("subscriptions: {}\n"), 0o644)
	if err := mergeFeeds(p, feeds); err == nil {
		t.Error("配列でない subscriptions が通った")
	}
}

func rewriteFile(t *testing.T, root, rel string, f func(*doc.Doc)) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	d, err := doc.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	f(d)
	out, _ := d.Render()
	if err := os.WriteFile(filepath.Join(root, rel), out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func nouNewer(t *testing.T, dbp string) {
	t.Helper()
	db, _ := sql.Open("sqlite", dbp)
	defer db.Close()
	if _, err := db.Exec(`UPDATE items SET markdown='nou で直した', updated_at='2026-12-10T00:00:00.000Z' WHERE id='c1'`); err != nil {
		t.Fatal(err)
	}
}

// 手元の書き換えは、updated を進めていなくても nou の版で上書きしない。
func TestImportKeepsDirectEditsWithoutUpdatedBump(t *testing.T) {
	cases := map[string]func(*doc.Doc){
		"本文だけ":           func(d *doc.Doc) { d.Body += "\n手で足した本文\n" },
		"frontmatter だけ": func(d *doc.Doc) { d.Set("foo", doc.Str("bar")) },
		"ingest の追記": func(d *doc.Doc) {
			d.Body += "\n## 本文\n\n取り込んだ\n"
			d.Set("updated", doc.TS("2026-12-09T00:00:00+09:00"))
		},
	}
	for name, edit := range cases {
		for _, nouChanged := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/nou変更=%v", name, nouChanged), func(t *testing.T) {
				dbp := makeDB(t)
				root := t.TempDir()
				if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
					t.Fatal(err)
				}
				p, d1 := byNou(walk(t, root), "c1")
				id1 := d1.String("id")
				if d1.String("nou_hash") == "" {
					t.Fatal("nou_hash が書かれていない")
				}
				rewriteFile(t, root, p, edit)
				before, _ := os.ReadFile(filepath.Join(root, p))
				if nouChanged {
					nouNewer(t, dbp)
				}
				rep, err := Import(Options{DB: dbp, Root: root})
				if err != nil {
					t.Fatal(err)
				}
				after, _ := os.ReadFile(filepath.Join(root, p))
				if !bytes.Equal(before, after) {
					t.Fatalf("手元の編集を上書きした:\n%s", after)
				}
				found := false
				for _, e := range rep.EditedLocal {
					found = found || strings.Contains(e, id1)
				}
				if !found && nouChanged {
					t.Fatalf("報告に出ていない: %+v", rep.EditedLocal)
				}
			})
		}
	}
}

// nou_hash の無い(段 1 で作った)ファイル: nou の版と同じなら無編集、違えば編集済み。
func TestImportStage1FilesWithoutHash(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	files := walk(t, root)
	strip := func(p string) {
		rewriteFile(t, root, p, func(d *doc.Doc) {
			for i := 0; i+1 < len(d.Meta.Content); i += 2 {
				if d.Meta.Content[i].Value == "nou_hash" {
					d.Meta.Content = append(d.Meta.Content[:i], d.Meta.Content[i+2:]...)
					break
				}
			}
		})
	}
	p1, _ := byNou(files, "c1")
	p2, _ := byNou(files, "c2")
	strip(p1)
	strip(p2)
	rewriteFile(t, root, p2, func(d *doc.Doc) { d.Body += "\n手元の追記(updated は進めない)\n" })
	edited, _ := os.ReadFile(filepath.Join(root, p2))
	rep, err := Import(Options{DB: dbp, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Updated != 0 || len(rep.EditedLocal) != 1 {
		t.Fatalf("%+v", rep)
	}
	if got, _ := os.ReadFile(filepath.Join(root, p2)); !bytes.Equal(got, edited) {
		t.Error("nou_hash の無い編集済みファイルを上書きした")
	}
	if _, d := byNou(walk(t, root), "c1"); d.String("nou_hash") == "" {
		t.Error("無編集の段 1 ファイルに nou_hash が付いていない")
	}
	rep, _ = Import(Options{DB: dbp, Root: root})
	if rep.Updated != 0 {
		t.Fatalf("2 回目: %+v", rep)
	}
}

func TestImportHashDetails(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	files := walk(t, root)

	// コレクションにも nou_hash が付き、直接編集は守られる
	pcol, col := byNou(files, "col-ml")
	if col == nil || col.String("nou_hash") == "" {
		t.Fatal("コレクションに nou_hash が無い")
	}
	rewriteFile(t, root, pcol, func(d *doc.Doc) { d.Body += "\n手で足した\n" })
	edited, _ := os.ReadFile(filepath.Join(root, pcol))

	// アプリが updated を進めずに視聴済みにした動画は、nou の更新で題は入り、watch は残る
	pv, v := byNou(files, "v2")
	oldHash := v.String("nou_hash")
	rewriteFile(t, root, pv, func(d *doc.Doc) {
		d.Set("watch", doc.Map("state", doc.Str("watched"), "at", doc.TS("2026-12-09T00:00:00+09:00"), "by", doc.Str("app")))
	})
	db, _ := sql.Open("sqlite", dbp)
	_, err := db.Exec(`UPDATE items SET title='直した題', updated_at='2026-12-10T00:00:00.000Z' WHERE id='v2'`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Import(Options{DB: dbp, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, pcol)); !bytes.Equal(got, edited) {
		t.Error("編集したコレクションを上書きした")
	}
	for _, e := range rep.EditedLocal {
		if strings.Contains(e, "直した題") {
			t.Errorf("watch だけの変更が編集扱いになった: %v", rep.EditedLocal)
		}
	}
	_, v = byNou(walk(t, root), "v2")
	if v.String("title") != "直した題" || !strings.Contains(string(mustRender(v)), "by: app") {
		t.Errorf("nou の更新が入らない・watch が消えた:\n%s", mustRender(v))
	}
	if v.String("nou_hash") == "" || v.String("nou_hash") == oldHash {
		t.Error("書き直したのに nou_hash が更新されていない")
	}
}

func TestDryRunKeepsStage1FilesAsTheyAre(t *testing.T) {
	dbp := makeDB(t)
	root := t.TempDir()
	if _, err := Import(Options{DB: dbp, Root: root}); err != nil {
		t.Fatal(err)
	}
	p, _ := byNou(walk(t, root), "c1")
	rewriteFile(t, root, p, func(d *doc.Doc) {
		for i := 0; i+1 < len(d.Meta.Content); i += 2 {
			if d.Meta.Content[i].Value == "nou_hash" {
				d.Meta.Content = append(d.Meta.Content[:i], d.Meta.Content[i+2:]...)
				break
			}
		}
	})
	before, _ := os.ReadFile(filepath.Join(root, p))
	if _, err := Import(Options{DB: dbp, Root: root, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(filepath.Join(root, p)); !bytes.Equal(before, after) {
		t.Error("dry-run がファイルを書き換えた")
	}
}
