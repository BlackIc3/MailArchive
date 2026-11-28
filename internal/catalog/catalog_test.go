package catalog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"mailarchive/internal/imapx"
)

func TestDiscoveryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	err = c.SaveDiscovery(ctx, []imapx.Folder{
		{Name: "INBOX", Selectable: true, SpecialUse: `\Inbox`, Messages: 10, Bytes: 1000, UIDValidity: 7},
		{Name: "Archiv/2015", Selectable: true, Messages: 5, Bytes: 500},
		{Name: "[Gmail]", Selectable: false},
	}, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()

	// Reopen to make sure migrations are idempotent.
	c, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	folders, err := c.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 3 || folders[0].Name != "INBOX" {
		t.Fatalf("unexpected folders: %+v", folders)
	}
	s, err := c.Summary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Folders != 2 || s.ServerMessages != 15 || s.ServerBytes != 1500 {
		t.Fatalf("unexpected summary: %+v", s)
	}

	// A second discovery without "Archiv/2015" keeps it but marks it absent.
	if err := c.SaveDiscovery(ctx, []imapx.Folder{{Name: "INBOX", Selectable: true, Messages: 11, Bytes: 1100}}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	folders, _ = c.Folders(ctx)
	for _, f := range folders {
		if f.Name == "Archiv/2015" && f.PresentOnServer {
			t.Error("removed folder still marked present")
		}
	}
}

func TestCommitBatchAndFailures(t *testing.T) {
	c, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if err := c.SaveDiscovery(ctx, []imapx.Folder{{Name: "INBOX", Selectable: true, Messages: 2, Bytes: 30, UIDValidity: 9}}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ids, _ := c.FolderIDs(ctx)
	inbox := ids["INBOX"]

	if err := c.RecordFailure(ctx, inbox, 9, 2, 20, "boom"); err != nil {
		t.Fatal(err)
	}
	sha := [32]byte{1}
	err = c.CommitBatch(ctx,
		[]BlobRow{{SHA256: sha, PackID: 1, Offset: 16, RecordLen: 100, RawLen: 10, CompressedLen: 40}},
		[]MessageRow{
			{FolderID: inbox, UIDValidity: 9, UID: 1, SHA256: sha, Size: 10, Flags: []string{`\Seen`}},
			{FolderID: inbox, UIDValidity: 9, UID: 2, SHA256: sha, Size: 20}, // duplicate content, retried
		})
	if err != nil {
		t.Fatal(err)
	}
	uids, _ := c.ArchivedUIDs(ctx, inbox, 9)
	if len(uids) != 2 {
		t.Fatalf("archived uids: %v", uids)
	}
	ends, _ := c.PackEnds(ctx)
	if ends[1] != 116 {
		t.Fatalf("pack ends: %v", ends)
	}
	blobs, _ := c.KnownBlobs(ctx)
	if _, ok := blobs[sha]; !ok || len(blobs) != 1 {
		t.Fatalf("blobs: %v", blobs)
	}
	s, _ := c.Summary(ctx)
	if s.ArchivedMessages != 2 || s.ArchivedBytes != 30 || s.StoredBytes != 100 || s.FailedMessages != 0 {
		t.Fatalf("summary: %+v", s)
	}
}

// Special characters in the archive path must never make two
// accounts share a catalog or open a file outside the account folder.
func TestOpenWithSpecialCharactersInPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Mail #Archiv %20 & Co")
	for _, acc := range []string{"a", "b"} {
		dir := filepath.Join(root, acc)
		os.MkdirAll(dir, 0o700)
		c, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if acc == "a" {
			c.SaveDiscovery(context.Background(), []imapx.Folder{{Name: "INBOX", Selectable: true, Messages: 5}}, nil, time.Now())
		} else if s, _ := c.Summary(context.Background()); s.Folders != 0 {
			t.Fatal("account b sees account a's catalog")
		}
		c.Close()
		if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
			t.Fatalf("catalog not created inside %s", dir)
		}
	}
	if _, err := Open(filepath.Join(t.TempDir(), "what?")); !errors.Is(err, ErrUnsupportedPath) && runtime.GOOS != "windows" {
		t.Fatalf("'?' in path must be refused, got %v", err)
	}
}

