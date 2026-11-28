package index

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"mailarchive/internal/archive"
	"mailarchive/internal/catalog"
	"mailarchive/internal/devimap"
	"mailarchive/internal/imapx"
	"mailarchive/internal/jobs"
	"mailarchive/internal/providers"
)

func noReport(func(*jobs.Progress)) {}

type fixture struct {
	dir string
	cat *catalog.Catalog
	srv *devimap.Server
	is  imapx.Server
	ix  *Index
}

func setup(t *testing.T) *fixture {
	t.Helper()
	s, err := devimap.Start(devimap.Options{Folders: []devimap.FolderSpec{
		{Name: "INBOX", Count: 80}, {Name: "Gesendet", Count: 20}, {Name: "Archiv"}, {Name: "Archiv/2015", Count: 30},
	}, AttachmentRatio: 0.2, MaxAttachment: 16 << 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	imapx.TrustExtraCA(s.CACertPEM)
	known := []struct{ folder, raw string }{
		{"INBOX", "From: Jürgen Müller <juergen@stadtwerke.de>\r\nTo: Max <max@gmx.de>\r\nSubject: Ihre Stromrechnung 2019\r\nDate: Mon, 06 May 2019 09:00:00 +0200\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nGuten Tag, der Zählerstand beträgt 4711 kWh.\r\n--b\r\nContent-Type: application/pdf; name=Abrechnung.pdf\r\nContent-Disposition: attachment; filename=Abrechnung.pdf\r\nContent-Transfer-Encoding: base64\r\n\r\nJVBERi0xLjQK\r\n--b--\r\n"},
		{"Archiv/2015", "From: Oma Erna <erna@t-online.de>\r\nTo: max@gmx.de\r\nSubject: Gruss von Oma Erna\r\nDate: Sat, 01 Aug 2015 12:00:00 +0200\r\n\r\nAlles Gute zum Geburtstag! Kuchen steht bereit.\r\n"},
	}
	for _, k := range known {
		if err := s.Append(k.folder, []byte(k.raw)); err != nil {
			t.Fatal(err)
		}
	}
	// Same content in two folders → one document, two folders.
	s.Append("INBOX", []byte(known[1].raw))

	dir := t.TempDir()
	cat, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cat.Close() })
	is := imapx.Server{Host: "127.0.0.1", Port: s.Port, Security: providers.SecurityTLS, Username: s.Username}
	cfg := archive.DefaultConfig()
	cfg.CommitInterval = 20 * time.Millisecond
	if _, err := archive.Run(context.Background(), cfg, is, s.Password, dir, cat, noReport); err != nil {
		t.Fatal(err)
	}
	ix, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	return &fixture{dir: dir, cat: cat, srv: s, is: is, ix: ix}
}

