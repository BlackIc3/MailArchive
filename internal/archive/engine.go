package archive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mailarchive/internal/catalog"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/imapx"
	"mailarchive/internal/jobs"
	"mailarchive/internal/pack"
)

// LockFile (inside the account folder) is held while the archive is written.
const LockFile = ".lock"

// Config tunes the archive engine (connection limits, batch sizes, timeouts).
type Config struct {
	StartConns, MaxConns int

	BatchBytes   int64 // cut batches at this many bytes …
	BatchCount   int   // … or this many messages
	LargeMessage int64 // messages above this size get their own batch

	RampInterval   time.Duration // add a connection after this long without errors
	BackoffMin     time.Duration
	BackoffMax     time.Duration
	MaxConnFailure int // consecutive failed connects (no success in between) before giving up

	CommitInterval time.Duration // fsync + catalog commit at least this often …
	CommitBytes    int64         // … or after this many new bytes

	StallTimeout time.Duration // kill a connection that made no progress for this long
	MaxAttempts  int           // attempts per message before it is recorded as failed
}

func DefaultConfig() Config {
	return Config{
		StartConns: 2, MaxConns: 4,
		BatchBytes: 16 << 20, BatchCount: 500, LargeMessage: 32 << 20,
		RampInterval: 30 * time.Second, BackoffMin: 5 * time.Second, BackoffMax: 5 * time.Minute,
		MaxConnFailure: 12,
		CommitInterval: 2 * time.Second, CommitBytes: 64 << 20,
		StallTimeout: 2 * time.Minute, MaxAttempts: 4,
	}
}

// Stats summarises one archive run.
type Stats struct {
	Archived    int64 `json:"archived"`
	Bytes       int64 `json:"bytes"`
	StoredBytes int64 `json:"storedBytes"`
	Deduped     int64 `json:"deduped"`
	Failed      int64 `json:"failed"`
	Vanished    int64 `json:"vanished"` // deleted on the server during the run
	Skipped     int64 `json:"skipped"`  // folder changed (UIDVALIDITY) – retried next run
}

// Reporter receives progress mutations (jobs.Job.Update).
type Reporter func(func(*jobs.Progress))

// Run archives every message of the account that isn't archived yet. It is
// resumable: stopping at any point loses at most the last ~2 s of work, and
// the next run continues where this one stopped.
func Run(ctx context.Context, cfg Config, srv imapx.Server, password, accountDir string, cat *catalog.Catalog, report Reporter) (Stats, error) {
	if cfg.MaxConns < 1 {
		cfg.MaxConns = 1
	}
	cfg.StartConns = max(1, min(cfg.StartConns, cfg.MaxConns))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	e := &engine{
		cfg: cfg, srv: srv, pw: password, cat: cat, report: report, cancel: cancel,
		sched: newScheduler(),
		ctl:   newController(cfg),
		items: make(chan item, 32),
	}

	report(func(p *jobs.Progress) { *p = jobs.Progress{Phase: "connect"} })

	// Exactly one writer per archive, across processes (a second app
	// instance, or the dev and the installed app on the same folder).
	unlock, err := fsutil.Lock(filepath.Join(accountDir, LockFile))
	if err != nil {
		return e.stats(), err
	}
	defer unlock()

	// Open the packs first: recovery re-registers records that were written
	// but not committed, so planning doesn't download them again.
	w, err := e.openPacks(ctx, filepath.Join(accountDir, "packs"))
	if err != nil {
		return e.stats(), err
	}
	closeWriter := func() error { return w.Close() }

	folders, err := e.plan(ctx)
	if err != nil {
		closeWriter()
		return e.stats(), err
	}
	_, total := e.sched.Totals()
	report(func(p *jobs.Progress) {
		p.Phase = "download"
		p.Current = ""
		p.MessagesTotal, p.BytesTotal = total.messages, total.bytes
	})
	if total.messages == 0 {
		if err := closeWriter(); err != nil {
			return e.stats(), err
		}
		e.markSynced(folders)
		return e.stats(), nil
	}

	known, err := cat.KnownBlobs(ctx)
	if err != nil {
		closeWriter()
		return e.stats(), err
	}

	writerDone := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				err := fmt.Errorf("internal error in writer: %v", r)
				e.setFatal(err)
				for range e.items { // keep draining so workers can finish
				}
				writerDone <- err
			}
		}()
		writerDone <- e.writer(w, known)
	}()
	progressDone := make(chan struct{})
	progressStopped := make(chan struct{})
	go func() {
		defer close(progressStopped)
		e.progressLoop(total.bytes, progressDone)
	}()

	var wg sync.WaitGroup
	for i := 0; i < cfg.MaxConns; i++ {
		wg.Add(1)
		go e.worker(ctx, i, &wg)
	}
	wg.Wait()
	close(e.items)
	werr := <-writerDone
	if cerr := closeWriter(); werr == nil {
		werr = cerr
	}
	close(progressDone)
	<-progressStopped
	e.publish(total.bytes, 0)

	switch {
	case e.fatalErr() != nil:
		return e.stats(), e.fatalErr()
	case werr != nil:
		return e.stats(), werr
	case ctx.Err() != nil:
		return e.stats(), context.Canceled
	}
	e.markSynced(folders)
	return e.stats(), nil
}

