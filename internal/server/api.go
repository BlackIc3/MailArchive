package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mailarchive/internal/accounts"
	"mailarchive/internal/archive"
	"mailarchive/internal/catalog"
	"mailarchive/internal/config"
	"mailarchive/internal/export"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/i18n"
	"mailarchive/internal/imapx"
	"mailarchive/internal/jobs"
	"mailarchive/internal/platform"
	"mailarchive/internal/providers"
)

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/ping", s.ping)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("POST /api/settings/pick-folder", s.pickFolder)
	mux.HandleFunc("POST /api/open", s.openFolder)
	mux.HandleFunc("POST /api/quit", s.quit)

	mux.HandleFunc("GET /api/providers", s.listProviders)
	mux.HandleFunc("POST /api/providers/detect", s.detectProvider)

	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("POST /api/accounts", s.createAccount)
	mux.HandleFunc("POST /api/accounts/test", s.testAccount)
	mux.HandleFunc("PUT /api/accounts/{id}", s.updateAccount)
	mux.HandleFunc("DELETE /api/accounts/{id}", s.deleteAccount)
	mux.HandleFunc("GET /api/accounts/{id}/folders", s.listFolders)
	mux.HandleFunc("POST /api/accounts/{id}/discover", s.startDiscover)
	mux.HandleFunc("POST /api/accounts/{id}/archive", s.startArchive)
	mux.HandleFunc("POST /api/accounts/{id}/export", s.startExport)
	mux.HandleFunc("POST /api/accounts/{id}/verify", s.startVerify)

	s.explorerRoutes(mux)

	mux.HandleFunc("GET /api/jobs", s.listJobs)
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.cancelJob)
	mux.HandleFunc("GET /api/events", s.events)
}

func (s *Server) ping(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"app": "mailarchive", "version": s.d.Version})
}

func (s *Server) quit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	if s.d.Quit != nil {
		go func() { time.Sleep(200 * time.Millisecond); s.d.Quit() }()
	}
}

// --- settings ---------------------------------------------------------------

type settingsView struct {
	config.Settings
	ResolvedLanguage string `json:"resolvedLanguage"`
	Version          string `json:"version"`
	Dev              bool   `json:"dev"`
	DefaultExportDir string `json:"defaultExportDir"`
}

