package export

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"mailarchive/internal/archive"
	"mailarchive/internal/catalog"
	"mailarchive/internal/devimap"
	"mailarchive/internal/imapx"
	"mailarchive/internal/jobs"
	"mailarchive/internal/providers"
)

func noReport(func(*jobs.Progress)) {}

// archiveFixture archives a generated mailbox and returns its catalog,
// account dir and the server (for expected content).
func archiveFixture(t *testing.T) (*catalog.Catalog, string, *devimap.Server) {
	t.Helper()
	s, err := devimap.Start(devimap.Options{
		Folders: []devimap.FolderSpec{
			{Name: "INBOX", Count: 40}, {Name: "Gesendet", Count: 10},
			{Name: "Archiv", Count: 0}, {Name: "Archiv/2015", Count: 15}, {Name: "Entwürfe", Count: 3},
		},
		AttachmentRatio: 0.2, MaxAttachment: 32 << 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := imapx.TrustExtraCA(s.CACertPEM); err != nil {
		t.Fatal(err)
	}
	// An ISO-8859-1 encoded subject and one without subject.
	s.Append("INBOX", []byte("Subject: =?iso-8859-1?q?Gr=FC=DFe_aus_M=FCnchen?=\r\nDate: Tue, 14 Mar 2017 10:30:00 +0100\r\n\r\nHallo\r\n"))
	s.Append("INBOX", []byte("From: a@b.de\r\n\r\nohne Betreff\r\n"))

	dir := t.TempDir()
	cat, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cat.Close() })
	cfg := archive.DefaultConfig()
	cfg.CommitInterval = 20 * time.Millisecond
	srv := imapx.Server{Host: "127.0.0.1", Port: s.Port, Security: providers.SecurityTLS, Username: s.Username}
	if _, err := archive.Run(context.Background(), cfg, srv, s.Password, dir, cat, func(func(*jobs.Progress)) {}); err != nil {
		t.Fatal(err)
	}
	return cat, dir, s
}

func emlFiles(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".eml") {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			out[filepath.ToSlash(rel)] = sha256.Sum256(b)
		}
		return nil
	})
	return out
}

