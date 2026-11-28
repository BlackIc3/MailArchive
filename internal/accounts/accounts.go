// Package accounts manages the account folders below <archiveRoot>/accounts.
// Each account folder is self-contained (account.json, catalog, packs), so an
// archive root can be copied to another computer and opened there.
package accounts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"mailarchive/internal/catalog"
	"mailarchive/internal/config"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/imapx"
)

const accountFile = "account.json"

var ErrNotFound = errors.New("account not found")

// Account is the persisted account description (never contains the password).
type Account struct {
	ID        string       `json:"id"`
	Label     string       `json:"label"`
	Email     string       `json:"email"`
	PresetID  string       `json:"presetId,omitempty"`
	Server    imapx.Server `json:"server"`
	MaxConns  int          `json:"maxConns,omitempty"`  // 0 = preset default
	ExportDir string       `json:"exportDir,omitempty"` // last export destination
	// Broken is set (only in listings) when account.json can't be read; the
	// archive is still on disk and must not be hidden from the user.
	Broken    string    `json:"broken,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Store reads and writes accounts below an archive root.
type Store struct {
	mu   sync.Mutex
	root string
}

func NewStore(archiveRoot string) *Store { return &Store{root: archiveRoot} }

// SetRoot switches to another archive root.
func (s *Store) SetRoot(root string) {
	s.mu.Lock()
	s.root = root
	s.mu.Unlock()
}

func (s *Store) Root() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.root
}

func (s *Store) accountsDir() string { return filepath.Join(s.Root(), "accounts") }

// Dir returns the folder of an account.
func (s *Store) Dir(id string) string { return filepath.Join(s.accountsDir(), id) }

// List returns all accounts, sorted by label.
func (s *Store) List() ([]Account, error) {
	entries, err := os.ReadDir(s.accountsDir())
	if errors.Is(err, os.ErrNotExist) {
		return []Account{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Account{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		a, err := s.Get(e.Name())
		switch {
		case err == nil:
		case errors.Is(err, ErrNotFound) && !holdsArchive(filepath.Join(s.accountsDir(), e.Name())):
			continue // not an account folder
		default:
			// account.json unreadable, missing, or the folder was renamed
			// (e.g. "… - Kopie"): an archive lives here, so show it.
			if err == nil || errors.Is(err, ErrNotFound) {
				err = errors.New("account settings missing or folder renamed")
			}
			a = Account{ID: e.Name(), Label: e.Name(), Broken: err.Error()}
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label) })
	return out, nil
}

// Get loads one account.
func (s *Store) Get(id string) (Account, error) {
	if !validID(id) {
		return Account{}, ErrNotFound
	}
	data, err := os.ReadFile(filepath.Join(s.Dir(id), accountFile))
	if errors.Is(err, os.ErrNotExist) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	var a Account
	if err := json.Unmarshal(data, &a); err != nil {
		return Account{}, err
	}
	a.ID = id // the folder name is authoritative
	return a, nil
}

// Create assigns an ID, creates the account folder and catalog.
// The account folder is created exclusively: an existing folder (another
// account's archive) is never reused, and on failure only the folder created
// by this call is removed.
func (s *Store) Create(a Account) (Account, error) {
	a.CreatedAt = time.Now().UTC()
	if err := os.MkdirAll(s.accountsDir(), 0o700); err != nil {
		return Account{}, err
	}
	var dir string
	for attempt := 0; ; attempt++ {
		a.ID = idGen(a.Email)
		dir = s.Dir(a.ID)
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) || attempt >= 20 {
			return Account{}, err
		}
	}
	cleanup := func() { os.RemoveAll(dir) } // ours alone: created exclusively above
	if err := os.Mkdir(filepath.Join(dir, "packs"), 0o700); err != nil {
		cleanup()
		return Account{}, err
	}
	if err := s.write(a); err != nil {
		cleanup()
		return Account{}, err
	}
	c, err := catalog.Open(dir)
	if err != nil {
		cleanup()
		return Account{}, err
	}
	c.Close()
	return a, nil
}

// Update overwrites account.json.
func (s *Store) Update(a Account) error {
	if _, err := s.Get(a.ID); err != nil {
		return err
	}
	return s.write(a)
}

func (s *Store) write(a Account) error {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(filepath.Join(s.Dir(a.ID), accountFile), data, 0o600)
}

// Delete removes the account folder including all archived mail. It refuses
// while another process is writing the archive.
func (s *Store) Delete(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	dir := s.Dir(id)
	unlock, err := fsutil.Lock(filepath.Join(dir, ".lock"))
	if err != nil {
		return err
	}
	// Remove everything while holding the lock, so no archive run can start
	// in between; only the lock file itself (which Windows can't delete
	// while it's open) and the empty folder go after releasing it.
	entries, err := os.ReadDir(dir)
	if err != nil {
		unlock()
		return err
	}
	for _, e := range entries {
		if e.Name() == ".lock" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			unlock()
			return err
		}
	}
	unlock()
	return os.RemoveAll(dir)
}

// holdsArchive reports whether dir contains archive data.
func holdsArchive(dir string) bool {
	for _, n := range []string{catalog.FileName, "packs"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

// OpenCatalog opens the account's catalog. The caller must close it.
func (s *Store) OpenCatalog(id string) (*catalog.Catalog, error) {
	if _, err := s.Get(id); err != nil {
		return nil, err
	}
	return catalog.Open(s.Dir(id))
}

// Summary returns the catalog summary of an account.
func (s *Store) Summary(ctx context.Context, id string) (catalog.Summary, error) {
	c, err := s.OpenCatalog(id)
	if err != nil {
		return catalog.Summary{}, err
	}
	defer c.Close()
	return c.Summary(ctx)
}

var (
	idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,80}$`)
	slugStrip = regexp.MustCompile(`[^a-z0-9]+`)
)

func validID(id string) bool { return idPattern.MatchString(id) }

// newID builds a readable, filesystem-safe id like "max-gmx-de-3f9a".
func newID(email string) string {
	slug := strings.Trim(slugStrip.ReplaceAllString(strings.ToLower(email), "-"), "-")
	if len(slug) > 60 {
		slug = slug[:60]
	}
	if slug == "" {
		slug = "account"
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%s", slug, hex.EncodeToString(b))
}

// idGen is replaceable in tests.
var idGen = newID
