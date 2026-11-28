package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"

	"mailarchive/internal/imapx"
)

// driverName is a dedicated driver instance whose connection hook applies our
// pragmas. The database is opened by plain file path – never as a "file:"
// URI, where characters like '#', '?' or '%' in a folder name would change
// which file is opened.
const driverName = "mailarchive-sqlite"

func init() {
	drv := &sqlite.Driver{}
	drv.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		for _, p := range []string{
			"PRAGMA journal_mode=WAL",
			"PRAGMA busy_timeout=10000",
			"PRAGMA foreign_keys=ON",
			"PRAGMA synchronous=FULL",
			// macOS: make fsync a real flush to the medium (no-op elsewhere).
			"PRAGMA fullfsync=ON",
			"PRAGMA checkpoint_fullfsync=ON",
		} {
			if _, err := conn.ExecContext(context.Background(), p, nil); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
		return nil
	})
	sql.Register(driverName, drv)
}

const FileName = "catalog.sqlite"

// Catalog is an open catalog database.
type Catalog struct {
	db *sql.DB
}

// migrations are applied in order; PRAGMA user_version tracks progress.
var migrations = []string{
	// v1
	`
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);

CREATE TABLE folders (
	id                 INTEGER PRIMARY KEY,
	name               TEXT NOT NULL UNIQUE,
	delimiter          TEXT NOT NULL DEFAULT '',
	special_use        TEXT NOT NULL DEFAULT '',
	selectable         INTEGER NOT NULL DEFAULT 1,
	uid_validity       INTEGER NOT NULL DEFAULT 0,
	uid_next           INTEGER NOT NULL DEFAULT 0,
	server_messages    INTEGER NOT NULL DEFAULT 0,
	server_bytes       INTEGER NOT NULL DEFAULT 0,
	discover_error     TEXT NOT NULL DEFAULT '',
	present_on_server  INTEGER NOT NULL DEFAULT 1,
	last_discovered_at TEXT,
	last_synced_at     TEXT
);

CREATE TABLE blobs (
	sha256         BLOB PRIMARY KEY,
	pack_id        INTEGER NOT NULL,
	offset         INTEGER NOT NULL,
	record_len     INTEGER NOT NULL,
	raw_len        INTEGER NOT NULL,
	compressed_len INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE messages (
	folder_id     INTEGER NOT NULL REFERENCES folders(id),
	uid_validity  INTEGER NOT NULL,
	uid           INTEGER NOT NULL,
	sha256        BLOB NOT NULL REFERENCES blobs(sha256),
	internal_date TEXT,
	size          INTEGER NOT NULL,
	flags         TEXT NOT NULL DEFAULT '',
	archived_at   TEXT NOT NULL,
	PRIMARY KEY (folder_id, uid_validity, uid)
) WITHOUT ROWID;
CREATE INDEX messages_sha ON messages(sha256);

CREATE TABLE plan (
	folder_id    INTEGER NOT NULL REFERENCES folders(id),
	uid_validity INTEGER NOT NULL,
	uid          INTEGER NOT NULL,
	size         INTEGER NOT NULL,
	attempts     INTEGER NOT NULL DEFAULT 0,
	last_error   TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (folder_id, uid_validity, uid)
) WITHOUT ROWID;

CREATE TABLE jobs (
	id          TEXT PRIMARY KEY,
	kind        TEXT NOT NULL,
	state       TEXT NOT NULL,
	started_at  TEXT NOT NULL,
	finished_at TEXT,
	stats_json  TEXT NOT NULL DEFAULT '{}',
	error       TEXT NOT NULL DEFAULT ''
);
`,
	// v2: damage tracking (verify). A damaged blob keeps its rows – nothing
	// is forgotten – but counts as "not archived" so the next run downloads
	// the message again and replaces the location.
	`ALTER TABLE blobs ADD COLUMN damaged INTEGER NOT NULL DEFAULT 0;`,
	// v3: the server's UID list per folder from the last scan, so "not yet
	// archived" is computed exactly (counts alone are misleading once mail is
	// deleted on the server), and failure records that are kept as "lost"
	// instead of being deleted when the message disappears from the server.
	`
CREATE TABLE server_uids (
	folder_id    INTEGER NOT NULL REFERENCES folders(id),
	uid_validity INTEGER NOT NULL,
	uid          INTEGER NOT NULL,
	size         INTEGER NOT NULL,
	PRIMARY KEY (folder_id, uid_validity, uid)
) WITHOUT ROWID;
ALTER TABLE folders ADD COLUMN uids_known INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plan ADD COLUMN lost INTEGER NOT NULL DEFAULT 0;
`,
}

