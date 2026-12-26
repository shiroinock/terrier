package xsync

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/ingest"
	"github.com/shiroinock/terrier/cli/internal/xgone"
	"github.com/shiroinock/terrier/cli/internal/xseen"
)

// rescanFixture: n posts are taken in by a sync (the numbers 1..n), then the fake X changes.
func rescanFixture(t *testing.T, n int) *fixture {
	t.Helper()
	f := newFixture(t, n)
	f.login()
	if n > 100 { // a long list is taken in with a bigger budget of the sync
		_ = os.MkdirAll(filepath.Join(f.root, "config"), 0o755)
		_ = os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("daily_budget: 2000\n"), 0o644)
	}
	if res := f.sync(nil); res.Created != n {
		t.Fatalf("取り込みの下ごしらえ: %+v\n%s", res, f.out.String())
	}
	f.x.gone, f.x.hidden = map[string]string{}, map[string]bool{}
	f.now = f.now.Add(24 * time.Hour)
	return f
}

// dropFromBookmarks takes posts out of the bookmark list (a bookmark removed, or a post deleted).
func (f *fixture) dropFromBookmarks(nums ...int) {
	f.x.mu.Lock()
	defer f.x.mu.Unlock()
	var keep []int
	for _, p := range f.x.posts {
		drop := false
		for _, n := range nums {
			drop = drop || p == n
		}
		if !drop {
			keep = append(keep, p)
		}
	}
	f.x.posts = keep
	f.x.pageTok = map[string]bool{}
}

func (f *fixture) rescan(mod func(*RescanOptions)) *RescanResult {
	f.t.Helper()
	ro := RescanOptions{Options: f.opts()}
	if mod != nil {
		mod(&ro)
	}
	res, err := Rescan(context.Background(), ro)
	if err != nil {
		f.t.Fatalf("rescan: %v\n%s", err, f.out.String())
	}
	return res
}

