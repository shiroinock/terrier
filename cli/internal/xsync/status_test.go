package xsync

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
		if err == nil || info == nil || info.failureCount() != 1 || info.LastFailure != "config_read" || info.LastSuccess != first {
			t.Fatalf("status: %+v %v", info, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r := f.sync(func(o *Options) { o.BackfillOnly = true })
	if r.Pages != 0 || f.state2().failureCount() != 1 {
		t.Fatal("0ページで失敗が消えた")
	}
	f.sync(nil)
	if st := f.state2(); st.ConsecutiveFailures == nil || st.failureCount() != 0 || st.LastFailure != "config_read" || st.LastSuccess != stamp(f.now) {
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
	if st := f.state2(); st.failureCount() != 1 || st.LastFailure != StopLoginRequired {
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
	if err := json.Unmarshal(b, &m); err != nil || m.X.Used != 0 || m.X.Budget != 0 || m.X.failureCount() != 2 || m.X.LastFailure != "config_read" {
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

func TestLegacyStatusBeforeFirstResult(t *testing.T) {
	f := newFixture(t, 2)
	f.login()
	f.sync(nil)
	st := f.state2()
	st.Health, st.LastTotal = Health{}, nil
	st.LastError = StopCredits
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	m := st.manifest(f.root, 300)
	if m.ConsecutiveFailures != nil || m.Total != 2 {
		t.Fatalf("旧版: %+v", m)
	}
	if err := os.Mkdir(filepath.Join(f.root, "config", "x.yaml"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(context.Background(), f.opts()); err == nil {
		t.Fatal("読み取り失敗が必要")
	}
	b, err := os.ReadFile(filepath.Join(f.root, "index", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var man struct{ X ManifestStatus }
	if err := json.Unmarshal(b, &man); err != nil || man.X.Total != 2 || man.X.failureCount() != 1 {
		t.Fatalf("%+v %v", man.X, err)
	}
}

func TestBudgetSkipWithPendingIndex(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	f.sync(nil)
	st := f.state2()
	st.IndexPending = true
	for i := 0; i < DefaultDailyBudget; i++ {
		st.Keys = append(st.Keys, strconv.Itoa(i))
	}
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.root, "index")
	if err := os.Rename(dir, dir+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	r := f.sync(nil)
	got := f.state2()
	if r.Stopped != StopBudget || r.Pages != 0 || !got.IndexPending || got.LastSuccess != st.LastSuccess || got.failureCount() != 0 || got.LastFailure != "" {
		t.Fatalf("%+v %+v", r, got.Health)
	}
}

func TestLegacyFailureSurvivesSuccess(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	st := f.state2()
	st.LastError, st.LastErrorAt = StopCredits, stamp(f.now)
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Hour)
	f.sync(nil)
	got := f.state2()
	if got.LastFailure != StopCredits || got.LastFailureAt != st.LastErrorAt || got.LastError != "" || got.LastSuccess != stamp(f.now) {
		t.Fatalf("%+v", got.Health)
	}
}

func TestRescanPersistsCurrentTotal(t *testing.T) {
	f := rescanFixture(t, 2)
	st := f.state2()
	st.LastTotal = new(1)
	if err := saveState(f.state, f.root, st); err != nil {
		t.Fatal(err)
	}
	f.rescan(nil)
	if got := f.state2(); got.LastTotal == nil || *got.LastTotal != 2 {
		t.Fatal("見回り後の手元の件数が古い")
	}
}

func TestOnlyManifestWritable(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	f.sync(nil)
	dir := filepath.Dir(statePath(f.state, f.root))
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	if probe, err := os.CreateTemp(dir, "probe"); err == nil {
		probe.Close()
		t.Skip("書き込み禁止でも書ける実行ユーザー")
	}
	for n := 1; n <= 2; n++ {
		f.now = f.now.Add(time.Minute)
		if _, err := Sync(context.Background(), f.opts()); err == nil {
			t.Fatal("保存に失敗しなかった")
		}
		info, err := Status(f.opts())
		if err != nil || info.failureCount() != n || info.LastFailure != "state_write" {
			t.Fatalf("%+v %v", info, err)
		}
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	f.sync(nil)
	if got := f.state2(); got.failureCount() != 0 || got.LastFailure != "state_write" || got.LastSuccess != stamp(f.now) {
		t.Fatal(got.Health)
	}
}

func TestUnwrittenSeenEntriesAreNotCounted(t *testing.T) {
	f := newFixture(t, 2)
	f.login()
	// 台帳を読み終えてから、保存する前に書き込めない状態にする。
	f.x.fail = func(r *http.Request) (int, string) {
		if filepath.Base(r.URL.Path) == "bookmarks" {
			if err := os.MkdirAll(xseen.Path(f.root), 0700); err != nil {
				t.Error(err)
			}
		}
		return 0, ""
	}
	res := f.sync(nil)
	st := f.state2()
	if res.Created != 2 || res.Stopped != StopError || st.LastFailure != "seen_write" || st.LastTotal == nil || *st.LastTotal != 0 {
		t.Fatalf("%+v total=%v", res, st.LastTotal)
	}
}

func TestWriteFailureRestoresDisplayedTotalOnly(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	f.sync(nil)
	st := f.state2()
	shared := st.manifest(f.root, 300)
	shared.Total = 3
	shared.LastFailure = "state_write"
	shared.LastFailureAt = stamp(f.now.Add(time.Minute))
	shared.ConsecutiveFailures = new(1)
	shared.Used = 999
	shared.BackfillDone = !st.BackfillDone
	b, err := json.Marshal(map[string]any{"x": shared})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "index", "manifest.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	got := f.state2()
	if got.LastTotal == nil || *got.LastTotal != 3 || got.Used() != st.Used() || got.BackfillDone != st.BackfillDone {
		t.Fatal("共有先から表示用の件数だけを引き継げなかった")
	}
}

func TestIndexFailureStopsSync(t *testing.T) {
	f := newFixture(t, 1)
	f.login()
	dir := filepath.Join(f.root, "index")
	if err := os.Rename(dir, dir+".bak"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Sync(context.Background(), f.opts())
	st := f.state2()
	if err == nil || r == nil || r.Pages == 0 || r.Stopped != StopError || st.LastFailure != "index_write" || !st.IndexPending {
		t.Fatalf("%+v %v %+v", r, err, st.Health)
	}
}
