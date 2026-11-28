package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// FolderIDs maps folder names to their catalog ids.
func (c *Catalog) FolderIDs(ctx context.Context) (map[string]int64, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT id, name FROM folders`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var (
			id   int64
			name string
		)
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[name] = id
	}
	return out, rows.Err()
}

// ArchivedUIDs returns the UIDs of a folder (for one UIDVALIDITY) that are
// already archived intact. Messages whose stored copy is damaged are left
// out, so they get downloaded again.
func (c *Catalog) ArchivedUIDs(ctx context.Context, folderID int64, uidValidity uint32) (map[uint32]struct{}, error) {
	rows, err := c.db.QueryContext(ctx,
		`SELECT m.uid FROM messages m JOIN blobs b ON b.sha256 = m.sha256
		 WHERE m.folder_id = ? AND m.uid_validity = ? AND b.damaged = 0`, folderID, uidValidity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint32]struct{}{}
	for rows.Next() {
		var uid uint32
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out[uid] = struct{}{}
	}
	return out, rows.Err()
}

// KnownBlobs returns the hashes of all intact stored messages (for dedup; a
// damaged copy must never be reused).
func (c *Catalog) KnownBlobs(ctx context.Context) (map[[sha256.Size]byte]struct{}, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT sha256 FROM blobs WHERE damaged = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[sha256.Size]byte]struct{}{}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var k [sha256.Size]byte
		copy(k[:], b)
		out[k] = struct{}{}
	}
	return out, rows.Err()
}

// PackEnds returns, per pack id, the end offset of the last committed record.
func (c *Catalog) PackEnds(ctx context.Context) (map[int]int64, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT pack_id, MAX(offset + record_len) FROM blobs GROUP BY pack_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int64{}
	for rows.Next() {
		var (
			id  int
			end int64
		)
		if err := rows.Scan(&id, &end); err != nil {
			return nil, err
		}
		out[id] = end
	}
	return out, rows.Err()
}

// BlobRow is a newly written pack record.
type BlobRow struct {
	SHA256        [sha256.Size]byte
	PackID        int
	Offset        int64
	RecordLen     int64
	RawLen        int64
	CompressedLen int64
}

// MessageRow maps a (folder, UID) to a blob.
type MessageRow struct {
	FolderID     int64
	UIDValidity  uint32
	UID          uint32
	SHA256       [sha256.Size]byte
	InternalDate time.Time
	Size         int64
	Flags        []string
}

// CommitBatch stores new blobs and message mappings in one transaction and
// clears their failure records. The pack data must be fsynced before.
func (c *Catalog) CommitBatch(ctx context.Context, blobs []BlobRow, msgs []MessageRow) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(blobs) > 0 {
		st, err := tx.PrepareContext(ctx, `INSERT INTO blobs
			(sha256, pack_id, offset, record_len, raw_len, compressed_len) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(sha256) DO UPDATE SET pack_id = excluded.pack_id, offset = excluded.offset,
				record_len = excluded.record_len, raw_len = excluded.raw_len,
				compressed_len = excluded.compressed_len, damaged = 0
			WHERE blobs.damaged = 1`)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, b := range blobs {
			if _, err := st.ExecContext(ctx, b.SHA256[:], b.PackID, b.Offset, b.RecordLen, b.RawLen, b.CompressedLen); err != nil {
				return err
			}
		}
	}
	if len(msgs) > 0 {
		st, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO messages
			(folder_id, uid_validity, uid, sha256, internal_date, size, flags, archived_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer st.Close()
		del, err := tx.PrepareContext(ctx, `DELETE FROM plan WHERE folder_id = ? AND uid_validity = ? AND uid = ?`)
		if err != nil {
			return err
		}
		defer del.Close()
		now := time.Now().UTC().Format(time.RFC3339)
		for _, m := range msgs {
			var idate any
			if !m.InternalDate.IsZero() {
				idate = m.InternalDate.UTC().Format(time.RFC3339)
			}
			if _, err := st.ExecContext(ctx, m.FolderID, m.UIDValidity, m.UID, m.SHA256[:], idate,
				m.Size, strings.Join(m.Flags, " "), now); err != nil {
				return err
			}
			if _, err := del.ExecContext(ctx, m.FolderID, m.UIDValidity, m.UID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// RecordFailure remembers that a message could not be archived.
func (c *Catalog) RecordFailure(ctx context.Context, folderID int64, uidValidity, uid uint32, size int64, msg string) error {
	_, err := c.db.ExecContext(ctx, `
INSERT INTO plan (folder_id, uid_validity, uid, size, attempts, last_error) VALUES (?, ?, ?, ?, 1, ?)
ON CONFLICT(folder_id, uid_validity, uid) DO UPDATE SET attempts = attempts + 1, last_error = excluded.last_error, lost = 0`,
		folderID, uidValidity, uid, size, msg)
	return err
}

// MarkSynced records that a folder was fully processed by an archive run.
func (c *Catalog) MarkSynced(ctx context.Context, folderID int64, at time.Time) error {
	_, err := c.db.ExecContext(ctx, `UPDATE folders SET last_synced_at = ? WHERE id = ?`,
		at.UTC().Format(time.RFC3339), folderID)
	return err
}

// JobRecord is one entry of the job history.
type JobRecord struct {
	ID, Kind, State string
	StartedAt       time.Time
	FinishedAt      time.Time
	StatsJSON       string
	Error           string
}

// SaveJob inserts or updates a job history row.
func (c *Catalog) SaveJob(ctx context.Context, j JobRecord) error {
	var finished any
	if !j.FinishedAt.IsZero() {
		finished = j.FinishedAt.UTC().Format(time.RFC3339)
	}
	if j.StatsJSON == "" {
		j.StatsJSON = "{}"
	}
	_, err := c.db.ExecContext(ctx, `
INSERT INTO jobs (id, kind, state, started_at, finished_at, stats_json, error) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET state = excluded.state, finished_at = excluded.finished_at,
	stats_json = excluded.stats_json, error = excluded.error`,
		j.ID, j.Kind, j.State, j.StartedAt.UTC().Format(time.RFC3339), finished, j.StatsJSON, j.Error)
	return err
}

// ExportItem is one archived message with its location in the packs.
type ExportItem struct {
	Folder       string
	Delimiter    string
	UID          uint32
	SHA256       [sha256.Size]byte
	InternalDate time.Time
	Size         int64
	PackID       int
	Offset       int64
	RecordLen    int64
}

// ExportTotals counts the messages ExportItems will return.
func (c *Catalog) ExportTotals(ctx context.Context) (messages, bytes int64, err error) {
	err = c.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size), 0) FROM messages`).Scan(&messages, &bytes)
	return
}

