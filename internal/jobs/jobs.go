// Package jobs runs long-running background work (discovery, archiving,
// verification, export, indexing) and publishes progress snapshots on an
// event bus.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"
)

type Kind string

const (
	KindDiscover    Kind = "discover"
	KindArchive     Kind = "archive"
	KindExport      Kind = "export"
	KindVerify      Kind = "verify"
	KindIndex       Kind = "index"
	KindIndexVerify Kind = "index-verify"
)

type State string

const (
	StateRunning  State = "running"
	StateDone     State = "done"
	StateFailed   State = "failed"
	StateCanceled State = "canceled"
)

// Progress is the generic, UI-facing progress of a job. Fields that don't
// apply to a job kind stay zero.
type Progress struct {
	Phase         string `json:"phase,omitempty"`
	Current       string `json:"current,omitempty"`
	FoldersTotal  int    `json:"foldersTotal,omitempty"`
	FoldersDone   int    `json:"foldersDone,omitempty"`
	MessagesTotal int64  `json:"messagesTotal,omitempty"`
	MessagesDone  int64  `json:"messagesDone,omitempty"`
	BytesTotal    int64  `json:"bytesTotal,omitempty"`
	BytesDone     int64  `json:"bytesDone,omitempty"`
	BytesPerSec   int64  `json:"bytesPerSec,omitempty"`
	EtaSec        int64  `json:"etaSec,omitempty"`
	Connections   int    `json:"connections,omitempty"`
	// Archive-specific.
	AlreadyArchived int64  `json:"alreadyArchived,omitempty"` // skipped because archived earlier
	StoredBytes     int64  `json:"storedBytes,omitempty"`     // compressed bytes written this run
	Failed          int64  `json:"failed,omitempty"`          // messages that could not be archived/exported
	Skipped         int64  `json:"skipped,omitempty"`         // folder changed during the run; archive again
	LastError       string `json:"lastError,omitempty"`
	// Export-specific.
	Existing int64  `json:"existing,omitempty"` // identical file already in the destination
	Target   string `json:"target,omitempty"`   // export folder
	// Verify-specific.
	Damaged  int64 `json:"damaged,omitempty"`  // newly found damaged messages
	Repaired int64 `json:"repaired,omitempty"` // previously damaged, now intact
	// Index verify.
	Missing int64 `json:"missing,omitempty"` // archived but not in the index
	Orphans int64 `json:"orphans,omitempty"` // in the index, not intact in the archive
}

// Percent returns 0..100 based on bytes, then messages, then folders.
func (p Progress) Percent() int {
	switch {
	case p.BytesTotal > 0:
		return int(p.BytesDone * 100 / p.BytesTotal)
	case p.MessagesTotal > 0:
		return int(p.MessagesDone * 100 / p.MessagesTotal)
	case p.FoldersTotal > 0:
		return p.FoldersDone * 100 / p.FoldersTotal
	}
	return 0
}

// JobError is a classified error.
type JobError struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Snapshot is the serialisable state of a job.
type Snapshot struct {
	ID         string     `json:"id"`
	Kind       Kind       `json:"kind"`
	AccountID  string     `json:"accountId"`
	State      State      `json:"state"`
	Progress   Progress   `json:"progress"`
	Error      *JobError  `json:"error,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// Job is handed to the job function to report progress.
type Job struct {
	m       *Manager
	mu      sync.Mutex
	snap    Snapshot
	cancel  context.CancelFunc
	lastPub time.Time
}

// Update mutates the progress and publishes it (rate-limited to 4/s).
func (j *Job) Update(fn func(*Progress)) {
	j.mu.Lock()
	fn(&j.snap.Progress)
	now := time.Now()
	if now.Sub(j.lastPub) < 250*time.Millisecond {
		j.mu.Unlock()
		return
	}
	j.lastPub = now
	s := j.snap
	j.mu.Unlock()
	j.m.bus.Publish(Event{Type: "job", Job: &s})
}

// Snapshot returns the current state of the job.
func (j *Job) Snapshot() Snapshot { return j.snapshot() }

func (j *Job) snapshot() Snapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.snap
}

// Func is the body of a job. Returning an error marks the job failed; the
// classify function of the manager turns it into a JobError.
type Func func(ctx context.Context, j *Job) error

// ErrBusy is returned when an account already runs a job.
var ErrBusy = errors.New("another task is already running for this account")

// Manager owns all jobs.
type Manager struct {
	mu       sync.Mutex
	jobs     map[string]*Job
	bus      *Bus
	classify func(error) JobError
	wg       sync.WaitGroup
}

func NewManager(bus *Bus, classify func(error) JobError) *Manager {
	return &Manager{jobs: map[string]*Job{}, bus: bus, classify: classify}
}

// Start runs fn in the background. Only one job per account runs at a time.
func (m *Manager) Start(kind Kind, accountID string, fn Func) (Snapshot, error) {
	m.mu.Lock()
	for _, j := range m.jobs {
		s := j.snapshot()
		if s.AccountID == accountID && s.State == StateRunning {
			m.mu.Unlock()
			return Snapshot{}, ErrBusy
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &Job{m: m, cancel: cancel, snap: Snapshot{
		ID: newID(), Kind: kind, AccountID: accountID, State: StateRunning, StartedAt: time.Now().UTC(),
	}}
	m.jobs[j.snap.ID] = j
	m.pruneLocked()
	m.mu.Unlock()

	snap := j.snapshot()
	m.bus.Publish(Event{Type: "job", Job: &snap})
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("job panicked", "job", snap.ID, "panic", r)
					err = errors.New("internal error")
				}
			}()
			return fn(ctx, j)
		}()
		now := time.Now().UTC()
		j.mu.Lock()
		j.snap.FinishedAt = &now
		switch {
		case err == nil:
			j.snap.State = StateDone
		case errors.Is(err, context.Canceled) || ctx.Err() != nil:
			j.snap.State = StateCanceled
		default:
			j.snap.State = StateFailed
			je := m.classify(err)
			j.snap.Error = &je
			slog.Warn("job failed", "job", j.snap.ID, "kind", j.snap.Kind, "account", accountID, "err", err)
		}
		final := j.snap
		j.mu.Unlock()
		m.bus.Publish(Event{Type: "job", Job: &final})
	}()
	return snap, nil
}

// Cancel stops a running job.
func (m *Manager) Cancel(id string) bool {
	m.mu.Lock()
	j, ok := m.jobs[id]
	m.mu.Unlock()
	if ok {
		j.cancel()
	}
	return ok
}

// CancelAll stops all jobs and waits up to timeout for them to finish.
func (m *Manager) CancelAll(timeout time.Duration) {
	m.mu.Lock()
	for _, j := range m.jobs {
		j.cancel()
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		slog.Warn("jobs did not stop in time")
	}
}

// List returns all known jobs, newest first.
func (m *Manager) List() []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, j.snapshot())
	}
	sort.Slice(out, func(a, b int) bool { return out[a].StartedAt.After(out[b].StartedAt) })
	return out
}

// Running returns the running jobs.
func (m *Manager) Running() []Snapshot {
	var out []Snapshot
	for _, s := range m.List() {
		if s.State == StateRunning {
			out = append(out, s)
		}
	}
	return out
}

// pruneLocked keeps finished jobs for one hour so the UI can show results.
func (m *Manager) pruneLocked() {
	cutoff := time.Now().Add(-time.Hour)
	for id, j := range m.jobs {
		s := j.snapshot()
		if s.FinishedAt != nil && s.FinishedAt.Before(cutoff) {
			delete(m.jobs, id)
		}
	}
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
