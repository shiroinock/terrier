package xsync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/xgone"
)

// A post that X says may not be read ("Authorization Error") is not taken away: it gets a mark, and everything stays.
func TestRescanOnlyMarksAPostThatXSaysIsNotReadableAndKeepsEverything(t *testing.T) {
	f := rescanFixture(t, 6)
	f.addMemo(2, "自分のメモ")
	f.withSummary(2, true)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Authorization Error"
	before := f.read(2)
	res := f.rescan(nil)
	if res.Removed != 0 || res.Gone != 0 || res.Unreadable != 1 || res.Flagged != 1 || res.FlaggedTotal != 1 || res.Held || res.Stopped != "" || res.Phase != "" {
		t.Fatalf("%+v\n%s", res, f.out.String())
	}
	got := f.read(2)
	for _, kept := range []string{"作り物の投稿 2", "引用された投稿", "自分のメモ", "自分の言葉の要約", "https://x.com/someone2/status/" + postID(2), "state: unreadable"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q が無い:\n%s", kept, got)
		}
	}
	if strings.Contains(got, "state: unavailable") {
		t.Error("消えたことにした")
	}
	// only the mark changed
	if strings.Replace(got, "state: unreadable", "state: active", 1) == before {
		t.Log("(日時の欄も変わる)")
	}
	if it := f.itemOf(2); it.State != xgone.StateUnreadable {
		t.Errorf("state = %q", it.State)
	}
	list, bad, err := ListUnreadable(f.root)
	if err != nil || bad != 0 || len(list) != 1 || list[0].PostID != postID(2) || list[0].URL == "" {
		t.Errorf("一覧: %+v %d %v", list, bad, err)
	}
}

func TestRescanDryRunTellsWhatIsRemovedAndWhatIsOnlyMarkedApart(t *testing.T) {
	f := rescanFixture(t, 6)
	f.dropFromBookmarks(1, 2)
	f.x.gone[postID(1)] = "Not Found Error"
	f.x.gone[postID(2)] = "Authorization Error"
	before := snapshotItems(t, f)
	res := f.rescan(func(ro *RescanOptions) { ro.DryRun = true })
	sameItems(t, f, before, "--dry-run")
	var rm, mark int
	for _, l := range res.Plan {
		switch {
		case strings.HasPrefix(l, "消す: 資料") && strings.Contains(l, postID(1)):
			rm++
		case strings.HasPrefix(l, "読めない印: 資料") && strings.Contains(l, postID(2)):
			mark++
		}
	}
	if rm != 1 || mark != 1 || len(res.Plan) != 2 || res.Gone != 1 || res.Unreadable != 1 || res.FlaggedTotal != 1 {
		t.Errorf("%+v", res)
	}
}

// The marks are not counted towards the limit of posts that may be removed at once.
func TestMarksOfPostsThatAreNotReadableDoNotCountTowardsTheLimit(t *testing.T) {
	f := rescanFixture(t, 8) // the limit is 3
	f.dropFromBookmarks(1, 2, 3, 4, 5, 6, 7)
	for n := 1; n <= 3; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	for n := 4; n <= 7; n++ {
		f.x.gone[postID(n)] = "Authorization Error"
	}
	res := f.rescan(nil)
	if res.Held || res.Removed != 3 || res.Flagged != 4 || res.FlaggedTotal != 4 {
		t.Fatalf("%+v\n%s", res, f.out.String())
	}
	for n := 4; n <= 7; n++ {
		if g := f.read(n); !strings.Contains(g, "state: unreadable") || !strings.Contains(g, "作り物の投稿 ") {
			t.Errorf("投稿 %d: %s", n, g)
		}
	}
}

// Only the posts that are not found count: four of them are over the limit, and then nothing at all is done (the marks wait too).
func TestTooManyNotFoundHoldsEvenWhenSomeOthersAreOnlyMarked(t *testing.T) {
	f := rescanFixture(t, 8)
	f.dropFromBookmarks(1, 2, 3, 4, 5)
	for n := 1; n <= 4; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	f.x.gone[postID(5)] = "Authorization Error"
	before := snapshotItems(t, f)
	res := f.rescan(nil)
	if !res.Held || res.Removed != 0 || res.Flagged != 0 {
		t.Fatalf("%+v", res)
	}
	sameItems(t, f, before, "止めた")
}

