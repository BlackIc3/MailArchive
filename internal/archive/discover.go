package archive

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"mailarchive/internal/accounts"
	"mailarchive/internal/catalog"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/imapx"
	"mailarchive/internal/jobs"
	"mailarchive/internal/secrets"
)

// ErrPasswordMissing means no password is stored for the account.
var ErrPasswordMissing = errors.New("password missing")

// Deps are the services the job bodies need.
type Deps struct {
	Accounts *accounts.Store
	Secrets  *secrets.Store
}

// DiscoverJob returns a job body that lists all folders of the account and
// counts messages and bytes, then stores the result in the catalog.
func DiscoverJob(d Deps, accountID string) jobs.Func {
	return func(ctx context.Context, j *jobs.Job) error {
		acc, err := d.Accounts.Get(accountID)
		if err != nil {
			return err
		}
		pw, err := d.Secrets.Get(accountID)
		if err != nil {
			return ErrPasswordMissing
		}

		j.Update(func(p *jobs.Progress) { p.Phase = "connect" })
		c, err := imapx.Connect(ctx, acc.Server, pw)
		if err != nil {
			return err
		}
		defer c.Close()

		start := time.Now()
		j.Update(func(p *jobs.Progress) { p.Phase = "scan" })
		touch, stopWatch := c.Watch(ctx, DefaultConfig().StallTimeout)
		defer stopWatch()
		folders, refs, err := c.Discover(ctx, func(dp imapx.DiscoverProgress) {
			touch()
			j.Update(func(p *jobs.Progress) {
				p.FoldersTotal = dp.FoldersTotal
				p.FoldersDone = dp.FoldersDone
				p.Current = dp.Current
				p.MessagesDone = dp.Messages
				p.BytesDone = dp.Bytes
			})
		})
		if err != nil {
			return err
		}

		cat, err := d.Accounts.OpenCatalog(accountID)
		if err != nil {
			return err
		}
		defer cat.Close()
		if err := cat.SaveDiscovery(ctx, folders, refs, time.Now()); err != nil {
			return err
		}
		slog.Info("discovery finished", "account", accountID, "folders", len(folders), "took", time.Since(start).Round(time.Millisecond))
		j.Update(func(p *jobs.Progress) { p.Phase = "done"; p.Current = "" })
		return nil
	}
}

// ClassifyError maps job errors to stable codes for the UI.
func ClassifyError(err error) jobs.JobError {
	switch {
	case errors.Is(err, ErrPasswordMissing):
		return jobs.JobError{Code: "password_missing"}
	case errors.Is(err, accounts.ErrNotFound):
		return jobs.JobError{Code: "account_not_found"}
	}
	if errors.Is(err, fsutil.ErrLocked) {
		return jobs.JobError{Code: "archive_locked"}
	}
	if je, ok := classifyStorage(err); ok {
		return je
	}
	if code := catalog.StorageCode(err); code != "" {
		return jobs.JobError{Code: code, Detail: err.Error()}
	}
	ce := imapx.Classify(err)
	return jobs.JobError{Code: ce.Code, Detail: ce.Detail}
}
