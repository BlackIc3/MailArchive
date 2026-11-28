// Command mailarchive is the MailArchive desktop app: a tray icon plus a local
// web UI for archiving IMAP mailboxes.
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"

	"mailarchive/internal/app"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

func init() {
	// The tray (Cocoa on macOS) must run on the main OS thread.
	runtime.LockOSThread()
}

func main() {
	var opts app.Options
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.BoolVar(&opts.NoTray, "no-tray", false, "run without system-tray icon (quit with Ctrl+C or from the UI)")
	flag.BoolVar(&opts.NoBrowser, "no-browser", false, "don't open the browser on start (e.g. for autostart)")
	flag.BoolVar(&opts.Dev, "dev", false, "development mode: allow the Vite dev server (localhost:5173), separate keychain entries")
	flag.StringVar(&opts.ConfigDir, "config-dir", "", "use this directory for settings and logs instead of the OS config dir")
	flag.StringVar(&opts.ArchiveRoot, "archive-root", "", "default archive folder for a fresh config (default ~/Documents/MailArchive)")
	flag.StringVar(&opts.DevCA, "dev-ca", "", "with --dev: trust certificates from this PEM file (dev test server)")
	flag.StringVar(&opts.DevIMAP, "dev-imap", "", "with --dev: host:port of the dev test IMAP server (adds a provider preset)")
	flag.IntVar(&opts.Port, "port", 0, fmt.Sprintf("HTTP port (default %d, random if busy)", app.PreferredPort))
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}
	opts.Version = version
	if err := app.Run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "mailarchive:", err)
		os.Exit(1)
	}
}
