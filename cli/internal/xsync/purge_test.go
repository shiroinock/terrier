package xsync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shiroinock/terrier/cli/internal/summarize"
	"github.com/shiroinock/terrier/cli/internal/xseen"
	"github.com/shiroinock/terrier/cli/internal/xtoken"
)

func (f *fixture) purge(mod func(*PurgeOptions)) (*PurgeResult, error) {
	po := PurgeOptions{Options: f.opts()}
	if mod != nil {
		mod(&po)
	}
	return Purge(context.Background(), po)
}

// withSummary puts a summary into the item of a post: a draft whose hash is right, or one a person wrote.
func (f *fixture) withSummary(post int, edited bool) {
	f.t.Helper()
	p := f.itemOf(post).Path
	b, _ := os.ReadFile(p)
	s := string(b)
	text := summarize.DraftText([]string{"要約の点。"})
	fm := "summary:\n  state: draft\n  by: claude\n  hash: " + summarize.Hash(text) + "\n"
	sec := "## 要約\n\n" + text + "\n\n"
	if edited {
		fm = "summary:\n  state: edited\n  by: claude\n"
		sec = "## 要約\n\n- 自分の言葉の要約。\n\n"
	}
	s = strings.Replace(s, "\n---\n", "\n"+fm+"---\n", 1)
	s = strings.Replace(s, "## 本文", sec+"## 本文", 1)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func TestPurgeOnePostTakesItsContentAndTheEditedSummaryButNotTheNotesOrTheList(t *testing.T) {
	f := rescanFixture(t, 4)
	f.addMemo(2, "自分のメモ")
	f.withSummary(2, true)
	f.withSummary(3, false)
	res, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(2) })
	if err != nil || len(res.Items) != 1 || !res.Items[0].Changed || !res.Done {
		t.Fatalf("%+v %v", res, err)
	}
	got := f.read(2)
	for _, gone := range []string{"作り物の投稿 2", "自分の言葉の要約", "summary:"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q が残っている", gone)
		}
	}
	for _, kept := range []string{"自分のメモ", "https://x.com/someone2/status/" + postID(2), "state: unavailable"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q が無い:\n%s", kept, got)
		}
	}
	if !strings.Contains(f.read(3), "作り物の投稿 3") || !strings.Contains(f.read(3), "要約の点") {
		t.Error("ほかの投稿を変えた")
	}
	seen, _ := xseen.Load(f.root)
	if !seen.Has(postID(2)) {
		t.Error("控えから消した(同期が取り込み直す)")
	}
	f.now = f.now.Add(24 * 3600e9)
	f.sync(nil)
	if strings.Contains(f.read(2), "作り物の投稿 2") {
		t.Error("同期が消した内容を書き戻した")
	}
	if len(f.x.lookups) != 0 {
		t.Error("purge が X に聞いた")
	}
}

func TestPurgeDryRunChangesNothingAndNeedsNoLock(t *testing.T) {
	f := rescanFixture(t, 3)
	f.withSummary(1, true)
	before := snapshotItems(t, f)
	unlock, _ := lockForTest(f) // a running sync: a dry run only reads
	defer unlock()
	res, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(1); po.DryRun = true })
	if err != nil || res.Locked || len(res.Items) != 1 || res.Items[0].Changed || !res.Items[0].Effects.Body || res.Items[0].Effects.EditedSummary != "remove" {
		t.Fatalf("%+v %v", res, err)
	}
	sameItems(t, f, before, "dry-run")
}

func TestPurgeRefusesWhatItCannotMeanAndWaitsForTheLock(t *testing.T) {
	f := rescanFixture(t, 2)
	for _, po := range []PurgeOptions{{}, {PostID: "abc"}, {PostID: postID(1), All: true}, {PostID: "1; rm -rf"}} {
		po.Options = f.opts()
		if _, err := Purge(context.Background(), po); err == nil {
			t.Errorf("通った: %+v", po)
		}
	}
	if _, err := f.purge(func(po *PurgeOptions) { po.PostID = "12345" }); err == nil || !strings.Contains(err.Error(), "見つからない") {
		t.Errorf("資料の無い投稿: %v", err)
	}
	unlock, _ := lockForTest(f)
	defer unlock()
	res, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(1); po.Options.LockWait = 0 })
	if err != nil || !res.Locked {
		t.Errorf("%+v %v", res, err)
	}
}

