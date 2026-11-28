// Package export writes archived messages as plain .eml files into a folder
// tree that mirrors the mailbox. It reads only the local
// archive, never the mail server, and is the "no lock-in, no data loss"
// guarantee: every file is the exact original message, readable by any mail
// program.
package export

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode ISO-8859-x, Windows-125x, … subjects
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"mailarchive/internal/catalog"
	"mailarchive/internal/fsutil"
	"mailarchive/internal/jobs"
	"mailarchive/internal/pack"
)

// Options configure an export run.
type Options struct {
	PacksDir    string // the account's pack directory
	Destination string // target root chosen by the user
	AccountName string // becomes the top-level folder inside Destination
	Lang        string // "de" or "en" (info file, empty subjects)
	Workers     int    // parallel writers (default 4)
}

// Stats summarise an export run.
type Stats struct {
	Written  int64  `json:"written"`  // new or rewritten files
	Existing int64  `json:"existing"` // identical file already present
	Failed   int64  `json:"failed"`   // message could not be read or verified
	Bytes    int64  `json:"bytes"`
	Dir      string `json:"dir"` // the account's export folder
}

// FileNameFor is the .eml file name a message gets when saved on its own
// (same scheme as the export, without folder context).
func FileNameFor(date time.Time, subj string, sum [32]byte) string {
	if strings.TrimSpace(subj) == "" {
		subj = "Mail"
	}
	return fileName("", date, subj, sum, 6)
}

// AccountDir is the folder inside destination that holds one account's export.
func AccountDir(destination, accountName string) string {
	return filepath.Join(destination, sanitizeSegment(accountName, 80))
}

// ManifestFileName remembers which directory each IMAP folder was exported
// to, so re-exports stay consistent.
const ManifestFileName = ".mailarchive-folders.json"

// InfoFileName is the explanatory text file written into every export.
const InfoFileName = "MailArchive-Export-Info.txt"

// ErrDestination means the destination folder can't be used.
var ErrDestination = errors.New("export destination not usable")