func (f *fixture) itemOf(post int) xgone.Item {
	f.t.Helper()
	items, _, err := xgone.Scan(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, it := range items {
		if it.PostID == postID(post) {
			return it
		}
	}
	f.t.Fatalf("投稿 %d の資料が無い", post)
	return xgone.Item{}
}

func (f *fixture) read(post int) string {
	f.t.Helper()
	b, err := os.ReadFile(f.itemOf(post).Path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *fixture) addMemo(post int, memo string) {
	f.t.Helper()
	p := f.itemOf(post).Path
	b, _ := os.ReadFile(p)
	s := strings.Replace(string(b), "## 本文", "## メモ\n\n"+memo+"\n\n## 本文", 1)
	if s == string(b) {
		f.t.Fatal("本文の節が無い")
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func snapshotItems(t *testing.T, f *fixture) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range f.items() {
		b, _ := os.ReadFile(p)
		out[p] = string(b)
	}
	return out
}

func sameItems(t *testing.T, f *fixture, before map[string]string, what string) {
	t.Helper()
	for p, s := range snapshotItems(t, f) {
		if before[p] != s {
			t.Errorf("%s: 資料が変わった: %s", what, filepath.Base(p))
		}
	}
}

func TestRescanTakesTheContentOfAPostThatXSaysIsGoneAndKeepsWhatThePersonHas(t *testing.T) {
	f := rescanFixture(t, 6)
	f.addMemo(2, "自分のメモ")
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Not Found Error"
	res := f.rescan(nil)
	if res.Removed != 1 || res.Gone != 1 || res.Held || res.Stopped != "" || res.Phase != "" {
		t.Fatalf("%+v\n%s", res, f.out.String())
	}
	got := f.read(2)
	for _, gone := range []string{"作り物の投稿 2", "引用された投稿"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q が残っている", gone)
		}
	}
	for _, kept := range []string{"自分のメモ", "https://x.com/someone2/status/" + postID(2), "state: unavailable", "X ブックマーク"} {
		if kept == "X ブックマーク" {
			continue // the collection is an id
		}
		if !strings.Contains(got, kept) {
			t.Errorf("%q が無い:\n%s", kept, got)
		}
	}
	if !strings.Contains(f.read(3), "作り物の投稿 3") {
		t.Error("無関係な投稿の本文が消えた")
	}
	// the post stays in the list: the sync does not bring it back
	seen, _ := xseen.Load(f.root)
	if !seen.Has(postID(2)) {
		t.Error("取り込み済みの控えから消えた")
	}
	if st := f.state2(); st.Rescan != nil || st.LastRescan == "" {
		t.Errorf("%+v", st)
	}
	// the sync of the next day does not make the item again
	f.now = f.now.Add(24 * time.Hour)
	f.x.mu.Lock()
	f.x.posts = append([]int{2}, f.x.posts...) // it is bookmarked again, and it is there
	f.x.pageTok = map[string]bool{}
	f.x.mu.Unlock()
	f.sync(nil)
	if strings.Contains(f.read(2), "作り物の投稿 2") {
		t.Error("同期が消した本文を書き戻した")
	}
}

func TestRescanTakesNothingWhenXDoesNotSayPlainly(t *testing.T) {
	f := rescanFixture(t, 6)
	f.dropFromBookmarks(1, 2, 3, 4)
	f.x.gone[postID(1)] = "Forbidden" // another reason
	f.x.gone[postID(2)] = ""          // an error without a title
	f.x.hidden[postID(3)] = true      // not mentioned at all
	// 4 exists
	before := snapshotItems(t, f)
	res := f.rescan(nil)
	if res.Removed != 0 || res.Gone != 0 || res.Held {
		t.Fatalf("%+v", res)
	}
	for p, s := range snapshotItems(t, f) {
		if !strings.Contains(s, "state: active") && !strings.Contains(s, "state: removed") {
			t.Errorf("%s の状態が変わった", filepath.Base(p))
		}
		if before[p] != s && !strings.Contains(s, "state: removed") {
			t.Errorf("%s が変わった", filepath.Base(p))
		}
	}
	for n := 1; n <= 4; n++ {
		if !strings.Contains(f.read(n), "作り物の投稿 "+strings.TrimSpace(string(rune('0'+n)))) {
			t.Errorf("投稿 %d の本文が消えた", n)
		}
	}
}

func TestRescanTakesNothingWhenTheCallFails(t *testing.T) {
	for name, status := range map[string]int{"429": 429, "500": 500, "402": 402, "401": 401, "400": 400} {
		t.Run(name, func(t *testing.T) {
			f := rescanFixture(t, 6)
			f.dropFromBookmarks(2)
			f.x.gone[postID(2)] = "Not Found Error"
			f.x.fail = func(r *http.Request) (int, string) {
				if r.URL.Path == "/2/tweets" {
					return status, `{"title":"x"}`
				}
				return 0, ""
			}
			before := snapshotItems(t, f)
			res, err := Rescan(context.Background(), RescanOptions{Options: f.opts()})
			if err != nil {
				t.Fatal(err)
			}
			if res.Removed != 0 || res.Stopped == "" {
				t.Errorf("%+v", res)
			}
			sameItems(t, f, before, name)
			if st := f.state2(); st.Rescan == nil || len(st.Rescan.Gone) != 0 {
				t.Errorf("途中の状態: %+v", st.Rescan)
			}
		})
	}
}

func TestRescanTakesNothingWhenTheAnswerCannotBeRead(t *testing.T) {
	f := rescanFixture(t, 4)
	f.dropFromBookmarks(2)
	f.x.fail = func(r *http.Request) (int, string) {
		if r.URL.Path == "/2/tweets" {
			return 200, `not json {{{`
		}
		return 0, ""
	}
	before := snapshotItems(t, f)
	res := f.rescan(nil)
	if res.Removed != 0 || res.Stopped != StopError {
		t.Errorf("%+v", res)
	}
	sameItems(t, f, before, "読めない答え")
}

func TestRescanTakesNothingWhenXCannotBeReached(t *testing.T) {
	f := rescanFixture(t, 4)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Not Found Error"
	f.x.srv.Close()
	before := snapshotItems(t, f)
	res := f.rescan(nil)
	if res.Removed != 0 || res.Stopped == "" {
		t.Errorf("%+v", res)
	}
	sameItems(t, f, before, "届かない")
}

func TestRescanMarksAPostThatIsNotABookmarkAnymoreButKeepsItsText(t *testing.T) {
	f := rescanFixture(t, 5)
	f.dropFromBookmarks(3) // exists on X, no longer bookmarked
	res := f.rescan(nil)
	if res.Marked != 1 || res.Removed != 0 {
		t.Fatalf("%+v", res)
	}
	got := f.read(3)
	if !strings.Contains(got, "state: removed") || !strings.Contains(got, "作り物の投稿 3") {
		t.Errorf("外した印か本文:\n%s", got)
	}
	// bookmarked again: back to active, on the next rescan
	f.now = f.now.Add(40 * 24 * time.Hour)
	f.x.mu.Lock()
	f.x.posts = append([]int{3}, f.x.posts...)
	f.x.pageTok = map[string]bool{}
	f.x.mu.Unlock()
	if res := f.rescan(nil); res.Marked != 1 {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(f.read(3), "state: active") {
		t.Error("ブックマークし直したのに active に戻らない")
	}
}

func TestRescanHoldsBackWhenTooManyAreGoneAtOnce(t *testing.T) {
	f := rescanFixture(t, 10) // the limit is max(3, 10% of 10) = 3
	f.dropFromBookmarks(1, 2, 3, 4)
	for n := 1; n <= 4; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	before := snapshotItems(t, f)
	res := f.rescan(nil)
	if !res.Held || res.Removed != 0 || res.Limit != 3 || res.Phase != phaseHeld || len(f.notes) != 1 {
		t.Fatalf("%+v notes %v", res, f.notes)
	}
	sameItems(t, f, before, "止めた回")
	if len(res.Plan) != 4 || !strings.Contains(res.Plan[0], "消す: 資料 ") {
		t.Errorf("対象の一覧: %v", res.Plan)
	}
	if man, _ := os.ReadFile(filepath.Join(f.root, "index", "manifest.json")); !strings.Contains(string(man), `"rescan_held": 4`) {
		t.Errorf("manifest に止めた数が無い: %s", man)
	}
	// the next day: still held, quiet, and no questions for X
	f.now = f.now.Add(24 * time.Hour)
	n := len(f.x.lookups)
	res = f.rescan(nil)
	if !res.Held || len(f.notes) != 1 || len(f.x.lookups) != n {
		t.Errorf("%+v notes %d lookups %d→%d", res, len(f.notes), n, len(f.x.lookups))
	}
	sameItems(t, f, before, "次の日")
	// a person who has seen the list raises the limit for one run
	res = f.rescan(func(ro *RescanOptions) { ro.MaxGone = 3 })
	if !res.Held || res.Removed != 0 {
		t.Errorf("足りない --max-gone で消した: %+v", res)
	}
	res = f.rescan(func(ro *RescanOptions) { ro.MaxGone = 4 })
	if res.Held || res.Removed != 4 || res.Phase != "" {
		t.Errorf("%+v", res)
	}
	for n := 1; n <= 4; n++ {
		if strings.Contains(f.read(n), "作り物の投稿") {
			t.Errorf("投稿 %d の本文が残っている", n)
		}
	}
}

func TestRescanLimitIsAShareOfTheItemsWithAFloorAndACeiling(t *testing.T) {
	for _, c := range []struct{ items, want int }{{5, 3}, {20, 3}, {40, 4}, {200, 20}, {2000, 50}, {100000, 50}} {
		r := &rescanner{o: &RescanOptions{}, rs: &RescanState{Eligible: c.items}}
		if got := r.limit(); got != c.want {
			t.Errorf("%d 件: %d のはずが %d", c.items, c.want, got)
		}
	}
	if r := (&rescanner{o: &RescanOptions{MaxGone: 7}, rs: &RescanState{Eligible: 5}}); r.limit() != 7 {
		t.Error("--max-gone が効かない")
	}
}

func TestRescanDryRunReadsButWritesNoItemAndTheRealRunUsesWhatItLearned(t *testing.T) {
	f := rescanFixture(t, 6)
	f.dropFromBookmarks(2, 3)
	f.x.gone[postID(2)] = "Not Found Error"
	before := snapshotItems(t, f)
	res := f.rescan(func(ro *RescanOptions) { ro.DryRun = true })
	if res.Removed != 0 || res.Marked != 0 || res.Phase != phaseReady || len(res.Plan) != 2 {
		t.Fatalf("%+v", res)
	}
	sameItems(t, f, before, "dry-run")
	if !strings.Contains(strings.Join(res.Plan, "\n"), "消す: 資料") || !strings.Contains(strings.Join(res.Plan, "\n"), "印だけ") {
		t.Errorf("%v", res.Plan)
	}
	n := len(f.x.lookups)
	res = f.rescan(nil)
	if res.Removed != 1 || res.Marked != 1 || len(f.x.lookups) != n {
		t.Errorf("%+v lookups %d→%d", res, n, len(f.x.lookups))
	}
}

func TestRescanGoesOnTheNextDayWhenTheBudgetRunsOut(t *testing.T) {
	f := rescanFixture(t, 40)
	_ = os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("rescan_budget: 150\n"), 0o644)
	f.dropFromBookmarks(5)
	f.x.gone[postID(5)] = "Not Found Error"
	var res *RescanResult
	for day := 0; day < 6; day++ {
		res = f.rescan(nil)
		if res.Removed > 0 || (res.Phase == "" && res.Stopped == "") {
			break
		}
		if res.Stopped != StopBudget {
			t.Fatalf("day %d: %+v\n%s", day, res, f.out.String())
		}
		if day == 0 && strings.Contains(f.read(5), "作り物の投稿 5") == false {
			t.Fatal("終わる前に消した")
		}
		f.now = f.now.Add(24 * time.Hour)
	}
	if res.Removed != 1 {
		t.Fatalf("最後まで進まなかった: %+v", res)
	}
	if strings.Contains(f.read(5), "作り物の投稿 5") {
		t.Error("消えていない")
	}
}

func TestRescanIsMonthlyAndForceStartsOne(t *testing.T) {
	f := rescanFixture(t, 3)
	if res := f.rescan(nil); res.NotDue || res.Phase != "" {
		t.Fatalf("%+v", res)
	}
	n := len(f.x.lookups)
	f.now = f.now.Add(7 * 24 * time.Hour)
	if res := f.rescan(nil); !res.NotDue || res.Next.IsZero() || len(f.x.lookups) != n {
		t.Errorf("1 週間後にもう始めた: %+v", res)
	}
	if res := f.rescan(func(ro *RescanOptions) { ro.Force = true }); res.NotDue {
		t.Errorf("--force が効かない: %+v", res)
	}
	f.now = f.now.Add(30 * 24 * time.Hour)
	if res := f.rescan(nil); res.NotDue {
		t.Errorf("4 週間たったのに始めない: %+v", res)
	}
}

func TestRescanDoesNotUseWhatItLearnedLongAgo(t *testing.T) {
	f := rescanFixture(t, 6)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Not Found Error"
	f.rescan(func(ro *RescanOptions) { ro.DryRun = true }) // ready, with post 2 gone
	f.x.gone = map[string]string{}                         // it is there again
	f.x.mu.Lock()
	f.x.posts = append([]int{2}, f.x.posts...)
	f.x.pageTok = map[string]bool{}
	f.x.mu.Unlock()
	f.now = f.now.Add(20 * 24 * time.Hour)
	res := f.rescan(nil)
	if res.Removed != 0 || strings.Contains(f.read(2), "state: unavailable") {
		t.Errorf("古い答えで消した: %+v", res)
	}
}

func TestRescanLeavesAnUnavailableItemAloneAndNeedsALogin(t *testing.T) {
	f := rescanFixture(t, 4)
	f.dropFromBookmarks(1)
	f.x.gone[postID(1)] = "Not Found Error"
	f.rescan(nil)
	first := f.read(1)
	f.now = f.now.Add(60 * 24 * time.Hour)
	n := len(f.x.lookups)
	f.rescan(nil)
	if f.read(1) != first || len(f.x.lookups) != n {
		t.Error("消し終えた資料をまた見た")
	}
	// a lost login: nothing is asked
	st := f.state2()
	st.LoginRequired = true
	_ = saveState(f.state, f.root, st)
	f.now = f.now.Add(60 * 24 * time.Hour)
	if res := f.rescan(nil); res.Stopped != StopLoginRequired || len(f.x.lookups) != n {
		t.Errorf("%+v", res)
	}
}

func TestRescanRefusesWithoutALoginAndWaitsForTheLock(t *testing.T) {
	f := newFixture(t, 2)
	if _, err := Rescan(context.Background(), RescanOptions{Options: f.opts()}); err == nil || !strings.Contains(err.Error(), "ログイン") {
		t.Errorf("%v", err)
	}
	f.login()
	unlock, _ := lockForTest(f)
	defer unlock()
	res, err := Rescan(context.Background(), RescanOptions{Options: f.opts()})
	if err != nil || !res.Locked {
		t.Errorf("%+v %v", res, err)
	}
}

func TestRescanCountsItsResourcesInItsOwnBudget(t *testing.T) {
	f := rescanFixture(t, 6)
	st0 := f.state2()
	before := st0.Used()
	f.dropFromBookmarks(2)
	f.rescan(nil)
	st := f.state2()
	if st.Used() != before {
		t.Errorf("見回りが同期の日の予算を使った: %d → %d", before, st.Used())
	}
	if len(st.RescanKeys) == 0 {
		t.Error("見回りの resource を数えていない")
	}
}

func lockForTest(f *fixture) (func(), bool) {
	unlock, ok, err := ingest.TryLock(f.cache)
	if err != nil || !ok {
		f.t.Fatal("ロックを取れない")
	}
	return unlock, ok
}

func TestRescanDoesNotCallEverythingUnbookmarkedWhenNoBookmarkCameBack(t *testing.T) {
	f := rescanFixture(t, 5)
	f.dropFromBookmarks(1, 2, 3, 4, 5) // the list is empty (an outage, or everything was removed)
	res := f.rescan(nil)
	if res.Marked != 0 || res.Removed != 0 || len(res.Warnings) == 0 {
		t.Fatalf("%+v", res)
	}
	for n := 1; n <= 5; n++ {
		if strings.Contains(f.read(n), "state: removed") {
			t.Errorf("投稿 %d に外した印が付いた", n)
		}
	}
}

func TestRescanDoesNotMarkAnItemThatWasMadeAfterItBegan(t *testing.T) {
	f := rescanFixture(t, 160)
	_ = os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("rescan_budget: 150\n"), 0o644)
	if res := f.rescan(nil); res.Stopped != StopBudget || res.Phase != phaseWalk {
		t.Fatalf("1 日目は途中で止まるはず: %+v", res)
	}
	// the day after: a new bookmark, taken in by the sync while the rescan is going on
	f.now = f.now.Add(24 * time.Hour)
	f.x.addNewest(1)
	if r := f.sync(nil); r.Created != 1 {
		t.Fatalf("%+v", r)
	}
	for day := 0; day < 5; day++ {
		if res := f.rescan(nil); res.Phase == "" {
			break
		}
		f.now = f.now.Add(24 * time.Hour)
	}
	if st := f.state2(); st.Rescan != nil || st.LastRescan == "" {
		t.Fatalf("見回りが終わっていない: %+v", st.Rescan)
	}
	if got := f.read(161); !strings.Contains(got, "state: active") {
		t.Errorf("見回りの途中で取り込んだ資料に、外した印が付いた:\n%s", got)
	}
}

func TestAWalkThatTakesMoreThanTwoWeeksIsNotThrownAway(t *testing.T) {
	f := rescanFixture(t, 160)
	_ = os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("rescan_budget: 150\n"), 0o644)
	f.rescan(nil)
	started := f.state2().Rescan.Started
	f.now = f.now.Add(20 * 24 * time.Hour)
	f.rescan(nil)
	if st := f.state2(); st.Rescan != nil && st.Rescan.Started != started {
		t.Errorf("途中の見回りを捨てて最初からやり直した: %s → %s", started, st.Rescan.Started)
	}
}