type engine struct {
	cfg    Config
	srv    imapx.Server
	pw     string
	cat    *catalog.Catalog
	report Reporter
	cancel context.CancelFunc

	sched *scheduler
	ctl   *controller
	items chan item

	archived, bytes, stored, deduped, failed, vanished, skipped atomic.Int64
	alreadyArchived                                             int64

	mu       sync.Mutex
	fatal    error
	lastErr  string
	rate     float64
	lastDone int64
	lastTick time.Time
}

type item struct {
	folder *folderPlan
	meta   imapx.FetchedMessage
	data   pack.Compressed
}

func (e *engine) stats() Stats {
	return Stats{
		Archived: e.archived.Load(), Bytes: e.bytes.Load(), StoredBytes: e.stored.Load(),
		Deduped: e.deduped.Load(), Failed: e.failed.Load(), Vanished: e.vanished.Load(), Skipped: e.skipped.Load(),
	}
}

func (e *engine) setFatal(err error) {
	e.mu.Lock()
	if e.fatal == nil {
		e.fatal = err
		slog.Warn("archive aborted", "err", err)
	}
	e.mu.Unlock()
	e.cancel()
}

func (e *engine) fatalErr() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fatal
}

func (e *engine) noteError(msg string) {
	e.mu.Lock()
	e.lastErr = msg
	e.mu.Unlock()
}

// --- planning ---------------------------------------------------------------