func (s *Server) settingsView(st config.Settings) settingsView {
	exportDir := config.DefaultExportDir()
	if s.d.Dev { // keep dev exports next to the dev archive (./.dev/export)
		exportDir = filepath.Join(filepath.Dir(st.ArchiveRoot), "export")
	}
	return settingsView{
		Settings: st, ResolvedLanguage: i18n.Resolve(st.Language), Version: s.d.Version, Dev: s.d.Dev,
		DefaultExportDir: exportDir,
	}
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsView(s.d.Settings.Get()))
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ArchiveRoot *string `json:"archiveRoot"`
		Language    *string `json:"language"`
		Theme       *string `json:"theme"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.ArchiveRoot != nil && len(s.d.Jobs.Running()) > 0 {
		writeErr(w, http.StatusConflict, "jobs_running", "")
		return
	}
	var code string
	st, err := s.d.Settings.Update(func(st *config.Settings) error {
		if req.Language != nil {
			if !config.ValidLanguage(*req.Language) {
				code = "invalid_language"
				return errors.New(*req.Language)
			}
			st.Language = *req.Language
		}
		if req.Theme != nil {
			if !config.ValidTheme(*req.Theme) {
				code = "invalid_theme"
				return errors.New(*req.Theme)
			}
			st.Theme = *req.Theme
		}
		if req.ArchiveRoot != nil {
			root, err := prepareArchiveRoot(*req.ArchiveRoot)
			if err != nil {
				code = "archive_root_invalid"
				return err
			}
			st.ArchiveRoot = root
		}
		return nil
	})
	if err != nil {
		if code == "" {
			code = "save_failed"
		}
		writeErr(w, http.StatusBadRequest, code, err.Error())
		return
	}
	if req.ArchiveRoot != nil && s.d.Index != nil {
		s.d.Index.CloseAll()
	}
	s.d.Accounts.SetRoot(st.ArchiveRoot)
	if s.d.OnSettingsChanged != nil {
		s.d.OnSettingsChanged(st)
	}
	s.d.Bus.Publish(jobs.Event{Type: "settings"})
	writeJSON(w, http.StatusOK, s.settingsView(st))
}

// prepareArchiveRoot validates the folder, creates it and checks that it's
// writable.
func prepareArchiveRoot(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return "", errors.New("path must be absolute")
	}
	p = filepath.Clean(p)
	if err := os.MkdirAll(p, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(p, ".write-test-*")
	if err != nil {
		return "", fmt.Errorf("folder is not writable: %w", err)
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return p, nil
}

func (s *Server) pickFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title string `json:"title"`
		Start string `json:"start"`
	}
	if !decode(w, r, &req) {
		return
	}
	start := req.Start
	if start == "" {
		start = s.d.Settings.Get().ArchiveRoot
	}
	path, err := platform.PickFolder(req.Title, start)
	switch {
	case errors.Is(err, platform.ErrCanceled):
		writeJSON(w, http.StatusOK, map[string]any{"canceled": true})
	case err != nil:
		writeErr(w, http.StatusNotImplemented, "picker_unavailable", err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]any{"path": path})
	}
}

// openFolder opens the archive root, an account folder or an account's
// export folder in the file manager. Arbitrary paths are deliberately not
// accepted.
func (s *Server) openFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID string `json:"accountId"`
		Export    bool   `json:"export"`
	}
	if !decode(w, r, &req) {
		return
	}
	target := s.d.Accounts.Root()
	if req.AccountID != "" {
		acc, err := s.d.Accounts.Get(req.AccountID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "account_not_found", "")
			return
		}
		target = s.d.Accounts.Dir(req.AccountID)
		if req.Export {
			if acc.ExportDir == "" {
				writeErr(w, http.StatusNotFound, "export_not_found", "")
				return
			}
			target = export.AccountDir(acc.ExportDir, exportName(acc))
		}
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		writeErr(w, http.StatusInternalServerError, "open_failed", err.Error())
		return
	}
	if err := platform.Open(target); err != nil {
		writeErr(w, http.StatusInternalServerError, "open_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- providers --------------------------------------------------------------

func (s *Server) listProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, providers.All())
}

func (s *Server) detectProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &req) {
		return
	}
	sug, ok := providers.Detect(r.Context(), req.Email)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid_email", "")
		return
	}
	writeJSON(w, http.StatusOK, sug)
}

// --- accounts ---------------------------------------------------------------

type accountView struct {
	accounts.Account
	HasPassword bool            `json:"hasPassword"`
	Summary     catalog.Summary `json:"summary"`
}

func (s *Server) view(ctx context.Context, a accounts.Account) accountView {
	v := accountView{Account: a, HasPassword: s.d.Secrets.Has(a.ID)}
	if sum, err := s.d.Accounts.Summary(ctx, a.ID); err == nil {
		v.Summary = sum
	}
	return v
}

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	list, err := s.d.Accounts.List()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	out := make([]accountView, 0, len(list))
	for _, a := range list {
		out = append(out, s.view(r.Context(), a))
	}
	writeJSON(w, http.StatusOK, out)
}

type accountRequest struct {
	Label    string       `json:"label"`
	Email    string       `json:"email"`
	PresetID string       `json:"presetId"`
	Server   imapx.Server `json:"server"`
	Password string       `json:"password"`
	MaxConns int          `json:"maxConns"`
}

func (req *accountRequest) normalize() {
	req.Label = strings.TrimSpace(req.Label)
	req.Email = strings.TrimSpace(req.Email)
	req.Server.Host = strings.TrimSpace(req.Server.Host)
	req.Server.Username = strings.TrimSpace(req.Server.Username)
	if req.Label == "" {
		req.Label = req.Email
	}
	if req.MaxConns < 0 {
		req.MaxConns = 0
	}
	if req.MaxConns > 16 {
		req.MaxConns = 16
	}
}

func (req *accountRequest) validate() *imapx.Error {
	if providers.Domain(req.Email) == "" {
		return &imapx.Error{Code: "invalid_email"}
	}
	if err := req.Server.Validate(); err != nil {
		return imapx.Classify(err)
	}
	return nil
}

func (s *Server) testAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		accountRequest
		AccountID string `json:"accountId"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.normalize()
	if err := req.Server.Validate(); err != nil {
		e := imapx.Classify(err)
		writeErr(w, http.StatusBadRequest, e.Code, e.Detail)
		return
	}
	pw := req.Password
	if pw == "" && req.AccountID != "" {
		pw, _ = s.d.Secrets.Get(req.AccountID)
	}
	if pw == "" {
		writeErr(w, http.StatusBadRequest, "password_missing", "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	start := time.Now()
	c, err := imapx.Connect(ctx, req.Server, pw)
	if err != nil {
		e := imapx.Classify(err)
		writeErr(w, http.StatusBadGateway, e.Code, e.Detail)
		return
	}
	caps := c.Raw().Caps()
	c.Close()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"latencyMs": time.Since(start).Milliseconds(),
		"idle":      caps.Has("IDLE"),
		"condstore": caps.Has("CONDSTORE"),
	})
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	var req accountRequest
	if !decode(w, r, &req) {
		return
	}
	req.normalize()
	if e := req.validate(); e != nil {
		writeErr(w, http.StatusBadRequest, e.Code, e.Detail)
		return
	}
	if req.Password == "" {
		writeErr(w, http.StatusBadRequest, "password_missing", "")
		return
	}
	a, err := s.d.Accounts.Create(accounts.Account{
		Label: req.Label, Email: req.Email, PresetID: req.PresetID, Server: req.Server, MaxConns: req.MaxConns,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "save_failed", err.Error())
		return
	}
	persisted, _ := s.d.Secrets.Set(a.ID, req.Password)
	s.d.Bus.Publish(jobs.Event{Type: "accounts"})
	writeJSON(w, http.StatusCreated, map[string]any{"account": s.view(r.Context(), a), "passwordPersisted": persisted})
}

