package pack

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	"mailarchive/internal/fsutil"
)

const (
	fileMagic   = "MAPK"
	recMagic    = "MREC"
	version     = 1
	HeaderSize  = 16 // file header
	RecHeadSize = 4 + 4 + 4 + 8 + sha256.Size + 4

	// DefaultMaxSize keeps packs below FAT32's 4 GiB limit with margin and
	// makes backups/copies manageable.
	DefaultMaxSize = 1 << 30
)

var (
	ErrCorrupt = errors.New("pack: corrupt data")
	crcTable   = crc32.MakeTable(crc32.Castagnoli)
)

// Location addresses one record.
type Location struct {
	PackID    int
	Offset    int64
	RecordLen int64
}

// Header is the fixed part of a record.
type Header struct {
	SHA256  [sha256.Size]byte
	RawLen  int64
	MetaLen int
	DataLen int
}

// FileName returns the file name of a pack id, e.g. "000001.pack".
func FileName(id int) string { return fmt.Sprintf("%06d.pack", id) }

// --- Writer -----------------------------------------------------------------

// Size limits enforced on write so that every record written can be read
// back (the reader rejects anything larger as implausible).
const (
	MaxMetaLen = 1 << 20
	MaxDataLen = 1 << 31
	MaxRawLen  = 1<<31 - 1 // the decoder's memory limit; no real mail comes close
)

// ErrTooLarge is returned by Append for a message that can't be stored. It
// is not sticky: nothing was written.
var ErrTooLarge = errors.New("pack: message too large to archive")

// Writer appends records to the current pack and rolls over to a new file
// when it would exceed maxSize. It is not safe for concurrent use. After any
// I/O error the writer refuses further writes: a partially written record
// must never be followed by more records.
type Writer struct {
	dir     string
	maxSize int64
	id      int
	f       *os.File
	bw      *bufio.Writer
	off     int64
	err     error // sticky
}

// RecoverFunc receives every valid record found beyond what the catalog
// knows (see OpenWriter).
type RecoverFunc func(loc Location, hdr Header, meta []byte) error

// Problem describes a pack the catalog knows that is missing (ValidEnd 0) or
// shorter than recorded. Records ending beyond ValidEnd are unreadable; the
// caller marks them damaged so they get downloaded again. Such a pack is
// never appended to.
type Problem struct {
	PackID    int
	ValidEnd  int64
	Missing   bool
	BadHeader bool // file header damaged; records are intact, only appending stops
}

