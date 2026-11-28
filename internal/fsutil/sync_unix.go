//go:build !windows

package fsutil

func syncDir(dir string) error { return syncFile(dir) }