func TestAHeldRescanWaitsForAPersonAndAnOldAnswerIsNotUsed(t *testing.T) {
	f := rescanFixture(t, 10)
	f.dropFromBookmarks(1, 2, 3, 4)
	for n := 1; n <= 4; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	if res := f.rescan(nil); !res.Held {
		t.Fatalf("%+v", res)
	}
	before := snapshotItems(t, f)
	f.now = f.now.Add(20 * 24 * time.Hour)
	n := len(f.x.lookups)
	res := f.rescan(func(ro *RescanOptions) { ro.MaxGone = 10 })
	if !res.Held || res.Removed != 0 || len(f.x.lookups) != n || len(f.notes) != 1 {
		t.Fatalf("古い答えで消した・聞き直した・また知らせた: %+v lookups %d→%d notes %d", res, n, len(f.x.lookups), len(f.notes))
	}
	sameItems(t, f, before, "古い答え")
	if st := f.state2(); st.Rescan == nil || st.Rescan.Phase != phaseHeld {
		t.Errorf("止めた見回りが捨てられた: %+v", st.Rescan)
	}
	// --force asks again from the start
	f.x.gone = map[string]string{}
	res = f.rescan(func(ro *RescanOptions) { ro.Force = true })
	if res.Held || res.Removed != 0 {
		t.Errorf("%+v", res)
	}
}