// Run exports all archived messages of one account. Re-running into the same
// destination only writes what's missing or different, so it's safe to
// repeat after archiving new mail.
func Run(ctx context.Context, cat *catalog.Catalog, o Options, report func(func(*jobs.Progress))) (Stats, error) {
	if o.Workers <= 0 {
		o.Workers = 4
	}
	accDir := AccountDir(o.Destination, o.AccountName)
	st := Stats{Dir: accDir}
	if err := os.MkdirAll(accDir, 0o755); err != nil {
		return st, fmt.Errorf("%w: %v", ErrDestination, err)
	}

	totalMsgs, totalBytes, err := cat.ExportTotals(ctx)
	if err != nil {
		return st, err
	}
	report(func(p *jobs.Progress) {
		*p = jobs.Progress{Phase: "export", MessagesTotal: totalMsgs, BytesTotal: totalBytes, Target: accDir}
	})

	e := &exporter{o: o, accDir: accDir, dirs: newDirMapper(accDir), seen: map[string]map[[32]byte]bool{}, names: map[string][32]byte{}}
	items := make(chan catalog.ExportItem, 64)
	var wg sync.WaitGroup
	for i := 0; i < o.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range items {
				if ctx.Err() != nil || e.fatalErr() != nil {
					continue // drain
				}
				e.exportSafe(it)
			}
		}()
	}

	done := make(chan struct{})
	progressStopped := make(chan struct{})
	go func() {
		defer close(progressStopped)
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				e.publish(report)
			}
		}
	}()

	// Folder directories are stable across runs: the assignment of earlier
	// exports is read from the manifest first, new folders are added in
	// sorted order (so collision suffixes like " (2)" never depend on
	// processing order), and the manifest is saved before any mail is
	// written.
	if err := e.dirs.load(filepath.Join(accDir, ManifestFileName)); err != nil {
		return st, fmt.Errorf("%w: %v", ErrDestination, err)
	}
	folders, err := cat.ExportFolders(ctx)
	if err != nil {
		return st, err
	}
	for _, f := range folders {
		if _, err := e.dirs.dirFor(f[0], f[1]); err != nil {
			return st, fmt.Errorf("%w: %v", ErrDestination, err)
		}
	}
	if err := e.dirs.save(filepath.Join(accDir, ManifestFileName)); err != nil {
		return st, fmt.Errorf("%w: %v", ErrDestination, err)
	}

	qerr := cat.ExportItems(ctx, func(it catalog.ExportItem) error {
		if e.fatalErr() != nil {
			return e.fatalErr()
		}
		// The same content can appear twice in one folder after the server
		// renumbered it (UIDVALIDITY change); export it once per folder.
		if !e.firstInFolder(it) {
			e.done.Add(1)
			e.doneBytes.Add(it.Size)
			return nil
		}
		select {
		case items <- it:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	close(items)
	wg.Wait()
	close(done)
	<-progressStopped
	e.publish(report)

	st.Written, st.Existing, st.Failed, st.Bytes = e.written.Load(), e.existing.Load(), e.failed.Load(), e.doneBytes.Load()
	switch {
	case e.fatalErr() != nil:
		return st, e.fatalErr()
	case ctx.Err() != nil:
		return st, context.Canceled
	case qerr != nil:
		return st, qerr
	}
	if err := writeInfoFile(accDir, o, st); err != nil {
		return st, fmt.Errorf("%w: %v", ErrDestination, err)
	}
	// Make the new directory entries durable, from the deepest folder up to
	// the destination.
	if err := e.dirs.syncAll(o.Destination); err != nil {
		return st, fmt.Errorf("%w: %v", ErrDestination, err)
	}
	return st, nil
}

type exporter struct {
	o      Options
	accDir string
	dirs   *dirMapper

	seenMu sync.Mutex
	seen   map[string]map[[32]byte]bool

	done, doneBytes, written, existing, failed atomic.Int64
	fileErrors                                 atomic.Int64

	namesMu sync.Mutex
	names   map[string][32]byte // case-folded path → content written there

	mu      sync.Mutex
	fatal   error
	lastErr string
	current string
}

func (e *exporter) firstInFolder(it catalog.ExportItem) bool {
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	m := e.seen[it.Folder]
	if m == nil {
		m = map[[32]byte]bool{}
		e.seen[it.Folder] = m
	}
	if m[it.SHA256] {
		return false
	}
	m[it.SHA256] = true
	return true
}

func (e *exporter) fatalErr() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fatal
}

func (e *exporter) setFatal(err error) {
	e.mu.Lock()
	if e.fatal == nil {
		e.fatal = err
	}
	e.mu.Unlock()
}

func (e *exporter) fail(it catalog.ExportItem, err error) {
	e.failed.Add(1)
	e.mu.Lock()
	e.lastErr = fmt.Sprintf("%s (UID %d): %v", it.Folder, it.UID, err)
	e.mu.Unlock()
}

func (e *exporter) publish(report func(func(*jobs.Progress))) {
	e.mu.Lock()
	lastErr, cur := e.lastErr, e.current
	e.mu.Unlock()
	done, bytes, failed, existing := e.done.Load(), e.doneBytes.Load(), e.failed.Load(), e.existing.Load()
	report(func(p *jobs.Progress) {
		p.MessagesDone, p.BytesDone, p.Failed, p.Existing = done, bytes, failed, existing
		p.LastError, p.Current = lastErr, cur
	})
}

// exportSafe turns a panic (a bug) into a fatal error instead of crashing
// the app.
func (e *exporter) exportSafe(it catalog.ExportItem) {
	defer func() {
		if r := recover(); r != nil {
			e.setFatal(fmt.Errorf("internal error: %v", r))
		}
	}()
	e.export(it)
}

// maxConsecutiveFileErrors stops an export whose destination evidently
// went away (e.g. a USB drive was unplugged) instead of failing every file.
const maxConsecutiveFileErrors = 20

// export writes one message. Problems with a single message or file are
// counted and reported; a full disk or a destination that keeps failing
// stops the run.
func (e *exporter) export(it catalog.ExportItem) {
	defer func() {
		e.done.Add(1)
		e.doneBytes.Add(it.Size)
	}()
	e.mu.Lock()
	e.current = it.Folder
	e.mu.Unlock()

	if it.PackID == 0 {
		e.fail(it, errors.New("no stored data for this message in the archive"))
		return
	}
	// ReadMessage verifies the record checksum and the SHA-256 of the
	// decompressed bytes. Additionally the content must be the one the
	// catalog expects for this message, so a wrong catalog entry can never
	// export a different (if intact) mail.
	raw, err := pack.ReadMessage(e.o.PacksDir, pack.Location{PackID: it.PackID, Offset: it.Offset, RecordLen: it.RecordLen}, it.SHA256)
	if err != nil {
		e.fail(it, err)
		return
	}

	dir, err := e.dirs.dirFor(it.Folder, it.Delimiter)
	if err != nil {
		e.fileError(it, err)
		return
	}
	date := messageDate(raw, it.InternalDate)
	subj := subject(raw, e.o.Lang)
	path := e.claim(dir, date, subj, it.SHA256)

	same, err := sameContent(path, raw, it.SHA256)
	if err != nil {
		e.fileError(it, err)
		return
	}
	if same {
		e.existing.Add(1)
		e.fileOK()
		return
	}
	tmp := filepath.Join(dir, ".mailarchive-"+hex.EncodeToString(it.SHA256[:8])+".tmp")
	if err := writeFileSync(path, tmp, raw, date); err != nil {
		e.fileError(it, err)
		return
	}
	e.written.Add(1)
	e.fileOK()
}

// claim returns the path for a message. Names are unique per run: if the
// normal name is already used by a different message (same minute, subject
// and 48-bit hash prefix – astronomically unlikely, but then one mail would
// overwrite the other), the full 256-bit hash is used instead. The key is
// case-folded and NFC-normalized like Windows/macOS filesystems compare.
func (e *exporter) claim(dir string, date time.Time, subj string, sum [32]byte) string {
	e.namesMu.Lock()
	defer e.namesMu.Unlock()
	rel, err := filepath.Rel(e.accDir, dir)
	if err != nil {
		rel = dir
	}
	for _, hexBytes := range []int{6, 32} {
		p := filepath.Join(dir, fileName(rel, date, subj, sum, hexBytes))
		key := foldKey(p)
		if owner, taken := e.names[key]; !taken || owner == sum {
			e.names[key] = sum
			return p
		}
	}
	// Unreachable: the full hash differs whenever the content differs.
	panic("export: no unique file name")
}

// foldKey compares paths the way case-insensitive, normalising filesystems
// (NTFS, APFS) do: NFC plus Unicode case folding (also ς/σ, ß/ss …).
func foldKey(p string) string {
	return cases.Fold().String(norm.NFC.String(p))
}

func (e *exporter) fileOK() { e.fileErrors.Store(0) }

// fileError handles a destination-side problem with one message.
func (e *exporter) fileError(it catalog.ExportItem, err error) {
	if fsutil.IsDiskFull(err) {
		e.setFatal(fmt.Errorf("%w: %v", ErrDestination, err))
		return
	}
	e.fail(it, err)
	if e.fileErrors.Add(1) >= maxConsecutiveFileErrors {
		e.setFatal(fmt.Errorf("%w: %d files in a row could not be written: %v", ErrDestination, maxConsecutiveFileErrors, err))
	}
}

// sameContent reports whether path already holds exactly this message.
func sameContent(path string, raw []byte, sum [32]byte) (bool, error) {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !st.Mode().IsRegular() || st.Size() != int64(len(raw)) {
		return false, nil
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	return sha256.Sum256(existing) == sum, nil
}

// writeFileSync writes atomically (temp file + rename), flushes to disk and
// sets the file time to the message date. A reader never sees a half-written
// file under the final name.
func writeFileSync(path, tmp string, data []byte, mtime time.Time) error {
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(tmp, mtime, mtime)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// --- naming -----------------------------------------------------------------

// Name limits. Linux and macOS allow 255 bytes per name, Windows 255 UTF-16
// units; Explorer and many mail programs can't open paths longer than 260
// characters (MAX_PATH), so whole paths are kept below maxPathUnits by
// shortening the subject.
const (
	maxSegmentRunes = 60  // readable length for a subject or folder name
	maxSegmentBytes = 180 // UTF-8; leaves room for date, hash and ".eml" within 255 bytes
	maxPathUnits    = 240 // UTF-16 units for the full path, below Windows' 260
	// destAllowance is the part of maxPathUnits reserved for the destination
	// folder. Names are computed relative to the account folder so they stay
	// identical when the same drive is mounted elsewhere (a re-export must
	// find its files again).
	destAllowance = 80
)

// fileName builds "2019-03-14_1530_Subject_3f9ac2e1b7d0.eml": sortable by
// date, readable, and unique per folder through the content hash. The
// subject is shortened (or dropped) so the full path stays below
// maxPathUnits.
// relDir is the directory relative to the account's export folder; the
// destination itself is accounted for by destAllowance.
func fileName(relDir string, date time.Time, subj string, sum [32]byte, hexBytes int) string {
	stamp := "0000-00-00_0000"
	if !date.IsZero() {
		// The time as written in the mail (its own UTC offset), not the
		// computer's time zone: the name must not change between machines.
		stamp = date.Format("2006-01-02_1504")
	}
	suffix := "_" + hex.EncodeToString(sum[:hexBytes]) + ".eml"
	budget := maxPathUnits - destAllowance - 1 - utf16Len(relDir) - 1 - len(stamp) - 1 - len(suffix)
	subj = truncateUTF16(sanitizeSegment(subj, maxSegmentRunes), budget)
	// Byte limit of Linux/macOS (255 per name), which the 64-character hash
	// variant would otherwise exceed with long multi-byte subjects.
	subj = truncateRunesBytes(subj, maxSegmentRunes, 255-len(stamp)-1-len(suffix)-1)
	if subj == "" || subj == "_" {
		return stamp + suffix
	}
	return stamp + "_" + subj + suffix
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// truncateUTF16 shortens s to at most max UTF-16 units (at a rune boundary)
// and trims what Windows doesn't allow at the end of a name.
func truncateUTF16(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf16Len(s) <= max {
		return s
	}
	n := 0
	for i, r := range s {
		if n+utf16.RuneLen(r) > max {
			return strings.TrimRight(s[:i], " .")
		}
		n += utf16.RuneLen(r)
	}
	return s
}

func parseHeader(raw []byte) (mail.Header, bool) {
	th, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(raw)))
	if err != nil && th.Len() == 0 {
		return mail.Header{}, false
	}
	return mail.Header{Header: message.Header{Header: th}}, true
}

func subject(raw []byte, lang string) string {
	h, ok := parseHeader(raw)
	var s string
	if ok {
		s, _ = h.Subject()
		if s == "" {
			s = h.Get("Subject") // undecodable: keep the raw text
		}
	}
	if strings.TrimSpace(s) == "" {
		if lang == "de" {
			return "Ohne Betreff"
		}
		return "No subject"
	}
	return s
}

// messageDate prefers the Date header – what every mail program shows, and
// correct even for mailboxes migrated between providers – and falls back to
// the server's receive time when the header is missing or implausible.
func messageDate(raw []byte, internal time.Time) time.Time {
	if h, ok := parseHeader(raw); ok {
		// Deliberately no comparison with "now": the name must not change
		// between runs when the clock passes a (future) header date.
		if d, err := h.Date(); err == nil && d.Year() >= 1980 && d.Year() <= 2200 {
			return d
		}
	}
	return internal
}

// windowsReserved are device names Windows refuses as file or folder names,
// with or without an extension ("NUL.txt", "COM¹.eml").
var windowsReserved = func() map[string]bool {
	m := map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true}
	for _, d := range []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³"} {
		m["COM"+d], m["LPT"+d] = true, true
	}
	return m
}()

