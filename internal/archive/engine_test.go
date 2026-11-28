package archive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mailarchive/internal/catalog"
	"mailarchive/internal/devimap"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/imapx"
	"mailarchive/internal/jobs"
	"mailarchive/internal/pack"
	"mailarchive/internal/providers"
)

func startServer(t *testing.T, o devimap.Options) (*devimap.Server, imapx.Server) {
	t.Helper()
	if o.Folders == nil {
		o.Folders = []devimap.FolderSpec{{Name: "INBOX", Count: 60}, {Name: "Gesendet", Count: 25}, {Name: "Archiv", Count: 0}, {Name: "Archiv/2015", Count: 30}}
	}
	if o.MaxAttachment == 0 {
		o.AttachmentRatio, o.MaxAttachment = 0.2, 64<<10
	}
	s, err := devimap.Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := imapx.TrustExtraCA(s.CACertPEM); err != nil {
		t.Fatal(err)
	}
	return s, imapx.Server{Host: "127.0.0.1", Port: s.Port, Security: providers.SecurityTLS, Username: s.Username}
}

func testConfig() Config {
	cfg := DefaultConfig()
	cfg.StartConns, cfg.MaxConns = 2, 3
	cfg.BatchCount = 7 // many small batches
	cfg.CommitInterval = 50 * time.Millisecond
	cfg.BackoffMin, cfg.BackoffMax = 10*time.Millisecond, 200*time.Millisecond
	cfg.RampInterval = 100 * time.Millisecond
	return cfg
}

type recorder struct {
	mu sync.Mutex
	p  jobs.Progress
	on func(jobs.Progress)
}

func (r *recorder) report(fn func(*jobs.Progress)) {
	r.mu.Lock()
	fn(&r.p)
	p := r.p
	r.mu.Unlock()
	if r.on != nil {
		r.on(p)
	}
}

