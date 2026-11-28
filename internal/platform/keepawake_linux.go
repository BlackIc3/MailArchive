//go:build linux

package platform

import (
	"os/exec"
)

// KeepAwake prevents idle sleep while a long job runs (systemd-inhibit).
// The returned function releases it. Missing tools are silently ignored.
func KeepAwake(reason string) (release func()) {
	path, err := exec.LookPath("systemd-inhibit")
	if err != nil {
		return func() {}
	}
	cmd := exec.Command(path, "--what=idle:sleep", "--who=MailArchive", "--why="+reason, "--mode=block", "sleep", "infinity")
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	go cmd.Wait()
	return func() { _ = cmd.Process.Kill() }
}
