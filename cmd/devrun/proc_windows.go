//go:build windows

package main

import (
	"os/exec"
	"strconv"
)

func newProcessGroup(*exec.Cmd) {}

// killTree stops the process and all its children (npm.cmd → node/vite).
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
}