// OpenWriter prepares dir for appending. committed maps pack id → end offset
// of the last record the catalog knows about.
//
// Recovery never discards data:
//   - valid records beyond the committed end (written but not committed –
//     after a crash, or when the catalog lost recent transactions) are
//     verified (checksum, decompression, content hash) and passed to recover
//     so they can be re-registered;
//   - a bad record doesn't end the scan: it resynchronises on the next valid
//     record, so one damaged spot can't hide the records after it;
//   - only bytes after the last valid record are cut off, and even those are
//     first saved next to the pack as "<pack>.tail-<time>";
//   - packs that are missing or shorter than recorded are reported as
//     problems (not an error), so archiving can continue in a new pack;
//   - an unknown file with a broken header is renamed aside, never deleted.
func OpenWriter(dir string, committed map[int]int64, maxSize int64, recover RecoverFunc) (*Writer, []Problem, error) {
	if maxSize <= HeaderSize+RecHeadSize {
		maxSize = DefaultMaxSize
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) && len(committed) > 0 {
		// The catalog knows data but the whole packs folder is gone (wrong
		// drive, sync conflict, …). Don't recreate it and declare everything
		// damaged – stop and let the user restore it.
		return nil, nil, fmt.Errorf("%w: the folder %s is missing", ErrCorrupt, dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	ids, err := listPacks(dir)
	if err != nil {
		return nil, nil, err
	}
	maxID := 0
	var problems []Problem
	for id, end := range committed {
		maxID = max(maxID, id)
		if !contains(ids, id) {
			problems = append(problems, Problem{PackID: id, Missing: true})
			continue
		}
		st, err := os.Stat(filepath.Join(dir, FileName(id)))
		if err != nil {
			return nil, nil, err
		}
		if st.Size() < end {
			problems = append(problems, Problem{PackID: id, ValidEnd: st.Size()})
		}
	}
	sort.Slice(problems, func(a, b int) bool { return problems[a].PackID < problems[b].PackID })
	isProblem := func(id int) bool {
		for _, p := range problems {
			if p.PackID == id {
				return true
			}
		}
		return false
	}

	ends := map[int]int64{}
	var usable []int
	for _, id := range ids {
		maxID = max(maxID, id)
		if isProblem(id) {
			continue // short: nothing beyond its end to recover, never append
		}
		path := filepath.Join(dir, FileName(id))
		end, known := committed[id]
		if !known {
			end = HeaderSize
			st, err := os.Stat(path)
			if err != nil {
				return nil, nil, err
			}
			f, err := os.Open(path)
			if err != nil {
				return nil, nil, err
			}
			herr := checkFileHeader(f)
			f.Close()
			if herr != nil {
				// No committed record lives here and the header itself is
				// incomplete or foreign: keep the file aside, never delete.
				if err := quarantine(path, st.Size()); err != nil {
					return nil, nil, err
				}
				continue
			}
		}
		validEnd, err := recoverTail(dir, id, end, recover)
		if err != nil {
			return nil, nil, err
		}
		ends[id] = validEnd
		usable = append(usable, id)
	}

	w := &Writer{dir: dir, maxSize: maxSize}
	if len(usable) > 0 {
		last := usable[len(usable)-1]
		if last == maxID && ends[last] < maxSize {
			err := w.open(last, ends[last])
			if err == nil {
				return w, problems, nil
			}
			if !errors.Is(err, ErrCorrupt) {
				return nil, nil, err
			}
			// A damaged file header must not block archiving: its records
			// are still readable (reads don't need the header), so just
			// never append to it again and continue in a new pack.
			slog.Warn("pack: damaged file header, continuing in a new pack", "pack", FileName(last), "err", err)
			problems = append(problems, Problem{PackID: last, ValidEnd: ends[last], BadHeader: true})
		}
	}
	return w, problems, w.create(maxID + 1)
}

// recoverTail reports every valid record after start and truncates whatever
// follows the last valid one (after saving it aside). Returns the end of the
// last valid record.
func recoverTail(dir string, id int, start int64, recover RecoverFunc) (int64, error) {
	path := filepath.Join(dir, FileName(id))
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := st.Size()
	off, validEnd := start, start
	for off < size {
		hdr, meta, data, err := readRecordLimited(bufio.NewReaderSize(io.NewSectionReader(f, off, size-off), 1<<16), size-off)
		if err == nil {
			err = verifyContent(hdr, data)
		}
		if err != nil {
			// Damaged or torn: look for the next valid record instead of
			// giving up on everything that follows.
			next, ferr := findNextRecord(f, off+1, size)
			if ferr != nil {
				return 0, ferr
			}
			if next < 0 {
				break
			}
			slog.Warn("pack: skipped damaged region", "pack", FileName(id), "from", off, "to", next)
			off = next
			continue
		}
		recLen := int64(RecHeadSize + len(meta) + len(data))
		if recover != nil {
			if err := recover(Location{PackID: id, Offset: off, RecordLen: recLen}, hdr, meta); err != nil {
				return 0, err
			}
		}
		off += recLen
		validEnd = off
	}
	f.Close()
	if validEnd == size {
		return validEnd, nil
	}
	// Save the unparseable remainder before cutting it off.
	if err := saveTail(path, validEnd, size); err != nil {
		return 0, err
	}
	if err := os.Truncate(path, validEnd); err != nil {
		return 0, err
	}
	if err := syncPath(path); err != nil {
		return 0, err
	}
	return validEnd, nil
}

// verifyContent decompresses a record and checks its length and hash, so a
// record is only ever registered under the hash of what it really contains.
func verifyContent(hdr Header, data []byte) error {
	raw, err := Decompress(data)
	if err != nil {
		return err
	}
	if int64(len(raw)) != hdr.RawLen || sha256.Sum256(raw) != hdr.SHA256 {
		return fmt.Errorf("%w: content does not match record header", ErrCorrupt)
	}
	return nil
}

// findNextRecord returns the offset of the next valid record at or after
// from, or -1.
func findNextRecord(f *os.File, from, size int64) (int64, error) {
	const chunk = 1 << 20
	buf := make([]byte, chunk+3)
	for pos := from; pos < size; pos += chunk {
		n, err := f.ReadAt(buf, pos)
		if err != nil && err != io.EOF {
			return -1, err
		}
		b := buf[:n]
		for i := 0; ; {
			k := bytes.Index(b[i:], []byte(recMagic))
			if k < 0 {
				break
			}
			cand := pos + int64(i+k)
			hdr, _, data, err := readRecordLimited(bufio.NewReader(io.NewSectionReader(f, cand, size-cand)), size-cand)
			if err == nil && verifyContent(hdr, data) == nil {
				return cand, nil
			}
			i += k + 1
		}
	}
	return -1, nil
}

func saveTail(path string, from, size int64) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	dst := fmt.Sprintf("%s.tail-%d", path, time.Now().UnixNano())
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.NewSectionReader(src, from, size-from)); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return fsutil.SyncDir(filepath.Dir(path))
}

