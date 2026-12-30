package xsync

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/handed"
)

// picture puts a made-up copy of a picture where the Mac app would keep it.
func picture(t *testing.T, dir, item string) string {
	t.Helper()
	p := filepath.Join(dir, item, "a.jpg")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func there(p string) bool { _, err := os.Stat(p); return err == nil }

func TestRescanTakesThePicturesOfAPostThatIsGoneOnly(t *testing.T) {
	f := rescanFixture(t, 6)
	dir := t.TempDir()
	gone, unreadable, kept := picture(t, dir, f.itemOf(2).ID), picture(t, dir, f.itemOf(3).ID), picture(t, dir, f.itemOf(4).ID)
	f.dropFromBookmarks(2, 3)
	f.x.gone[postID(2)] = "Not Found Error"
	f.x.gone[postID(3)] = "Authorization Error"
	dry := f.rescan(func(ro *RescanOptions) { ro.PicturesDir = dir; ro.DryRun = true })
	if !there(gone) {
		t.Fatalf("--dry-run が消した: %+v", dry)
	}
	res := f.rescan(func(ro *RescanOptions) { ro.PicturesDir = dir })
	if res.Removed != 1 || there(gone) {
		t.Errorf("消えた投稿の写しが残った: %+v\n%s", res, f.out.String())
	}
	// 前の回に中身を消した資料の写しが戻っていたら、次の見回りが消す
	gone = picture(t, dir, f.itemOf(2).ID)
	f.now = f.now.Add(40 * 24 * time.Hour)
	f.rescan(func(ro *RescanOptions) { ro.PicturesDir = dir })
	if there(gone) {
		t.Errorf("戻った写しが残った\n%s", f.out.String())
	}
	if !there(unreadable) || !there(kept) {
		t.Error("消してはいけない写しを消した")
	}
}

func TestPurgeTakesThePictures(t *testing.T) {
	f := rescanFixture(t, 3)
	dir := t.TempDir()
	one, other := picture(t, dir, f.itemOf(1).ID), picture(t, dir, f.itemOf(2).ID)
	left, elsewhere := picture(t, dir, f.itemOf(3).ID), picture(t, dir, "01jfa2n4w8k3m5q7r9s1t2v6xz")
	if err := os.Remove(f.itemOf(3).Path); err != nil { // the person deleted the item
		t.Fatal(err)
	}
	purge := func(id string, all, dry bool) *PurgeResult {
		res, err := f.purge(func(po *PurgeOptions) { po.PicturesDir = dir; po.PostID = id; po.All = all; po.DryRun = dry })
		if err != nil || (!dry && !res.Done) {
			t.Fatalf("%+v %v", res, err)
		}
		return res
	}
	purge(postID(1), false, true)
	if !there(one) {
		t.Fatal("--dry-run が消した")
	}
	purge(postID(1), false, false)
	if there(one) || !there(other) {
		t.Error("1 件の purge が消すのは、その資料の写しだけ")
	}
	// もう中身を消した資料でも、写しが戻っていれば消す
	one = picture(t, dir, f.itemOf(1).ID)
	if res := purge(postID(1), false, false); there(one) || res.Items[0].Changed || !res.Items[0].Pictures {
		t.Error("戻った写しが残った")
	}
	purge("", true, false)
	if there(other) || there(left) {
		t.Error("purge --all のあとに写しが残った(消した資料の写しも消す)")
	}
	if !there(elsewhere) {
		t.Error("別の置き場の写しを消した")
	}
}

func TestAPictureThatCannotBeDeletedLeavesTheItemForTheNextRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root は書けないフォルダからも消せる")
	}
	f := rescanFixture(t, 3)
	dir := t.TempDir()
	p := picture(t, dir, f.itemOf(1).ID)
	if err := os.Chmod(filepath.Dir(p), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(p), 0o700) })
	before := f.read(1)
	run := func() *PurgeResult {
		res, _ := f.purge(func(po *PurgeOptions) { po.PicturesDir = dir; po.PostID = postID(1) })
		return res
	}
	if res := run(); res.Done || f.read(1) != before {
		t.Errorf("写しが残ったのに済んだことにした: %+v", res)
	}
	_ = os.Chmod(filepath.Dir(p), 0o700)
	if res := run(); !res.Done || there(p) || f.read(1) == before {
		t.Errorf("やり直せない: %+v", res)
	}
}

func TestDropFolderStaysInItsFolder(t *testing.T) {
	dir := t.TempDir()
	p := picture(t, dir, "keep")
	for _, id := range []string{"", ".", "..", "../keep", "keep"} {
		if _, err := dropFolder(filepath.Join(dir, "images"), id); err != nil || !there(p) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := dropFolder(dir, ""); err != nil || !there(p) {
		t.Error("空の id でフォルダごと消した")
	}
}

// garenne に渡した写しも、投稿の中身と一緒に消す
func TestTheHandedCopiesGoToo(t *testing.T) {
	f := rescanFixture(t, 4)
	dir := handed.Dir(f.state)
	hand := func(i int) string {
		p := filepath.Join(dir, f.itemOf(i).ID, "item.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f.read(i)), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gone, purged, kept := hand(1), hand(2), hand(3)
	f.dropFromBookmarks(1)
	f.x.gone[postID(1)] = "Not Found Error"
	f.rescan(nil)
	if there(gone) || !there(purged) || !there(kept) {
		t.Errorf("rescan: 消えた投稿 %v・ほか %v %v\n%s", there(gone), there(purged), there(kept), f.out.String())
	}
	res, err := f.purge(func(po *PurgeOptions) { po.PostID = postID(2) })
	if err != nil || !res.Done || !res.Items[0].Pictures || there(purged) || !there(kept) {
		t.Errorf("purge: %+v %v", res, err)
	}
	if res, err = f.purge(func(po *PurgeOptions) { po.All = true }); err != nil || !res.Done || there(kept) {
		t.Errorf("purge --all: %+v %v", res, err)
	}
}
