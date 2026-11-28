package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mailarchive/internal/accounts"
	"mailarchive/internal/config"
	"mailarchive/internal/jobs"
	"mailarchive/internal/secrets"
)

func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	st, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	bus := jobs.NewBus()
	return New(Deps{
		Version:  "test",
		Settings: st,
		Accounts: accounts.NewStore(dir),
		Secrets:  secrets.New("MailArchive-test"),
		Jobs:     jobs.NewManager(bus, func(error) jobs.JobError { return jobs.JobError{Code: "x"} }),
		Bus:      bus,
	}, 47321).Handler()
}

func TestGuard(t *testing.T) {
	h := newTestServer(t)
	cases := []struct {
		name, method, host, origin, ctype string
		want                              int
	}{
		{"get ok", "GET", "127.0.0.1:47321", "", "", http.StatusOK},
		{"localhost ok", "GET", "localhost:47321", "", "", http.StatusOK},
		{"dns rebinding", "GET", "evil.example:47321", "", "", http.StatusForbidden},
		{"wrong port", "GET", "127.0.0.1:8080", "", "", http.StatusForbidden},
		{"post no origin", "POST", "127.0.0.1:47321", "", "application/json", http.StatusForbidden},
		{"post foreign origin", "POST", "127.0.0.1:47321", "https://evil.example", "application/json", http.StatusForbidden},
		{"post form (csrf)", "POST", "127.0.0.1:47321", "http://127.0.0.1:47321", "application/x-www-form-urlencoded", http.StatusUnsupportedMediaType},
		{"post ok", "POST", "127.0.0.1:47321", "http://127.0.0.1:47321", "application/json", http.StatusOK},
	}
	for _, c := range cases {
		path := "/api/ping"
		var body *strings.Reader
		if c.method == "POST" {
			path = "/api/providers/detect"
			body = strings.NewReader(`{"email":"max@gmx.de"}`)
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(c.method, path, body)
		req.Host = c.host
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.ctype != "" {
			req.Header.Set("Content-Type", c.ctype)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: got %d, want %d (%s)", c.name, rec.Code, c.want, rec.Body.String())
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: CORS header must never be set", c.name)
		}
	}
}

func TestThemeSetting(t *testing.T) {
	h := newTestServer(t)
	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PUT", "/api/settings", strings.NewReader(body))
		req.Host = "127.0.0.1:47321"
		req.Header.Set("Origin", "http://127.0.0.1:47321")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := put(`{"theme":"dark"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"theme":"dark"`) {
		t.Fatalf("set dark: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"theme":"purple"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_theme") {
		t.Fatalf("invalid theme accepted: %d %s", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest("GET", "/api/settings", nil)
	req.Host = "127.0.0.1:47321"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"theme":"dark"`) {
		t.Fatalf("theme not kept after invalid update: %s", rec.Body.String())
	}
}