func TestRescanTakesTheConflictCopiesOfAGonePostToo(t *testing.T) {
	f := rescanFixture(t, 6)
	src, _ := os.ReadFile(f.itemOf(2).Path)
	_ = os.MkdirAll(filepath.Join(f.root, "conflicts"), 0o755)
	cp := filepath.Join(f.root, "conflicts", "copy.md")
	_ = os.WriteFile(cp, src, 0o644)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Not Found Error"
	res := f.rescan(func(ro *RescanOptions) { ro.DryRun = true })
	if !strings.Contains(strings.Join(res.Plan, "\n"), "衝突コピー") {
		t.Errorf("dry-run の一覧に衝突コピーが無い: %v", res.Plan)
	}
	if b, _ := os.ReadFile(cp); string(b) != string(src) {
		t.Fatal("dry-run で衝突コピーを変えた")
	}
	res = f.rescan(nil)
	if res.Removed != 2 || res.Copies != 1 {
		t.Fatalf("%+v", res)
	}
	if b, _ := os.ReadFile(cp); strings.Contains(string(b), "作り物の投稿 2") {
		t.Error("衝突コピーに本文が残っている")
	}
}

func TestTheWarningAboutFilesThatCannotBeReadComesOnce(t *testing.T) {
	f := rescanFixture(t, 4)
	broken := filepath.Join(f.root, "items", "2026", "broken.md")
	_ = os.MkdirAll(filepath.Dir(broken), 0o755)
	_ = os.WriteFile(broken, []byte("---\n: : :\n"), 0o644)
	res := f.rescan(nil)
	n := 0
	for _, w := range res.Warnings {
		if strings.Contains(w, "読めないファイル") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("警告が %d 回: %v", n, res.Warnings)
	}
}

