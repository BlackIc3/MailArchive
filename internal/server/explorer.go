package server

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mailarchive/internal/catalog"
	"mailarchive/internal/export"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/index"
	"mailarchive/internal/jobs"
	"mailarchive/internal/pack"
)

func (s *Server) explorerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/accounts/{id}/index", s.indexStatus)
	mux.HandleFunc("POST /api/accounts/{id}/index", s.startIndex)
	mux.HandleFunc("POST /api/accounts/{id}/index/verify", s.startIndexVerify)
	mux.HandleFunc("DELETE /api/accounts/{id}/index", s.removeIndex)
	mux.HandleFunc("GET /api/accounts/{id}/index/folders", s.indexFolders)
	mux.HandleFunc("GET /api/accounts/{id}/search", s.search)
	mux.HandleFunc("GET /api/accounts/{id}/suggest", s.suggest)
	mux.HandleFunc("GET /api/accounts/{id}/stats", s.stats)
	mux.HandleFunc("GET /api/accounts/{id}/messages/{doc}", s.message)
	mux.HandleFunc("GET /api/accounts/{id}/messages/{doc}/parts/{part}", s.messagePart)
	mux.HandleFunc("GET /api/accounts/{id}/messages/{doc}/raw", s.messageRaw)
}

func (s *Server) accountDir(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if _, err := s.d.Accounts.Get(id); err != nil {
		writeErr(w, http.StatusNotFound, "account_not_found", "")
		return "", false
	}
	return s.d.Accounts.Dir(id), true
}

// openIndex returns the account's index or writes the error.
func (s *Server) openIndex(w http.ResponseWriter, r *http.Request) (*index.Index, bool) {
	dir, ok := s.accountDir(w, r)
	if !ok {
		return nil, false
	}
	ix, err := s.d.Index.Get(dir)
	switch {
	case errors.Is(err, index.ErrNoIndex):
		writeErr(w, http.StatusNotFound, "index_missing", "")
		return nil, false
	case errors.Is(err, index.ErrOldSchema):
		writeErr(w, http.StatusConflict, "index_outdated", "")
		return nil, false
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "index_error", err.Error())
		return nil, false
	}
	return ix, true
}

