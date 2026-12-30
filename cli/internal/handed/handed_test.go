package handed

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	kept  = "01jfa2n4w8k3m5q7r9s1000001"
	gone  = "01jfa2n4w8k3m5q7r9s1000002"
	other = "01jfa2n4w8k3m5q7r9s1000003"
	wiped = "01jfa2n4w8k3m5q7r9s1000004"
	away  = "01jfa2n4w8k3m5q7r9s1000005"
	out   = "01jfa2n4w8k3m5q7r9s1000006"
	plain = "01jfa2n4w8k3m5q7r9s1000007"
)

var now = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func put(t *testing.T, p, text string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func there(p string) bool { _, err := os.Stat(p); return err == nil }

func post(id, x string) string {
	return "---\nid: " + id + "\ntype: clip\ntitle: 見本\nurl: https://x.com/mihon/status/1\n" + x + "---\n## 本文\n\n作り物\n"
}

const active = "x:\n  source: api\n  state: active\n"

// hand は、アプリが置く形の写しを作る
func hand(t *testing.T, dir, root, id string, at time.Time) {
	t.Helper()
	put(t, filepath.Join(dir, id, "root"), root, at)
	put(t, filepath.Join(dir, id, "item.md"), post(id, active), at)
}

func TestACopyLivesForAWeek(t *testing.T) {
	dir := t.TempDir()
	hand(t, dir, "/x", kept, now.Add(-Life+time.Minute))
	hand(t, dir, "/x", gone, now.Add(-Life))
	put(t, filepath.Join(dir, ".old.tmp", "item.md"), "x", now)
	put(t, filepath.Join(dir, ".new.tmp", "item.md"), "x", now)
	put(t, filepath.Join(dir, "人のファイル"), "x", now.Add(-90*24*time.Hour))
	_ = os.Chtimes(filepath.Join(dir, ".old.tmp"), now.Add(-2*time.Hour), now.Add(-2*time.Hour))
	_ = os.Chtimes(filepath.Join(dir, ".new.tmp"), now, now)
	if _, _, ok := Find(dir, gone, now); ok {
		t.Error("7日たった写しを、まだ読める")
	}
	if err := Expire(dir, now); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{kept: true, gone: false, ".old.tmp": false, ".new.tmp": true, "人のファイル": true} {
		if there(filepath.Join(dir, name)) != want {
			t.Errorf("%s: 残る=%v のはず", name, want)
		}
	}
	if _, _, ok := Find(dir, "../"+kept, now); ok {
		t.Error("ID でない値で、外を見た")
	}
	if err := Expire(filepath.Join(dir, "none"), now); err != nil {
		t.Errorf("まだ何も渡していないとき: %v", err)
	}
}

func TestSweepFollowsTheLibrary(t *testing.T) {
	dir, root, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
	for _, id := range []string{kept, gone, wiped, away, out} {
		hand(t, dir, root, id, now)
	}
	hand(t, dir, elsewhere, other, now)
	// 投稿の中身を取っていない資料(x の欄が無い)。人が直しただけでは消さない
	hand(t, dir, root, plain, now)
	put(t, filepath.Join(dir, plain, "item.md"), post(plain, ""), now)
	put(t, filepath.Join(root, "items/clip/2026/12", plain+"-見本.md"), post(plain, "status: archived\n"), now)
	items := filepath.Join(root, "items/clip/2026/12")
	put(t, filepath.Join(items, kept+"-見本.md"), post(kept, "status: archived\n"+active), now) // 人が直しただけ
	put(t, filepath.Join(items, wiped+"-見本.md"), post(wiped, ""), now)                        // purge --all
	put(t, filepath.Join(items, out+"-見本.md"), post(out, "x:\n  state: unavailable\n"), now)  // rescan・purge
	put(t, filepath.Join(items, "."+away+"-見本.md.icloud"), "x", now)
	if err := Sweep(dir, root, now); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{kept: true, gone: false, other: true, wiped: false, away: true, out: false, plain: true} {
		if there(filepath.Join(dir, id)) != want {
			t.Errorf("%s: 残る=%v のはず", id, want)
		}
	}
	// 置き場が見えないだけのとき、資料が消えたことにしない
	if err := os.Rename(filepath.Join(root, "items"), filepath.Join(root, "x")); err != nil {
		t.Fatal(err)
	}
	if err := Sweep(dir, root, now); err == nil || !there(filepath.Join(dir, kept)) {
		t.Errorf("読めない置き場で消した: %v", err)
	}
}

// 古いと見たあとに、アプリが新しい写しに替えていたら、消さない
func TestACopyThatWasRenewedIsNotDeleted(t *testing.T) {
	dir := t.TempDir()
	hand(t, dir, "/x", kept, now)
	if err := removeOld(dir, kept, now); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := Find(dir, kept, now); !ok {
		t.Error("新しい写しを消した")
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("書きかけが残った: %v", left)
	}
	if err := removeOld(dir, gone, now); err != nil {
		t.Errorf("もう無いとき: %v", err)
	}
}
