package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mailarchive/internal/catalog"
	"mailarchive/internal/jobs"
	"mailarchive/internal/pack"
)

// BuildStats summarise an index run.
type BuildStats struct {
	Indexed  int64 `json:"indexed"`  // newly indexed messages
	Existing int64 `json:"existing"` // already in the index
	Failed   int64 `json:"failed"`   // could not be read from the archive
	Problems int64 `json:"problems"` // indexed, but parts of the MIME structure were unreadable
}

type source struct {
	sha  [sha256.Size]byte
	loc  catalog.BlobLocation
	date time.Time // internal date (fallback)
	size int64
}

type parsedDoc struct {
	src source
	p   *Parsed
	err error
}

// Build brings the index up to date with the archive: new contents are
// parsed and added (in parallel), and all folder locations are refreshed.
// Already indexed contents are not parsed again, so updating after an
// archive run is quick.
func (ix *Index) Build(ctx context.Context, cat *catalog.Catalog, accountDir string, report func(func(*jobs.Progress))) (BuildStats, error) {
	var st BuildStats
	report(func(p *jobs.Progress) { *p = jobs.Progress{Phase: "index-plan"} })

	folders, err := cat.FolderRows(ctx)
	if err != nil {
		return st, err
	}
	known := map[[sha256.Size]byte]int64{}
	rows, err := ix.db.QueryContext(ctx, `SELECT id, sha256 FROM docs`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var (
			id  int64
			sha []byte
		)
		if err := rows.Scan(&id, &sha); err != nil {
			rows.Close()
			return st, err
		}
		var k [sha256.Size]byte
		copy(k[:], sha)
		known[k] = id
	}
	rows.Close()

	var (
		items []catalog.IndexItem
		todo  []source
		seen  = map[[sha256.Size]byte]bool{}
		bytes int64
	)
	err = cat.IndexItems(ctx, func(it catalog.IndexItem) error {
		items = append(items, it)
		if _, ok := known[it.SHA256]; ok || seen[it.SHA256] {
			if !seen[it.SHA256] {
				st.Existing++
			}
			seen[it.SHA256] = true
			return nil
		}
		seen[it.SHA256] = true
		todo = append(todo, source{sha: it.SHA256, loc: it.Loc, date: it.InternalDate, size: it.Size})
		bytes += it.Size
		return nil
	})
	if err != nil {
		return st, err
	}
	report(func(p *jobs.Progress) {
		p.Phase = "index"
		p.MessagesTotal, p.BytesTotal = int64(len(todo)), bytes
	})

	// Parse in parallel, write from one goroutine in large transactions.
	packs := filepath.Join(accountDir, "packs")
	in := make(chan source, 64)
	out := make(chan parsedDoc, 64)
	workers := max(1, runtime.NumCPU()-1)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range in {
				raw, err := pack.ReadMessage(packs, pack.Location{PackID: s.loc.PackID, Offset: s.loc.Offset, RecordLen: s.loc.RecordLen}, s.sha)
				if err != nil {
					out <- parsedDoc{src: s, err: err}
					continue
				}
				p, err := Parse(raw)
				out <- parsedDoc{src: s, p: p, err: err}
			}
		}()
	}
	go func() {
		defer close(in)
		for _, s := range todo {
			select {
			case in <- s:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(out) }()

	var done, doneBytes, failed atomic.Int64
	stopProgress := make(chan struct{})
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		t := time.NewTicker(400 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stopProgress:
				return
			case <-t.C:
				d, b, f := done.Load(), doneBytes.Load(), failed.Load()
				report(func(p *jobs.Progress) { p.MessagesDone, p.BytesDone, p.Failed = d, b, f })
			}
		}
	}()

	w := newWriter(ix.db)
	var werr error
	for pd := range out {
		if werr != nil || ctx.Err() != nil {
			continue // drain
		}
		if pd.err != nil {
			failed.Add(1)
			slog.Warn("index: message not indexed", "err", pd.err)
		} else {
			id, err := w.add(ctx, pd.src, pd.p)
			if err != nil {
				werr = err
				continue
			}
			known[pd.src.sha] = id
			st.Indexed++
			if len(pd.p.Problems) > 0 {
				st.Problems++
			}
		}
		done.Add(1)
		doneBytes.Add(pd.src.size)
	}
	if werr == nil {
		werr = w.flush(ctx)
	}
	close(stopProgress)
	<-progressDone
	st.Failed = failed.Load()
	report(func(p *jobs.Progress) {
		p.MessagesDone, p.BytesDone, p.Failed = done.Load(), doneBytes.Load(), st.Failed
	})
	if werr != nil {
		return st, werr
	}
	if err := ctx.Err(); err != nil {
		return st, err // what's indexed so far is kept; the next run continues
	}

	// Locations and folders reflect the archive exactly (cheap to rebuild).
	report(func(p *jobs.Progress) { p.Phase = "index-finish" })
	if err := ix.replaceLocations(ctx, folders, items, known); err != nil {
		return st, err
	}
	return st, nil
}