// openPacks opens the pack writer and re-registers records that are in the
// packs but not in the catalog.
func (e *engine) openPacks(ctx context.Context, dir string) (*pack.Writer, error) {
	ends, err := e.cat.PackEnds(ctx)
	if err != nil {
		return nil, err
	}
	var recs []catalog.RecoveredRecord
	unusable := 0
	w, problems, err := pack.OpenWriter(dir, ends, pack.DefaultMaxSize, func(loc pack.Location, hdr pack.Header, meta []byte) error {
		var m recordMeta
		if err := json.Unmarshal(meta, &m); err != nil || m.Folder == "" || m.UID == 0 {
			// Valid checksum but unusable meta: keep the bytes, just don't
			// register them, and report it.
			slog.Warn("pack record without usable meta", "pack", loc.PackID, "offset", loc.Offset)
			unusable++
			return nil
		}
		recs = append(recs, catalog.RecoveredRecord{
			Folder: m.Folder, Delimiter: m.Delimiter,
			MessageRow: catalog.MessageRow{
				UIDValidity: m.UIDValidity, UID: m.UID, SHA256: hdr.SHA256,
				InternalDate: m.InternalDate, Size: hdr.RawLen, Flags: m.Flags,
			},
			Blob: catalog.BlobRow{
				SHA256: hdr.SHA256, PackID: loc.PackID, Offset: loc.Offset, RecordLen: loc.RecordLen,
				RawLen: hdr.RawLen, CompressedLen: int64(hdr.DataLen),
			},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := e.cat.CommitRecovered(ctx, recs); err != nil {
		w.Close()
		return nil, err
	}
	if len(recs) > 0 {
		slog.Info("archive: recovered uncommitted messages from packs", "count", len(recs))
	}
	if unusable > 0 {
		e.noteError(fmt.Sprintf("%d stored records could not be assigned to a folder", unusable))
	}
	// Missing or short packs: mark what's gone as damaged (rows are kept);
	// those messages are downloaded again below if the server still has
	// them. Writing continues in a fresh pack.
	for _, p := range problems {
		n, err := e.cat.MarkPackDamaged(ctx, p.PackID, p.ValidEnd)
		if err != nil {
			w.Close()
			return nil, err
		}
		slog.Warn("archive: pack problem", "pack", pack.FileName(p.PackID), "missing", p.Missing, "badHeader", p.BadHeader, "damagedMessages", n)
		if n > 0 {
			e.noteError(fmt.Sprintf("%s missing or damaged – %d messages will be downloaded again", pack.FileName(p.PackID), n))
		}
	}
	return w, nil
}

type folderPlan struct {
	name        string
	delimiter   string
	incomplete  atomic.Bool // UIDVALIDITY changed or folder unavailable during the run
	gone        atomic.Bool // EXAMINE refused: skip remaining batches
	id          int64
	uidValidity uint32
	scanFailed  bool
}

// plan lists all folders and their messages (UID + size) on one connection,
// stores the result as discovery data, and queues everything not archived.
func (e *engine) plan(ctx context.Context) ([]*folderPlan, error) {
	c, err := imapx.Connect(ctx, e.srv, e.pw)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	e.ctl.loggedIn.Store(true)
	touch, stopWatch := c.Watch(ctx, e.cfg.StallTimeout)
	defer stopWatch()

	folders, err := c.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	selectable := 0
	for _, f := range folders {
		if f.Selectable {
			selectable++
		}
	}
	e.report(func(p *jobs.Progress) { p.Phase = "plan"; p.FoldersTotal = selectable })

	refs := map[string][]imapx.MessageRef{}
	var seenMsgs, seenBytes int64
	done := 0
	for i := range folders {
		f := &folders[i]
		if !f.Selectable {
			continue
		}
		e.report(func(p *jobs.Progress) { p.Current = f.Name; p.FoldersDone = done })
		touch()
		err := c.ScanFolder(ctx, f, func(chunk []imapx.MessageRef) {
			touch()
			refs[f.Name] = append(refs[f.Name], chunk...)
			for _, r := range chunk {
				seenMsgs++
				seenBytes += r.Size
			}
			e.report(func(p *jobs.Progress) { p.MessagesDone, p.BytesDone = seenMsgs, seenBytes })
		})
		if err != nil {
			ce := imapx.Classify(err)
			if ctx.Err() != nil || c.Closed() {
				return nil, ce
			}
			f.Error = ce.Error()
			delete(refs, f.Name)
		} else if _, ok := refs[f.Name]; !ok {
			refs[f.Name] = nil // scanned, empty
		}
		done++
	}
	if err := e.cat.SaveDiscovery(ctx, folders, refs, time.Now()); err != nil {
		return nil, err
	}
	ids, err := e.cat.FolderIDs(ctx)
	if err != nil {
		return nil, err
	}

	var plans []*folderPlan
	for _, f := range orderFolders(folders) {
		if !f.Selectable {
			continue
		}
		fp := &folderPlan{name: f.Name, delimiter: f.Delimiter, id: ids[f.Name], uidValidity: f.UIDValidity, scanFailed: f.Error != ""}
		plans = append(plans, fp)
		archived, err := e.cat.ArchivedUIDs(ctx, fp.id, fp.uidValidity)
		if err != nil {
			return nil, err
		}
		if !fp.scanFailed {
			// Failure records of messages no longer on the server are stale.
			present := make(map[uint32]struct{}, len(refs[f.Name]))
			for _, r := range refs[f.Name] {
				present[r.UID] = struct{}{}
			}
			if err := e.cat.PrunePlan(ctx, fp.id, fp.uidValidity, present); err != nil {
				return nil, err
			}
		}
		var pending []imapx.MessageRef
		for _, r := range refs[f.Name] {
			if _, ok := archived[r.UID]; ok {
				e.alreadyArchived++
			} else {
				pending = append(pending, r)
			}
		}
		for _, b := range e.makeBatches(fp, pending) {
			e.sched.Add(b)
		}
	}
	already := e.alreadyArchived
	e.report(func(p *jobs.Progress) {
		p.FoldersDone = selectable
		p.AlreadyArchived = already
		p.MessagesDone, p.BytesDone = 0, 0
	})
	return plans, nil
}

// orderFolders puts INBOX first and keeps the server order otherwise.
func orderFolders(fs []imapx.Folder) []imapx.Folder {
	out := append([]imapx.Folder(nil), fs...)
	sort.SliceStable(out, func(i, j int) bool {
		return strings.EqualFold(out[i].Name, "INBOX") && !strings.EqualFold(out[j].Name, "INBOX")
	})
	return out
}

func (e *engine) makeBatches(f *folderPlan, refs []imapx.MessageRef) []*batch {
	sort.Slice(refs, func(i, j int) bool { return refs[i].UID < refs[j].UID })
	var (
		out []*batch
		cur *batch
	)
	flush := func() {
		if cur != nil && len(cur.uids) > 0 {
			out = append(out, cur)
		}
		cur = nil
	}
	for _, r := range refs {
		if r.Size >= e.cfg.LargeMessage {
			out = append(out, &batch{folder: f, uids: []uint32{r.UID}, sizes: map[uint32]int64{r.UID: r.Size}, bytes: r.Size})
			continue
		}
		if cur == nil {
			cur = &batch{folder: f, sizes: map[uint32]int64{}}
		}
		cur.uids = append(cur.uids, r.UID)
		cur.sizes[r.UID] = r.Size
		cur.bytes += r.Size
		if cur.bytes >= e.cfg.BatchBytes || len(cur.uids) >= e.cfg.BatchCount {
			flush()
		}
	}
	flush()
	return out
}

func (e *engine) markSynced(folders []*folderPlan) {
	now := time.Now()
	for _, f := range folders {
		if !f.scanFailed && !f.incomplete.Load() {
			if err := e.cat.MarkSynced(context.Background(), f.id, now); err != nil {
				slog.Warn("mark synced", "folder", f.name, "err", err)
			}
		}
	}
}

// --- workers ----------------------------------------------------------------

func (e *engine) worker(ctx context.Context, idx int, wg *sync.WaitGroup) {
	defer wg.Done()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("archive worker panicked", "panic", r)
			e.setFatal(fmt.Errorf("internal error: %v", r))
		}
	}()
	var (
		conn *imapx.Client
		cur  *folderPlan
	)
	comp := pack.NewCompressor()
	drop := func(graceful bool) {
		if conn == nil {
			return
		}
		if graceful {
			conn.Close()
		} else {
			conn.Kill()
		}
		conn, cur = nil, nil
		e.ctl.active.Add(-1)
	}
	defer func() { drop(ctx.Err() == nil) }()

	for ctx.Err() == nil {
		// Workers beyond the current target idle (and release their
		// connection) until the controller ramps up again.
		if idx >= e.ctl.Target() {
			drop(true)
			if e.sched.Done() {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		b := e.sched.Next(ctx, cur)
		if b == nil {
			return
		}
		if conn == nil {
			if err := e.ctl.WaitBackoff(ctx); err != nil {
				e.sched.Retry(b)
				return
			}
			c, err := imapx.Connect(ctx, e.srv, e.pw)
			if err != nil {
				e.sched.Retry(b)
				if e.connectFailed(err) {
					return
				}
				continue
			}
			conn = c
			e.ctl.active.Add(1)
		}
		if err := e.process(ctx, conn, &cur, b, comp); err != nil {
			drop(false)
		}
	}
}

// connectFailed handles a failed connection attempt and reports whether the
// worker should stop.
func (e *engine) connectFailed(err error) bool {
	ce := imapx.Classify(err)
	if ce.Code == imapx.CodeCanceled {
		return true
	}
	if !e.ctl.loggedIn.Load() && (ce.Code == imapx.CodeAuth || ce.Code == imapx.CodeCertificate || ce.Code == imapx.CodeInvalidSettings) {
		e.setFatal(err)
		return true
	}
	// Anything else – including auth failures after earlier successful
	// logins, which some providers use for "too many connections" – is
	// treated as a throttling signal.
	e.noteError(ce.Error())
	// Give up only if nothing works: while other connections are healthy, a
	// refused connection just means we hit the provider's limit.
	if n := e.ctl.OnThrottle(); n >= e.cfg.MaxConnFailure && e.ctl.active.Load() == 0 {
		e.setFatal(err)
		return true
	}
	return false
}

// process fetches one batch. A non-nil error means the connection must be
// discarded; the unfinished part of the batch has been re-queued.
func (e *engine) process(ctx context.Context, conn *imapx.Client, cur **folderPlan, b *batch, comp *pack.Compressor) error {
	f := b.folder
	if f.gone.Load() {
		// The folder can't be opened (deleted/renamed during the run): skip
		// its remaining batches; the next run re-plans from a fresh scan.
		e.skipped.Add(int64(len(b.uids)))
		e.sched.Finish()
		return nil
	}
	// Every blocking IMAP call below runs under a watchdog: a stalled server
	// or a cancelled run closes the connection instead of hanging.
	touch, stopWatch := conn.Watch(ctx, e.cfg.StallTimeout)
	defer stopWatch()

	if *cur != f {
		// EXAMINE changes the selected mailbox – and a failed one leaves
		// none selected – so forget the old one first. Otherwise a later
		// batch could be fetched from the wrong folder and stored under its
		// UIDs.
		*cur = nil
		uv, err := conn.Examine(f.name)
		if err != nil {
			ce := imapx.Classify(err)
			switch {
			case ctx.Err() != nil:
				// Paused/cancelled: no attempt counted, nothing recorded.
				e.sched.Finish()
				return err
			case conn.Closed() || ce.Code == imapx.CodeThrottled || ce.Code == imapx.CodeTimeout ||
				ce.Code == imapx.CodeConnect || ce.Code == imapx.CodeTLS:
				// Transient: back off and retry.
				e.noteError(fmt.Sprintf("%s: %s", f.name, ce.Error()))
				e.retry(b, err, false)
				e.ctl.OnThrottle()
				return err
			default:
				// The server refuses the folder (deleted, renamed, no
				// access). Not a throttling signal and not a reason to
				// record each message as failed: skip the folder for this
				// run, flag it incomplete, and let the next scan decide.
				f.gone.Store(true)
				f.incomplete.Store(true)
				e.skipped.Add(int64(len(b.uids)))
				e.noteError(fmt.Sprintf("%s: folder could not be opened (%s) – archive again", f.name, ce.Error()))
				e.sched.Finish()
				return nil // connection is fine; nothing selected
			}
		}
		if uv != f.uidValidity {
			// The server renumbered the folder since planning. Its old UIDs
			// mean nothing now; the next run re-plans it. Not "done": the
			// folder is flagged incomplete and the run reports the skip.
			f.incomplete.Store(true)
			e.skipped.Add(int64(len(b.uids)))
			e.noteError(fmt.Sprintf("%s: folder changed on the server (UIDVALIDITY) – archive again", f.name))
			e.sched.Finish()
			return nil // the folder is selected, but *cur stays nil
		}
		*cur = f
	}

	requested := make(map[uint32]bool, len(b.uids))
	for _, u := range b.uids {
		requested[u] = true
	}
	received := map[uint32]bool{}
	var empty []uint32

	touch()
	err := imapx.FetchBodies(conn, b.uids,
		func(r io.Reader) (pack.Compressed, error) {
			return comp.Compress(&activityReader{r: r, touch: touch})
		},
		func(m imapx.FetchedMessage, data pack.Compressed, ok bool) error {
			touch()
			// Only a response with a body counts; a flag-only update for the
			// same UID must neither mark it done nor shadow the real body.
			if !ok || !requested[m.UID] || received[m.UID] {
				return nil
			}
			if data.RawLen == 0 && m.Size > 0 {
				// An empty body for a message the server says has content
				// is not the message. Record as failed, retried next run.
				received[m.UID] = true
				empty = append(empty, m.UID)
				return nil
			}
			received[m.UID] = true
			if m.Size == 0 {
				m.Size = b.sizes[m.UID]
			}
			select {
			case e.items <- item{folder: f, meta: m, data: data}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})

	var remaining []uint32
	for _, u := range b.uids {
		if !received[u] {
			remaining = append(remaining, u)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			e.sched.Finish()
			return err
		}
		if len(remaining) == 0 {
			e.sched.Finish()
		} else {
			e.retry(&batch{folder: f, uids: remaining, sizes: b.sizes, attempts: b.attempts}, err, len(received) > 0)
		}
		e.noteError(imapx.Classify(err).Error())
		e.ctl.OnThrottle()
		return err
	}
	// Requested but not returned. Usually deleted on the server meanwhile,
	// but a server may also refuse a single broken message. Never skip
	// silently: record as failed (shown in the UI, retried next run). If the
	// message really is gone, the next run marks the record as lost.
	if len(remaining) > 0 {
		e.recordFailures(f, b.sizes, remaining, "message not returned by the server")
	}
	if len(empty) > 0 {
		e.recordFailures(f, b.sizes, empty, "server returned an empty message body")
	}
	e.sched.Finish()
	e.ctl.OnSuccess()
	return nil
}

// retry re-queues a batch after an error. Attempts only count when the batch
// made no progress at all, so a flaky connection doesn't fail innocent
// messages. Repeatedly failing batches are split down to single messages;
// only a single message that keeps failing is recorded as failed.
func (e *engine) retry(b *batch, err error, progressed bool) {
	if !progressed {
		b.attempts++
	}
	switch {
	case len(b.uids) > 1 && b.attempts >= 2:
		// Isolate a bad message: split until single messages remain. The
		// halves get a fresh budget so innocent messages are never failed
		// together with a "poison" one.
		mid := len(b.uids) / 2
		e.sched.Retry(&batch{folder: b.folder, uids: b.uids[:mid], sizes: b.sizes, attempts: 1})
		e.sched.AddFront(&batch{folder: b.folder, uids: b.uids[mid:], sizes: b.sizes, attempts: 1})
	case b.attempts >= e.cfg.MaxAttempts:
		e.failBatch(b, b.uids, imapx.Classify(err).Error())
	default:
		e.sched.Retry(b)
	}
}

// failBatch records messages as failed and finishes the batch.
func (e *engine) failBatch(b *batch, uids []uint32, msg string) {
	e.recordFailures(b.folder, b.sizes, uids, msg)
	e.sched.Finish()
}

// recordFailures stores failed messages in the catalog (shown in the UI and
// retried on the next run).
func (e *engine) recordFailures(f *folderPlan, sizes map[uint32]int64, uids []uint32, msg string) {
	for _, u := range uids {
		if err := e.cat.RecordFailure(context.Background(), f.id, f.uidValidity, u, sizes[u], msg); err != nil {
			slog.Warn("record failure", "err", err)
		}
	}
	e.failed.Add(int64(len(uids)))
	e.noteError(fmt.Sprintf("%s: %s", f.name, msg))
}

type activityReader struct {
	r     io.Reader
	touch func()
}

func (a *activityReader) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if n > 0 {
		a.touch()
	}
	return n, err
}

// --- writer -----------------------------------------------------------------

type recordMeta struct {
	Folder       string    `json:"folder"`
	Delimiter    string    `json:"delimiter,omitempty"`
	UID          uint32    `json:"uid"`
	UIDValidity  uint32    `json:"uidValidity"`
	InternalDate time.Time `json:"internalDate"`
	Flags        []string  `json:"flags,omitempty"`
}

// writer is the only goroutine that touches the pack files and commits to
// the catalog. Pack data is fsynced before the catalog transaction, so the
// catalog never references bytes that aren't on disk.
func (e *engine) writer(w *pack.Writer, known map[[32]byte]struct{}) error {
	var (
		blobs   []catalog.BlobRow
		msgs    []catalog.MessageRow
		pending int64
		failed  error
	)
	commit := func() error {
		if len(msgs) == 0 && len(blobs) == 0 {
			return nil
		}
		if err := w.Sync(); err != nil {
			return err
		}
		// Background context: work that reached the writer is committed even
		// when the run is being cancelled.
		if err := e.cat.CommitBatch(context.Background(), blobs, msgs); err != nil {
			return err
		}
		blobs, msgs, pending = blobs[:0], msgs[:0], 0
		return nil
	}
	fail := func(err error) {
		failed = err
		e.setFatal(err)
	}
	t := time.NewTicker(e.cfg.CommitInterval)
	defer t.Stop()
	for {
		select {
		case it, ok := <-e.items:
			if !ok {
				if failed == nil {
					failed = commit()
				}
				return failed
			}
			if failed != nil {
				continue // drain so workers don't block
			}
			sha := it.data.SHA256
			if _, dup := known[sha]; dup {
				e.deduped.Add(1)
			} else {
				meta, _ := json.Marshal(recordMeta{
					Folder: it.folder.name, Delimiter: it.folder.delimiter, UID: it.meta.UID, UIDValidity: it.folder.uidValidity,
					InternalDate: it.meta.InternalDate, Flags: it.meta.Flags,
				})
				loc, err := w.Append(sha, it.data.RawLen, meta, it.data.Data)
				if errors.Is(err, pack.ErrTooLarge) {
					// Nothing written; this one message can't be stored.
					e.recordFailures(it.folder, map[uint32]int64{it.meta.UID: it.meta.Size}, []uint32{it.meta.UID}, err.Error())
					continue
				}
				if err != nil {
					fail(err)
					continue
				}
				known[sha] = struct{}{}
				blobs = append(blobs, catalog.BlobRow{
					SHA256: sha, PackID: loc.PackID, Offset: loc.Offset, RecordLen: loc.RecordLen,
					RawLen: it.data.RawLen, CompressedLen: int64(len(it.data.Data)),
				})
				pending += loc.RecordLen
				e.stored.Add(loc.RecordLen)
			}
			msgs = append(msgs, catalog.MessageRow{
				FolderID: it.folder.id, UIDValidity: it.folder.uidValidity, UID: it.meta.UID, SHA256: sha,
				InternalDate: it.meta.InternalDate, Size: it.meta.Size, Flags: it.meta.Flags,
			})
			e.archived.Add(1)
			e.bytes.Add(it.meta.Size)
			if pending >= e.cfg.CommitBytes || len(msgs) >= 2000 {
				if err := commit(); err != nil {
					fail(err)
				}
			}
		case <-t.C:
			if failed == nil {
				if err := commit(); err != nil {
					fail(err)
				}
			}
		}
	}
}

// --- progress ---------------------------------------------------------------

func (e *engine) progressLoop(totalBytes int64, done <-chan struct{}) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			e.publish(totalBytes, e.ctl.active.Load())
		}
	}
}

// publish pushes counters, a smoothed transfer rate and the ETA.
func (e *engine) publish(totalBytes int64, conns int32) {
	doneBytes := e.bytes.Load()
	e.mu.Lock()
	now := time.Now()
	if !e.lastTick.IsZero() {
		if dt := now.Sub(e.lastTick).Seconds(); dt > 0 {
			inst := float64(doneBytes-e.lastDone) / dt
			if e.rate == 0 {
				e.rate = inst
			} else {
				e.rate = 0.2*inst + 0.8*e.rate // EWMA over ~2.5 s
			}
		}
	}
	e.lastTick, e.lastDone = now, doneBytes
	rate, lastErr := e.rate, e.lastErr
	e.mu.Unlock()

	var eta int64
	if rate > 1 {
		eta = int64(float64(totalBytes-doneBytes) / rate)
	}
	s := e.stats()
	e.report(func(p *jobs.Progress) {
		p.MessagesDone = s.Archived + s.Failed + s.Vanished + s.Skipped
		p.BytesDone = doneBytes
		p.BytesPerSec = int64(rate)
		p.EtaSec = eta
		p.Connections = int(conns)
		p.StoredBytes = s.StoredBytes
		p.Failed = s.Failed
		p.Skipped = s.Skipped
		p.LastError = lastErr
		p.Current = ""
	})
}

// --- scheduler --------------------------------------------------------------

type batch struct {
	folder   *folderPlan
	uids     []uint32
	sizes    map[uint32]int64
	bytes    int64
	attempts int
}

type totals struct {
	messages, bytes int64
}

// scheduler hands out batches, preferring the folder a worker has already
// selected (saves EXAMINE round trips). outstanding counts batches that are
// queued or in flight; the run is done when it reaches zero.
type scheduler struct {
	mu          sync.Mutex
	queues      map[*folderPlan][]*batch
	order       []*folderPlan
	outstanding int
	total       totals
	changed     chan struct{}
}

func newScheduler() *scheduler {
	return &scheduler{queues: map[*folderPlan][]*batch{}, changed: make(chan struct{})}
}

func (s *scheduler) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Add queues a new batch.
func (s *scheduler) Add(b *batch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outstanding++
	if _, ok := s.queues[b.folder]; !ok {
		s.order = append(s.order, b.folder)
	}
	s.queues[b.folder] = append(s.queues[b.folder], b)
	s.total.messages += int64(len(b.uids))
	for _, u := range b.uids {
		s.total.bytes += b.sizes[u]
	}
	s.notifyLocked()
}

// AddFront queues an extra batch (from a split) at the front.
func (s *scheduler) AddFront(b *batch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outstanding++
	s.queues[b.folder] = append([]*batch{b}, s.queues[b.folder]...)
	s.notifyLocked()
}

// Retry puts an in-flight batch back at the front of its queue.
func (s *scheduler) Retry(b *batch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queues[b.folder] = append([]*batch{b}, s.queues[b.folder]...)
	s.notifyLocked()
}

// Finish marks an in-flight batch as completed.
func (s *scheduler) Finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outstanding--
	s.notifyLocked()
}

