// Command devrun is the development loop: it runs the Vite dev server (UI
// changes appear instantly via hot module reload) and rebuilds + restarts the
// Go backend whenever a .go file changes.
//
//	go run ./cmd/devrun          # then open http://localhost:5173
//	go run ./cmd/devrun -open    # also opens the browser
//
// Dev data lives in ./.dev (settings, logs, archive) and passwords use the
// separate keychain service "MailArchive-dev", so a real installation is
// never touched. Works on Linux, macOS and Windows; no extra tools needed.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"mailarchive/internal/devimap"
)

var (
	uiPort      = flag.Int("ui-port", 5173, "Vite dev server port (the URL you open)")
	backendPort = flag.Int("backend-port", 47322, "backend port (differs from the installed app's 47321)")
	openBrowser = flag.Bool("open", false, "open the browser once everything is up")
	noUI        = flag.Bool("no-ui", false, "don't start Vite (backend only)")
	imapPort    = flag.Int("imap-port", 1993, "port of the built-in test IMAP server (0 = disabled)")
	imapConns   = flag.Int("imap-conns", 3, "test server: max simultaneous connections (like a provider limit)")
	imapRate    = flag.Float64("imap-rate", 1.5, "test server: MB/s per connection (0 = unlimited)")
)

func main() {
	flag.Parse()
	root, err := findRepoRoot()
	if err != nil {
		fatal(err)
	}
	devDir := filepath.Join(root, ".dev")
	must(os.MkdirAll(filepath.Join(devDir, "bin"), 0o755))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var vite *exec.Cmd
	if !*noUI {
		vite = startVite(root)
	}
	b := &backend{root: root, devDir: devDir, port: *backendPort}
	if *imapPort > 0 {
		imapSrv, caPath := startTestIMAP(devDir)
		defer imapSrv.Close()
		b.extraArgs = []string{"--dev-imap", imapSrv.Addr, "--dev-ca", caPath}
	}
	b.rebuild()

	if *openBrowser {
		go func() {
			url := fmt.Sprintf("http://localhost:%d/", *uiPort)
			if *noUI {
				url = fmt.Sprintf("http://127.0.0.1:%d/", *backendPort)
			}
			waitHTTP(url, 30*time.Second)
			openURL(url)
		}()
	}

	logf("dev", "ready – UI: http://localhost:%d  (backend :%d, data: %s)", *uiPort, *backendPort, rel(root, devDir))
	logf("dev", "watching Go files; Ctrl+C to stop")
	watch(ctx, root, b.rebuild)

	logf("dev", "stopping …")
	b.stop()
	if vite != nil {
		killTree(vite)
	}
}

// --- backend ----------------------------------------------------------------

type backend struct {
	root, devDir string
	port         int

	extraArgs []string

	mu      sync.Mutex
	cmd     *exec.Cmd
	binPath string
	builds  int
}

// rebuild compiles the backend into a fresh file and, only if that worked,
// swaps the running process. A broken build leaves the old one running.
func (b *backend) rebuild() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.builds++
	bin := filepath.Join(b.devDir, "bin", fmt.Sprintf("mailarchive-%d%s", b.builds, exeSuffix()))
	start := time.Now()
	logf("go", "building …")
	build := exec.Command(goBinary(), "build", "-o", bin, "./cmd/mailarchive")
	build.Dir = b.root
	out, err := build.CombinedOutput()
	if err != nil {
		logf("go", "BUILD FAILED – keeping the previous version running:\n%s", strings.TrimSpace(string(out)))
		return
	}
	logf("go", "built in %s", time.Since(start).Round(time.Millisecond))

	b.stopLocked()
	if b.binPath != "" {
		os.Remove(b.binPath)
	}
	b.binPath = bin

	cmd := exec.Command(bin,
		"--dev", "--no-tray", "--no-browser",
		"--port", strconv.Itoa(b.port),
		"--config-dir", filepath.Join(b.devDir, "config"),
		"--archive-root", filepath.Join(b.devDir, "archive"),
	)
	cmd.Args = append(cmd.Args, b.extraArgs...)
	cmd.Dir = b.root
	pipeOutput(cmd, "api")
	if err := cmd.Start(); err != nil {
		logf("go", "cannot start backend: %v", err)
		return
	}
	b.cmd = cmd
	go cmd.Wait()
	if waitHTTP(fmt.Sprintf("http://127.0.0.1:%d/api/ping", b.port), 10*time.Second) {
		logf("go", "backend running (restart took %s)", time.Since(start).Round(time.Millisecond))
	} else {
		logf("go", "backend did not answer – see [api] output above")
	}
}

func (b *backend) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
	if b.binPath != "" {
		os.Remove(b.binPath)
	}
}

