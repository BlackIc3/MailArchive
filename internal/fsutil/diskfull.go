package fsutil

import (
	"errors"
	"runtime"
	"syscall"
)

// IsDiskFull recognises "no space left" on Unix (ENOSPC) and Windows
// (ERROR_DISK_FULL, ERROR_HANDLE_DISK_FULL).
func IsDiskFull(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	if runtime.GOOS == "windows" {
		return errno == 112 || errno == 39
	}
	return errno == syscall.ENOSPC
}
