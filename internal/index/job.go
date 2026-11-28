package index

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"mailarchive/internal/accounts"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/jobs"
)

// ErrDamaged means the index failed its integrity check; rebuild it.
var ErrDamaged = errors.New("search index is damaged")

// BuildJob creates or updates an account's search index.
func BuildJob(m *Manager, store *accounts.Store, accountID string) jobs.Func {
	return func(ctx context.Context, j *jobs.Job) error {
		dir := store.Dir(accountID)
		unlock, err := fsutil.Lock(filepath.Join(dir, LockFile))
		if err != nil {
			return err
		}
		defer unlock()
		cat, err := store.OpenCatalog(accountID)
		if err != nil {
			return err
		}
		defer cat.Close()
		ix, err := m.OpenOrCreate(dir)
		if err != nil {
			return err
		}
		start := time.Now()
		st, err := ix.Build(ctx, cat, dir, j.Update)
		slog.Info("index build finished", "account", accountID, "indexed", st.Indexed, "existing", st.Existing,
			"failed", st.Failed, "problems", st.Problems, "err", err, "took", time.Since(start).Round(time.Millisecond))
		j.Update(func(p *jobs.Progress) { p.Existing = st.Existing })
		return err
	}
}

// VerifyJob checks an account's search index against the archive.
func VerifyJob(m *Manager, store *accounts.Store, accountID string) jobs.Func {
	return func(ctx context.Context, j *jobs.Job) error {
		dir := store.Dir(accountID)
		ix, err := m.Get(dir)
		if err != nil {
			return err
		}
		cat, err := store.OpenCatalog(accountID)
		if err != nil {
			return err
		}
		defer cat.Close()
		j.Update(func(p *jobs.Progress) { *p = jobs.Progress{Phase: "index-verify"} })
		intact, err := cat.KnownBlobs(ctx)
		if err != nil {
			return err
		}
		r, err := ix.Verify(ctx, intact)
		if err != nil {
			return err
		}
		j.Update(func(p *jobs.Progress) {
			p.MessagesDone, p.MessagesTotal, p.Missing, p.Orphans, p.LastError = r.Docs, r.Docs, r.Missing, r.Orphans, r.Integrity
		})
		slog.Info("index verify finished", "account", accountID, "docs", r.Docs, "missing", r.Missing, "orphans", r.Orphans, "integrity", r.Integrity)
		if r.Integrity != "" {
			return ErrDamaged
		}
		return nil
	}
}