// Completeness comes from the server's UID list, not counts.
func TestPendingIsExact(t *testing.T) {
	c, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	folders := []imapx.Folder{{Name: "INBOX", Selectable: true, UIDValidity: 1, Messages: 2}}
	c.SaveDiscovery(ctx, folders, map[string][]imapx.MessageRef{"INBOX": {{UID: 1, Size: 10}, {UID: 2, Size: 20}}}, time.Now())
	ids, _ := c.FolderIDs(ctx)
	commit := func(uid uint32) {
		sha := [32]byte{byte(uid)}
		if err := c.CommitBatch(ctx, []BlobRow{{SHA256: sha, PackID: 1, Offset: int64(uid) * 100, RecordLen: 100}},
			[]MessageRow{{FolderID: ids["INBOX"], UIDValidity: 1, UID: uid, SHA256: sha, Size: 10}}); err != nil {
			t.Fatal(err)
		}
	}
	commit(1)
	commit(2)
	s, _ := c.Summary(ctx)
	if !s.PendingKnown || s.PendingMessages != 0 {
		t.Fatalf("expected complete: %+v", s)
	}
	// On the server: 1 and 2 deleted, 3 arrived. Counts say 2 archived of 1
	// on the server – the old logic called that complete.
	c.SaveDiscovery(ctx, folders, map[string][]imapx.MessageRef{"INBOX": {{UID: 3, Size: 30}}}, time.Now())
	s, _ = c.Summary(ctx)
	if s.PendingMessages != 1 || s.PendingBytes != 30 {
		t.Fatalf("new mail must be pending: %+v", s)
	}
	fs, _ := c.Folders(ctx)
	if fs[0].PendingMessages != 1 {
		t.Fatalf("folder pending wrong: %+v", fs[0])
	}
	// A damaged copy counts as pending again.
	commit(3)
	c.SetDamaged(ctx, [32]byte{3}, true)
	if s, _ = c.Summary(ctx); s.PendingMessages != 1 {
		t.Fatalf("damaged copy must be pending: %+v", s)
	}
}

// Failures of mails that vanished are kept as "lost".
func TestFailuresBecomeLostNotDeleted(t *testing.T) {
	c, _ := Open(t.TempDir())
	defer c.Close()
	ctx := context.Background()
	c.SaveDiscovery(ctx, []imapx.Folder{{Name: "INBOX", Selectable: true, UIDValidity: 1}}, nil, time.Now())
	ids, _ := c.FolderIDs(ctx)
	c.RecordFailure(ctx, ids["INBOX"], 1, 7, 100, "boom")
	if err := c.PrunePlan(ctx, ids["INBOX"], 1, map[uint32]struct{}{}); err != nil {
		t.Fatal(err)
	}
	s, _ := c.Summary(ctx)
	if s.FailedMessages != 0 || s.LostMessages != 1 {
		t.Fatalf("expected the failure to be kept as lost: %+v", s)
	}
	// It comes back on the server: retry it again.
	c.PrunePlan(ctx, ids["INBOX"], 1, map[uint32]struct{}{7: {}})
	if s, _ = c.Summary(ctx); s.FailedMessages != 1 || s.LostMessages != 0 {
		t.Fatalf("reappeared mail must be retried: %+v", s)
	}
}

// A failed scan must not make a folder look complete.
func TestFailedScanIsNeverComplete(t *testing.T) {
	c, _ := Open(t.TempDir())
	defer c.Close()
	ctx := context.Background()
	ok := []imapx.Folder{{Name: "INBOX", Selectable: true, UIDValidity: 5, Messages: 3, Bytes: 30}}
	c.SaveDiscovery(ctx, ok, map[string][]imapx.MessageRef{"INBOX": {{UID: 1}, {UID: 2}, {UID: 3}}}, time.Now())
	if s, _ := c.Summary(ctx); !s.PendingKnown || s.PendingMessages != 3 {
		t.Fatalf("setup: %+v", s)
	}
	// Next scan fails half-way (SELECT error: zero values, partial counts).
	failed := []imapx.Folder{{Name: "INBOX", Selectable: true, UIDValidity: 0, Messages: 0, Error: "server_error: NO"}}
	c.SaveDiscovery(ctx, failed, map[string][]imapx.MessageRef{}, time.Now())
	s, _ := c.Summary(ctx)
	if s.PendingKnown || s.FolderErrors != 1 {
		t.Fatalf("failed scan must make the state unknown: %+v", s)
	}
	fs, _ := c.Folders(ctx)
	if fs[0].UIDsKnown || fs[0].UIDValidity != 5 || fs[0].Messages != 3 {
		t.Fatalf("previous values must be kept, folder unknown: %+v", fs[0])
	}
	// A later successful scan restores a known state.
	c.SaveDiscovery(ctx, ok, map[string][]imapx.MessageRef{"INBOX": {{UID: 1}, {UID: 2}, {UID: 3}}}, time.Now())
	if s, _ := c.Summary(ctx); !s.PendingKnown || s.FolderErrors != 0 {
		t.Fatalf("successful rescan: %+v", s)
	}
}

func TestRenumberedFolderDropsOldFailures(t *testing.T) {
	c, _ := Open(t.TempDir())
	defer c.Close()
	ctx := context.Background()
	c.SaveDiscovery(ctx, []imapx.Folder{{Name: "INBOX", Selectable: true, UIDValidity: 1}}, nil, time.Now())
	ids, _ := c.FolderIDs(ctx)
	c.RecordFailure(ctx, ids["INBOX"], 1, 7, 100, "boom")
	c.PrunePlan(ctx, ids["INBOX"], 2, map[uint32]struct{}{}) // renumbered
	if s, _ := c.Summary(ctx); s.FailedMessages != 0 || s.LostMessages != 0 {
		t.Fatalf("old-UIDVALIDITY record must not be reported: %+v", s)
	}
}