func (ix *Index) replaceLocations(ctx context.Context, folders []catalog.FolderRow, items []catalog.IndexItem, ids map[[sha256.Size]byte]int64) error {
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM folders`, `DELETE FROM locations`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	fs, err := tx.PrepareContext(ctx, `INSERT INTO folders (id, name, delimiter, special_use) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer fs.Close()
	for _, f := range folders {
		if _, err := fs.ExecContext(ctx, f.ID, f.Name, f.Delimiter, f.SpecialUse); err != nil {
			return err
		}
	}
	ls, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO locations (doc_id, folder_id, uid_validity, uid, flags) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ls.Close()
	for _, it := range items {
		id, ok := ids[it.SHA256]
		if !ok {
			continue // could not be read
		}
		if _, err := ls.ExecContext(ctx, id, it.FolderID, it.UIDValidity, it.UID, it.Flags); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta (key, value) VALUES ('built_at', ?)`,
		time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	return tx.Commit()
}

// writer inserts documents in transactions of batchSize.
type writer struct {
	db      *sql.DB
	tx      *sql.Tx
	pending int
}

const batchSize = 500

func newWriter(db *sql.DB) *writer { return &writer{db: db} }

func (w *writer) begin(ctx context.Context) error {
	if w.tx != nil {
		return nil
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	w.tx = tx
	return nil
}

func (w *writer) flush(ctx context.Context) error {
	if w.tx == nil {
		return nil
	}
	err := w.tx.Commit()
	w.tx, w.pending = nil, 0
	return err
}

func (w *writer) add(ctx context.Context, s source, p *Parsed) (int64, error) {
	if err := w.begin(ctx); err != nil {
		return 0, err
	}
	date := p.Date
	if date.IsZero() || date.Year() < 1980 || date.Year() > 2200 {
		date = s.date
	}
	var fromAddr, fromName string
	if len(p.From) > 0 {
		fromAddr, fromName = p.From[0].Addr, p.From[0].Name
	}
	atts := p.Attachments()
	res := w.tx.QueryRowContext(ctx, `INSERT INTO docs
		(sha256, date, from_addr, from_name, to_summary, subject, snippet, size, attachments, message_id, problems)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		s.sha[:], date.Unix(), fromAddr, fromName, summary(append(append([]Address{}, p.To...), p.Cc...)),
		p.Subject, p.Snippet(), s.size, len(atts), p.MessageID, strings.Join(p.Problems, "; "))
	var id int64
	if err := res.Scan(&id); err != nil {
		return 0, fmt.Errorf("index doc: %w", err)
	}

	roles := []struct {
		list []Address
		role int
	}{{p.From, 1}, {p.To, 2}, {p.Cc, 3}, {p.Bcc, 4}}
	seen := map[string]bool{}
	for _, r := range roles {
		for _, a := range r.list {
			if a.Addr == "" || seen[fmt.Sprint(r.role, a.Addr)] {
				continue
			}
			seen[fmt.Sprint(r.role, a.Addr)] = true
			sent, recv := 0, 1
			if r.role == 1 {
				sent, recv = 1, 0
			}
			var aid int64
			if err := w.tx.QueryRowContext(ctx, `INSERT INTO addresses (addr, name, sent, received) VALUES (?, ?, ?, ?)
				ON CONFLICT(addr) DO UPDATE SET sent = sent + excluded.sent, received = received + excluded.received,
					name = CASE WHEN addresses.name = '' THEN excluded.name ELSE addresses.name END
				RETURNING id`, a.Addr, a.Name, sent, recv).Scan(&aid); err != nil {
				return 0, fmt.Errorf("index address: %w", err)
			}
			if _, err := w.tx.ExecContext(ctx, `INSERT OR IGNORE INTO doc_addresses (addr_id, role, doc_id) VALUES (?, ?, ?)`, aid, r.role, id); err != nil {
				return 0, err
			}
		}
	}
	var files []string
	for _, a := range atts {
		if _, err := w.tx.ExecContext(ctx, `INSERT OR IGNORE INTO attachments (doc_id, part, filename, mime, size) VALUES (?, ?, ?, ?, ?)`,
			id, a.Index, a.Filename, a.ContentType, a.Size); err != nil {
			return 0, err
		}
		files = append(files, a.Filename)
	}
	sender := addrText(p.From) + " " + addrText(p.ReplyTo)
	recipients := addrText(p.To) + " " + addrText(p.Cc) + " " + addrText(p.Bcc)
	fileText := strings.Join(files, " ")
	if _, err := w.tx.ExecContext(ctx, `INSERT INTO fts (rowid, subject, sender, recipients, body, files) VALUES (?, ?, ?, ?, ?, ?)`,
		id, p.Subject, sender, recipients, p.Text, fileText); err != nil {
		return 0, fmt.Errorf("index text: %w", err)
	}
	if _, err := w.tx.ExecContext(ctx, `INSERT INTO tri (rowid, subject, sender, recipients, files) VALUES (?, ?, ?, ?, ?)`,
		id, p.Subject, sender, recipients, fileText); err != nil {
		return 0, fmt.Errorf("index text: %w", err)
	}
	w.pending++
	if w.pending >= batchSize {
		if err := w.flush(ctx); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func addrText(list []Address) string {
	var b strings.Builder
	for _, a := range list {
		b.WriteString(a.Name)
		b.WriteByte(' ')
		b.WriteString(a.Addr)
		b.WriteByte(' ')
	}
	return b.String()
}

// summary is the recipient line shown in result lists.
func summary(list []Address) string {
	var parts []string
	for i, a := range list {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("+%d", len(list)-3))
			break
		}
		if a.Name != "" {
			parts = append(parts, a.Name)
		} else {
			parts = append(parts, a.Addr)
		}
	}
	return strings.Join(parts, ", ")
}
