// Package fsutil holds small durability helpers shared by the pack writer and
// the exporter.
package fsutil

import "os"

// SyncDir flushes a directory's entries (new, renamed or removed files) to
// disk, so a file that was fsynced doesn't vanish after a power loss because
// its directory entry wasn't written yet. Windows has no directory fsync (and
// NTFS journals metadata), so it is a no-op there.
func SyncDir(dir string) error {
	return syncDir(dir)
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