func TestExportRoundTrip(t *testing.T) {
	cat, accDir, s := archiveFixture(t)
	dest := t.TempDir()
	opts := Options{PacksDir: filepath.Join(accDir, "packs"), Destination: dest, AccountName: "max@gmx.de", Lang: "de"}

	var mu sync.Mutex
	var last jobs.Progress
	st, err := Run(context.Background(), cat, opts, func(fn func(*jobs.Progress)) { mu.Lock(); fn(&last); mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	total, _ := s.Totals()
	if st.Written != int64(total) || st.Failed != 0 || last.MessagesDone != last.MessagesTotal {
		t.Fatalf("stats %+v, progress %+v, server %d", st, last, total)
	}

	files := emlFiles(t, st.Dir)
	if len(files) != total {
		t.Fatalf("%d files, want %d", len(files), total)
	}
	// Every server message exists byte-for-byte, in the right folder.
	want := s.Hashes()
	perDir := map[string]int{}
	got := map[[32]byte]bool{}
	for rel, h := range files {
		got[h] = true
		perDir[filepath.Dir(filepath.FromSlash(rel))]++
	}
	for h := range want {
		if !got[h] {
			t.Fatalf("message %x missing in export", h[:4])
		}
	}
	if perDir["INBOX"] != 42 || perDir[filepath.Join("Archiv", "2015")] != 15 || perDir["Entwürfe"] != 3 {
		t.Fatalf("folder layout wrong: %v", perDir)
	}
	var sawUmlaut, sawNoSubject bool
	for rel := range files {
		sawUmlaut = sawUmlaut || strings.Contains(rel, "2017-03-14_") && strings.Contains(rel, "Grüße aus München")
		sawNoSubject = sawNoSubject || strings.Contains(rel, "Ohne Betreff")
	}
	if !sawUmlaut || !sawNoSubject {
		t.Fatalf("subject decoding failed: umlaut=%v noSubject=%v", sawUmlaut, sawNoSubject)
	}
	if _, err := os.Stat(filepath.Join(st.Dir, InfoFileName)); err != nil {
		t.Fatal("info file missing")
	}

	// Re-run: nothing to write.
	st2, err := Run(context.Background(), cat, opts, noReport)
	if err != nil || st2.Written != 0 || st2.Existing != int64(total) {
		t.Fatalf("second run: %+v %v", st2, err)
	}

	// A damaged file gets rewritten.
	for rel := range files {
		os.WriteFile(filepath.Join(st.Dir, filepath.FromSlash(rel)), []byte("kaputt"), 0o644)
		break
	}
	st3, err := Run(context.Background(), cat, opts, noReport)
	if err != nil || st3.Written != 1 {
		t.Fatalf("repair run: %+v %v", st3, err)
	}
	for rel, h := range emlFiles(t, st.Dir) {
		if h != files[rel] {
			t.Fatalf("%s differs after repair", rel)
		}
	}
}

func TestExportSkipsCorruptMessages(t *testing.T) {
	cat, accDir, s := archiveFixture(t)
	// Flip a byte in the middle of the first pack: one record becomes invalid.
	p := filepath.Join(accDir, "packs", "000001.pack")
	data, _ := os.ReadFile(p)
	data[len(data)/2] ^= 0xff
	os.WriteFile(p, data, 0o600)

	st, err := Run(context.Background(), cat, Options{PacksDir: filepath.Join(accDir, "packs"), Destination: t.TempDir(), AccountName: "x"}, noReport)
	if err != nil {
		t.Fatal(err)
	}
	total, _ := s.Totals()
	if st.Failed < 1 || st.Written+st.Failed != int64(total) {
		t.Fatalf("expected one corrupt message to be skipped, got %+v of %d", st, total)
	}
}

func TestSanitizeSegment(t *testing.T) {
	cases := map[string]string{
		`Re: Rechnung 12/2019 "wichtig"?`: "Re_ Rechnung 12_2019 _wichtig__",
		"  viel   Platz \t\r\n ":          "viel Platz",
		"CON":                             "_CON",
		"nul.txt":                         "_nul.txt",
		"COM¹":                            "_COM¹",
		"lpt0.backup":                     "_lpt0.backup",
		"CONOUT$":                         "_CONOUT$",
		"con .txt":                        "_con .txt", // Windows ignores the space before the dot
		"CONSOLE":                         "CONSOLE",   // only exact device names are reserved
		"...":                             "_",
		"":                                "_",
		".hidden":                         "hidden",
		"Grüße aus München":               "Grüße aus München",
		"ends with dot.":                  "ends with dot",
		"Rechnung\u202Egpj.exe":           "Rechnunggpj.exe", // right-to-left override removed
		"zero\u200Bwidth\uFEFF":           "zerowidth",
		"C1\u0085next\u009Fend":           "C1 next_end", // NEL is whitespace, other C1 controls → _
		"Gru\u0308\u00DFe":                "Grüße",       // decomposed (macOS) → composed
		"tab\there":                       "tab here",
	}
	for in, want := range cases {
		if got := sanitizeSegment(in, 60); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sanitizeSegment(strings.Repeat("ä", 100), 60); len([]rune(got)) != 60 {
		t.Errorf("not truncated: %d runes", len([]rune(got)))
	}
	// 60 four-byte runes would be 240 bytes: the byte cap must kick in.
	if got := sanitizeSegment(strings.Repeat("😀", 60), 60); len(got) > maxSegmentBytes || !utf8.ValidString(got) {
		t.Errorf("emoji name too long or broken: %d bytes", len(got))
	}
}

// TestNamesSafeEverywhere generates hostile names and checks every rule that
// Windows, macOS and Linux impose, then actually creates each file.
func TestNamesSafeEverywhere(t *testing.T) {
	pool := []rune("aÄß. \t\r\n:/\\|?*\"<>\x00\x01\x1f\x7f\u0085\u009f\u00a0\u200b\u200d\u202e\u2066\u2028\ufeff\ue000\ufffd" +
		"😀👨‍👩‍👧中文עברית\u0301\u0308$¹COMLPTNULcon")
	rng := rand.New(rand.NewPCG(1, 2))
	dir := t.TempDir()
	long := filepath.Join(dir, strings.Repeat("x", 150)) // deep destination
	os.MkdirAll(long, 0o755)
	var sum [32]byte
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for n := rng.IntN(120); n > 0; n-- {
			b.WriteRune(pool[rng.IntN(len(pool))])
		}
		if i%50 == 0 {
			b.Reset()
			b.WriteString([]string{"CON", "nul.eml", "COM³", " LPT1 ", "...", "CONIN$"}[i/50%6])
		}
		in := b.String()
		seg := sanitizeSegment(in, maxSegmentRunes)
		checkName(t, in, seg)

		sum[0], sum[1] = byte(i), byte(i>>8)
		target := dir
		if i%2 == 1 {
			target = long
		}
		name := fileName(target, time.Date(2020, 1, 2, 3, 4, 0, 0, time.Local), in, sum, 6)
		checkName(t, in, name)
		if !strings.HasSuffix(name, ".eml") || !strings.HasPrefix(name, "2020-01-02_0304") {
			t.Fatalf("bad file name %q", name)
		}
		if full := filepath.Join(target, name); utf16Len(full) > maxPathUnits {
			t.Fatalf("path too long (%d units): %q", utf16Len(full), full)
		}
		if i%10 == 0 { // the real filesystem must accept it
			if err := os.WriteFile(filepath.Join(target, name), nil, 0o644); err != nil {
				t.Fatalf("cannot create %q: %v", name, err)
			}
		}
	}
}

func checkName(t *testing.T, in, name string) {
	t.Helper()
	fail := func(why string) { t.Fatalf("%s: %q → %q", why, in, name) }
	switch {
	case name == "" || name == "." || name == "..":
		fail("empty or dot name")
	case !utf8.ValidString(name):
		fail("invalid UTF-8")
	case len(name) > 255:
		fail("more than 255 bytes (Linux/macOS limit)")
	case utf16Len(name) > 255:
		fail("more than 255 UTF-16 units (Windows limit)")
	case !norm.NFC.IsNormalString(name):
		fail("not NFC")
	case strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.HasPrefix(name, " ") || strings.HasPrefix(name, "."):
		fail("leading/trailing dot or space")
	case strings.ContainsAny(name, `<>:"/\|?*`):
		fail("character forbidden on Windows")
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Co, unicode.Cs) || r == utf8.RuneError {
			fail(fmt.Sprintf("control/invisible character U+%04X", r))
		}
		if unicode.IsSpace(r) && r != ' ' {
			fail(fmt.Sprintf("non-plain whitespace U+%04X", r))
		}
	}
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if windowsReserved[strings.ToUpper(strings.TrimRight(base, " "))] {
		fail("Windows device name")
	}
}

func TestFileNameKeepsPathShort(t *testing.T) {
	var sum [32]byte
	date := time.Date(2019, 3, 14, 15, 30, 0, 0, time.Local)
	short := fileName("/home/u/export/a@b.de/INBOX", date, "Rechnung 1234", sum, 6)
	if short != "2019-03-14_1530_Rechnung 1234_000000000000.eml" {
		t.Fatalf("unexpected name %q", short)
	}
	// A deep folder: the subject is shortened so the whole path fits
	// (destination allowance + account-relative folders + name).
	deep := strings.Repeat("Ordner"+string(filepath.Separator), 10)
	name := fileName(deep, date, strings.Repeat("Sehr langer Betreff ", 10), sum, 6)
	if destAllowance+1+utf16Len(deep)+1+utf16Len(name) > maxPathUnits || !strings.Contains(name, "Sehr langer") {
		t.Fatalf("path too long (%d) or subject lost: %q", destAllowance+1+utf16Len(deep)+1+utf16Len(name), name)
	}
	// No room at all: the subject is dropped, date and hash remain.
	if got := fileName(strings.Repeat("d", 300), date, "Betreff", sum, 6); got != "2019-03-14_1530_000000000000.eml" {
		t.Fatalf("expected subject-less name, got %q", got)
	}
}

func TestDirMapperCollisions(t *testing.T) {
	root := t.TempDir()
	m := newDirMapper(root)
	a, _ := m.dirFor("Kunden:A", "/")
	b, _ := m.dirFor("Kunden_A", "/")
	c, _ := m.dirFor("kunden_a", "/") // case-only difference
	again, _ := m.dirFor("Kunden:A", "/")
	if a == b || b == c || a == c || a != again {
		t.Fatalf("collisions not resolved: %q %q %q", a, b, c)
	}
	nested, _ := m.dirFor("INBOX.Rechnungen.2020", ".")
	if nested != filepath.Join(root, "INBOX", "Rechnungen", "2020") {
		t.Fatalf("delimiter not honoured: %q", nested)
	}
}

func TestClaimResolvesHashPrefixCollision(t *testing.T) {
	e := &exporter{names: map[string][32]byte{}}
	dir := t.TempDir()
	date := time.Date(2020, 5, 1, 12, 0, 0, 0, time.Local)
	var a, b [32]byte
	a[0], b[0] = 0xab, 0xab // identical 48-bit prefix …
	b[31] = 1               // … but different content
	pa := e.claim(dir, date, "Betreff", a)
	pb := e.claim(dir, date, "Betreff", b)
	if pa == pb {
		t.Fatal("two different mails got the same file name")
	}
	if !strings.Contains(filepath.Base(pb), hex.EncodeToString(b[:])) {
		t.Fatalf("expected full-hash name, got %q", pb)
	}
	if again := e.claim(dir, date, "BETREFF", a); strings.EqualFold(again, pb) {
		t.Fatal("case-insensitive collision not detected")
	}
	if e.claim(dir, date, "Betreff", a) != pa {
		t.Fatal("same content must keep its name")
	}
}

func TestExportReportsMissingAndMismatchedData(t *testing.T) {
	cat, accDir, s := archiveFixture(t)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(accDir, catalog.FileName)+"?_pragma=foreign_keys(0)")
	if err != nil {
		t.Fatal(err)
	}
	// 1) a message whose stored data vanished from the catalog
	if _, err := db.Exec(`DELETE FROM blobs WHERE sha256 = (SELECT sha256 FROM messages ORDER BY uid LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	// 2) a catalog entry pointing to another (intact) record
	if _, err := db.Exec(`UPDATE blobs SET (pack_id, offset, record_len) =
		(SELECT pack_id, offset, record_len FROM blobs ORDER BY offset LIMIT 1)
		WHERE sha256 = (SELECT sha256 FROM blobs ORDER BY offset DESC LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	st, err := Run(context.Background(), cat, Options{PacksDir: filepath.Join(accDir, "packs"), Destination: t.TempDir(), AccountName: "x"}, noReport)
	if err != nil {
		t.Fatal(err)
	}
	total, _ := s.Totals()
	if st.Failed != 2 || st.Written != int64(total)-2 {
		t.Fatalf("expected exactly 2 reported failures, got %+v (total %d)", st, total)
	}
}

func TestExportSurvivesSingleUnwritableFile(t *testing.T) {
	cat, accDir, s := archiveFixture(t)
	dest := t.TempDir()
	opts := Options{PacksDir: filepath.Join(accDir, "packs"), Destination: dest, AccountName: "x"}
	st, err := Run(context.Background(), cat, opts, noReport)
	if err != nil {
		t.Fatal(err)
	}
	// Replace one exported file by a directory: it can't be written again.
	files := emlFiles(t, st.Dir)
	for rel := range files {
		p := filepath.Join(st.Dir, filepath.FromSlash(rel))
		os.Remove(p)
		os.MkdirAll(filepath.Join(p, "blocker"), 0o755)
		break
	}
	st, err = Run(context.Background(), cat, opts, noReport)
	total, _ := s.Totals()
	if err != nil || st.Failed != 1 || st.Existing != int64(total)-1 {
		t.Fatalf("one bad file must not stop the export: %+v %v", st, err)
	}
}

func TestReservedFolderNames(t *testing.T) {
	root := t.TempDir()
	m := newDirMapper(root)
	info, _ := m.dirFor(InfoFileName, "/")
	if info == filepath.Join(root, InfoFileName) {
		t.Fatal("folder took the info file's name")
	}
	eml, _ := m.dirFor("Wichtig.eml", "/")
	if !strings.HasSuffix(eml, "Wichtig.eml_") {
		t.Fatalf("folder looking like a mail file not renamed: %q", eml)
	}
}

// Names don't depend on the computer's time zone or on where
// the destination drive is mounted.
func TestFileNamesAreStable(t *testing.T) {
	var sum [32]byte
	d := time.Date(2019, 3, 14, 10, 30, 0, 0, time.FixedZone("", 3600)) // as written in the mail
	a := fileName("INBOX", d, "Betreff", sum, 6)
	b := fileName("INBOX", d.In(time.FixedZone("", -7*3600)).In(d.Location()), "Betreff", sum, 6)
	if a != b || !strings.HasPrefix(a, "2019-03-14_1030_") {
		t.Fatalf("name depends on time zone: %q vs %q", a, b)
	}
	e1 := &exporter{names: map[string][32]byte{}, accDir: "/mnt/usb/x@y.de"}
	e2 := &exporter{names: map[string][32]byte{}, accDir: "/media/erika/USB-STICK-MIT-LANGEM-NAMEN/Sicherungen/2026/x@y.de"}
	long := strings.Repeat("Langer Betreff ", 6)
	n1 := filepath.Base(e1.claim(filepath.Join(e1.accDir, "INBOX"), d, long, sum))
	n2 := filepath.Base(e2.claim(filepath.Join(e2.accDir, "INBOX"), d, long, sum))
	if n1 != n2 {
		t.Fatalf("name depends on mount path: %q vs %q", n1, n2)
	}
}

// A folder's export directory stays the same when a
// new folder with a colliding name appears later.
func TestFolderDirectoriesStableAcrossRuns(t *testing.T) {
	root := t.TempDir()
	mf := filepath.Join(root, ManifestFileName)
	m1 := newDirMapper(root)
	m1.load(mf)
	first, _ := m1.dirFor("Kunden_A", "/")
	if err := m1.save(mf); err != nil {
		t.Fatal(err)
	}
	// Next run: "Kunden:A" sorts before "Kunden_A" and sanitizes to the
	// same name – it must not take over the existing directory.
	m2 := newDirMapper(root)
	m2.load(mf)
	other, _ := m2.dirFor("Kunden:A", "/")
	again, _ := m2.dirFor("Kunden_A", "/")
	if again != first || other == first {
		t.Fatalf("directories moved: first %q, again %q, other %q", first, again, other)
	}
	// A manifest pointing outside the account folder is ignored.
	os.WriteFile(mf, []byte(`{"version":1,"folders":{"X":"../../etc"}}`), 0o644)
	m3 := newDirMapper(root)
	m3.load(mf)
	if d, _ := m3.dirFor("X", "/"); !strings.HasPrefix(d, root) {
		t.Fatalf("escaped the account folder: %q", d)
	}
}

func TestFallbackNameWithinByteLimit(t *testing.T) {
	var sum [32]byte
	name := fileName("INBOX", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), strings.Repeat("漢", 60), sum, 32)
	if len(name) > 255 {
		t.Fatalf("full-hash name has %d bytes", len(name))
	}
}