func (s *Server) updateAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a, err := s.d.Accounts.Get(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "account_not_found", "")
		return
	}
	var req accountRequest
	if !decode(w, r, &req) {
		return
	}
	req.normalize()
	if e := req.validate(); e != nil {
		writeErr(w, http.StatusBadRequest, e.Code, e.Detail)
		return
	}
	a.Label, a.Email, a.PresetID, a.Server, a.MaxConns = req.Label, req.Email, req.PresetID, req.Server, req.MaxConns
	if err := s.d.Accounts.Update(a); err != nil {
		writeErr(w, http.StatusInternalServerError, "save_failed", err.Error())
		return
	}
	persisted := true
	if req.Password != "" {
		persisted, _ = s.d.Secrets.Set(a.ID, req.Password)
	}
	s.d.Bus.Publish(jobs.Event{Type: "accounts"})
	writeJSON(w, http.StatusOK, map[string]any{"account": s.view(r.Context(), a), "passwordPersisted": persisted})
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	for _, j := range s.d.Jobs.Running() {
		if j.AccountID == id {
			writeErr(w, http.StatusConflict, "jobs_running", "")
			return
		}
	}
	if s.d.Index != nil {
		s.d.Index.Close(s.d.Accounts.Dir(id)) // Windows can't delete open files
	}
	if err := s.d.Accounts.Delete(id); err != nil {
		if errors.Is(err, accounts.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "account_not_found", "")
			return
		}
		if errors.Is(err, fsutil.ErrLocked) {
			writeErr(w, http.StatusConflict, "archive_locked", "")
			return
		}
		writeErr(w, http.StatusInternalServerError, "delete_failed", err.Error())
		return
	}
	s.d.Secrets.Delete(id)
	slog.Info("account removed (including its local archive)", "account", id)
	s.d.Bus.Publish(jobs.Event{Type: "accounts"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listFolders(w http.ResponseWriter, r *http.Request) {
	c, err := s.d.Accounts.OpenCatalog(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "account_not_found", "")
		return
	}
	defer c.Close()
	folders, err := c.Folders(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "catalog_error", err.Error())
		return
	}
	if folders == nil {
		folders = []catalog.FolderInfo{}
	}
	writeJSON(w, http.StatusOK, folders)
}

