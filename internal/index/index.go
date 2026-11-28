// Package index is the optional search index of an account:
// a separate SQLite database (<account>/index.sqlite) built from the local
// archive only. It can be deleted and rebuilt at any time; the archive never
// depends on it.
package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

const (
	FileName      = "index.sqlite"
	LockFile      = ".index.lock"
	schemaVersion = 1
	driverName    = "mailarchive-index"
)

var (
	// ErrNoIndex means the account has no search index (yet).
	ErrNoIndex = errors.New("no search index")
	// ErrOldSchema means the index was built by another version and must be
	// rebuilt.
	ErrOldSchema = errors.New("search index must be rebuilt for this version")
)

func init() {
	drv := &sqlite.Driver{}
	drv.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		for _, p := range []string{
			"PRAGMA journal_mode=WAL",
			"PRAGMA busy_timeout=10000",
			// Rebuildable data: favour speed over durability.
			"PRAGMA synchronous=NORMAL",
			"PRAGMA temp_store=MEMORY",
			"PRAGMA cache_size=-65536",   // 64 MB page cache
			"PRAGMA mmap_size=268435456", // 256 MB memory-mapped reads
			"PRAGMA foreign_keys=ON",
		} {
			if _, err := conn.ExecContext(context.Background(), p, nil); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
		return nil
	})
	sqlDriverRegister(drv)
}

var registerOnce sync.Once

func sqlDriverRegister(drv *sqlite.Driver) {
	registerOnce.Do(func() { sql.Register(driverName, drv) })
}