func (s *scheduler) Done() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outstanding <= 0
}

func (s *scheduler) Totals() (int, totals) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outstanding, s.total
}

// Next blocks until a batch is available (nil when all work is done or ctx
// is cancelled).
func (s *scheduler) Next(ctx context.Context, prefer *folderPlan) *batch {
	for {
		s.mu.Lock()
		if b := s.popLocked(prefer); b != nil {
			s.mu.Unlock()
			return b
		}
		if s.outstanding <= 0 {
			s.mu.Unlock()
			return nil
		}
		ch := s.changed
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil
		}
	}
}

func (s *scheduler) popLocked(prefer *folderPlan) *batch {
	pop := func(f *folderPlan) *batch {
		q := s.queues[f]
		if len(q) == 0 {
			return nil
		}
		s.queues[f] = q[1:]
		return q[0]
	}
	if prefer != nil {
		if b := pop(prefer); b != nil {
			return b
		}
	}
	for _, f := range s.order {
		if b := pop(f); b != nil {
			return b
		}
	}
	return nil
}

// --- connection controller (AIMD) -------------------------------------------

type controller struct {
	cfg      Config
	active   atomic.Int32
	loggedIn atomic.Bool

	mu           sync.Mutex
	target       int
	lastChange   time.Time // any target change (restarts the ramp timer)
	lastDecrease time.Time
	backoff      time.Duration
	until        time.Time
	failures     int // consecutive throttle signals without a success
}

