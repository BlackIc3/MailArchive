//go:build windows

package platform

import (
	"os/exec"
	"syscall"
)

// hideWindow prevents a console window from flashing up.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
