package archive

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"mailarchive/internal/catalog"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/jobs"
	"mailarchive/internal/pack"
	"mailarchive/internal/platform"
	"mailarchive/internal/providers"
)

// ArchiveJob returns a job body that archives all new messages of an account.
func ArchiveJob(d Deps, accountID string) jobs.Func {
	return func(ctx context.Context, j *jobs.Job) error {
		acc, err := d.Accounts.Get(accountID)
		if err != nil {
			return err
		}
		pw, err := d.Secrets.Get(accountID)
		if err != nil {
			return ErrPasswordMissing
		}
		cat, err := d.Accounts.OpenCatalog(accountID)
		if err != nil {
			return err
		}
		defer cat.Close()

		cfg := DefaultConfig()
		if p, ok := providers.ByID(acc.PresetID); ok {
			cfg.StartConns, cfg.MaxConns = p.StartConns, p.MaxConns
		}
		if acc.MaxConns > 0 {
			cfg.MaxConns = acc.MaxConns
		}

		release := platform.KeepAwake("MailArchive archiviert E-Mails")
		defer release()

		started := time.Now()
		rec := catalogJob(j, started)
		_ = cat.SaveJob(ctx, rec)

		stats, err := Run(ctx, cfg, acc.Server, pw, d.Accounts.Dir(accountID), cat, j.Update)

		rec.FinishedAt = time.Now()
		statsJSON, _ := json.Marshal(stats)
		rec.StatsJSON = string(statsJSON)
		switch {
		case err == nil:
			rec.State = string(jobs.StateDone)
		case errors.Is(err, context.Canceled):
			rec.State = string(jobs.StateCanceled)
		default:
			rec.State = string(jobs.StateFailed)
			rec.Error = err.Error()
		}
		_ = cat.SaveJob(context.Background(), rec)
		slog.Info("archive finished", "account", accountID, "state", rec.State,
			"archived", stats.Archived, "bytes", stats.Bytes, "stored", stats.StoredBytes,
			"failed", stats.Failed, "took", time.Since(started).Round(time.Second))
		return err
	}
}

// classifyStorage maps disk and archive integrity errors to UI codes.
func classifyStorage(err error) (jobs.JobError, bool) {
	switch {
	case IsDiskFull(err):
		return jobs.JobError{Code: "disk_full", Detail: err.Error()}, true
	case errors.Is(err, pack.ErrCorrupt):
		return jobs.JobError{Code: "archive_corrupt", Detail: err.Error()}, true
	}
	return jobs.JobError{}, false
}

// catalogJob builds the job-history row for a running job.
func catalogJob(j *jobs.Job, started time.Time) catalog.JobRecord {
	s := j.Snapshot()
	return catalog.JobRecord{ID: s.ID, Kind: string(s.Kind), State: string(jobs.StateRunning), StartedAt: started}
}

// IsDiskFull recognises a full disk (see fsutil.IsDiskFull).
func IsDiskFull(err error) bool { return fsutil.IsDiskFull(err) }
