// Package server serves the embedded web UI and the JSON/SSE API on loopback.
package server

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mailarchive/internal/accounts"
	"mailarchive/internal/archive"
	"mailarchive/internal/config"
	"mailarchive/internal/index"
	"mailarchive/internal/jobs"
	"mailarchive/internal/secrets"
)

// The Vite build writes into ui/dist. ui/README.md keeps the directory in
// version control so the embed works before the UI was built.
//
//go:embed all:ui
var uiFS embed.FS

// Deps are the services the HTTP layer uses.
type Deps struct {
	Version  string
	Settings *config.Store
	Accounts *accounts.Store
	Secrets  *secrets.Store
	Jobs     *jobs.Manager
	Bus      *jobs.Bus
	// OnSettingsChanged is called after settings were saved.
	OnSettingsChanged func(config.Settings)
	// Quit asks the application to shut down.
	Quit func()
	// Dev enables development mode (extra origins, UI badge).
	Dev bool
	// DevOrigins are extra allowed origins (Vite dev server).
	DevOrigins []string
	// Index keeps search index handles.
	Index *index.Manager
}

type Server struct {
	d    Deps
	port int
	arch archive.Deps
}

func New(d Deps, port int) *Server {
	return &Server{d: d, port: port, arch: archive.Deps{Accounts: d.Accounts, Secrets: d.Secrets}}
}

// Handler returns the root handler including security middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)

	dist, err := fs.Sub(uiFS, "ui/dist")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /", spaHandler(dist))
	return s.guard(mux)
}

func (s *Server) allowedHost(host string) bool {
	p := strconv.Itoa(s.port)
	return host == "127.0.0.1:"+p || host == "localhost:"+p
}

func (s *Server) allowedOrigin(origin string) bool {
	p := strconv.Itoa(s.port)
	if origin == "http://127.0.0.1:"+p || origin == "http://localhost:"+p {
		return true
	}
	for _, o := range s.d.DevOrigins {
		if origin == o {
			return true
		}
	}
	return false
}

// guard protects the loopback server against other websites in the user's
// browser: the Host header must name this server (defeats DNS rebinding),
// and state-changing requests need a matching Origin and a JSON content type
// (cross-site forms can't send JSON without a CORS preflight, which is never
// approved). No CORS headers are ever sent.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data: https: http:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")

		if !s.allowedHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.allowedOrigin(r.Header.Get("Origin")) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// spaHandler serves static files and falls back to index.html for client
// routes. If the UI wasn't built, it shows a short hint.
func spaHandler(dist fs.FS) http.Handler {
	files := http.FileServer(http.FS(dist))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if _, err := fs.Stat(dist, path); err != nil {
			path = "index.html"
			r.URL.Path = "/"
		}
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>MailArchive</title>
<p style="font-family:sans-serif">The web UI is not built. Run <code>make web</code> (or <code>npm run build</code> in <code>web/</code>) and rebuild.</p>`)
			return
		}
		if path == "index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(index)
			return
		}
		if strings.HasPrefix(path, "assets/") { // hashed file names from Vite
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}

// --- JSON helpers -----------------------------------------------------------

type apiError struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("write json", "err", err)
	}
}

func writeErr(w http.ResponseWriter, status int, code, detail string) {
	writeJSON(w, status, map[string]apiError{"error": {Code: code, Detail: detail}})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return false
	}
	return true
}

// sseHeartbeat is the interval of "ping" events. Besides keeping idle
// streams open, the UI uses them to detect dead streams (sleep, proxies).
const sseHeartbeat = 5 * time.Second
