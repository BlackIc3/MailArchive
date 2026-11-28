// Package platform contains small OS integrations: opening URLs and folders,
// and the native folder picker.
package platform

import (
	"errors"
	"os/exec"
	"runtime"

	"github.com/ncruces/zenity"
)

// Open opens a URL or a local path with the OS default handler.
func Open(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // reap
	return nil
}

// ErrCanceled is returned when the user closes the folder picker.
var ErrCanceled = errors.New("canceled")

// PickFolder shows the native "choose folder" dialog.
func PickFolder(title, start string) (string, error) {
	path, err := zenity.SelectFile(zenity.Directory(), zenity.Title(title), zenity.Filename(start))
	if errors.Is(err, zenity.ErrCanceled) {
		return "", ErrCanceled
	}
	return path, err
}
