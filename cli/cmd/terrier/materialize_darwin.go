package main

import (
	"syscall"
	"unsafe"
)

// launchd から起動すると、未ダウンロードのファイルを読むたびに
// EDEADLK で失敗し得る。定期ジョブの実行中は Go がどのスレッドで読んでも
// 取り寄せられるようにする。Apple TN3150、setiopolicy_np(3) 参照。
func allowMaterialization() error {
	// 配布版は CGO 無効。XNU bsd/sys/resource_private.h の
	// iopolicysys(IOPOL_CMD_SET, struct _iopol_param_t *) を使う。
	const (
		set                      = 2
		processScope             = 0
		materializeDatalessFiles = 3
		on                       = 2
	)
	args := [3]int32{processScope, materializeDatalessFiles, on}
	_, _, errno := syscall.Syscall(syscall.SYS_IOPOLICYSYS, set, uintptr(unsafe.Pointer(&args)), 0)
	if errno != 0 {
		return errno
	}
	return nil
}