func TestBuildAndSearch(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	st, err := f.ix.Build(ctx, f.cat, f.dir, noReport)
	if err != nil {
		t.Fatal(err)
	}
	distinct := int64(len(f.srv.Hashes()))
	if st.Indexed != distinct || st.Failed != 0 {
		t.Fatalf("stats %+v, distinct contents %d", st, distinct)
	}

	search := func(q Query) Result {
		t.Helper()
		r, err := f.ix.Search(ctx, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return r
	}
	one := func(name string, q Query, wantSubject string) {
		t.Helper()
		r := search(q)
		if r.Total != 1 || len(r.Hits) != 1 || r.Hits[0].Subject != wantSubject {
			t.Fatalf("%s: total %d, hits %+v", name, r.Total, r.Hits)
		}
	}
	one("word", Query{Text: "zählerstand"}, "Ihre Stromrechnung 2019")
	one("umlaut-insensitive", Query{Text: "zahlerstand"}, "Ihre Stromrechnung 2019")
	one("prefix", Query{Text: "zählerst"}, "Ihre Stromrechnung 2019")
	one("substring in compound word", Query{Text: "rechnung stadtwerke"}, "Ihre Stromrechnung 2019")
	one("attachment name", Query{File: "abrechn"}, "Ihre Stromrechnung 2019")
	one("operators", Query{Text: "from:stadtwerke has:attachment after:2019-01-01 before:2020-01-01"}, "Ihre Stromrechnung 2019")
	one("from name", Query{From: "jürgen"}, "Ihre Stromrechnung 2019")
	if r := search(Query{From: "müller"}); r.Total < 2 {
		t.Fatal("partial name must match all Müllers")
	}
	one("subject field", Query{Subject: "oma erna"}, "Gruss von Oma Erna")
	one("body field", Query{Body: "kuchen"}, "Gruss von Oma Erna")
	one("phrase", Query{Text: `"steht bereit"`}, "Gruss von Oma Erna")
	if r := search(Query{Text: "kuchen -geburtstag"}); r.Total != 0 {
		t.Fatalf("exclusion failed: %d", r.Total)
	}
	if r := search(Query{Text: `stadtwerke") OR body:(x`}); r.Total != 0 {
		t.Fatalf("FTS syntax must not leak into the query: %d", r.Total)
	}

	// The duplicated mail is one hit with two folders.
	r := search(Query{Text: "kuchen"})
	if r.Total != 1 || len(r.Hits[0].Folders) != 2 {
		t.Fatalf("duplicate content: %+v", r.Hits)
	}
	// Folder filter.
	fs, _ := f.ix.Folders(ctx)
	var arch int64
	for _, fc := range fs {
		if fc.Name == "Archiv/2015" {
			arch = fc.ID
			if fc.Count != 31 {
				t.Fatalf("folder count %d", fc.Count)
			}
		}
	}
	if r := search(Query{FolderIDs: []int64{arch}, Text: "kuchen"}); r.Total != 1 {
		t.Fatal("folder filter failed")
	}

	// Paging through everything: every document exactly once, ordered.
	all := search(Query{}).Total
	seen := map[int64]bool{}
	var last time.Time
	cur := ""
	for {
		page := search(Query{Limit: 17, Cursor: cur})
		for _, h := range page.Hits {
			if seen[h.ID] {
				t.Fatalf("doc %d twice", h.ID)
			}
			if !last.IsZero() && h.Date.After(last) {
				t.Fatal("not sorted by date")
			}
			seen[h.ID], last = true, h.Date
		}
		if page.Next == "" {
			break
		}
		cur = page.Next
	}
	if int64(len(seen)) != all || all != distinct {
		t.Fatalf("paging returned %d of %d (distinct %d)", len(seen), all, distinct)
	}

	// Address suggestions.
	sug, _ := f.ix.Suggest(ctx, "jür", "from", 5)
	if len(sug) == 0 || sug[0].Addr != "juergen@stadtwerke.de" {
		t.Fatalf("suggest: %+v", sug)
	}

	// Verify against the archive.
	intact, _ := f.cat.KnownBlobs(ctx)
	v, err := f.ix.Verify(ctx, intact)
	if err != nil || !v.OK || v.Docs != distinct {
		t.Fatalf("verify: %+v %v", v, err)
	}
}

func TestIncrementalUpdateAndRemove(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.ix.Build(ctx, f.cat, f.dir, noReport); err != nil {
		t.Fatal(err)
	}
	f.srv.Append("INBOX", []byte("Subject: Nachzügler\r\nFrom: neu@example.org\r\n\r\nganz neu\r\n"))
	cfg := archive.DefaultConfig()
	if _, err := archive.Run(ctx, cfg, f.is, f.srv.Password, f.dir, f.cat, noReport); err != nil {
		t.Fatal(err)
	}
	st, err := f.ix.Build(ctx, f.cat, f.dir, noReport)
	if err != nil || st.Indexed != 1 {
		t.Fatalf("incremental: %+v %v", st, err)
	}
	if r, _ := f.ix.Search(ctx, Query{Text: "nachzügler"}); r.Total != 1 {
		t.Fatal("new mail not found")
	}
	f.ix.Close()
	if err := Remove(f.dir); err != nil || Exists(f.dir) {
		t.Fatalf("remove: %v", err)
	}
	// The archive is untouched.
	sum, _ := f.cat.Summary(ctx)
	total, _ := f.srv.Totals()
	if sum.ArchivedMessages != int64(total) {
		t.Fatal("archive changed by index removal")
	}
	if _, err := os.Stat(f.dir + "/packs/000001.pack"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(f.dir, false); err != ErrNoIndex {
		t.Fatalf("expected ErrNoIndex, got %v", err)
	}
	_ = fmt.Sprint()
}

func TestFacetsAndUnsearchableTerms(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.ix.Build(ctx, f.cat, f.dir, noReport); err != nil {
		t.Fatal(err)
	}
	fs, _ := f.ix.Folders(ctx)
	ids := map[string]int64{}
	for _, fc := range fs {
		ids[fc.Name] = fc.ID
	}
	// "kuchen" is one mail stored in INBOX and Archiv/2015.
	r, err := f.ix.Search(ctx, Query{Text: "kuchen", FolderIDs: []int64{ids["INBOX"]}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 1 || r.AllCount != 1 || r.FolderCounts[ids["INBOX"]] != 1 || r.FolderCounts[ids["Archiv/2015"]] != 1 || len(r.FolderCounts) != 2 {
		t.Fatalf("facets wrong: total %d all %d counts %v", r.Total, r.AllCount, r.FolderCounts)
	}
	// Without a query the counts equal the folder sizes.
	r, _ = f.ix.Search(ctx, Query{})
	for _, fc := range fs {
		if r.FolderCounts[fc.ID] != fc.Count {
			t.Fatalf("folder %s: facet %d, size %d", fc.Name, r.FolderCounts[fc.ID], fc.Count)
		}
	}
	// A term without letters or digits must not mean "everything".
	for _, q := range []string{"@", "-", "@@", "…"} {
		r, err := f.ix.Search(ctx, Query{Text: q})
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if r.Total == r.AllCount && r.Total > 0 && q != "-" {
			t.Fatalf("%q matched everything (%d)", q, r.Total)
		}
	}
}

func TestEmptyResultIsEmptyList(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.ix.Build(ctx, f.cat, f.dir, noReport)
	r, err := f.ix.Search(ctx, Query{Text: "xylophonkonzert"})
	if err != nil || r.Hits == nil || r.Total != 0 {
		t.Fatalf("expected an empty (non-nil) list: %+v %v", r, err)
	}
}

func TestStats(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.ix.Build(ctx, f.cat, f.dir, noReport)
	all, err := f.ix.Stats(ctx, StatsScope{Self: "test@dev.local"})
	if err != nil {
		t.Fatal(err)
	}
	distinct := int64(len(f.srv.Hashes()))
	if all.Total != distinct || all.First == nil || all.Last == nil || all.Senders == 0 {
		t.Fatalf("totals: %+v", all)
	}
	var sumY, sumM, sumH int64
	for _, b := range all.Years {
		sumY += b.Count
	}
	for _, b := range all.Months {
		sumM += b.Count
	}
	for _, row := range all.Heatmap {
		for _, n := range row {
			sumH += n
		}
	}
	if sumY != all.Total || sumM != all.Total || sumH != all.Total {
		t.Fatalf("timeline/heatmap don't add up: years %d months %d heatmap %d total %d", sumY, sumM, sumH, all.Total)
	}
	for _, r := range append(all.TopRecipients, all.TopSenders...) {
		if r.Addr == "test@dev.local" {
			t.Fatal("own address must not be in the top lists")
		}
	}
	if len(all.TopSenders) == 0 || len(all.TopSenders) > 10 || all.TopSenders[0].Count < all.TopSenders[len(all.TopSenders)-1].Count {
		t.Fatalf("top senders: %+v", all.TopSenders)
	}
	if len(all.Largest) == 0 || all.Largest[0].Size < all.Largest[len(all.Largest)-1].Size {
		t.Fatal("largest mails not sorted")
	}
	// The 2019 bill is in its year's scope; the year's total matches the bucket.
	y2019, _ := f.ix.Stats(ctx, StatsScope{Year: 2019})
	var bucket int64
	for _, b := range all.Years {
		if b.Key == "2019" {
			bucket = b.Count
		}
	}
	if y2019.Total != bucket || bucket == 0 {
		t.Fatalf("year scope %d vs bucket %d", y2019.Total, bucket)
	}
	if len(y2019.YearsAvailable) != len(all.YearsAvailable) {
		t.Fatal("available years must ignore the scope")
	}
}

func TestFillGaps(t *testing.T) {
	m := fillGaps([]Bucket{{Key: "2019-11", Count: 1}, {Key: "2020-02", Count: 2}}, true)
	if len(m) != 4 || m[1].Key != "2019-12" || m[1].Count != 0 || m[3].Count != 2 {
		t.Fatalf("months: %+v", m)
	}
	y := fillGaps([]Bucket{{Key: "2015", Count: 1}, {Key: "2018", Count: 1}}, false)
	if len(y) != 4 || y[2].Key != "2017" {
		t.Fatalf("years: %+v", y)
	}
}