func openCatalog(t *testing.T, dir string) *catalog.Catalog {
	t.Helper()
	c, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// verifyArchive checks, through the catalog, that every stored message is
// readable, matches its fingerprint, and that the archive holds exactly the
// server's distinct messages.
func verifyArchive(t *testing.T, dir string, cat *catalog.Catalog, s *devimap.Server) {
	t.Helper()
	want := s.Hashes()
	got := map[[32]byte]bool{}
	err := cat.VerifyItems(context.Background(), func(it catalog.VerifyItem) error {
		if it.Damaged {
			return fmt.Errorf("blob %x still marked damaged", it.SHA256[:4])
		}
		raw, err := pack.ReadMessage(filepath.Join(dir, "packs"), pack.Location{PackID: it.PackID, Offset: it.Offset, RecordLen: it.RecordLen}, it.SHA256)
		if err != nil {
			return err
		}
		if sha256.Sum256(raw) != it.SHA256 {
			return fmt.Errorf("blob %x has other content", it.SHA256[:4])
		}
		got[it.SHA256] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("archive has %d distinct messages, server %d", len(got), len(want))
	}
	for h := range want {
		if !got[h] {
			t.Fatalf("message %x missing from archive", h[:4])
		}
	}
	msgs, _ := s.Totals()
	sum, _ := cat.Summary(context.Background())
	if sum.ArchivedMessages != int64(msgs) || sum.FailedMessages != 0 {
		t.Fatalf("catalog: %+v, server has %d messages", sum, msgs)
	}
}

func TestArchiveFullIncrementalDedup(t *testing.T) {
	s, srv := startServer(t, devimap.Options{})
	// Same message in two folders → stored once.
	dup := []byte("From: a@b.de\r\nSubject: doppelt\r\n\r\nzweimal da\r\n")
	if err := s.Append("INBOX", dup); err != nil {
		t.Fatal(err)
	}
	if err := s.Append("Archiv/2015", dup); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cat := openCatalog(t, dir)
	ctx := context.Background()

	var rec recorder
	stats, err := Run(ctx, testConfig(), srv, s.Password, dir, cat, rec.report)
	if err != nil {
		t.Fatal(err)
	}
	total, _ := s.Totals()
	if stats.Archived != int64(total) || stats.Deduped != 1 || stats.Failed != 0 {
		t.Fatalf("stats %+v, server has %d", stats, total)
	}
	if rec.p.MessagesDone != rec.p.MessagesTotal || rec.p.BytesDone != rec.p.BytesTotal {
		t.Fatalf("final progress incomplete: %+v", rec.p)
	}
	verifyArchive(t, dir, cat, s)

	// Nothing new → nothing downloaded.
	rec = recorder{}
	stats, err = Run(ctx, testConfig(), srv, s.Password, dir, cat, rec.report)
	if err != nil || stats.Archived != 0 || rec.p.AlreadyArchived != int64(total) {
		t.Fatalf("second run: %+v %+v %v", stats, rec.p, err)
	}

	// One new mail → exactly one download.
	if err := s.Append("INBOX", []byte("Subject: neu\r\n\r\nneue Mail\r\n")); err != nil {
		t.Fatal(err)
	}
	stats, err = Run(ctx, testConfig(), srv, s.Password, dir, cat, (&recorder{}).report)
	if err != nil || stats.Archived != 1 {
		t.Fatalf("incremental run: %+v %v", stats, err)
	}
	verifyArchive(t, dir, cat, s)

	folders, _ := cat.Folders(ctx)
	for _, f := range folders {
		if f.Selectable && f.LastSyncedAt == nil {
			t.Errorf("folder %s not marked synced", f.Name)
		}
	}
}

func TestArchiveRespectsConnectionLimit(t *testing.T) {
	s, srv := startServer(t, devimap.Options{MaxConns: 2})
	cfg := testConfig()
	cfg.StartConns, cfg.MaxConns = 4, 4 // more than the server allows
	dir := t.TempDir()
	cat := openCatalog(t, dir)
	stats, err := Run(context.Background(), cfg, srv, s.Password, dir, cat, (&recorder{}).report)
	if err != nil {
		t.Fatal(err)
	}
	if s.Rejected() == 0 {
		t.Fatal("expected the server to reject connections")
	}
	if stats.Failed != 0 {
		t.Fatalf("throttling must not fail messages: %+v", stats)
	}
	verifyArchive(t, dir, cat, s)
}

func TestArchiveResumesAfterCancel(t *testing.T) {
	s, srv := startServer(t, devimap.Options{BytesPerSec: 400 << 10})
	dir := t.TempDir()
	cat := openCatalog(t, dir)

	ctx, cancel := context.WithCancel(context.Background())
	rec := recorder{on: func(p jobs.Progress) {
		if p.Phase == "download" && p.MessagesDone >= 15 {
			cancel()
		}
	}}
	_, err := Run(ctx, testConfig(), srv, s.Password, dir, cat, rec.report)
	if err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
	sum, _ := cat.Summary(context.Background())
	total, _ := s.Totals()
	if sum.ArchivedMessages == 0 || sum.ArchivedMessages >= int64(total) {
		t.Fatalf("expected a partial archive, got %d of %d", sum.ArchivedMessages, total)
	}

	s.SetLimits(0, 0)
	rec = recorder{}
	stats, err := Run(context.Background(), testConfig(), srv, s.Password, dir, cat, rec.report)
	if err != nil {
		t.Fatal(err)
	}
	if rec.p.AlreadyArchived != sum.ArchivedMessages || stats.Archived != int64(total)-sum.ArchivedMessages {
		t.Fatalf("resume: already %d, archived %d, before %d, total %d", rec.p.AlreadyArchived, stats.Archived, sum.ArchivedMessages, total)
	}
	verifyArchive(t, dir, cat, s)
}

func TestArchiveWrongPassword(t *testing.T) {
	s, srv := startServer(t, devimap.Options{Folders: []devimap.FolderSpec{{Name: "INBOX", Count: 3}}})
	_ = s
	dir := t.TempDir()
	_, err := Run(context.Background(), testConfig(), srv, "falsch", dir, openCatalog(t, dir), (&recorder{}).report)
	if imapx.Classify(err).Code != imapx.CodeAuth {
		t.Fatalf("expected auth error, got %v", err)
	}
}

// TestRecoveryWithoutServer simulates a catalog that lost its last
// transactions (power loss, archive copied without the -wal file) while the
// mails are no longer available on the server: everything must come back
// from the packs alone.
func TestRecoveryWithoutServer(t *testing.T) {
	s, srv := startServer(t, devimap.Options{})
	dir := t.TempDir()
	cat := openCatalog(t, dir)
	if _, err := Run(context.Background(), testConfig(), srv, s.Password, dir, cat, (&recorder{}).report); err != nil {
		t.Fatal(err)
	}
	before, _ := cat.Summary(context.Background())

	// Forget the newest records of the last pack.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, catalog.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var cutoff int64
	db.QueryRow(`SELECT offset FROM blobs ORDER BY pack_id DESC, offset DESC LIMIT 1 OFFSET 20`).Scan(&cutoff)
	res, err := db.Exec(`DELETE FROM messages WHERE sha256 IN (SELECT sha256 FROM blobs WHERE offset > ? AND pack_id = (SELECT MAX(pack_id) FROM blobs))`, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	lost, _ := res.RowsAffected()
	if _, err := db.Exec(`DELETE FROM blobs WHERE offset > ? AND pack_id = (SELECT MAX(pack_id) FROM blobs)`, cutoff); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if lost == 0 {
		t.Fatal("test setup: nothing removed")
	}

	s.Close() // mails are gone from the server
	if _, err := Run(context.Background(), testConfig(), srv, s.Password, dir, cat, (&recorder{}).report); err == nil {
		t.Fatal("expected a connection error")
	}
	after, _ := cat.Summary(context.Background())
	if after.ArchivedMessages != before.ArchivedMessages || after.StoredBytes != before.StoredBytes {
		t.Fatalf("recovery incomplete: before %+v, after %+v (removed %d)", before, after, lost)
	}
}

func TestSecondWriterIsRefused(t *testing.T) {
	s, srv := startServer(t, devimap.Options{Folders: []devimap.FolderSpec{{Name: "INBOX", Count: 3}}})
	dir := t.TempDir()
	unlock, err := fsutil.Lock(filepath.Join(dir, LockFile))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, err = Run(context.Background(), testConfig(), srv, s.Password, dir, openCatalog(t, dir), (&recorder{}).report)
	if !errors.Is(err, fsutil.ErrLocked) || ClassifyError(err).Code != "archive_locked" {
		t.Fatalf("expected archive_locked, got %v", err)
	}
}

// TestVerifyMarksDamageAndArchiveRepairs: a damaged stored copy is found by
// Verify and replaced by the next archive run – no rows are ever dropped.
func TestVerifyMarksDamageAndArchiveRepairs(t *testing.T) {
	s, srv := startServer(t, devimap.Options{})
	dir := t.TempDir()
	cat := openCatalog(t, dir)
	ctx := context.Background()
	if _, err := Run(ctx, testConfig(), srv, s.Password, dir, cat, (&recorder{}).report); err != nil {
		t.Fatal(err)
	}
	st, err := Verify(ctx, dir, cat, (&recorder{}).report)
	if err != nil || st.Damaged != 0 || st.Checked == 0 {
		t.Fatalf("clean archive: %+v %v", st, err)
	}

	// Damage one record in the middle of the first pack.
	p := filepath.Join(dir, "packs", "000001.pack")
	data, _ := os.ReadFile(p)
	data[len(data)/2] ^= 0xff
	os.WriteFile(p, data, 0o600)

	st, err = Verify(ctx, dir, cat, (&recorder{}).report)
	if err != nil || st.Damaged != 1 {
		t.Fatalf("expected one damaged message: %+v %v", st, err)
	}
	sum, _ := cat.Summary(ctx)
	total, _ := s.Totals()
	if sum.DamagedMessages < 1 || sum.ArchivedMessages != int64(total) {
		t.Fatalf("damage must be marked without forgetting rows: %+v", sum)
	}

	// The next archive run downloads the damaged message again.
	stats, err := Run(ctx, testConfig(), srv, s.Password, dir, cat, (&recorder{}).report)
	if err != nil || stats.Archived < 1 {
		t.Fatalf("repair run: %+v %v", stats, err)
	}
	st, err = Verify(ctx, dir, cat, (&recorder{}).report)
	if err != nil || st.Damaged != 0 {
		t.Fatalf("after repair: %+v %v", st, err)
	}
	sum, _ = cat.Summary(ctx)
	if sum.DamagedMessages != 0 || sum.ArchivedMessages != int64(total) {
		t.Fatalf("summary after repair: %+v", sum)
	}
	verifyArchive(t, dir, cat, s)
}

// After a UIDVALIDITY mismatch on folder B, a following batch
// of folder A must be fetched from A again – never from B under A's UIDs.
func TestNoStaleFolderAfterUIDValidityMismatch(t *testing.T) {
	s, srv := startServer(t, devimap.Options{Folders: []devimap.FolderSpec{{Name: "INBOX"}, {Name: "Other"}}})
	for i := 1; i <= 4; i++ {
		s.Append("INBOX", []byte(fmt.Sprintf("Subject: INBOX %d\r\n\r\nx\r\n", i)))
		s.Append("Other", []byte(fmt.Sprintf("Subject: Other %d\r\n\r\ny\r\n", i)))
	}
	ctx := context.Background()
	conn, err := imapx.Connect(ctx, srv, s.Password)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	inboxUV, _ := conn.Examine("INBOX")

	cfg := testConfig()
	e := &engine{cfg: cfg, sched: newScheduler(), ctl: newController(cfg), items: make(chan item, 16),
		report: func(func(*jobs.Progress)) {}, cancel: func() {}}
	inbox := &folderPlan{name: "INBOX", uidValidity: inboxUV}
	other := &folderPlan{name: "Other", uidValidity: 999999} // changed since planning
	sizes := map[uint32]int64{}
	batches := []*batch{
		{folder: inbox, uids: []uint32{1}, sizes: sizes},
		{folder: other, uids: []uint32{1}, sizes: sizes},
		{folder: inbox, uids: []uint32{3, 4}, sizes: sizes},
	}
	for _, b := range batches {
		e.sched.Add(b)
	}
	var cur *folderPlan
	comp := pack.NewCompressor()
	for _, b := range batches {
		if err := e.process(ctx, conn, &cur, b, comp); err != nil {
			t.Fatal(err)
		}
	}
	close(e.items)
	for it := range e.items {
		if it.folder != inbox {
			t.Fatalf("unexpected item for %s", it.folder.name)
		}
		raw, _ := pack.Decompress(it.data.Data)
		if want := fmt.Sprintf("Subject: INBOX %d", it.meta.UID); !strings.HasPrefix(string(raw), want) {
			t.Fatalf("INBOX UID %d stored with wrong content: %q", it.meta.UID, raw[:20])
		}
	}
	if e.skipped.Load() != 1 || !other.incomplete.Load() {
		t.Fatal("mismatch must be counted and the folder flagged incomplete")
	}
}

// A missing or truncated pack must not block archiving; the
// affected mails are downloaded again while the server still has them.
func TestMissingOrShortPackIsRepaired(t *testing.T) {
	for _, mode := range []string{"missing", "short"} {
		t.Run(mode, func(t *testing.T) {
			s, srv := startServer(t, devimap.Options{})
			dir := t.TempDir()
			cat := openCatalog(t, dir)
			ctx := context.Background()
			if _, err := Run(ctx, testConfig(), srv, s.Password, dir, cat, (&recorder{}).report); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "packs", "000001.pack")
			if mode == "missing" {
				os.Remove(p)
			} else {
				st, _ := os.Stat(p)
				os.Truncate(p, st.Size()/2)
			}
			stats, err := Run(ctx, testConfig(), srv, s.Password, dir, cat, (&recorder{}).report)
			if err != nil || stats.Archived == 0 {
				t.Fatalf("archiving must continue and re-download: %+v %v", stats, err)
			}
			verifyArchive(t, dir, cat, s)
			if sum, _ := cat.Summary(ctx); sum.DamagedMessages != 0 || sum.PendingMessages != 0 {
				t.Fatalf("not fully repaired: %+v", sum)
			}
		})
	}
}

// One message the server can't deliver must not drag
// innocent messages of its batch into "failed".
func TestPoisonMessageIsIsolated(t *testing.T) {
	s, srv := startServer(t, devimap.Options{Folders: []devimap.FolderSpec{{Name: "INBOX", Count: 60}}, PoisonUID: 30})
	cfg := testConfig()
	cfg.BatchCount = 60 // all in one batch
	cfg.StartConns, cfg.MaxConns = 1, 1
	dir := t.TempDir()
	cat := openCatalog(t, dir)
	stats, err := Run(context.Background(), cfg, srv, s.Password, dir, cat, (&recorder{}).report)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failed != 1 || stats.Archived != 59 {
		t.Fatalf("expected exactly the poison message to fail: %+v", stats)
	}
	if sum, _ := cat.Summary(context.Background()); sum.FailedMessages != 1 || sum.PendingMessages != 1 {
		t.Fatalf("summary: %+v", sum)
	}
}

// A folder that can't be opened (deleted/renamed
// during the run) is skipped and flagged – no throttling, no mass failures.
func TestVanishedFolderIsSkipped(t *testing.T) {
	s, srv := startServer(t, devimap.Options{Folders: []devimap.FolderSpec{{Name: "INBOX", Count: 2}}})
	ctx := context.Background()
	conn, err := imapx.Connect(ctx, srv, s.Password)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cfg := testConfig()
	e := &engine{cfg: cfg, sched: newScheduler(), ctl: newController(cfg), items: make(chan item, 4),
		report: func(func(*jobs.Progress)) {}, cancel: func() {}}
	gone := &folderPlan{name: "Gelöscht", uidValidity: 1}
	b1 := &batch{folder: gone, uids: []uint32{1, 2}, sizes: map[uint32]int64{}}
	b2 := &batch{folder: gone, uids: []uint32{3}, sizes: map[uint32]int64{}}
	e.sched.Add(b1)
	e.sched.Add(b2)
	target := e.ctl.Target()
	var cur *folderPlan
	comp := pack.NewCompressor()
	for _, b := range []*batch{b1, b2} {
		if err := e.process(ctx, conn, &cur, b, comp); err != nil {
			t.Fatalf("connection must be kept: %v", err)
		}
	}
	if e.skipped.Load() != 3 || e.failed.Load() != 0 || !gone.incomplete.Load() || e.ctl.Target() != target || !e.sched.Done() {
		t.Fatalf("skipped=%d failed=%d incomplete=%v target %d→%d done=%v",
			e.skipped.Load(), e.failed.Load(), gone.incomplete.Load(), target, e.ctl.Target(), e.sched.Done())
	}
}
