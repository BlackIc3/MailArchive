// Package app wires everything together: settings, server, jobs and tray.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"mailarchive/internal/accounts"
	"mailarchive/internal/archive"
	"mailarchive/internal/config"
	"mailarchive/internal/export"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/i18n"
	"mailarchive/internal/imapx"
	"mailarchive/internal/index"
	"mailarchive/internal/jobs"
	"mailarchive/internal/platform"
	"mailarchive/internal/providers"
	"mailarchive/internal/secrets"
	"mailarchive/internal/server"
	"mailarchive/internal/tray"
)

// PreferredPort is tried first so the UI URL stays stable across restarts.
const PreferredPort = 47321

type Options struct {
	Version   string
	NoTray    bool
	NoBrowser bool
	Dev       bool // development mode: Vite origin, separate keychain entries
	Port      int  // 0 = PreferredPort with random fallback
	// ConfigDir overrides the OS config dir (settings, logs, instance file).
	ConfigDir string
	// ArchiveRoot is the default archive folder for a fresh config.
	ArchiveRoot string
	// DevCA is a PEM file with extra trusted certificates, DevIMAP the
	// address of the dev test server (both only honoured with Dev).
	DevCA   string
	DevIMAP string
}

type App struct {
	opts     Options
	cfgDir   string
	settings *config.Store
	jobs     *jobs.Manager
	bus      *jobs.Bus
	tray     *tray.Tray
	url      string

	quitOnce sync.Once
	quitCh   chan struct{}
}

// Run starts the app and blocks until it quits.
func Run(opts Options) error {
	cfgDir, err := config.Dir(opts.ConfigDir)
	if err != nil {
		return fmt.Errorf("config dir: %w", err)
	}
	closeLog := setupLogging(cfgDir)
	defer closeLog()
	slog.Info("starting", "version", opts.Version, "config", cfgDir, "dev", opts.Dev)

	// Single instance: if one is running, just open its UI and leave.
	if url, ok := runningInstance(cfgDir); ok {
		slog.Info("already running, opening UI", "url", url)
		if !opts.NoBrowser {
			return platform.Open(url)
		}
		return nil
	}

	if opts.Dev {
		if err := setupDevIMAP(opts); err != nil {
			return err
		}
	}

	settings, err := config.Open(cfgDir, opts.ArchiveRoot)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(settings.Get().ArchiveRoot, 0o700); err != nil {
		slog.Warn("cannot create archive root", "path", settings.Get().ArchiveRoot, "err", err)
	}

	a := &App{opts: opts, cfgDir: cfgDir, settings: settings, quitCh: make(chan struct{})}
	a.bus = jobs.NewBus()
	a.jobs = jobs.NewManager(a.bus, classifyJobError)

	ln, err := listen(opts.Port)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	a.url = fmt.Sprintf("http://127.0.0.1:%d/", port)

	var devOrigins []string
	keychainService := config.AppName
	if opts.Dev {
		devOrigins = []string{"http://localhost:5173", "http://127.0.0.1:5173"}
		keychainService = config.AppName + "-dev"
	}
	indexes := index.NewManager()
	defer indexes.CloseAll()
	srv := server.New(server.Deps{
		Version:  opts.Version,
		Settings: settings,
		Accounts: accounts.NewStore(settings.Get().ArchiveRoot),
		Secrets:  secrets.New(keychainService),
		Jobs:     a.jobs,
		Bus:      a.bus,
		OnSettingsChanged: func(config.Settings) {
			if a.tray != nil {
				a.tray.Refresh()
			}
		},
		Quit:       a.Quit,
		Dev:        opts.Dev,
		DevOrigins: devOrigins,
		Index:      indexes,
	}, port)

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout: the SSE stream is long-lived.
	}
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server", "err", err)
			a.Quit()
		}
	}()
	slog.Info("listening", "url", a.url)

	if err := writeInstance(cfgDir, port); err != nil {
		slog.Warn("cannot write instance file", "err", err)
	}
	defer os.Remove(filepath.Join(cfgDir, instanceFile))

	go a.watchSignals()
	go a.watchJobsForTray()

	if !opts.NoBrowser {
		a.OpenUI()
	}

	if opts.NoTray {
		<-a.quitCh
	} else {
		a.tray = tray.New(a)
		go func() {
			<-a.quitCh
			a.tray.Stop()
		}()
		a.tray.Run(nil) // blocks on the main thread until Stop
	}

	slog.Info("shutting down")
	a.jobs.CancelAll(10 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	return nil
}

// --- tray.Controller --------------------------------------------------------

func (a *App) OpenUI() {
	if err := platform.Open(a.url); err != nil {
		slog.Warn("cannot open browser", "err", err)
	}
}