const schema = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE folders (
	id          INTEGER PRIMARY KEY, -- the catalog's folder id
	name        TEXT NOT NULL,
	delimiter   TEXT NOT NULL DEFAULT '',
	special_use TEXT NOT NULL DEFAULT ''
);
-- One document per distinct message content (a mail in two folders is one
-- document with two locations).
CREATE TABLE docs (
	id          INTEGER PRIMARY KEY,
	sha256      BLOB NOT NULL UNIQUE,
	date        INTEGER NOT NULL, -- unix seconds
	from_addr   TEXT NOT NULL DEFAULT '',
	from_name   TEXT NOT NULL DEFAULT '',
	to_summary  TEXT NOT NULL DEFAULT '',
	subject     TEXT NOT NULL DEFAULT '',
	snippet     TEXT NOT NULL DEFAULT '',
	size        INTEGER NOT NULL,
	attachments INTEGER NOT NULL DEFAULT 0,
	message_id  TEXT NOT NULL DEFAULT '',
	problems    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX docs_date ON docs(date, id);
CREATE INDEX docs_size ON docs(size);
CREATE TABLE locations (
	doc_id       INTEGER NOT NULL,
	folder_id    INTEGER NOT NULL,
	uid_validity INTEGER NOT NULL,
	uid          INTEGER NOT NULL,
	flags        TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (folder_id, uid_validity, uid)
) WITHOUT ROWID;
CREATE INDEX locations_doc ON locations(doc_id, folder_id);
CREATE TABLE addresses (
	id       INTEGER PRIMARY KEY,
	addr     TEXT NOT NULL UNIQUE,
	name     TEXT NOT NULL DEFAULT '',
	sent     INTEGER NOT NULL DEFAULT 0, -- as sender
	received INTEGER NOT NULL DEFAULT 0  -- as recipient
);
CREATE TABLE doc_addresses (
	addr_id INTEGER NOT NULL,
	role    INTEGER NOT NULL, -- 1 from, 2 to, 3 cc, 4 bcc
	doc_id  INTEGER NOT NULL,
	PRIMARY KEY (addr_id, role, doc_id)
) WITHOUT ROWID;
CREATE INDEX doc_addresses_doc ON doc_addresses(doc_id);
CREATE TABLE attachments (
	doc_id   INTEGER NOT NULL,
	part     INTEGER NOT NULL,
	filename TEXT NOT NULL,
	mime     TEXT NOT NULL,
	size     INTEGER NOT NULL,
	PRIMARY KEY (doc_id, part)
) WITHOUT ROWID;
-- Words and word prefixes (umlaut-insensitive) over everything …
CREATE VIRTUAL TABLE fts USING fts5(subject, sender, recipients, body, files,
	tokenize = 'unicode61 remove_diacritics 2', prefix = '2 3',
	content = '', contentless_delete = 1);
-- … plus substrings ("rechnung" in "Stromrechnung") over the short fields.
CREATE VIRTUAL TABLE tri USING fts5(subject, sender, recipients, files,
	tokenize = 'trigram remove_diacritics 1',
	content = '', contentless_delete = 1);
`

// Index is an open search index.
type Index struct {
	db   *sql.DB
	path string
}

// Path returns the index file of an account folder.
func Path(accountDir string) string { return filepath.Join(accountDir, FileName) }

// Exists reports whether an index file is present.
func Exists(accountDir string) bool {
	_, err := os.Stat(Path(accountDir))
	return err == nil
}

// Open opens the index; create makes a new, empty one if there is none.
func Open(accountDir string, create bool) (*Index, error) {
	path, err := filepath.Abs(Path(accountDir))
	if err != nil {
		return nil, err
	}
	if strings.ContainsRune(path, '?') {
		return nil, fmt.Errorf("unsupported character '?' in path %s", path)
	}
	if !create && !Exists(accountDir) {
		return nil, ErrNoIndex
	}
	db, err := sql.Open(driverName, path)
	if err != nil {
		return nil, err
	}
	ix := &Index{db: db, path: path}
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		db.Close()
		return nil, err
	}
	switch {
	case v == 0 && create:
		if err := ix.createSchema(); err != nil {
			db.Close()
			return nil, err
		}
	case v == 0:
		db.Close()
		return nil, ErrNoIndex
	case v != schemaVersion:
		db.Close()
		return nil, ErrOldSchema
	}
	return ix, nil
}

func (ix *Index) createSchema() error {
	tx, err := ix.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return fmt.Errorf("index schema: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func (ix *Index) Close() error { return ix.db.Close() }

// Remove deletes the index files of an account. The archive is untouched.
// The caller must have closed all handles.
func Remove(accountDir string) error {
	var first error
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(Path(accountDir) + suffix); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

// Status describes the index for the UI.
type Status struct {
	Exists       bool       `json:"exists"`
	NeedsRebuild bool       `json:"needsRebuild,omitempty"` // other schema version or unreadable
	Docs         int64      `json:"docs"`
	SizeBytes    int64      `json:"sizeBytes"`
	BuiltAt      *time.Time `json:"builtAt,omitempty"`
	Missing      int64      `json:"missing"` // archived contents not in the index yet (estimate)
	Error        string     `json:"error,omitempty"`
}

// FileSize sums the index files on disk.
func FileSize(accountDir string) int64 {
	var n int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if st, err := os.Stat(Path(accountDir) + suffix); err == nil {
			n += st.Size()
		}
	}
	return n
}

// Docs returns the number of indexed documents and the build time.
func (ix *Index) Docs(ctx context.Context) (int64, *time.Time, error) {
	var n int64
	if err := ix.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM docs`).Scan(&n); err != nil {
		return 0, nil, err
	}
	var built string
	_ = ix.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'built_at'`).Scan(&built)
	if t, err := time.Parse(time.RFC3339, built); err == nil {
		return n, &t, nil
	}
	return n, nil, nil
}

// Manager keeps one open handle per account (reads benefit from SQLite's
// page cache) and closes them before an index is removed or rebuilt.
type Manager struct {
	mu   sync.Mutex
	open map[string]*Index
}

func NewManager() *Manager { return &Manager{open: map[string]*Index{}} }

// Get returns an open handle, or ErrNoIndex / ErrOldSchema.
func (m *Manager) Get(accountDir string) (*Index, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ix, ok := m.open[accountDir]; ok {
		if Exists(accountDir) {
			return ix, nil
		}
		ix.Close()
		delete(m.open, accountDir)
	}
	ix, err := Open(accountDir, false)
	if err != nil {
		return nil, err
	}
	m.open[accountDir] = ix
	return ix, nil
}

// OpenOrCreate returns a handle, creating an empty index if there is none.
// An index of another schema version is removed and recreated (it is only a
// derived copy of the archive).
func (m *Manager) OpenOrCreate(accountDir string) (*Index, error) {
	if ix, err := m.Get(accountDir); err == nil {
		return ix, nil
	} else if errors.Is(err, ErrOldSchema) {
		if err := Remove(accountDir); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, ErrNoIndex) {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ix, err := Open(accountDir, true)
	if err != nil {
		return nil, err
	}
	m.open[accountDir] = ix
	return ix, nil
}

// Close closes the handle of an account (before removal or rebuild).
func (m *Manager) Close(accountDir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ix, ok := m.open[accountDir]; ok {
		ix.Close()
		delete(m.open, accountDir)
	}
}

// CloseAll closes every handle.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, ix := range m.open {
		ix.Close()
		delete(m.open, k)
	}
}