// A post asked about by id is not the user's own: it costs five of the rescan's budget.
func TestALookupCostsFivePerPostOfTheRescansBudget(t *testing.T) {
	f := rescanFixture(t, 40)
	_ = os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("rescan_budget: 150\n"), 0o644)
	f.dropFromBookmarks(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	f.rescan(nil) // the 30 left in the bookmarks cost 30; the 10 that are not are asked about
	if st := f.state2(); st.Rescan != nil && st.Rescan.Phase != phaseWalk {
		if got := len(f.x.lookups); got != 1 {
			t.Fatalf("lookup %d 回", got)
		}
	}
	n := 0
	for _, ids := range f.x.lookups {
		n += len(ids)
	}
	if n != 10 {
		t.Fatalf("聞いた投稿 %d 件", n)
	}
	if got := len(f.state2().RescanKeys); got != 30+10*lookupCost {
		t.Errorf("数えた resource %d(30 + 10 × %d のはず)", got, lookupCost)
	}
}

func TestALookupNeverAsksForMoreThanTheBudgetAllows(t *testing.T) {
	f := rescanFixture(t, 40)
	_ = os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("rescan_budget: 150\n"), 0o644)
	f.dropFromBookmarks(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30)
	res := f.rescan(nil) // 10 walked, 30 to ask about = 150: the budget is 150 so it asks about 24 at most the first day
	if len(f.state2().RescanKeys) > 150 {
		t.Fatalf("予算を超えた: %d %+v", len(f.state2().RescanKeys), res)
	}
	if res.Stopped != StopBudget {
		t.Errorf("途中で止まるはず: %+v", res)
	}
}