// quarantine renames an unusable pack aside (empty ones are removed).
func quarantine(path string, size int64) error {
	if size == 0 {
		return os.Remove(path)
	}
	if err := os.Rename(path, fmt.Sprintf("%s.corrupt-%d", path, time.Now().UnixNano())); err != nil {
		return err
	}
	return fsutil.SyncDir(filepath.Dir(path))
}

func syncPath(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (w *Writer) open(id int, end int64) error {
	f, err := os.OpenFile(filepath.Join(w.dir, FileName(id)), os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := checkFileHeader(f); err != nil {
		f.Close()
		return fmt.Errorf("%s: %w", FileName(id), err)
	}
	if _, err := f.Seek(end, io.SeekStart); err != nil {
		f.Close()
		return err
	}
	w.id, w.f, w.off = id, f, end
	w.bw = bufio.NewWriterSize(f, 1<<20)
	return nil
}

func (w *Writer) create(id int) error {
	path := filepath.Join(w.dir, FileName(id))
	// O_EXCL: never overwrite an existing pack.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	var h [HeaderSize]byte
	copy(h[:], fileMagic)
	binary.LittleEndian.PutUint16(h[4:], version)
	if _, err := f.Write(h[:]); err != nil {
		f.Close()
		return err
	}
	// Make the new file and its directory entry durable before any record
	// that the catalog will reference is written into it.
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := fsutil.SyncDir(w.dir); err != nil {
		f.Close()
		return err
	}
	w.id, w.f, w.off = id, f, HeaderSize
	w.bw = bufio.NewWriterSize(f, 1<<20)
	return nil
}

// Append writes one record. data must be a complete zstd frame of the raw
// message whose hash and length are given.
func (w *Writer) Append(sha [sha256.Size]byte, rawLen int64, meta, data []byte) (Location, error) {
	if w.err != nil {
		return Location{}, w.err
	}
	if len(meta) > MaxMetaLen || len(data) > MaxDataLen || rawLen > MaxRawLen {
		return Location{}, fmt.Errorf("%w (%d bytes)", ErrTooLarge, rawLen)
	}
	recLen := int64(RecHeadSize + len(meta) + len(data))
	if w.off+recLen > w.maxSize && w.off > HeaderSize {
		if err := w.rollover(); err != nil {
			w.err = err
			return Location{}, err
		}
	}
	var h [RecHeadSize]byte
	copy(h[0:], recMagic)
	binary.LittleEndian.PutUint32(h[4:], uint32(len(meta)))
	binary.LittleEndian.PutUint32(h[8:], uint32(len(data)))
	binary.LittleEndian.PutUint64(h[12:], uint64(rawLen))
	copy(h[20:], sha[:])
	crc := crc32.Update(0, crcTable, meta)
	crc = crc32.Update(crc, crcTable, data)
	binary.LittleEndian.PutUint32(h[52:], crc)

	loc := Location{PackID: w.id, Offset: w.off, RecordLen: recLen}
	for _, b := range [][]byte{h[:], meta, data} {
		if _, err := w.bw.Write(b); err != nil {
			w.err = err
			return Location{}, err
		}
	}
	w.off += recLen
	return loc, nil
}

// Sync flushes buffered data and fsyncs the current pack. Call it before
// committing the catalog transaction that references the new records.
func (w *Writer) Sync() error {
	if w.err != nil {
		return w.err
	}
	if err := w.bw.Flush(); err != nil {
		w.err = err
		return err
	}
	if err := w.f.Sync(); err != nil {
		w.err = err
		return err
	}
	return nil
}

func (w *Writer) rollover() error {
	if err := w.Sync(); err != nil {
		return err
	}
	if err := w.f.Close(); err != nil {
		return err
	}
	return w.create(w.id + 1)
}

// Close syncs and closes the current pack.
func (w *Writer) Close() error {
	if w.f == nil {
		return nil
	}
	err := w.Sync()
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	w.f = nil
	return err
}

// --- Reading ----------------------------------------------------------------

// ReadRecord reads and verifies the record at loc. It returns the header,
// the meta JSON and the compressed data. The record must have exactly the
// length the catalog recorded.
func ReadRecord(dir string, loc Location) (Header, []byte, []byte, error) {
	f, err := os.Open(filepath.Join(dir, FileName(loc.PackID)))
	if err != nil {
		return Header{}, nil, nil, err
	}
	defer f.Close()
	if loc.Offset < HeaderSize || loc.RecordLen < RecHeadSize {
		return Header{}, nil, nil, fmt.Errorf("%w: invalid location %+v", ErrCorrupt, loc)
	}
	hdr, meta, data, err := readRecordLimited(bufio.NewReader(io.NewSectionReader(f, loc.Offset, loc.RecordLen)), loc.RecordLen)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		// A record the catalog knows is missing: the pack is short.
		err = fmt.Errorf("%w: record beyond end of pack", ErrCorrupt)
	}
	if err != nil {
		return Header{}, nil, nil, err
	}
	if int64(RecHeadSize+len(meta)+len(data)) != loc.RecordLen {
		return Header{}, nil, nil, fmt.Errorf("%w: record length differs from catalog", ErrCorrupt)
	}
	return hdr, meta, data, nil
}

// readRecordLimited reads one record and refuses lengths that can't fit in
// the remaining bytes (avoids huge allocations on garbage).
func readRecordLimited(r io.Reader, remaining int64) (Header, []byte, []byte, error) {
	return readRecordN(r, remaining)
}

func readRecord(r io.Reader) (Header, []byte, []byte, error) {
	return readRecordN(r, -1)
}

func readRecordN(r io.Reader, remaining int64) (Header, []byte, []byte, error) {
	var h [RecHeadSize]byte
	if n, err := io.ReadFull(r, h[:]); err != nil {
		if err == io.ErrUnexpectedEOF || (err == io.EOF && n > 0) {
			return Header{}, nil, nil, fmt.Errorf("%w: truncated record header", ErrCorrupt)
		}
		return Header{}, nil, nil, err
	}
	if string(h[0:4]) != recMagic {
		return Header{}, nil, nil, fmt.Errorf("%w: bad record magic", ErrCorrupt)
	}
	hdr := Header{
		MetaLen: int(binary.LittleEndian.Uint32(h[4:])),
		DataLen: int(binary.LittleEndian.Uint32(h[8:])),
		RawLen:  int64(binary.LittleEndian.Uint64(h[12:])),
	}
	copy(hdr.SHA256[:], h[20:52])
	want := binary.LittleEndian.Uint32(h[52:])
	if hdr.MetaLen > MaxMetaLen || hdr.DataLen > MaxDataLen || hdr.RawLen < 0 {
		return Header{}, nil, nil, fmt.Errorf("%w: implausible lengths", ErrCorrupt)
	}
	if remaining >= 0 && int64(RecHeadSize+hdr.MetaLen+hdr.DataLen) > remaining {
		return Header{}, nil, nil, fmt.Errorf("%w: record extends beyond available data", ErrCorrupt)
	}
	meta := make([]byte, hdr.MetaLen)
	data := make([]byte, hdr.DataLen)
	if _, err := io.ReadFull(r, meta); err != nil {
		return Header{}, nil, nil, truncErr(err)
	}
	if _, err := io.ReadFull(r, data); err != nil {
		return Header{}, nil, nil, truncErr(err)
	}
	crc := crc32.Update(0, crcTable, meta)
	crc = crc32.Update(crc, crcTable, data)
	if crc != want {
		return Header{}, nil, nil, fmt.Errorf("%w: checksum mismatch", ErrCorrupt)
	}
	return hdr, meta, data, nil
}

// truncErr reports a record that ends early as damage (ErrCorrupt). Other
// read errors – an I/O error on a flaky drive – are passed through, so
// callers don't mistake a temporary problem for damage.
func truncErr(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: truncated record", ErrCorrupt)
	}
	return err
}