// ErrUnsupportedPath means the path can't be opened safely.
var ErrUnsupportedPath = errors.New("unsupported character '?' in path")

// Open opens (and creates/migrates) the catalog in dir.
func Open(dir string) (*Catalog, error) {
	path, err := filepath.Abs(filepath.Join(dir, FileName))
	if err != nil {
		return nil, err
	}
	// The driver splits a DSN at the first '?' (only possible on macOS/Linux;
	// Windows forbids it in paths). Refuse rather than open another file.
	for _, r := range path {
		if r == '?' {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedPath, path)
		}
	}
	db, err := sql.Open(driverName, path)
	if err != nil {
		return nil, err
	}
	c := &Catalog{db: db}
	if err := c.checkFile(path); err != nil {
		db.Close()
		return nil, err
	}
	if err := c.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("catalog %s: %w", path, err)
	}
	return c, nil
}

// checkFile makes sure SQLite opened exactly the intended file.
func (c *Catalog) checkFile(path string) error {
	var (
		seq        int
		name, file string
	)
	if err := c.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &file); err != nil {
		return err
	}
	want, err1 := os.Stat(path)
	got, err2 := os.Stat(file)
	if err1 != nil || err2 != nil || !os.SameFile(want, got) {
		return fmt.Errorf("catalog: opened %q instead of %q", file, path)
	}
	return nil
}

// StorageCode maps SQLite errors to UI codes ("" if err isn't one).
func StorageCode(err error) string {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return ""
	}
	switch se.Code() & 0xff {
	case 13: // SQLITE_FULL
		return "disk_full"
	case 11, 26: // SQLITE_CORRUPT, SQLITE_NOTADB
		return "archive_corrupt"
	case 8, 10, 14: // SQLITE_READONLY, SQLITE_IOERR, SQLITE_CANTOPEN
		return "storage_error"
	}
	return ""
}

func (c *Catalog) Close() error { return c.db.Close() }

