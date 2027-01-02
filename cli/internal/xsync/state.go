package xsync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/xseen"
)

// State is the work state of the sync of one library on this Mac. It is not in the library (iCloud):
// it says where this Mac stands.
type State struct {
	Health
	LastTotal   *int   `json:"last_total,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	Username    string `json:"username,omitempty"`
	ConnectedAt string `json:"connected_at,omitempty"`
	// LoginRequired is set when X refused the refresh token: nothing is asked of X until the person logs in again.
	LoginRequired bool `json:"login_required,omitempty"`

	// Walked: a page of bookmarks was read after this login. Until then the first read is the backfill alone,
	// from the newest (the same bookmarks are not read twice).
	Walked        bool   `json:"walked,omitempty"`
	BackfillDone  bool   `json:"backfill_done,omitempty"`
	BackfillToken string `json:"backfill_token,omitempty"` // where the next page of old bookmarks starts
	// IncToken is where the look for new bookmarks goes on, when a run stopped (budget, an error) before
	// it came to a page with nothing new.
	IncToken string `json:"inc_token,omitempty"`
	// IndexPending: posts were written but the index was not published (too soon after the last one).
	IndexPending bool `json:"index_pending,omitempty"`
	// PerPost is the most resources one post has cost so far (3 at least): pages are sized by it.
	PerPost int `json:"per_post,omitempty"`
	// PostFails counts the runs in which a post could not be written, by post id.
	PostFails map[string]int `json:"post_fails,omitempty"`

	// Day is the UTC day the Keys were counted in; Keys are the resources already read that day (X counts
	// one resource once a day).
	Day  string   `json:"day,omitempty"`
	Keys []string `json:"keys,omitempty"`

	// Rescan is the monthly look at whether the posts are still on X (nil when none is going on).
	Rescan *RescanState `json:"rescan,omitempty"`
	// LastRescan is when the last rescan was done to the end.
	LastRescan string `json:"last_rescan,omitempty"`
	// RescanDay and RescanKeys count the resources the rescan read on a UTC day: it has a budget of its own.
	RescanDay  string   `json:"rescan_day,omitempty"`
	RescanKeys []string `json:"rescan_keys,omitempty"`

	LastRun     string `json:"last_run,omitempty"`
	LastCreated int    `json:"last_created,omitempty"`
	LastMerged  int    `json:"last_merged,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	LastErrorAt string `json:"last_error_at,omitempty"`
}

func statePath(stateDir, root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(stateDir, "x", hex.EncodeToString(sum[:8])+".json")
}

func loadState(stateDir, root string) (State, error) {
	var st State
	b, err := os.ReadFile(statePath(stateDir, root))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return State{}, errors.New("X の状態のファイルが読めない(消せば login からやり直せる)")
	}
	// 旧版のエラーは、次の成功や再ログインで LastError が消える前に
	// 引き継ぐ。何回連続したかは旧版からは分からない。
	if st.LastFailure == "" && st.LastError != "" {
		st.LastFailure, st.LastFailureAt = st.LastError, st.LastErrorAt
	}
	if st.UserID != "" {
		st.restoreWriteFailure(root)
	}
	return st, nil
}

// 手元に書けず共有先にだけ残った失敗を次の回にも数える。
// ログイン前・前回成功より古い記録は使わず、認証・予算・カーソルは
// 共有先から復元しない。使うのは保存失敗の時刻・回数と表示用の台帳件数だけ。
func (st *State) restoreWriteFailure(root string) {
	var prev struct{ X ManifestStatus }
	b, err := os.ReadFile(filepath.Join(root, "index", "manifest.json"))
	if err != nil || json.Unmarshal(b, &prev) != nil {
		return
	}
	x := prev.X
	if !x.Connected || x.LastFailure != "state_write" || x.LastSuccess != st.LastSuccess ||
		x.failureCount() <= st.failureCount() || x.failureCount() >= 1<<31-1 {
		return
	}
	at, err := time.Parse(time.RFC3339, x.LastFailureAt)
	if err != nil {
		return
	}
	for _, prior := range []string{st.ConnectedAt, st.LastSuccess, st.LastFailureAt} {
		if t, err := time.Parse(time.RFC3339, prior); err == nil && at.Before(t) {
			return
		}
	}
	if x.Total >= 0 {
		st.LastTotal = new(x.Total)
	}
	st.ConsecutiveFailures = new(x.failureCount())
	st.LastFailure, st.LastFailureAt = "state_write", stamp(at)
	st.LastError, st.LastErrorAt = StopError, stamp(at)
}