// ReadMessage reads, verifies and decompresses the message at loc. The
// result must hash to want (the catalog's fingerprint) – the catalog is the
// authority, so neither a damaged record header nor a wrong location can
// return other content.
func ReadMessage(dir string, loc Location, want [sha256.Size]byte) ([]byte, error) {
	_, _, data, err := ReadRecord(dir, loc)
	if err != nil {
		return nil, err
	}
	raw, err := Decompress(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if sha256.Sum256(raw) != want {
		return nil, fmt.Errorf("%w: content hash mismatch", ErrCorrupt)
	}
	return raw, nil
}

// Scan calls fn for every record of a pack file, in order.
func Scan(dir string, id int, fn func(loc Location, hdr Header, meta []byte) error) error {
	f, err := os.Open(filepath.Join(dir, FileName(id)))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := checkFileHeader(f); err != nil {
		return err
	}
	if _, err := f.Seek(HeaderSize, io.SeekStart); err != nil {
		return err
	}
	br := bufio.NewReaderSize(f, 1<<20)
	off := int64(HeaderSize)
	for {
		hdr, meta, data, err := readRecord(br)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s at offset %d: %w", FileName(id), off, err)
		}
		recLen := int64(RecHeadSize + len(meta) + len(data))
		if err := fn(Location{PackID: id, Offset: off, RecordLen: recLen}, hdr, meta); err != nil {
			return err
		}
		off += recLen
	}
}

