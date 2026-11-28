//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

// newProcessGroup puts the command in its own process group so that
// killTree also stops grandchildren (npm → node/vite).
func newProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pgid := -cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGTERM)
	time.Sleep(500 * time.Millisecond)
	_ = syscall.Kill(pgid, syscall.SIGKILL)
}
