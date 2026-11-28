package archive

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"mailarchive/internal/catalog"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/jobs"
	"mailarchive/internal/pack"
)

// VerifyStats summarise a verify run.
type VerifyStats struct {
	Checked    int64 `json:"checked"`
	Damaged    int64 `json:"damaged"`    // stored copy is provably damaged
	Repaired   int64 `json:"repaired"`   // was marked damaged, reads fine now
	Unreadable int64 `json:"unreadable"` // I/O error – not marked, reported only
}

// Verify reads every stored message and checks it against its fingerprint.
// Provably damaged copies (checksum/hash mismatch, missing pack) are marked,
// never deleted: the next archive run downloads them again if the server
// still has them. Other read errors (a locked or temporarily unavailable
// file) are reported but change nothing.
func Verify(ctx context.Context, accountDir string, cat *catalog.Catalog, report Reporter) (VerifyStats, error) {
	var st VerifyStats
	unlock, err := fsutil.Lock(filepath.Join(accountDir, LockFile))
	if err != nil {
		return st, err
	}
	defer unlock()

	total, totalBytes, err := cat.VerifyTotals(ctx)
	if err != nil {
		return st, err
	}
	report(func(p *jobs.Progress) {
		*p = jobs.Progress{Phase: "verify", MessagesTotal: total, BytesTotal: totalBytes}
	})
	packs := filepath.Join(accountDir, "packs")
	if _, err := os.Stat(packs); err != nil && total > 0 {
		// The whole folder is gone (wrong drive?): that's not proof that
		// each message is damaged. Report, mark nothing.
		return st, fmt.Errorf("%w: the folder %s is missing", pack.ErrCorrupt, packs)
	}
	var doneBytes int64
	var lastErr string
	last := time.Now()
	err = cat.VerifyItems(ctx, func(it catalog.VerifyItem) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, rerr := pack.ReadMessage(packs, pack.Location{PackID: it.PackID, Offset: it.Offset, RecordLen: it.RecordLen}, it.SHA256)
		switch {
		case rerr == nil && it.Damaged:
			if err := cat.SetDamaged(ctx, it.SHA256, false); err != nil {
				return err
			}
			st.Repaired++
		case rerr == nil:
		case errors.Is(rerr, pack.ErrCorrupt) || errors.Is(rerr, fs.ErrNotExist):
			if !it.Damaged {
				if err := cat.SetDamaged(ctx, it.SHA256, true); err != nil {
					return err
				}
			}
			st.Damaged++
			lastErr = rerr.Error()
			slog.Warn("verify: damaged message", "pack", it.PackID, "offset", it.Offset, "err", rerr)
		default:
			st.Unreadable++
			lastErr = rerr.Error()
			slog.Warn("verify: unreadable message", "pack", it.PackID, "offset", it.Offset, "err", rerr)
		}
		st.Checked++
		doneBytes += it.RecordLen
		if time.Since(last) > 250*time.Millisecond {
			last = time.Now()
			s, b, le := st, doneBytes, lastErr
			report(func(p *jobs.Progress) {
				p.MessagesDone, p.BytesDone, p.Damaged, p.Repaired, p.Failed, p.LastError = s.Checked, b, s.Damaged, s.Repaired, s.Unreadable, le
			})
		}
		return nil
	})
	report(func(p *jobs.Progress) {
		p.MessagesDone, p.BytesDone, p.Damaged, p.Repaired, p.Failed, p.LastError = st.Checked, doneBytes, st.Damaged, st.Repaired, st.Unreadable, lastErr
	})
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return st, context.Canceled
	}
	return st, err
}

// VerifyJob wraps Verify as a background job.
func VerifyJob(d Deps, accountID string) jobs.Func {
	return func(ctx context.Context, j *jobs.Job) error {
		cat, err := d.Accounts.OpenCatalog(accountID)
		if err != nil {
			return err
		}
		defer cat.Close()
		start := time.Now()
		st, err := Verify(ctx, d.Accounts.Dir(accountID), cat, j.Update)
		slog.Info("verify finished", "account", accountID, "checked", st.Checked, "damaged", st.Damaged,
			"repaired", st.Repaired, "unreadable", st.Unreadable, "err", err, "took", time.Since(start).Round(time.Second))
		return err
	}
}