func TestAnItemWhosePostIDIsNotDigitsDoesNotStopTheRescan(t *testing.T) {
	f := rescanFixture(t, 5)
	p := f.itemOf(1).Path
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, []byte(strings.Replace(string(b), "id: \""+postID(1)+"\"", "id: abc", 1)), 0o644)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Not Found Error"
	res := f.rescan(nil)
	if res.Stopped != "" || res.Removed != 1 || len(res.Warnings) == 0 {
		t.Fatalf("%+v\n%s", res, f.out.String())
	}
	if st := f.state2(); st.LastRescan == "" {
		t.Error("見回りが終わらなかった")
	}
}

func TestALongBookmarkListDoesNotMakeAnythingRemoved(t *testing.T) {
	old := bookmarkReach
	bookmarkReach = 5
	defer func() { bookmarkReach = old }()
	f := rescanFixture(t, 8)
	f.dropFromBookmarks(1, 2) // still bookmarked in fact, but beyond what X gave
	res := f.rescan(nil)
	if res.Marked != 0 || len(res.Warnings) == 0 || strings.Contains(f.read(1), "state: removed") {
		t.Fatalf("外した印を付けた: %+v", res)
	}
}

func TestACopyInConflictsCountsTowardsTheLimit(t *testing.T) {
	f := rescanFixture(t, 10)
	for n := 1; n <= 3; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	f.dropFromBookmarks(1, 2, 3)
	res := f.rescan(func(ro *RescanOptions) { ro.MaxGone = 2 })
	if !res.Held || res.Removed != 0 {
		t.Fatalf("上限を超えたのに消した: %+v", res)
	}
}