// sanitizeSegment makes s safe as a single file or folder name on Windows,
// macOS and Linux:
//   - Unicode NFC, so the same name is produced on every system (macOS
//     otherwise tends to store "ü" as "u" + combining diaeresis)
//   - invisible formatting characters (zero-width, right-to-left override –
//     a known trick to disguise file types) and private-use characters are
//     removed
//   - control characters and <>:"/\|?* become "_", any whitespace a single
//     space
//   - no leading/trailing dots or spaces (hidden files on macOS/Linux,
//     invalid on Windows)
//   - Windows device names (CON, NUL, COM1, …) are prefixed with "_"
//   - at most maxRunes characters and maxSegmentBytes UTF-8 bytes
func sanitizeSegment(s string, maxRunes int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		case unicode.In(r, unicode.Cf, unicode.Co, unicode.Cs) || r == utf8.RuneError:
			continue // invisible / not a real character
		case unicode.IsControl(r), strings.ContainsRune(`<>:"/\|?*`, r):
			r = '_'
		}
		space = false
		b.WriteRune(r)
	}
	// Normalize after filtering: removing an invisible character can bring a
	// letter and a combining accent together, which NFC then composes.
	out := strings.Trim(norm.NFC.String(b.String()), " .")
	out = truncateRunesBytes(out, maxRunes, maxSegmentBytes)
	// Cutting may separate a letter from its accent; normalize once more
	// (this never makes the string longer).
	out = strings.TrimRight(norm.NFC.String(out), " .")
	if out == "" {
		out = "_"
	}
	base := out
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if windowsReserved[strings.ToUpper(strings.TrimRight(base, " "))] {
		out = "_" + out
	}
	return out
}