func (c *Catalog) migrate() error {
	var version int
	if err := c.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("catalog schema v%d is newer than this app supports (v%d); please update MailArchive", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		tx, err := c.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration v%d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// FolderInfo is a folder as stored in the catalog, including archive stats.
// Pending counts are exact: messages from the last server scan that have no
// intact archived copy. UIDsKnown is false until the folder was scanned
// with this version.
type FolderInfo struct {
	imapx.Folder
	PresentOnServer  bool       `json:"presentOnServer"`
	ArchivedMessages int64      `json:"archivedMessages"` // all ever archived, incl. mail deleted on the server
	ArchivedBytes    int64      `json:"archivedBytes"`
	UIDsKnown        bool       `json:"uidsKnown"`
	PendingMessages  int64      `json:"pendingMessages"`
	PendingBytes     int64      `json:"pendingBytes"`
	FailedMessages   int64      `json:"failedMessages"`
	LastDiscoveredAt *time.Time `json:"lastDiscoveredAt,omitempty"`
	LastSyncedAt     *time.Time `json:"lastSyncedAt,omitempty"`
}

// SaveDiscovery upserts discovered folders and, for every folder present in
// uids, replaces its server UID list. Folders no longer on the server are
// kept (their archived mail stays valid) but flagged as not present.
func (c *Catalog) SaveDiscovery(ctx context.Context, folders []imapx.Folder, uids map[string][]imapx.MessageRef, at time.Time) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE folders SET present_on_server = 0`); err != nil {
		return err
	}
	ts := at.UTC().Format(time.RFC3339)
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO folders (name, delimiter, special_use, selectable, uid_validity, uid_next,
                     server_messages, server_bytes, discover_error, present_on_server, last_discovered_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
ON CONFLICT(name) DO UPDATE SET
	delimiter = excluded.delimiter, special_use = excluded.special_use,
	selectable = excluded.selectable, discover_error = excluded.discover_error,
	present_on_server = 1, last_discovered_at = excluded.last_discovered_at,
	-- A failed scan's numbers are unreliable: keep the previous ones, and
	-- the folder's state counts as unknown until a scan succeeds again.
	uid_validity    = CASE WHEN excluded.discover_error = '' THEN excluded.uid_validity    ELSE folders.uid_validity END,
	uid_next        = CASE WHEN excluded.discover_error = '' THEN excluded.uid_next        ELSE folders.uid_next END,
	server_messages = CASE WHEN excluded.discover_error = '' THEN excluded.server_messages ELSE folders.server_messages END,
	server_bytes    = CASE WHEN excluded.discover_error = '' THEN excluded.server_bytes    ELSE folders.server_bytes END,
	uids_known      = CASE WHEN excluded.discover_error = '' THEN folders.uids_known       ELSE 0 END`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range folders {
		if !f.Selectable {
			f.Error = "" // nothing to scan
		}
		if _, err := stmt.ExecContext(ctx, f.Name, f.Delimiter, f.SpecialUse, f.Selectable,
			f.UIDValidity, f.UIDNext, f.Messages, f.Bytes, f.Error, ts); err != nil {
			return err
		}
	}
	ins, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO server_uids (folder_id, uid_validity, uid, size) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	for _, f := range folders {
		refs, ok := uids[f.Name]
		if !ok || f.Error != "" {
			continue // not (successfully) scanned: keep the previous list
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM folders WHERE name = ?`, f.Name).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM server_uids WHERE folder_id = ?`, id); err != nil {
			return err
		}
		for _, r := range refs {
			if _, err := ins.ExecContext(ctx, id, f.UIDValidity, r.UID, r.Size); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE folders SET uids_known = 1 WHERE id = ?`, id); err != nil {
			return err
		}
	}
	// Folders that disappeared hold nothing on the server any more.
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_uids WHERE folder_id IN (SELECT id FROM folders WHERE present_on_server = 0)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE folders SET uids_known = 1 WHERE present_on_server = 0`); err != nil {
		return err
	}
	return tx.Commit()
}

// pendingSQL lists server messages (current UIDVALIDITY) without an intact
// archived copy.
const pendingSQL = `
SELECT s.folder_id, s.size FROM server_uids s
JOIN folders f ON f.id = s.folder_id AND f.uid_validity = s.uid_validity
LEFT JOIN messages m ON m.folder_id = s.folder_id AND m.uid_validity = s.uid_validity AND m.uid = s.uid
LEFT JOIN blobs b ON b.sha256 = m.sha256
WHERE m.uid IS NULL OR b.sha256 IS NULL OR b.damaged = 1`

// Folders returns all known folders with server and archive statistics.
func (c *Catalog) Folders(ctx context.Context) ([]FolderInfo, error) {
	rows, err := c.db.QueryContext(ctx, `
SELECT f.name, f.delimiter, f.special_use, f.selectable, f.uid_validity, f.uid_next,
       f.server_messages, f.server_bytes, f.discover_error, f.present_on_server,
       f.last_discovered_at, f.last_synced_at, f.uids_known,
       (SELECT COUNT(*) FROM messages m WHERE m.folder_id = f.id),
       (SELECT COALESCE(SUM(m.size), 0) FROM messages m WHERE m.folder_id = f.id),
       COALESCE(p.n, 0), COALESCE(p.bytes, 0),
       (SELECT COUNT(*) FROM plan WHERE plan.folder_id = f.id AND plan.lost = 0)
FROM folders f
LEFT JOIN (SELECT folder_id, COUNT(*) AS n, SUM(size) AS bytes FROM (`+pendingSQL+`) GROUP BY folder_id) p
       ON p.folder_id = f.id
ORDER BY CASE f.special_use WHEN '\Inbox' THEN 0 ELSE 1 END, f.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FolderInfo
	for rows.Next() {
		var (
			fi           FolderInfo
			disc, synced sql.NullString
		)
		if err := rows.Scan(&fi.Name, &fi.Delimiter, &fi.SpecialUse, &fi.Selectable, &fi.UIDValidity,
			&fi.UIDNext, &fi.Messages, &fi.Bytes, &fi.Error, &fi.PresentOnServer, &disc, &synced, &fi.UIDsKnown,
			&fi.ArchivedMessages, &fi.ArchivedBytes, &fi.PendingMessages, &fi.PendingBytes, &fi.FailedMessages); err != nil {
			return nil, err
		}
		fi.LastDiscoveredAt = parseTime(disc)
		fi.LastSyncedAt = parseTime(synced)
		out = append(out, fi)
	}
	return out, rows.Err()
}

// Summary aggregates an account's catalog for list views.
type Summary struct {
	Folders          int   `json:"folders"`
	ServerMessages   int64 `json:"serverMessages"`
	ServerBytes      int64 `json:"serverBytes"`
	ArchivedMessages int64 `json:"archivedMessages"`
	ArchivedBytes    int64 `json:"archivedBytes"`
	StoredBytes      int64 `json:"storedBytes"`     // compressed, deduplicated size on disk
	FailedMessages   int64 `json:"failedMessages"`  // could not be archived, retried next run
	LostMessages     int64 `json:"lostMessages"`    // could not be archived and are gone from the server
	DamagedMessages  int64 `json:"damagedMessages"` // found by verify, awaiting re-download
	// Exact "not yet archived" from the last server scan; only meaningful
	// when PendingKnown (every folder scanned successfully with this
	// version). A folder whose last scan failed makes it unknown.
	PendingKnown     bool       `json:"pendingKnown"`
	FolderErrors     int64      `json:"folderErrors"` // folders whose last scan failed
	PendingMessages  int64      `json:"pendingMessages"`
	PendingBytes     int64      `json:"pendingBytes"`
	LastDiscoveredAt *time.Time `json:"lastDiscoveredAt,omitempty"`
	LastSyncedAt     *time.Time `json:"lastSyncedAt,omitempty"`
}

func (c *Catalog) Summary(ctx context.Context) (Summary, error) {
	var (
		s            Summary
		disc, synced sql.NullString
	)
	err := c.db.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(SUM(server_messages), 0), COALESCE(SUM(server_bytes), 0),
       MAX(last_discovered_at), MAX(last_synced_at)
FROM folders WHERE present_on_server = 1 AND selectable = 1`).Scan(&s.Folders, &s.ServerMessages, &s.ServerBytes, &disc, &synced)
	if err != nil {
		return s, err
	}
	s.LastDiscoveredAt = parseTime(disc)
	s.LastSyncedAt = parseTime(synced)
	var unknown int64
	err = c.db.QueryRowContext(ctx, `
SELECT (SELECT COUNT(*) FROM messages), (SELECT COALESCE(SUM(size), 0) FROM messages),
       (SELECT COALESCE(SUM(record_len), 0) FROM blobs),
       (SELECT COUNT(*) FROM plan WHERE lost = 0), (SELECT COUNT(*) FROM plan WHERE lost = 1),
       (SELECT COUNT(*) FROM messages m JOIN blobs b ON b.sha256 = m.sha256 WHERE b.damaged = 1),
       (SELECT COUNT(*) FROM folders WHERE present_on_server = 1 AND selectable = 1
          AND (uids_known = 0 OR discover_error != '')),
       (SELECT COUNT(*) FROM (`+pendingSQL+`)), (SELECT COALESCE(SUM(size), 0) FROM (`+pendingSQL+`)),
       (SELECT COUNT(*) FROM folders WHERE present_on_server = 1 AND selectable = 1 AND discover_error != '')`).
		Scan(&s.ArchivedMessages, &s.ArchivedBytes, &s.StoredBytes, &s.FailedMessages, &s.LostMessages,
			&s.DamagedMessages, &unknown, &s.PendingMessages, &s.PendingBytes, &s.FolderErrors)
	s.PendingKnown = unknown == 0 && s.LastDiscoveredAt != nil
	return s, err
}

func parseTime(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, ns.String)
	if err != nil {
		return nil
	}
	return &t
}
