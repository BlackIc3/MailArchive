package pack

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func compress(t *testing.T, c *Compressor, raw []byte) Compressed {
	t.Helper()
	out, err := c.Compress(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRoundTripAndRollover(t *testing.T) {
	dir := t.TempDir()
	w, _, err := OpenWriter(dir, nil, 4096, nil) // tiny max size to force rollovers
	if err != nil {
		t.Fatal(err)
	}
	c := NewCompressor()
	type stored struct {
		loc Location
		raw []byte
	}
	var all []stored
	for i := 0; i < 50; i++ {
		raw := []byte(fmt.Sprintf("Subject: %d\r\n\r\n%s", i, bytes.Repeat([]byte("Hallo Welt "), i*10)))
		cm := compress(t, c, raw)
		loc, err := w.Append(cm.SHA256, cm.RawLen, []byte(`{"uid":1}`), cm.Data)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, stored{loc, raw})
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if all[len(all)-1].loc.PackID < 2 {
		t.Fatalf("expected rollover, last pack id %d", all[len(all)-1].loc.PackID)
	}
	for _, s := range all {
		got, err := ReadMessage(dir, s.loc, sha256.Sum256(s.raw))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, s.raw) {
			t.Fatalf("content mismatch at %+v", s.loc)
		}
	}
	// Scan finds every record.
	n := 0
	for id := 1; id <= all[len(all)-1].loc.PackID; id++ {
		if err := Scan(dir, id, func(Location, Header, []byte) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if n != len(all) {
		t.Fatalf("scan found %d records, want %d", n, len(all))
	}
}

func TestRecoveryKeepsUncommittedRecords(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	c := NewCompressor()
	a := compress(t, c, []byte("committed"))
	locA, _ := w.Append(a.SHA256, a.RawLen, []byte(`{"uid":1}`), a.Data)
	b := compress(t, c, []byte("written but not committed"))
	locB, _ := w.Append(b.SHA256, b.RawLen, []byte(`{"uid":2}`), b.Data)
	w.Close()

	// The catalog only knows record A (e.g. it lost its last transaction).
	committed := map[int]int64{1: locA.Offset + locA.RecordLen}
	var recovered []Location
	w, _, err := OpenWriter(dir, committed, 0, func(loc Location, hdr Header, meta []byte) error {
		if hdr.SHA256 != b.SHA256 || string(meta) != `{"uid":2}` {
			t.Errorf("unexpected recovered record %+v %s", hdr, meta)
		}
		recovered = append(recovered, loc)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 1 || recovered[0] != locB {
		t.Fatalf("recovered %v, want [%v]", recovered, locB)
	}
	cc := compress(t, c, []byte("after restart"))
	locC, _ := w.Append(cc.SHA256, cc.RawLen, nil, cc.Data)
	w.Close()
	if locC.Offset != locB.Offset+locB.RecordLen {
		t.Fatalf("new record must follow the recovered one, got offset %d", locC.Offset)
	}
	for _, l := range []Location{locA, locB, locC} {
		if _, _, _, err := ReadRecord(dir, l); err != nil {
			t.Fatalf("record at %+v lost: %v", l, err)
		}
	}
}

func TestRecoverySavesTornTail(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	c := NewCompressor()
	a := compress(t, c, []byte("complete"))
	locA, _ := w.Append(a.SHA256, a.RawLen, nil, a.Data)
	w.Close()
	// Simulate a crash in the middle of writing the next record.
	path := filepath.Join(dir, FileName(1))
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.Write([]byte("MREC\x10\x00\x00\x00garbage"))
	f.Close()

	w, _, err := OpenWriter(dir, map[int]int64{1: locA.Offset + locA.RecordLen}, 0, func(Location, Header, []byte) error {
		t.Error("garbage must not be recovered")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	tails, _ := filepath.Glob(path + ".tail-*")
	if len(tails) != 1 {
		t.Fatalf("torn tail not saved aside: %v", tails)
	}
	if b, _ := os.ReadFile(tails[0]); !bytes.HasPrefix(b, []byte("MREC")) {
		t.Fatalf("saved tail has wrong content: %q", b)
	}
	if _, err := ReadMessage(dir, locA, a.SHA256); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownBrokenPackIsQuarantined(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, FileName(1)), []byte("not a pack at all"), 0o600)
	w, _, err := OpenWriter(dir, nil, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	q, _ := filepath.Glob(filepath.Join(dir, FileName(1)+".corrupt-*"))
	if len(q) != 1 {
		t.Fatal("foreign file was not kept aside")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName(2))); err != nil {
		t.Fatal("expected a fresh pack with a new id")
	}
}

func TestDetectsCorruption(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	c := NewCompressor()
	a := compress(t, c, []byte("important mail"))
	loc, _ := w.Append(a.SHA256, a.RawLen, nil, a.Data)
	w.Close()

	path := filepath.Join(dir, FileName(1))
	data, _ := os.ReadFile(path)
	data[len(data)-3] ^= 0xff
	os.WriteFile(path, data, 0o600)
	if _, err := ReadMessage(dir, loc, a.SHA256); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("expected ErrCorrupt, got %v", err)
	}

	// A location whose length doesn't match the record is rejected.
	bad := loc
	bad.RecordLen += 5
	if _, err := ReadMessage(dir, bad, a.SHA256); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("expected ErrCorrupt for wrong length, got %v", err)
	}

	before, _ := os.ReadFile(path)
	// Catalog expects more data than the file has, and knows a pack that is
	// gone: both are reported, archiving continues in a fresh pack, and the
	// short pack is left untouched.
	w, problems, err := OpenWriter(dir, map[int]int64{1: int64(len(data)) + 100, 7: 100}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	if len(problems) != 2 || problems[0] != (Problem{PackID: 1, ValidEnd: int64(len(data))}) || !problems[1].Missing || problems[1].PackID != 7 {
		t.Fatalf("unexpected problems %+v", problems)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("short pack was modified")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName(8))); err != nil {
		t.Fatal("expected new pack 000008 after the highest known id")
	}
}

// One damaged record in an unregistered region must not take
// the following valid records with it.
func TestRecoveryResyncsAfterDamagedRecord(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	c := NewCompressor()
	var locs []Location
	var sums [][32]byte
	for i := 0; i < 5; i++ {
		cm := compress(t, c, []byte(fmt.Sprintf("Mail Nummer %d mit etwas Inhalt", i)))
		l, _ := w.Append(cm.SHA256, cm.RawLen, []byte(fmt.Sprintf(`{"uid":%d}`, i+1)), cm.Data)
		locs = append(locs, l)
		sums = append(sums, cm.SHA256)
	}
	w.Close()
	path := filepath.Join(dir, FileName(1))
	data, _ := os.ReadFile(path)
	data[locs[1].Offset+locs[1].RecordLen-2] ^= 0xff // damage record 2
	os.WriteFile(path, data, 0o600)
	sizeBefore := int64(len(data))

	// Catalog knows nothing (lost): everything must be found except record 2.
	var got []Location
	w, _, err := OpenWriter(dir, nil, 0, func(loc Location, _ Header, _ []byte) error {
		got = append(got, loc)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	if len(got) != 4 || got[0] != locs[0] || got[1] != locs[2] || got[3] != locs[4] {
		t.Fatalf("recovered %v, want records 1,3,4,5", got)
	}
	if st, _ := os.Stat(path); st.Size() != sizeBefore {
		t.Fatal("pack must not be truncated when valid records follow the damage")
	}
	for _, i := range []int{0, 2, 3, 4} {
		if _, err := ReadMessage(dir, locs[i], sums[i]); err != nil {
			t.Fatalf("record %d unreadable: %v", i+1, err)
		}
	}
}

// A bit flip in the (unchecksummed) record header must not make an intact
// message unreadable: the catalog's hash is the authority.
func TestHeaderDamageDoesNotHideContent(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	c := NewCompressor()
	a := compress(t, c, []byte("wichtige Mail"))
	loc, _ := w.Append(a.SHA256, a.RawLen, nil, a.Data)
	w.Close()
	path := filepath.Join(dir, FileName(1))
	data, _ := os.ReadFile(path)
	data[loc.Offset+25] ^= 0xff // inside the header's SHA field
	os.WriteFile(path, data, 0o600)
	if got, err := ReadMessage(dir, loc, a.SHA256); err != nil || string(got) != "wichtige Mail" {
		t.Fatalf("intact content unreadable after header damage: %v", err)
	}
}

func TestShortPackReadIsCorrupt(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	c := NewCompressor()
	a := compress(t, c, []byte("x"))
	loc, _ := w.Append(a.SHA256, a.RawLen, nil, a.Data)
	w.Close()
	os.Truncate(filepath.Join(dir, FileName(1)), loc.Offset) // record gone
	if _, err := ReadMessage(dir, loc, a.SHA256); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("missing record must be ErrCorrupt (damage), got %v", err)
	}
}

func TestTooLargeIsNotSticky(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	defer w.Close()
	if _, err := w.Append([32]byte{}, MaxRawLen+1, nil, []byte("x")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
	c := NewCompressor()
	a := compress(t, c, []byte("normal"))
	if _, err := w.Append(a.SHA256, a.RawLen, nil, a.Data); err != nil {
		t.Fatalf("writer must stay usable: %v", err)
	}
}

// A damaged file header of the last pack must not
// block archiving; its records stay readable.
func TestBadHeaderOfLastPackStartsNewPack(t *testing.T) {
	dir := t.TempDir()
	w, _, _ := OpenWriter(dir, nil, 0, nil)
	c := NewCompressor()
	a := compress(t, c, []byte("noch lesbar"))
	loc, _ := w.Append(a.SHA256, a.RawLen, nil, a.Data)
	w.Close()
	path := filepath.Join(dir, FileName(1))
	data, _ := os.ReadFile(path)
	copy(data, "XXXX")
	os.WriteFile(path, data, 0o600)

	w, problems, err := OpenWriter(dir, map[int]int64{1: loc.Offset + loc.RecordLen}, 0, nil)
	if err != nil {
		t.Fatalf("archiving must continue: %v", err)
	}
	w.Close()
	if len(problems) != 1 || !problems[0].BadHeader {
		t.Fatalf("problem not reported: %+v", problems)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName(2))); err != nil {
		t.Fatal("expected a new pack")
	}
	if _, err := ReadMessage(dir, loc, a.SHA256); err != nil {
		t.Fatalf("record must stay readable: %v", err)
	}
}

func TestMissingPacksFolderIsNotRecreated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "packs")
	if _, _, err := OpenWriter(dir, map[int]int64{1: 100}, 0, nil); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("expected ErrCorrupt, got %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("packs folder must not be recreated")
	}
}

// An I/O error is not "damage".
func TestIOErrorIsNotCorruption(t *testing.T) {
	ioErr := errors.New("input/output error")
	if err := truncErr(ioErr); errors.Is(err, ErrCorrupt) {
		t.Fatal("I/O error classified as damage")
	}
	if err := truncErr(io.ErrUnexpectedEOF); !errors.Is(err, ErrCorrupt) {
		t.Fatal("truncation must be damage")
	}
}