func checkFileHeader(f *os.File) error {
	var h [HeaderSize]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if string(h[:4]) != fileMagic {
		return fmt.Errorf("%w: not a pack file", ErrCorrupt)
	}
	if v := binary.LittleEndian.Uint16(h[4:]); v != version {
		return fmt.Errorf("pack: unsupported version %d", v)
	}
	return nil
}

func listPacks(dir string) ([]int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".pack") {
			continue
		}
		id, err := strconv.Atoi(strings.TrimSuffix(name, ".pack"))
		if err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	return ids, nil
}

func contains(ids []int, id int) bool {
	i := sort.SearchInts(ids, id)
	return i < len(ids) && ids[i] == id
}

// --- Compression ------------------------------------------------------------

// Compressor streams a message into a zstd frame while hashing it. Reuse one
// per goroutine.
type Compressor struct {
	enc  *zstd.Encoder
	buf  writerBuffer
	hash hash.Hash
	n    int64
}

func NewCompressor() *Compressor {
	// SpeedBetterCompression rather than the default: the faster levels skip
	// entropy coding on high-entropy blocks, so base64 attachments (most of a
	// mailbox's bytes) stay at 100 %; this level gets them to ~76 %. It is
	// still far faster than any IMAP download.
	enc, _ := zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedBetterCompression),
		zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(1<<22))
	return &Compressor{enc: enc, hash: sha256.New()}
}

// Compressed is the result of Compressor.Compress.
type Compressed struct {
	SHA256 [sha256.Size]byte
	RawLen int64
	Data   []byte // zstd frame (owned by the caller)
}

// Compress reads r to EOF.
func (c *Compressor) Compress(r io.Reader) (Compressed, error) {
	c.buf.b = c.buf.b[:0]
	c.hash.Reset()
	c.enc.Reset(&c.buf)
	n, err := io.Copy(io.MultiWriter(c.enc, c.hash), r)
	if err != nil {
		c.enc.Close()
		return Compressed{}, err
	}
	if err := c.enc.Close(); err != nil {
		return Compressed{}, err
	}
	out := Compressed{RawLen: n, Data: append([]byte(nil), c.buf.b...)}
	copy(out.SHA256[:], c.hash.Sum(nil))
	if cap(c.buf.b) > 64<<20 { // don't keep huge buffers around
		c.buf.b = nil
	}
	return out, nil
}

type writerBuffer struct{ b []byte }

func (w *writerBuffer) Write(p []byte) (int, error) { w.b = append(w.b, p...); return len(p), nil }

var (
	decOnce sync.Once
	decoder *zstd.Decoder
)

// Decompress decodes one zstd frame. Safe for concurrent use.
func Decompress(data []byte) ([]byte, error) {
	decOnce.Do(func() {
		decoder, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(1<<31))
	})
	return decoder.DecodeAll(data, nil)
}