func TestNothingDueIsNotAnErrorEvenWhenTheLoginHasExpired(t *testing.T) {
	f := rescanFixture(t, 3)
	f.rescan(nil) // a rescan is done: the next is a month away
	st := f.state2()
	st.LoginRequired = true
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	if res := f.rescan(nil); !res.NotDue || res.Stopped != "" {
		t.Errorf("次の見回りはまだなのに、ログインの切れを返した: %+v", res)
	}
}

func TestAHeldRescanTellsOnlyTheFirstTimeThatItIsHeld(t *testing.T) {
	f := rescanFixture(t, 10)
	f.dropFromBookmarks(1, 2, 3, 4)
	for n := 1; n <= 4; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	if res := f.rescan(nil); !res.Held || res.HeldAgain {
		t.Fatalf("%+v", res)
	}
	f.now = f.now.Add(24 * time.Hour)
	if res := f.rescan(nil); !res.Held || !res.HeldAgain {
		t.Fatalf("2 回目: %+v", res)
	}
}

func TestForceWithDryRunIsRefusedAndKeepsWhatWasStored(t *testing.T) {
	f := rescanFixture(t, 10)
	f.dropFromBookmarks(1, 2, 3, 4)
	for n := 1; n <= 4; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	if res := f.rescan(nil); !res.Held {
		t.Fatalf("%+v", res)
	}
	before := f.state2().Rescan
	_, err := Rescan(context.Background(), RescanOptions{Options: func() Options { o := f.opts(); o.DryRun = true; return o }(), Force: true})
	if err == nil {
		t.Fatal("--force と --dry-run が通った")
	}
	if after := f.state2().Rescan; after == nil || after.Phase != phaseHeld || len(after.Gone) != len(before.Gone) {
		t.Errorf("止めた見回りが変わった: %+v", after)
	}
}

func TestAnExpiredLoginDoesNotStopTheFinishOfWhatIsKnown(t *testing.T) {
	f := rescanFixture(t, 10)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Not Found Error"
	f.rescan(func(ro *RescanOptions) { ro.DryRun = true }) // asked: the answers are kept, ready to be applied
	st := f.state2()
	st.LoginRequired = true
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	if res := f.rescan(nil); res.Stopped != "" || res.Removed != 1 {
		t.Errorf("ログインが切れていても、聞き終えた答えは使えるはず: %+v", res)
	}
}

// A big library takes more than 14 days of lookups at the budget of a day: that is not stale, as long as each day goes on.
func TestARescanOfABigLibraryThatTakesMoreThanTwoWeeksOfLookupsStillFinishes(t *testing.T) {
	f := rescanFixture(t, 330)
	_ = os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("rescan_budget: 150\n"), 0o644)
	var drop []int
	for n := 11; n <= 330; n++ { // 320 posts to ask about, 30 a day: 11 days of them... and the walk's days before
		drop = append(drop, n)
	}
	f.dropFromBookmarks(drop...)
	f.rescan(nil)
	started := f.state2().Rescan.Started
	for day := 0; day < 40; day++ {
		f.now = f.now.Add(24 * time.Hour)
		f.rescan(nil)
		if st := f.state2(); st.Rescan == nil {
			break
		} else if st.Rescan.Started != started {
			t.Fatalf("day %d: 見回りを最初からやり直した", day)
		}
	}
	if f.state2().LastRescan == "" {
		t.Fatal("終わらなかった")
	}
	seen := map[string]int{}
	for _, ids := range f.x.lookups {
		for _, id := range ids {
			seen[id]++
		}
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("投稿 %s を %d 回聞いた", id, n)
		}
	}
}
