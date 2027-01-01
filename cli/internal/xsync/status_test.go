package xsync

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shiroinock/terrier/cli/internal/xseen"
)

func TestSyncStatusWhenSeenIsDirectory(t *testing.T) {
	f := newFixture(t, 1)
	f.login()

	// 製品側の構造体に項目が加わる前から、保存された JSON を検査する。
	type status struct {
		LastSuccess         string `json:"last_success"`
		ConsecutiveFailures int    `json:"consecutive_failures"`
		LastError           string `json:"last_error"`
	}
	read := func(path string, dst any) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	check := func(phase string, want status) {
		t.Helper()
		var local status
		read(statePath(f.state, f.root), &local)
		if local != want {
			t.Errorf("%s state: got %+v, want %+v", phase, local, want)
		}
		var manifest struct {
			X *status `json:"x"`
		}
		read(filepath.Join(f.root, "index", "manifest.json"), &manifest)
		if manifest.X == nil || *manifest.X != want {
			t.Errorf("%s manifest.x: got %+v, want %+v", phase, manifest.X, want)
		}
	}
	success := func(phase string) {
		t.Helper()
		r := f.sync(nil)
		if r.Locked || r.Disabled || r.Stopped != "" || r.Pages == 0 {
			t.Fatalf("%s: %+v", phase, r)
		}
		check(phase, status{LastSuccess: stamp(f.now)})
	}

	success("初回成功")
	first := stamp(f.now)
	// 権限に依存せず読み込みを失敗させ、復帰時には元の台帳を戻す。
	path := xseen.Path(f.root)
	backup := path + ".bak"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	for i, phase := range []string{"失敗1回目", "失敗2回目"} {
		f.now = f.now.Add(10 * time.Minute)
		if _, err := Sync(context.Background(), f.opts()); err == nil {
			t.Errorf("%s: x-seen.tsv がディレクトリなのにエラーが返らない", phase)
		}
		check(phase, status{LastSuccess: first, ConsecutiveFailures: i + 1, LastError: StopError})
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(10 * time.Minute)
	success("復帰")
}

func TestSyncHealthSkipsAndRecovery(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	f.sync(nil)
	first := stamp(f.now)
	f.now = f.now.Add(time.Hour)
	path := filepath.Join(f.root, "config", "x.yaml")
	if err := os.WriteFile(path, []byte("daily_budget: -1"), 0600); err != nil {
		t.Fatal(err)
	}
	o := f.opts()
	for _, dry := range []bool{false, true} {
		o.DryRun = dry
		if _, err := Sync(context.Background(), o); err == nil {
			t.Fatal("設定のエラーなし")
		}
		info, err := Status(o)
		if err == nil || info == nil || info.ConsecutiveFailures != 1 || info.LastFailure != "config_read" || info.LastSuccess != first {
			t.Fatalf("status: %+v %v", info, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r := f.sync(func(o *Options) { o.BackfillOnly = true })
	if r.Pages != 0 || f.state2().ConsecutiveFailures != 1 {
		t.Fatal("0ページで失敗が消えた")
	}
	f.sync(nil)
	if st := f.state2(); st.ConsecutiveFailures != 0 || st.LastFailure != "config_read" || st.LastSuccess != stamp(f.now) {
		t.Fatalf("復帰: %+v", st.Health)
	}
}

func TestFailureBeforeReadingSeen(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	f.sync(nil)
	st := f.state2()
	st.LoginRequired = true // 見回りがログイン切れを検出した
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	f.sync(nil)
	if st := f.state2(); st.ConsecutiveFailures != 1 || st.LastFailure != StopLoginRequired {
		t.Fatal(st.Health)
	}
	f.now = f.now.Add(24 * time.Hour)
	if err := os.WriteFile(filepath.Join(f.root, "config", "x.yaml"), []byte("daily_budget: -1"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(context.Background(), f.opts()); err == nil {
		t.Fatal("不正な設定で成功した")
	}
	b, err := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ X ManifestStatus }
	if err := json.Unmarshal(b, &m); err != nil || m.X.Used != 0 || m.X.Budget != 0 || m.X.ConsecutiveFailures != 2 || m.X.LastFailure != "config_read" {
		t.Fatalf("%+v %v", m.X, err)
	}
}

func TestStopAfterPostFailure(t *testing.T) {
	for _, reason := range []string{StopLoginRequired, StopCredits, StopRateLimited, StopError} {
		r := runner{res: &Result{Failed: 1, Stopped: reason}}
		if stop, last := r.outcome(); stop != reason || last != reason {
			t.Errorf("%s: %s %s", reason, stop, last)
		}
	}
}