func newController(cfg Config) *controller {
	return &controller{cfg: cfg, target: cfg.StartConns, lastChange: time.Now()}
}

func (c *controller) Target() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.target
}

// OnSuccess: additive increase after a quiet period.
func (c *controller) OnSuccess() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures, c.backoff = 0, 0
	if c.target < c.cfg.MaxConns && time.Since(c.lastChange) >= c.cfg.RampInterval {
		c.target++
		c.lastChange = time.Now()
		slog.Info("archive: more connections", "target", c.target)
	}
}

// OnThrottle: multiplicative decrease plus exponential backoff with jitter.
// Returns the number of consecutive failures.
func (c *controller) OnThrottle() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	// Several connections usually fail at once; halve only once per burst.
	if time.Since(c.lastDecrease) > 2*time.Second && c.target > 1 {
		c.target = max(1, c.target/2)
		c.lastChange, c.lastDecrease = time.Now(), time.Now()
		slog.Info("archive: fewer connections", "target", c.target)
	}
	c.backoff = min(max(c.backoff*2, c.cfg.BackoffMin), c.cfg.BackoffMax)
	jitter := time.Duration(float64(c.backoff) * (0.75 + 0.5*rand.Float64()))
	c.until = time.Now().Add(jitter)
	return c.failures
}

// WaitBackoff sleeps until the current backoff has passed.
func (c *controller) WaitBackoff(ctx context.Context) error {
	c.mu.Lock()
	d := time.Until(c.until)
	c.mu.Unlock()
	if d <= 0 {
		return nil
	}
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
