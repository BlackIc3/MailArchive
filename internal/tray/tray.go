// Package tray shows the system-tray icon with status and a small menu.
package tray

import (
	"runtime"
	"sync"

	"fyne.io/systray"
)

// Controller is what the tray needs from the application.
type Controller interface {
	OpenUI()
	OpenArchiveFolder()
	Quit()
	// T translates a tray string key in the current language.
	T(key string, args ...any) string
	// Status returns the one-line status text (e.g. "Ready").
	Status() string
}

// Tray wraps the systray menu items so labels can be refreshed (language
// change, job progress).
type Tray struct {
	c Controller

	mu         sync.Mutex
	ready      bool
	status     *systray.MenuItem
	open       *systray.MenuItem
	openFolder *systray.MenuItem
	quit       *systray.MenuItem
}

func New(c Controller) *Tray { return &Tray{c: c} }

// Run blocks until Stop is called. On macOS it must run on the main thread.
func (t *Tray) Run(onExit func()) {
	systray.Run(t.onReady, onExit)
}

// Stop ends the tray loop, making Run return.
func (t *Tray) Stop() { systray.Quit() }

func (t *Tray) onReady() {
	if runtime.GOOS == "darwin" {
		systray.SetTemplateIcon(iconTemplatePNG(), iconPNG())
	} else if runtime.GOOS == "windows" {
		systray.SetIcon(iconICO())
		// Windows convention: left click opens the app, right click the menu.
		systray.SetOnTapped(t.c.OpenUI)
	} else {
		systray.SetIcon(iconPNG())
	}
	systray.SetTitle("")

	t.mu.Lock()
	t.status = systray.AddMenuItem("", "")
	t.status.Disable()
	systray.AddSeparator()
	t.open = systray.AddMenuItem("", "")
	t.openFolder = systray.AddMenuItem("", "")
	systray.AddSeparator()
	t.quit = systray.AddMenuItem("", "")
	t.ready = true
	t.mu.Unlock()
	t.Refresh()

	go func() {
		for {
			select {
			case <-t.open.ClickedCh:
				t.c.OpenUI()
			case <-t.openFolder.ClickedCh:
				t.c.OpenArchiveFolder()
			case <-t.quit.ClickedCh:
				t.c.Quit()
				return
			}
		}
	}()
}

// Refresh re-reads labels and status from the controller.
func (t *Tray) Refresh() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.ready {
		return
	}
	status := t.c.Status()
	t.status.SetTitle(status)
	t.open.SetTitle(t.c.T("tray.open"))
	t.openFolder.SetTitle(t.c.T("tray.openFolder"))
	t.quit.SetTitle(t.c.T("tray.quit"))
	systray.SetTooltip("MailArchive – " + status)
}
