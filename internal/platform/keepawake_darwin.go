//go:build darwin

package platform

import (
	"os"
	"os/exec"
	"strconv"
)

// KeepAwake prevents idle sleep while a long job runs. caffeinate exits on
// its own if MailArchive dies (-w).
func KeepAwake(reason string) (release func()) {
	cmd := exec.Command("caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	go cmd.Wait()
	return func() { _ = cmd.Process.Kill() }
}