func (s *Server) indexStatus(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.accountDir(w, r)
	if !ok {
		return
	}
	st := index.Status{Exists: index.Exists(dir), SizeBytes: index.FileSize(dir)}
	if st.Exists {
		ix, err := s.d.Index.Get(dir)
		switch {
		case errors.Is(err, index.ErrOldSchema):
			st.NeedsRebuild = true
		case err != nil:
			st.NeedsRebuild, st.Error = true, err.Error()
		default:
			if st.Docs, st.BuiltAt, err = ix.Docs(r.Context()); err != nil {
				st.Error = err.Error()
			}
			if cat, err := s.d.Accounts.OpenCatalog(r.PathValue("id")); err == nil {
				if n, err := cat.IntactContentCount(r.Context()); err == nil && n > st.Docs {
					st.Missing = n - st.Docs
				}
				cat.Close()
			}
		}
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) startIndex(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.startJob(w, id, jobs.KindIndex, index.BuildJob(s.d.Index, s.d.Accounts, id))
}

func (s *Server) startIndexVerify(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.startJob(w, id, jobs.KindIndexVerify, index.VerifyJob(s.d.Index, s.d.Accounts, id))
}

// removeIndex deletes the search index; the archive is not touched.
func (s *Server) removeIndex(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, ok := s.accountDir(w, r)
	if !ok {
		return
	}
	for _, j := range s.d.Jobs.Running() {
		if j.AccountID == id {
			writeErr(w, http.StatusConflict, "jobs_running", "")
			return
		}
	}
	unlock, err := fsutil.Lock(filepath.Join(dir, index.LockFile))
	if err != nil {
		writeErr(w, http.StatusConflict, "archive_locked", err.Error())
		return
	}
	defer unlock()
	s.d.Index.Close(dir)
	if err := index.Remove(dir); err != nil {
		writeErr(w, http.StatusInternalServerError, "delete_failed", err.Error())
		return
	}
	s.d.Bus.Publish(jobs.Event{Type: "accounts"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) indexFolders(w http.ResponseWriter, r *http.Request) {
	ix, ok := s.openIndex(w, r)
	if !ok {
		return
	}
	fs, err := ix.Folders(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "index_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, fs)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	ix, ok := s.openIndex(w, r)
	if !ok {
		return
	}
	v := r.URL.Query()
	q := index.Query{
		Text: v.Get("q"), From: v.Get("from"), To: v.Get("to"), Subject: v.Get("subject"),
		Body: v.Get("body"), File: v.Get("file"), Cursor: v.Get("cursor"),
		HasAttachments: v.Get("attachments") == "1", Ascending: v.Get("sort") == "asc",
	}
	for _, f := range strings.Split(v.Get("folders"), ",") {
		if id, err := strconv.ParseInt(f, 10, 64); err == nil {
			q.FolderIDs = append(q.FolderIDs, id)
		}
	}
	q.After = parseDay(v.Get("after"), 0)
	q.Before = parseDay(v.Get("before"), 1) // inclusive end day
	q.MinSize, _ = strconv.ParseInt(v.Get("minSize"), 10, 64)
	q.MaxSize, _ = strconv.ParseInt(v.Get("maxSize"), 10, 64)
	q.Limit, _ = strconv.Atoi(v.Get("limit"))
	res, err := ix.Search(r.Context(), q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "search_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// parseDay parses YYYY-MM-DD in local time, plus addDays.
func parseDay(s string, addDays int) time.Time {
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return time.Time{}
	}
	return t.AddDate(0, 0, addDays)
}

func (s *Server) suggest(w http.ResponseWriter, r *http.Request) {
	ix, ok := s.openIndex(w, r)
	if !ok {
		return
	}
	v := r.URL.Query()
	limit, _ := strconv.Atoi(v.Get("limit"))
	out, err := ix.Suggest(r.Context(), v.Get("q"), v.Get("role"), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "search_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	ix, ok := s.openIndex(w, r)
	if !ok {
		return
	}
	acc, _ := s.d.Accounts.Get(r.PathValue("id"))
	v := r.URL.Query()
	sc := index.StatsScope{Self: acc.Email}
	sc.Year, _ = strconv.Atoi(v.Get("year"))
	sc.FolderID, _ = strconv.ParseInt(v.Get("folder"), 10, 64)
	st, err := ix.Stats(r.Context(), sc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "search_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// loadMessage reads a document's original bytes from the archive (verified
// against its fingerprint).
func (s *Server) loadMessage(w http.ResponseWriter, r *http.Request) (index.Doc, []byte, bool) {
	ix, ok := s.openIndex(w, r)
	if !ok {
		return index.Doc{}, nil, false
	}
	docID, err := strconv.ParseInt(r.PathValue("doc"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "")
		return index.Doc{}, nil, false
	}
	doc, err := ix.Doc(r.Context(), docID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "message_not_found", "")
		return index.Doc{}, nil, false
	}
	id := r.PathValue("id")
	cat, err := s.d.Accounts.OpenCatalog(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "catalog_error", err.Error())
		return index.Doc{}, nil, false
	}
	defer cat.Close()
	loc, err := cat.Blob(r.Context(), doc.SHA256)
	if errors.Is(err, catalog.ErrBlobNotFound) {
		writeErr(w, http.StatusNotFound, "message_damaged", "")
		return index.Doc{}, nil, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "catalog_error", err.Error())
		return index.Doc{}, nil, false
	}
	raw, err := pack.ReadMessage(filepath.Join(s.d.Accounts.Dir(id), "packs"),
		pack.Location{PackID: loc.PackID, Offset: loc.Offset, RecordLen: loc.RecordLen}, doc.SHA256)
	if err != nil {
		code := "storage_error"
		if errors.Is(err, pack.ErrCorrupt) {
			code = "message_damaged"
		}
		writeErr(w, http.StatusInternalServerError, code, err.Error())
		return index.Doc{}, nil, false
	}
	return doc, raw, true
}

type messageView struct {
	ID            int64         `json:"id"`
	Folders       []int64       `json:"folders"`
	Flags         []string      `json:"flags"`
	Size          int64         `json:"size"`
	Parsed        *index.Parsed `json:"message"`
	HTML          string        `json:"html,omitempty"` // prepared (safe) HTML body
	BlockedImages int           `json:"blockedImages"`
	Attachments   []index.Part  `json:"attachments"`
	FileName      string        `json:"fileName"` // suggested .eml name
}

func (s *Server) message(w http.ResponseWriter, r *http.Request) {
	doc, raw, ok := s.loadMessage(w, r)
	if !ok {
		return
	}
	p, err := index.Parse(raw)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "parse_failed", err.Error())
		return
	}
	v := messageView{ID: doc.ID, Folders: doc.Folders, Flags: doc.Flags, Size: int64(len(raw)), Parsed: p, Attachments: p.Attachments()}
	if v.Attachments == nil {
		v.Attachments = []index.Part{}
	}
	if p.HTML != "" {
		cids := map[string]int{}
		for _, pt := range p.Parts {
			if pt.ContentID != "" {
				cids[pt.ContentID] = pt.Index
			}
		}
		base := fmt.Sprintf("/api/accounts/%s/messages/%d/parts/", url.PathEscape(r.PathValue("id")), doc.ID)
		v.HTML, v.BlockedImages = index.PrepareHTML(p.HTML, func(cid string) string {
			if i, ok := cids[cid]; ok {
				return base + strconv.Itoa(i)
			}
			return ""
		}, r.URL.Query().Get("images") == "1")
	}
	v.FileName = export.FileNameFor(p.Date, p.Subject, doc.SHA256)
	writeJSON(w, http.StatusOK, v)
}

// inlineTypes may be shown in the browser; everything else is a download.
// SVG is deliberately not inline (it can carry scripts).
var inlineTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/bmp": true,
}

func (s *Server) messagePart(w http.ResponseWriter, r *http.Request) {
	_, raw, ok := s.loadMessage(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("part"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "")
		return
	}
	pt, data, err := index.ExtractPart(raw, n)
	if err != nil {
		writeErr(w, http.StatusNotFound, "part_not_found", err.Error())
		return
	}
	name := pt.Filename
	if name == "" {
		name = fmt.Sprintf("part-%d", n)
	}
	h := w.Header()
	// Attachments never run in our origin: no inline HTML/SVG/PDF, a
	// sandboxing CSP, no sniffing.
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	disp := "attachment"
	ctype := "application/octet-stream"
	if inlineTypes[pt.ContentType] && r.URL.Query().Get("download") != "1" {
		disp, ctype = "inline", pt.ContentType
	}
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

// messageRaw downloads the original message as .eml.
func (s *Server) messageRaw(w http.ResponseWriter, r *http.Request) {
	doc, raw, ok := s.loadMessage(w, r)
	if !ok {
		return
	}
	p, _ := index.Parse(raw)
	name := "message.eml"
	if p != nil {
		name = export.FileNameFor(p.Date, p.Subject, doc.SHA256)
	}
	h := w.Header()
	h.Set("Content-Type", "message/rfc822")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Content-Length", strconv.Itoa(len(raw)))
	w.Write(raw)
}