// ExportItems calls fn for every archived (folder, message), ordered by pack
// position so the packs are read sequentially. A message whose stored data
// is missing is still reported (PackID 0) so it can't be skipped silently.
func (c *Catalog) ExportItems(ctx context.Context, fn func(ExportItem) error) error {
	rows, err := c.db.QueryContext(ctx, `
SELECT f.name, f.delimiter, m.uid, m.sha256, COALESCE(m.internal_date, ''), m.size,
       COALESCE(b.pack_id, 0), COALESCE(b.offset, 0), COALESCE(b.record_len, 0)
FROM messages m
JOIN folders f ON f.id = m.folder_id
LEFT JOIN blobs b ON b.sha256 = m.sha256
ORDER BY b.pack_id, b.offset, f.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			it    ExportItem
			sha   []byte
			idate string
		)
		if err := rows.Scan(&it.Folder, &it.Delimiter, &it.UID, &sha, &idate, &it.Size,
			&it.PackID, &it.Offset, &it.RecordLen); err != nil {
			return err
		}
		copy(it.SHA256[:], sha)
		if idate != "" {
			it.InternalDate, _ = time.Parse(time.RFC3339, idate)
		}
		if err := fn(it); err != nil {
			return err
		}
	}
	return rows.Err()
}

// PrunePlan marks failure records as "lost" when their message is no longer
// on the server (or its folder vanished); records of an old UIDVALIDITY are
// dropped because the folder's mail is planned again under the new one.
// They are kept – and shown – so a mail that never made it into the archive
// doesn't silently disappear from view.
func (c *Catalog) PrunePlan(ctx context.Context, folderID int64, uidValidity uint32, present map[uint32]struct{}) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE plan SET lost = 1 WHERE lost = 0 AND folder_id IN (SELECT id FROM folders WHERE present_on_server = 0)`); err != nil {
		return err
	}
	// After the server renumbered the folder (new UIDVALIDITY), every mail
	// in it is planned again under its new UID – if one still can't be
	// archived it gets a new record. The old records point to numbers that
	// no longer exist; keeping them would wrongly report mail as "lost".
	if _, err := tx.ExecContext(ctx, `DELETE FROM plan WHERE folder_id = ? AND uid_validity != ?`, folderID, uidValidity); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT uid, lost FROM plan WHERE folder_id = ? AND uid_validity = ?`, folderID, uidValidity)
	if err != nil {
		return err
	}
	var gone, back []uint32
	for rows.Next() {
		var (
			uid  uint32
			lost bool
		)
		if err := rows.Scan(&uid, &lost); err != nil {
			rows.Close()
			return err
		}
		_, there := present[uid]
		switch {
		case !there && !lost:
			gone = append(gone, uid)
		case there && lost:
			back = append(back, uid) // reappeared: retry it again
		}
	}
	rows.Close()
	for _, list := range []struct {
		uids []uint32
		lost int
	}{{gone, 1}, {back, 0}} {
		for _, uid := range list.uids {
			if _, err := tx.ExecContext(ctx, `UPDATE plan SET lost = ? WHERE folder_id = ? AND uid_validity = ? AND uid = ?`,
				list.lost, folderID, uidValidity, uid); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// MarkPackDamaged marks every blob of a pack that ends beyond validEnd as
// damaged (validEnd 0: the whole pack is missing). Rows are kept.
func (c *Catalog) MarkPackDamaged(ctx context.Context, packID int, validEnd int64) (int64, error) {
	res, err := c.db.ExecContext(ctx, `UPDATE blobs SET damaged = 1 WHERE pack_id = ? AND offset + record_len > ? AND damaged = 0`, packID, validEnd)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RecoveredRecord is a pack record found during recovery that the catalog
// didn't know (see pack.OpenWriter).
type RecoveredRecord struct {
	Folder     string
	Delimiter  string
	MessageRow // FolderID is filled in by CommitRecovered
	Blob       BlobRow
}

// CommitRecovered registers recovered records in one transaction, creating
// folder rows as needed (marked "not on server" until the next discovery).
func (c *Catalog) CommitRecovered(ctx context.Context, recs []RecoveredRecord) error {
	if len(recs) == 0 {
		return nil
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids := map[string]int64{}
	for _, r := range recs {
		id, ok := ids[r.Folder]
		if !ok {
			if _, err := tx.ExecContext(ctx, `INSERT INTO folders (name, delimiter, present_on_server) VALUES (?, ?, 0)
				ON CONFLICT(name) DO NOTHING`, r.Folder, r.Delimiter); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT id FROM folders WHERE name = ?`, r.Folder).Scan(&id); err != nil {
				return err
			}
			ids[r.Folder] = id
		}
		b := r.Blob
		if _, err := tx.ExecContext(ctx, `INSERT INTO blobs
			(sha256, pack_id, offset, record_len, raw_len, compressed_len) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(sha256) DO UPDATE SET pack_id = excluded.pack_id, offset = excluded.offset,
				record_len = excluded.record_len, raw_len = excluded.raw_len,
				compressed_len = excluded.compressed_len, damaged = 0
			WHERE blobs.damaged = 1`,
			b.SHA256[:], b.PackID, b.Offset, b.RecordLen, b.RawLen, b.CompressedLen); err != nil {
			return err
		}
		m := r.MessageRow
		var idate any
		if !m.InternalDate.IsZero() {
			idate = m.InternalDate.UTC().Format(time.RFC3339)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO messages
			(folder_id, uid_validity, uid, sha256, internal_date, size, flags, archived_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, m.UIDValidity, m.UID, m.SHA256[:], idate, m.Size, strings.Join(m.Flags, " "),
			time.Now().UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM plan WHERE folder_id = ? AND uid_validity = ? AND uid = ?`,
			id, m.UIDValidity, m.UID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// VerifyItem is one stored blob to check.
type VerifyItem struct {
	SHA256    [sha256.Size]byte
	PackID    int
	Offset    int64
	RecordLen int64
	Damaged   bool
}

// VerifyTotals counts blobs and their stored bytes.
func (c *Catalog) VerifyTotals(ctx context.Context) (blobs, bytes int64, err error) {
	err = c.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(record_len), 0) FROM blobs`).Scan(&blobs, &bytes)
	return
}

