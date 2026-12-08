//go:build !darwin

package check

import "io/fs"

func isDataless(fs.FileInfo) bool { return false }
