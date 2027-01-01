//go:build darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestXSyncDryRunEnablesMaterialization(t *testing.T) {
	checkMaterialization(t, runXSync, "X にログインしていない", "--dry-run")
}

func TestXRescanDryRunEnablesMaterialization(t *testing.T) {
	checkMaterialization(t, runXRescan, "X にログインしていない", "--dry-run")
}

func TestIngestEnablesMaterialization(t *testing.T) {
	checkMaterialization(t, runIngest, "")
}

func TestSummarizeDryRunEnablesMaterialization(t *testing.T) {
	checkMaterialization(t, runSummarize, "", "--dry-run")
}

func checkMaterialization(t *testing.T, run func([]string) error, wantErr string, args ...string) {
	t.Helper()
	// プロセス全体に効くため、ポリシーを変更するのは子だけにする。
	const parent = "TERRIER_TEST_MATERIALIZE_POLICY_PARENT"
	if os.Getenv(parent) != strconv.Itoa(os.Getppid()) {
		home := t.TempDir()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^"+t.Name()+"$")
		cmd.Dir = home
		cmd.Env = []string{
			parent + "=" + strconv.Itoa(os.Getpid()),
			"HOME=" + home,
			"TMPDIR=" + home,
			"XDG_STATE_HOME=" + filepath.Join(home, "state"),
			"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
			"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
			"XDG_DATA_HOME=" + filepath.Join(home, "data"),
			"TERRIER_X_TOKEN_STORE=file",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("子プロセスが失敗: %v\n%s", err, out)
		}
		return
	}

	root := t.TempDir()
	const (
		get = 1
		set = 2
		// IOPOL_TYPE_VFS_MATERIALIZE_DATALESS_FILES で取り寄せを切る・入れる。
		off = 1
		on  = 2
	)
	policy := func(cmd uintptr, value int32) int32 {
		t.Helper()
		args := [3]int32{0, 3, value} // プロセス、取り寄せ、設定値
		_, _, errno := syscall.Syscall(syscall.SYS_IOPOLICYSYS, cmd, uintptr(unsafe.Pointer(&args)), 0)
		if errno != 0 {
			t.Fatalf("iopolicysys(cmd=%d, value=%d): %v", cmd, value, errno)
		}
		return args[2]
	}

	policy(set, off)
	if got := policy(get, 0); got != off {
		t.Fatalf("実行前の取り寄せ = %d, want OFF (%d)", got, off)
	}
	err := run(append(args, "--root", root))
	if got := policy(get, 0); got != on {
		t.Errorf("実行後の取り寄せ = %d, want ON (%d)", got, on)
	}
	if wantErr == "" {
		if err != nil {
			t.Errorf("空の置き場での実行に失敗: %v", err)
		}
	} else if err == nil || !strings.Contains(err.Error(), wantErr) {
		t.Errorf("未ログインのエラー %q を期待したが %v を返した", wantErr, err)
	}
}