// VerifyItems calls fn for every blob in pack order. The rows are read
// completely before fn runs, so fn may write to the catalog.
func (c *Catalog) VerifyItems(ctx context.Context, fn func(VerifyItem) error) error {
	rows, err := c.db.QueryContext(ctx, `SELECT sha256, pack_id, offset, record_len, damaged FROM blobs ORDER BY pack_id, offset`)
	if err != nil {
		return err
	}
	var items []VerifyItem
	for rows.Next() {
		var (
			it  VerifyItem
			sha []byte
		)
		if err := rows.Scan(&sha, &it.PackID, &it.Offset, &it.RecordLen, &it.Damaged); err != nil {
			rows.Close()
			return err
		}
		copy(it.SHA256[:], sha)
		items = append(items, it)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, it := range items {
		if err := fn(it); err != nil {
			return err
		}
	}
	return nil
}

// SetDamaged marks (or clears) a blob as damaged.
func (c *Catalog) SetDamaged(ctx context.Context, sum [sha256.Size]byte, damaged bool) error {
	_, err := c.db.ExecContext(ctx, `UPDATE blobs SET damaged = ? WHERE sha256 = ?`, damaged, sum[:])
	return err
}

// ExportFolders returns (name, delimiter) of every folder that has archived
// messages, sorted by name.
func (c *Catalog) ExportFolders(ctx context.Context) ([][2]string, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT name, delimiter FROM folders f
		WHERE EXISTS (SELECT 1 FROM messages m WHERE m.folder_id = f.id) ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var f [2]string
		if err := rows.Scan(&f[0], &f[1]); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// IndexItem is one archived (folder, message) for the search index.
type IndexItem struct {
	SHA256       [sha256.Size]byte
	FolderID     int64
	UIDValidity  uint32
	UID          uint32
	Flags        string
	InternalDate time.Time
	Size         int64
	Loc          BlobLocation
}

// BlobLocation is where a message's content is stored.
type BlobLocation struct {
	PackID    int
	Offset    int64
	RecordLen int64
}

// IndexItems calls fn for every archived message with an intact stored copy,
// in pack order (sequential reads). Damaged copies are left out until they
// were downloaded again.
func (c *Catalog) IndexItems(ctx context.Context, fn func(IndexItem) error) error {
	rows, err := c.db.QueryContext(ctx, `
SELECT m.sha256, m.folder_id, m.uid_validity, m.uid, m.flags, COALESCE(m.internal_date, ''), m.size,
       b.pack_id, b.offset, b.record_len
FROM messages m JOIN blobs b ON b.sha256 = m.sha256
WHERE b.damaged = 0
ORDER BY b.pack_id, b.offset`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			it    IndexItem
			sha   []byte
			idate string
		)
		if err := rows.Scan(&sha, &it.FolderID, &it.UIDValidity, &it.UID, &it.Flags, &idate, &it.Size,
			&it.Loc.PackID, &it.Loc.Offset, &it.Loc.RecordLen); err != nil {
			return err
		}
		copy(it.SHA256[:], sha)
		if idate != "" {
			it.InternalDate, _ = time.Parse(time.RFC3339, idate)
		}
		if err := fn(it); err != nil {
			return err
		}
	}
	return rows.Err()
}

// ErrBlobNotFound means no intact stored copy exists for a hash.
var ErrBlobNotFound = errors.New("message content not in archive")

// Blob returns the location of an intact stored copy.
func (c *Catalog) Blob(ctx context.Context, sum [sha256.Size]byte) (BlobLocation, error) {
	var l BlobLocation
	err := c.db.QueryRowContext(ctx, `SELECT pack_id, offset, record_len FROM blobs WHERE sha256 = ? AND damaged = 0`, sum[:]).
		Scan(&l.PackID, &l.Offset, &l.RecordLen)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrBlobNotFound
	}
	return l, err
}

// IntactContentCount is the number of distinct intact stored messages – what
// a complete search index contains.
func (c *Catalog) IntactContentCount(ctx context.Context) (int64, error) {
	var n int64
	err := c.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blobs b WHERE damaged = 0 AND EXISTS (SELECT 1 FROM messages m WHERE m.sha256 = b.sha256)`).Scan(&n)
	return n, err
}

// FolderRow is a folder's identity for the search index.
type FolderRow struct {
	ID         int64
	Name       string
	Delimiter  string
	SpecialUse string
}

// FolderRows lists all folders.
func (c *Catalog) FolderRows(ctx context.Context) ([]FolderRow, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT id, name, delimiter, special_use FROM folders ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FolderRow
	for rows.Next() {
		var f FolderRow
		if err := rows.Scan(&f.ID, &f.Name, &f.Delimiter, &f.SpecialUse); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