// truncateRunesBytes cuts s to maxRunes runes and maxBytes UTF-8 bytes at a
// rune boundary, then trims trailing dots and spaces again.
func truncateRunesBytes(s string, maxRunes, maxBytes int) string {
	n := 0
	for i := range s {
		if n == maxRunes || i > maxBytes {
			s = s[:i]
			break
		}
		n++
	}
	if len(s) > maxBytes {
		// The last rune crossed the byte limit.
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return strings.TrimRight(s, " .")
}

// dirMapper turns IMAP folder names into directories. Different folders
// whose sanitized names collide (e.g. "a:b" and "a_b") get distinct
// directories ("a_b (2)").
type dirMapper struct {
	root string
	mu   sync.Mutex
	byIn map[string]string // IMAP name → directory
	used map[string]string // lower-cased directory → IMAP name
}

func newDirMapper(root string) *dirMapper {
	m := &dirMapper{root: root, byIn: map[string]string{}, used: map[string]string{}}
	// The info file lives in the root; no folder may take its name.
	m.used[foldKey(filepath.Join(root, InfoFileName))] = "\x00reserved"
	return m
}

// folderSegment sanitizes one folder name. Names that look like our own
// files (".eml", ".tmp") get a "_" so folders and mail files can't be
// confused.
func folderSegment(s string, maxRunes int) string {
	seg := sanitizeSegment(s, maxRunes)
	if l := strings.ToLower(seg); strings.HasSuffix(l, ".eml") || strings.HasSuffix(l, ".tmp") {
		seg += "_"
	}
	return seg
}

type manifest struct {
	Version int               `json:"version"`
	Folders map[string]string `json:"folders"` // IMAP name → directory relative to the account folder ("/"-separated)
}

// load reserves the directories of earlier exports. Unusable entries (not a
// plain relative path inside the account folder) are ignored.
func (m *dirMapper) load(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var mf manifest
	if err := json.Unmarshal(data, &mf); err != nil {
		slog.Warn("export: unreadable folder manifest, starting fresh", "err", err)
		return nil
	}
	names := make([]string, 0, len(mf.Folders))
	for n := range mf.Folders {
		names = append(names, n)
	}
	sort.Strings(names)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, folder := range names {
		rel := filepath.FromSlash(mf.Folders[folder])
		if !filepath.IsLocal(rel) {
			continue
		}
		dir := filepath.Join(m.root, rel)
		if _, taken := m.used[foldKey(dir)]; taken {
			continue
		}
		m.used[foldKey(dir)] = folder
		m.byIn[folder] = dir
	}
	return nil
}

// save writes the folder → directory mapping atomically.
func (m *dirMapper) save(path string) error {
	m.mu.Lock()
	mf := manifest{Version: 1, Folders: map[string]string{}}
	for folder, dir := range m.byIn {
		rel, err := filepath.Rel(m.root, dir)
		if err != nil {
			m.mu.Unlock()
			return err
		}
		mf.Folders[folder] = filepath.ToSlash(rel)
	}
	m.mu.Unlock()
	data, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileSync(path, filepath.Join(filepath.Dir(path), ".mailarchive-manifest.tmp"), data, time.Time{})
}

// syncAll fsyncs every created directory and its parents up to stop.
func (m *dirMapper) syncAll(stop string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, d := range m.byIn {
		for p := d; ; p = filepath.Dir(p) {
			if seen[p] {
				break
			}
			seen[p] = true
			if err := fsutil.SyncDir(p); err != nil {
				return err
			}
			if p == stop || p == filepath.Dir(p) || len(p) <= len(stop) {
				break
			}
		}
	}
	return fsutil.SyncDir(m.root)
}

func (m *dirMapper) dirFor(folder, delim string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.byIn[folder]; ok {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", err
		}
		return d, nil
	}
	parts := []string{folder}
	if delim != "" {
		parts = strings.Split(folder, delim)
	}
	segs := make([]string, 0, len(parts))
	for _, p := range parts {
		segs = append(segs, folderSegment(p, maxSegmentRunes))
	}
	dir := filepath.Join(append([]string{m.root}, segs...)...)
	// Case-insensitive check: Windows and macOS filesystems usually are.
	for n := 2; ; n++ {
		owner, taken := m.used[foldKey(dir)]
		if !taken || owner == folder {
			break
		}
		segs[len(segs)-1] = fmt.Sprintf("%s (%d)", folderSegment(parts[len(parts)-1], 55), n)
		dir = filepath.Join(append([]string{m.root}, segs...)...)
	}
	m.used[foldKey(dir)] = folder
	m.byIn[folder] = dir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// --- info file --------------------------------------------------------------

func writeInfoFile(dir string, o Options, st Stats) error {
	now := time.Now().Format("2006-01-02 15:04")
	total := st.Written + st.Existing
	var text string
	if o.Lang == "de" {
		text = fmt.Sprintf(`MailArchive – Export von %s
Stand: %s
E-Mails: %d

Jede .eml-Datei ist eine E-Mail im Originalzustand, genau so, wie sie auf
dem Mail-Server lag – inklusive aller Anhänge. Die Ordner entsprechen den
Ordnern des Postfachs.

Öffnen: Doppelklick (Outlook, Thunderbird, Apple Mail und Windows Mail
können .eml-Dateien öffnen). Zum Importieren in ein Mailprogramm die
Dateien einfach in einen Ordner des Programms ziehen.

Die Dateinamen beginnen mit Datum und Uhrzeit des Empfangs, danach folgt der
Betreff. Die Zeichen am Ende sind eine Prüfsumme, damit kein Name doppelt
vorkommt.
`, o.AccountName, now, total)
	} else {
		text = fmt.Sprintf(`MailArchive – export of %s
As of: %s
E-mails: %d

Every .eml file is one e-mail exactly as it was stored on the mail server,
including all attachments. The folders mirror the folders of the mailbox.

To open one, double-click it (Outlook, Thunderbird, Apple Mail and Windows
Mail open .eml files). To import into a mail program, drag the files into
one of its folders.

File names start with the date and time the e-mail was received, followed by
the subject. The characters at the end are a checksum so no name repeats.
`, o.AccountName, now, total)
	}
	return writeFileSync(filepath.Join(dir, InfoFileName), filepath.Join(dir, ".mailarchive-info.tmp"),
		[]byte(strings.ReplaceAll(text, "\n", "\r\n")), time.Time{})
}