func TestAMarkGoesWhenThePostCanBeReadAgain(t *testing.T) {
	for name, back := range map[string]bool{"in the bookmarks again": true, "only asked for by id": false} {
		t.Run(name, func(t *testing.T) {
			f := rescanFixture(t, 5)
			f.dropFromBookmarks(2)
			f.x.gone[postID(2)] = "Authorization Error"
			if res := f.rescan(nil); res.Flagged != 1 {
				t.Fatalf("%+v", res)
			}
			f.now = f.now.Add(40 * 24 * time.Hour)
			delete(f.x.gone, postID(2)) // it can be read again
			if back {
				f.x.mu.Lock()
				f.x.posts = append([]int{2}, f.x.posts...)
				f.x.pageTok = map[string]bool{}
				f.x.mu.Unlock()
			}
			res := f.rescan(nil)
			if res.Marked < 1 || res.FlaggedTotal != 0 {
				t.Fatalf("%+v", res)
			}
			got := f.read(2)
			if strings.Contains(got, "state: unreadable") || !strings.Contains(got, "作り物の投稿 2") {
				t.Errorf("印が外れていない:\n%s", got)
			}
		})
	}
}

func TestAMarkStaysWhenXDoesNotSayAnything(t *testing.T) {
	f := rescanFixture(t, 5)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Authorization Error"
	f.rescan(nil)
	f.now = f.now.Add(40 * 24 * time.Hour)
	f.x.hidden[postID(2)] = true // the answer does not mention it
	delete(f.x.gone, postID(2))
	res := f.rescan(nil)
	if res.Marked != 0 || res.FlaggedTotal != 1 || !strings.Contains(f.read(2), "state: unreadable") {
		t.Errorf("%+v", res)
	}
}

// A post that was only marked and is now not found is removed as usual, and the body goes.
func TestAMarkedPostThatIsNotFoundLaterIsRemoved(t *testing.T) {
	f := rescanFixture(t, 5)
	f.addMemo(2, "自分のメモ")
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Authorization Error"
	f.rescan(nil)
	f.now = f.now.Add(40 * 24 * time.Hour)
	f.x.gone[postID(2)] = "Not Found Error"
	res := f.rescan(nil)
	if res.Removed != 1 || res.FlaggedTotal != 0 {
		t.Fatalf("%+v", res)
	}
	got := f.read(2)
	if strings.Contains(got, "作り物の投稿 2") || !strings.Contains(got, "state: unavailable") || !strings.Contains(got, "自分のメモ") {
		t.Errorf("%s", got)
	}
}

// A person chooses, one post at a time: purge takes a marked post out as it does any other.
func TestAMarkedPostCanBePurgedByThePerson(t *testing.T) {
	f := rescanFixture(t, 5)
	f.dropFromBookmarks(2, 3)
	f.x.gone[postID(2)] = "Authorization Error"
	f.x.gone[postID(3)] = "Authorization Error"
	f.rescan(nil)
	res, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(2) })
	if err != nil || !res.Done || len(res.Items) != 1 || !res.Items[0].Changed {
		t.Fatalf("%+v %v", res, err)
	}
	if got := f.read(2); strings.Contains(got, "作り物の投稿 2") || !strings.Contains(got, "state: unavailable") {
		t.Errorf("%s", got)
	}
	if !strings.Contains(f.read(3), "作り物の投稿 3") || !strings.Contains(f.read(3), "state: unreadable") {
		t.Error("選ばなかった投稿が変わった")
	}
	list, _, _ := ListUnreadable(f.root)
	if len(list) != 1 || list[0].PostID != postID(3) {
		t.Errorf("%+v", list)
	}
}

// Marks are looked at in the next rescan too, so an item that carries one is asked about again.
func TestAMarkedPostIsAskedAboutAgainByTheNextRescan(t *testing.T) {
	f := rescanFixture(t, 4)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Authorization Error"
	f.rescan(nil)
	f.now = f.now.Add(40 * 24 * time.Hour)
	f.x.lookups = nil
	f.rescan(nil)
	asked := false
	for _, l := range f.x.lookups {
		for _, id := range l {
			asked = asked || id == postID(2)
		}
	}
	if !asked {
		t.Error("印の付いた投稿をまた聞かなかった")
	}
}