// stopLocked stops the backend we started, and also any leftover dev backend
// on our port (e.g. from a devrun that was killed hard).
func (b *backend) stopLocked() {
	if b.cmd != nil || portOpen(b.port) {
		quitBackend(b.port)
	}
	// Wait until the port is free; kill our process if it doesn't go away.
	for i := 0; portOpen(b.port); i++ {
		if i == 100 { // 5 s
			if b.cmd != nil && b.cmd.Process != nil {
				_ = b.cmd.Process.Kill()
			}
		}
		if i > 140 {
			logf("go", "port %d still busy – is another dev backend running?", b.port)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	b.cmd = nil
}

// quitBackend asks a backend to quit gracefully – the same path as the UI's
// "Quit" button, so it works on every OS and lets running jobs stop cleanly.
func quitBackend(port int) {
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	req, _ := http.NewRequest(http.MethodPost, origin+"/api/quit", strings.NewReader("{}"))
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 2 * time.Second}
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
}

// --- test IMAP server -------------------------------------------------------

// startTestIMAP runs a generated mailbox (≈1,300 mails over 10 years, some
// with attachments) with a provider-like connection limit and bandwidth, so
// archiving can be tried and watched without a real account. It lives in the
// devrun process and therefore survives backend rebuilds.
func startTestIMAP(devDir string) (*devimap.Server, string) {
	start := time.Now()
	srv, err := devimap.Start(devimap.Options{
		Addr:        fmt.Sprintf("127.0.0.1:%d", *imapPort),
		Seed:        42,
		MaxConns:    *imapConns,
		BytesPerSec: int64(*imapRate * (1 << 20)),
	})
	if err != nil {
		fatal(fmt.Errorf("test IMAP server: %w", err))
	}
	caPath := filepath.Join(devDir, "test-imap-ca.pem")
	must(os.WriteFile(caPath, srv.CACertPEM, 0o600))
	n, size := srv.Totals()
	logf("imap", "test server on %s: %d mails, %.0f MB, max %d connections, %.1f MB/s each (took %s)",
		srv.Addr, n, float64(size)/(1<<20), *imapConns, *imapRate, time.Since(start).Round(time.Millisecond))
	logf("imap", "add mailbox %s / password %q in the UI", srv.Username, srv.Password)
	return srv, caPath
}

// --- vite -------------------------------------------------------------------

func startVite(root string) *exec.Cmd {
	web := filepath.Join(root, "web")
	npm := "npm"
	if runtime.GOOS == "windows" {
		npm = "npm.cmd"
	}
	if _, err := os.Stat(filepath.Join(web, "node_modules")); err != nil {
		logf("ui", "installing npm packages …")
		inst := exec.Command(npm, "install", "--no-fund", "--no-audit")
		inst.Dir = web
		pipeOutput(inst, "ui")
		if err := inst.Run(); err != nil {
			fatal(fmt.Errorf("npm install: %w", err))
		}
	}
	cmd := exec.Command(npm, "run", "dev", "--", "--port", strconv.Itoa(*uiPort), "--strictPort")
	cmd.Dir = web
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("MAILARCHIVE_BACKEND=http://127.0.0.1:%d", *backendPort),
		"FORCE_COLOR=0",
	)
	newProcessGroup(cmd)
	pipeOutput(cmd, "ui")
	if err := cmd.Start(); err != nil {
		fatal(fmt.Errorf("start vite: %w", err))
	}
	go func() {
		if err := cmd.Wait(); err != nil && !errors.Is(err, context.Canceled) {
			logf("ui", "vite exited: %v", err)
		}
	}()
	return cmd
}

// --- file watching ----------------------------------------------------------

// watch polls Go sources and calls onChange (debounced). Polling is boring
// but works identically on every OS and with every editor's save strategy.
func watch(ctx context.Context, root string, onChange func()) {
	last := fingerprint(root)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		fp := fingerprint(root)
		if fp == last {
			continue
		}
		// Debounce: wait until files stop changing (multi-file edits).
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
			next := fingerprint(root)
			if next == fp {
				break
			}
			fp = next
		}
		last = fp
		logf("dev", "Go change detected")
		onChange()
	}
}

func fingerprint(root string) string {
	h := sha256.New()
	for _, dir := range []string{"cmd/mailarchive", "internal"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "dist" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			if info, err := d.Info(); err == nil {
				fmt.Fprintf(h, "%s|%d|%d\n", path, info.ModTime().UnixNano(), info.Size())
			}
			return nil
		})
	}
	for _, f := range []string{"go.mod", "go.sum"} {
		if info, err := os.Stat(filepath.Join(root, f)); err == nil {
			fmt.Fprintf(h, "%s|%d\n", f, info.ModTime().UnixNano())
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// --- helpers ----------------------------------------------------------------

var logMu sync.Mutex

func logf(tag, format string, args ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	msg := fmt.Sprintf(format, args...)
	ts := time.Now().Format("15:04:05")
	for _, line := range strings.Split(msg, "\n") {
		fmt.Printf("%s [%-3s] %s\n", ts, tag, line)
	}
}

func pipeOutput(cmd *exec.Cmd, tag string) {
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			logf(tag, "%s", sc.Text())
		}
	}()
}

func goBinary() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	// Fall back to the toolchain that runs us (`go run` without go on PATH).
	if p := filepath.Join(runtime.GOROOT(), "bin", "go"+exeSuffix()); fileExists(p) {
		return p
	}
	return "go"
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if fileExists(filepath.Join(dir, "go.mod")) && fileExists(filepath.Join(dir, "cmd", "mailarchive")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run devrun inside the MailArchive repository")
		}
		dir = parent
	}
}

func waitHTTP(url string, timeout time.Duration) bool {
	client := http.Client{Timeout: time.Second}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if resp, err := client.Get(url); err == nil {
			resp.Body.Close()
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false
}

func portOpen(port int) bool {
	client := http.Client{Timeout: 300 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", port))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

func openURL(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func rel(base, p string) string {
	if r, err := filepath.Rel(base, p); err == nil {
		return r
	}
	return p
}

func must(err error) {
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "devrun:", err)
	os.Exit(1)
}
