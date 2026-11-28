package export

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"mailarchive/internal/accounts"
	"mailarchive/internal/catalog"
	"mailarchive/internal/jobs"
)

// Job returns a job body that exports an account's archive to destination.
func Job(store *accounts.Store, accountID, destination, lang string) jobs.Func {
	return func(ctx context.Context, j *jobs.Job) error {
		acc, err := store.Get(accountID)
		if err != nil {
			return err
		}
		cat, err := store.OpenCatalog(accountID)
		if err != nil {
			return err
		}
		defer cat.Close()

		started := time.Now()
		snap := j.Snapshot()
		rec := catalog.JobRecord{ID: snap.ID, Kind: string(snap.Kind), State: string(jobs.StateRunning), StartedAt: started}
		_ = cat.SaveJob(ctx, rec)

		name := acc.Email
		if name == "" {
			name = acc.Label
		}
		st, err := Run(ctx, cat, Options{
			PacksDir:    filepath.Join(store.Dir(accountID), "packs"),
			Destination: destination,
			AccountName: name,
			Lang:        lang,
		}, j.Update)

		rec.FinishedAt = time.Now()
		b, _ := json.Marshal(st)
		rec.StatsJSON = string(b)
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
		slog.Info("export finished", "account", accountID, "state", rec.State, "dir", st.Dir,
			"written", st.Written, "existing", st.Existing, "failed", st.Failed, "took", time.Since(started).Round(time.Second))
		return err
	}
}