// A held rescan goes on only when the person says so: purging one of the posts by hand does not.
func TestAHeldRescanDoesNotGoOnBecauseThePersonPurgedOneOfThePosts(t *testing.T) {
	f := rescanFixture(t, 8) // the limit is 3
	f.dropFromBookmarks(1, 2, 3, 4, 5)
	for n := 1; n <= 4; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	f.x.gone[postID(5)] = "Authorization Error"
	res := f.rescan(nil)
	if !res.Held || res.Removed != 0 || res.Flagged != 0 || res.FlaggedTotal != 0 { // the mark is not there either: it is not counted
		t.Fatalf("%+v", res)
	}
	if r, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(1) }); err != nil || !r.Done {
		t.Fatalf("%+v %v", r, err)
	}
	f.now = f.now.Add(24 * time.Hour)
	res = f.rescan(nil)
	if !res.Held || !res.HeldAgain || res.Removed != 0 {
		t.Fatalf("人が 1 件消しただけで、残りが消えた: %+v", res)
	}
	for n := 2; n <= 4; n++ {
		if !strings.Contains(f.read(n), "作り物の投稿 ") {
			t.Errorf("投稿 %d の本文が消えた", n)
		}
	}
	res = f.rescan(func(ro *RescanOptions) { ro.MaxGone = 3 })
	if res.Held || res.Removed != 3 || res.Flagged != 1 {
		t.Fatalf("--max-gone を付けても進まない: %+v", res)
	}
}

// The copies in conflicts/ carry the mark too, so that it is not lost when a person takes the copy's version.
func TestTheConflictCopyOfAPostThatIsNotReadableGetsTheMarkAndLosesItWithTheOriginal(t *testing.T) {
	f := rescanFixture(t, 5)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Authorization Error"
	main := f.itemOf(2)
	b, _ := os.ReadFile(main.Path)
	dir := filepath.Join(f.root, "conflicts")
	_ = os.MkdirAll(dir, 0o755)
	cp := filepath.Join(dir, "copy-"+filepath.Base(main.Path))
	if err := os.WriteFile(cp, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := f.rescan(nil); res.Flagged != 1 {
		t.Fatalf("%+v", res)
	}
	got, _ := os.ReadFile(cp)
	if !strings.Contains(string(got), "state: unreadable") || !strings.Contains(string(got), "作り物の投稿 2") {
		t.Errorf("コピーに印が無い・本文が変わった:\n%s", got)
	}
	f.now = f.now.Add(40 * 24 * time.Hour)
	delete(f.x.gone, postID(2))
	f.rescan(nil)
	if got, _ = os.ReadFile(cp); strings.Contains(string(got), "state: unreadable") {
		t.Errorf("コピーの印が外れていない:\n%s", got)
	}
}

// A copy that turns up in conflicts/ after the item itself was cleared is asked about too.
func TestACopyThatComesAfterTheItemWasClearedIsStillTakenOut(t *testing.T) {
	f := rescanFixture(t, 5)
	f.dropFromBookmarks(2)
	f.x.gone[postID(2)] = "Not Found Error"
	main := f.itemOf(2)
	old, _ := os.ReadFile(main.Path)
	if res := f.rescan(nil); res.Removed != 1 {
		t.Fatalf("%+v", res)
	}
	_ = os.MkdirAll(filepath.Join(f.root, "conflicts"), 0o755)
	cp := filepath.Join(f.root, "conflicts", "late-"+filepath.Base(main.Path))
	if err := os.WriteFile(cp, old, 0o644); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(40 * 24 * time.Hour)
	res := f.rescan(nil)
	if res.Copies != 1 {
		t.Fatalf("%+v", res)
	}
	if got, _ := os.ReadFile(cp); strings.Contains(string(got), "作り物の投稿 2") {
		t.Errorf("あとから来たコピーの本文が残っている:\n%s", got)
	}
}

func TestADryRunOfAHeldRescanSaysThatTheRealRunStaysHeldWithoutMaxGone(t *testing.T) {
	f := rescanFixture(t, 8)
	f.dropFromBookmarks(1, 2, 3, 4)
	for n := 1; n <= 4; n++ {
		f.x.gone[postID(n)] = "Not Found Error"
	}
	if res := f.rescan(nil); !res.Held {
		t.Fatalf("%+v", res)
	}
	if r, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(1) }); err != nil || !r.Done {
		t.Fatal(err)
	}
	res := f.rescan(func(ro *RescanOptions) { ro.DryRun = true })
	said := false
	for _, w := range res.Warnings {
		said = said || strings.Contains(w, "--max-gone 3")
	}
	if !said {
		t.Errorf("%+v", res.Warnings)
	}
}