func saveState(stateDir, root string, st State) error {
	p := statePath(stateDir, root)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	st.Keys = dedupe(st.Keys)
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFile0600(p, append(b, '\n'))
}

func writeFile0600(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".x-state-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func dedupe(in []string) []string {
	sort.Strings(in)
	out := in[:0]
	for i, s := range in {
		if i == 0 || s != in[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// rollover forgets the resources of an earlier UTC day.
func (st *State) rollover(now time.Time) {
	day := now.UTC().Format("2006-01-02")
	if st.Day != day {
		st.Day, st.Keys = day, nil
	}
}

// Used is how many resources were read today.
func (st *State) Used() int { return len(dedupe(append([]string(nil), st.Keys...))) }

// ManifestStatus is the "x" block of index/manifest.json: what the app can show. It holds numbers
// and states, never a name or a text.
type ManifestStatus struct {
	Health
	Connected     bool   `json:"connected"`
	LoginRequired bool   `json:"login_required,omitempty"`
	LastRun       string `json:"last_run,omitempty"`
	Created       int    `json:"created"`
	Merged        int    `json:"merged"`
	Used          int    `json:"resources_today"`
	Budget        int    `json:"daily_budget,omitempty"`
	BackfillDone  bool   `json:"backfill_done"`
	Total         int    `json:"taken_in"`
	LastError     string `json:"last_error,omitempty"`
	LastErrorAt   string `json:"last_error_at,omitempty"`
	LastRescan    string `json:"last_rescan,omitempty"`
	RescanHeld    int    `json:"rescan_held,omitempty"` // posts a rescan found gone and did not remove (too many at once)
}

func stamp(t time.Time) string { return doc.Stamp(t) }

func loadSeenCount(root string) (int, error) {
	s, err := xseen.Load(root)
	if err != nil {
		return 0, err
	}
	return s.Len(), nil
}

// Health は同期の結果だけを記録する。エラー本文にはパスや応答が
// 含まれるので、共有するのは固定の理由コードだけ。
type Health struct {
	LastSuccess         string `json:"last_success,omitempty"`
	ConsecutiveFailures *int   `json:"consecutive_failures,omitempty"`
	LastFailure         string `json:"last_failure,omitempty"`
	LastFailureAt       string `json:"last_failure_at,omitempty"`
}

func (h Health) failureCount() int {
	if h.ConsecutiveFailures == nil {
		return 0
	}
	return *h.ConsecutiveFailures
}

func (st *State) record(at time.Time, stop, reason string, pages int) {
	if reason != "" {
		st.ConsecutiveFailures = new(st.failureCount() + 1)
		st.LastFailure, st.LastFailureAt = reason, stamp(at)
		st.LastError, st.LastErrorAt = stop, stamp(at)
	} else if pages > 0 {
		st.LastSuccess = stamp(at)
		st.ConsecutiveFailures = new(0)
		st.LastError, st.LastErrorAt = "", ""
	}
}

func (st State) manifest(root string, budget int) ManifestStatus {
	// 旧版では手元に件数を保存していなかった。更新後初めての同期で
	// 台帳を読めなければ、前回の共有済み件数だけを引き継ぐ。
	total := 0
	if st.LastTotal != nil {
		total = *st.LastTotal
	} else if st.LastRun != "" {
		var prev struct {
			X struct {
				Total int `json:"taken_in"`
			}
		}
		if b, err := os.ReadFile(filepath.Join(root, "index", "manifest.json")); err == nil && json.Unmarshal(b, &prev) == nil {
			total = prev.X.Total
		}
	}
	return ManifestStatus{Health: st.Health, Connected: true, LoginRequired: st.LoginRequired,
		LastRun: st.LastRun, Created: st.LastCreated, Merged: st.LastMerged,
		Used: st.Used(), Budget: budget, BackfillDone: st.BackfillDone, Total: total,
		LastError: st.LastError, LastErrorAt: st.LastErrorAt, LastRescan: st.LastRescan, RescanHeld: heldPosts(st)}
}