// --- jobs -------------------------------------------------------------------

func (s *Server) startDiscover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.startJob(w, id, jobs.KindDiscover, archive.DiscoverJob(s.arch, id))
}

func (s *Server) startArchive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.startJob(w, id, jobs.KindArchive, archive.ArchiveJob(s.arch, id))
}

func (s *Server) startVerify(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.startJob(w, id, jobs.KindVerify, archive.VerifyJob(s.arch, id))
}

// startExport exports the local archive (no server access, no password
// needed) and remembers the destination for next time.
func (s *Server) startExport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	acc, err := s.d.Accounts.Get(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "account_not_found", "")
		return
	}
	var req struct {
		Destination string `json:"destination"`
	}
	if !decode(w, r, &req) {
		return
	}
	dest, err := prepareExportDir(req.Destination, s.d.Accounts.Root())
	if err != nil {
		writeErr(w, http.StatusBadRequest, "export_dir_invalid", err.Error())
		return
	}
	if acc.ExportDir != dest {
		acc.ExportDir = dest
		if err := s.d.Accounts.Update(acc); err != nil {
			writeErr(w, http.StatusInternalServerError, "save_failed", err.Error())
			return
		}
		s.d.Bus.Publish(jobs.Event{Type: "accounts"})
	}
	lang := i18n.Resolve(s.d.Settings.Get().Language)
	s.startJob(w, id, jobs.KindExport, export.Job(s.d.Accounts, id, dest, lang))
}

// exportName is the account's folder name inside an export destination.
func exportName(a accounts.Account) string {
	if a.Email != "" {
		return a.Email
	}
	return a.Label
}

// prepareExportDir validates and creates an export destination. Exporting
// into the archive's own account folders is refused (it would mix data).
func prepareExportDir(p, archiveRoot string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return "", errors.New("path must be absolute")
	}
	p = filepath.Clean(p)
	accountsDir := filepath.Join(archiveRoot, "accounts")
	if rel, err := filepath.Rel(accountsDir, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("must not be inside the archive's account folders")
	}
	return prepareArchiveRoot(p) // same checks: create + writable
}

func (s *Server) startJob(w http.ResponseWriter, id string, kind jobs.Kind, fn jobs.Func) {
	if _, err := s.d.Accounts.Get(id); err != nil {
		writeErr(w, http.StatusNotFound, "account_not_found", "")
		return
	}
	// Only discovery and archiving talk to the server.
	if (kind == jobs.KindDiscover || kind == jobs.KindArchive) && !s.d.Secrets.Has(id) {
		writeErr(w, http.StatusBadRequest, "password_missing", "")
		return
	}
	snap, err := s.d.Jobs.Start(kind, id, fn)
	if errors.Is(err, jobs.ErrBusy) {
		writeErr(w, http.StatusConflict, "jobs_running", "")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "start_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.d.Jobs.List())
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	if !s.d.Jobs.Cancel(r.PathValue("id")) {
		writeErr(w, http.StatusNotFound, "job_not_found", "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