func TestPurgeTellsWhichItemsQuoteThePostAndDoesNotEditThem(t *testing.T) {
	f := rescanFixture(t, 3)
	// item 3 is made to quote post 1
	p := f.itemOf(3).Path
	b, _ := os.ReadFile(p)
	s := strings.Replace(string(b), "quoted: \"1868000000000000003\"", "quoted: \""+postID(1)+"\"", 1)
	if s == string(b) {
		t.Fatal("引用の印が見つからない")
	}
	_ = os.WriteFile(p, []byte(s), 0o644)
	res, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(1) })
	if err != nil || len(res.Quoting) != 1 || res.Quoting[0] != f.itemOf(3).ID {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.Contains(f.read(3), "作り物の投稿 3") {
		t.Error("引用した側を書き換えた")
	}
}

func TestPurgeAllClearsEverythingOfXAndTheLoginButKeepsWhatThePersonHas(t *testing.T) {
	f := rescanFixture(t, 4)
	f.addMemo(1, "自分のメモ")
	f.withSummary(1, true)
	f.withSummary(2, false)
	other := filepath.Join(f.root, "items", "2026", "plain.md")
	_ = os.MkdirAll(filepath.Dir(other), 0o755)
	plain := "---\nid: 01jfa2n4w8k3m5q7r9s1t2v6zz\ntype: clip\ntitle: 普通の資料\nurl: https://example.com/\n---\n## 本文\n\nそのまま。\n"
	_ = os.WriteFile(other, []byte(plain), 0o644)
	res, err := f.purge(func(po *PurgeOptions) { po.All = true })
	if err != nil || !res.Done || len(res.Items) != 4 || len(res.Cleared) < 4 {
		t.Fatalf("%+v %v", res, err)
	}
	for n := 1; n <= 4; n++ {
		got := f.read(n)
		for _, gone := range []string{"作り物の投稿", "要約", "someone" + string(rune('0'+n)) + "\n", "author_id: \"100"} {
			if strings.Contains(got, gone) && gone != "someone"+string(rune('0'+n))+"\n" {
				t.Errorf("投稿 %d: %q が残っている", n, gone)
			}
		}
		if !strings.Contains(got, "https://x.com/someone"+string(rune('0'+n))+"/status/") {
			t.Errorf("投稿 %d: URL が消えた", n)
		}
	}
	if !strings.Contains(f.read(1), "自分のメモ") {
		t.Error("メモが消えた")
	}
	if b, _ := os.ReadFile(other); string(b) != plain {
		t.Error("X でない資料を変えた")
	}
	if _, err := os.Stat(xseen.Path(f.root)); !os.IsNotExist(err) {
		t.Error("取り込み済みの控えが残っている")
	}
	if _, err := f.store.Load("777"); err == nil {
		t.Error("トークンが残っている")
	}
	if files, _ := filepath.Glob(filepath.Join(f.state, "x", "*.json")); len(files) != 0 {
		t.Errorf("同期の状態が残っている: %v", files)
	}
	man, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	if !strings.Contains(string(man), `"connected": false`) {
		t.Errorf("manifest: %s", man)
	}
}

func TestPurgeAllKeepsTheListAndTheLoginWhileAFileCannotBeRead(t *testing.T) {
	f := rescanFixture(t, 3)
	broken := filepath.Join(f.root, "items", "2026", "broken.md")
	_ = os.MkdirAll(filepath.Dir(broken), 0o755)
	_ = os.WriteFile(broken, []byte("---\n: : :\n"), 0o644)
	res, err := f.purge(func(po *PurgeOptions) { po.All = true })
	if err != nil || res.Done || res.Unreadable != 1 || len(res.Cleared) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(xseen.Path(f.root)); err != nil {
		t.Error("読めないファイルがあるのに控えを消した")
	}
	if _, err := f.store.Load("777"); err != nil {
		t.Error("読めないファイルがあるのにトークンを消した")
	}
	if strings.Contains(f.read(1), "作り物の投稿") {
		t.Error("読めた資料は消えているはず")
	}
}

type deleteFailsStore struct{ xtoken.Store }

func (deleteFailsStore) Delete(string) error { return os.ErrPermission }

func TestPurgeAllSaysSoWhenTheTokenCannotBeDeleted(t *testing.T) {
	f := rescanFixture(t, 2)
	f.store = deleteFailsStore{f.store}
	res, err := f.purge(func(po *PurgeOptions) { po.All = true })
	if err == nil || res.Done {
		t.Errorf("トークンを消せなかったのに成功した: %+v %v", res, err)
	}
}