func (a *App) OpenArchiveFolder() {
	root := a.settings.Get().ArchiveRoot
	_ = os.MkdirAll(root, 0o700)
	if err := platform.Open(root); err != nil {
		slog.Warn("cannot open folder", "err", err)
	}
}

func (a *App) Quit() {
	a.quitOnce.Do(func() { close(a.quitCh) })
}

func (a *App) lang() string { return i18n.Resolve(a.settings.Get().Language) }

func (a *App) T(key string, args ...any) string { return i18n.T(a.lang(), key, args...) }

func (a *App) Status() string {
	running := a.jobs.Running()
	switch len(running) {
	case 0:
		return a.T("tray.idle")
	case 1:
		p := running[0].Progress
		if pct := p.Percent(); pct > 0 {
			return a.T("tray.progress", a.T("tray.running", 1), pct)
		}
		return a.T("tray.running", 1)
	default:
		return a.T("tray.runningN", len(running))
	}
}

// watchJobsForTray refreshes the tray status at most once per second.
func (a *App) watchJobsForTray() {
	ch, unsub := a.bus.Subscribe()
	defer unsub()
	var last time.Time
	for {
		select {
		case <-a.quitCh:
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.Type != "job" || a.tray == nil {
				continue
			}
			final := e.Job != nil && e.Job.State != jobs.StateRunning
			if final || time.Since(last) > time.Second {
				last = time.Now()
				a.tray.Refresh()
			}
		}
	}
}

func (a *App) watchSignals() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	select {
	case <-ch:
		a.Quit()
	case <-a.quitCh:
	}
}

// --- helpers ----------------------------------------------------------------

// classifyJobError maps any job error to a stable code for the UI.
func classifyJobError(err error) jobs.JobError {
	switch {
	case errors.Is(err, index.ErrNoIndex):
		return jobs.JobError{Code: "index_missing"}
	case errors.Is(err, index.ErrOldSchema):
		return jobs.JobError{Code: "index_outdated"}
	case errors.Is(err, index.ErrDamaged):
		return jobs.JobError{Code: "index_damaged"}
	}
	if errors.Is(err, export.ErrDestination) {
		if fsutil.IsDiskFull(err) {
			return jobs.JobError{Code: "disk_full", Detail: err.Error()}
		}
		return jobs.JobError{Code: "export_dir_invalid", Detail: err.Error()}
	}
	return archive.ClassifyError(err)
}

// setupDevIMAP trusts the dev test server's certificate and registers its
// provider preset. Never active outside --dev.
func setupDevIMAP(opts Options) error {
	if opts.DevCA != "" {
		pemData, err := os.ReadFile(opts.DevCA)
		if err != nil {
			return fmt.Errorf("dev CA: %w", err)
		}
		if err := imapx.TrustExtraCA(pemData); err != nil {
			return fmt.Errorf("dev CA: %w", err)
		}
	}
	if opts.DevIMAP != "" {
		host, portStr, err := net.SplitHostPort(opts.DevIMAP)
		if err != nil {
			return fmt.Errorf("dev IMAP address: %w", err)
		}
		port, _ := strconv.Atoi(portStr)
		providers.RegisterDev(host, port)
		slog.Info("dev IMAP test server registered", "addr", opts.DevIMAP)
	}
	return nil
}

func listen(port int) (net.Listener, error) {
	if port != 0 {
		return net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	}
	if ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(PreferredPort)); err == nil {
		return ln, nil
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

const instanceFile = "instance.json"

type instanceInfo struct {
	Port int `json:"port"`
	PID  int `json:"pid"`
}

func writeInstance(dir string, port int) error {
	data, _ := json.Marshal(instanceInfo{Port: port, PID: os.Getpid()})
	return config.WriteFileAtomic(filepath.Join(dir, instanceFile), data, 0o600)
}

// runningInstance checks whether another instance answers on the recorded
// port and returns its URL.
func runningInstance(dir string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(dir, instanceFile))
	if err != nil {
		return "", false
	}
	var info instanceInfo
	if json.Unmarshal(data, &info) != nil || info.Port == 0 {
		return "", false
	}
	base := fmt.Sprintf("http://127.0.0.1:%d/", info.Port)
	client := http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get(base + "api/ping")
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	var ping struct {
		App string `json:"app"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&ping) != nil || ping.App != "mailarchive" {
		return "", false
	}
	return base, true
}

// setupLogging writes logs to <config>/logs/mailarchive.log (there is no
// console on Windows GUI builds) and to stderr.
func setupLogging(cfgDir string) func() {
	logDir := filepath.Join(cfgDir, "logs")
	_ = os.MkdirAll(logDir, 0o700)
	path := filepath.Join(logDir, "mailarchive.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 10<<20 {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	var w io.Writer = os.Stderr
	if err == nil {
		w = io.MultiWriter(os.Stderr, f)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})))
	return func() {
		if f != nil {
			f.Close()
		}
	}
}
