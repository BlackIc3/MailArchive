package index

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestPerformance builds a large synthetic index and measures typical
// queries. Run with MAILARCHIVE_PERF=200000 go test -run Performance -v.
func TestPerformance(t *testing.T) {
	n := 0
	fmt.Sscan(os.Getenv("MAILARCHIVE_PERF"), &n)
	if n == 0 {
		t.Skip("set MAILARCHIVE_PERF=<number of mails>")
	}
	dir := t.TempDir()
	ix, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	ctx := context.Background()
	rng := rand.New(rand.NewPCG(1, 2))
	// Realistic vocabulary: 30,000 words with a Zipf distribution (a few very
	// common words, a long tail of rare ones), plus some meaningful words.
	base := strings.Fields(`rechnung termin vertrag urlaub projekt angebot bestellung kündigung versicherung steuer
		einladung geburtstag verein schule arzt bank konto lieferung paket zahlung mahnung bewerbung wohnung miete
		strom gas wasser handy internet auto werkstatt reise hotel flug bahn ticket konzert fotos garten nachbar`)
	words := make([]string, 30000)
	for i := range words {
		if i < len(base) {
			words[i] = base[i]
		} else {
			words[i] = fmt.Sprintf("wort%dx%s", i, base[i%len(base)][:3])
		}
	}
	zipf := rand.NewZipf(rand.New(rand.NewPCG(3, 4)), 1.07, 2, uint64(len(words)-1))
	word := func() string { return words[zipf.Uint64()] }
	people := make([]Address, 3000)
	for i := range people {
		people[i] = Address{Name: fmt.Sprintf("Person%d Nachname%d", i, i%97), Addr: fmt.Sprintf("person%d@domain%d.de", i, i%50)}
	}
	start := time.Now()
	w := newWriter(ix.db)
	for i := 0; i < n; i++ {
		var body strings.Builder
		for j := 0; j < 120; j++ {
			body.WriteString(word())
			body.WriteByte(' ')
		}
		p := &Parsed{
			Subject: fmt.Sprintf("%s %s Nr. %d", strings.Title(word()), word(), i),
			Date:    time.Now().Add(-time.Duration(rng.Int64N(int64(12 * 365 * 24 * time.Hour)))),
			From:    []Address{people[rng.IntN(len(people))]},
			To:      []Address{people[rng.IntN(len(people))], people[rng.IntN(len(people))]},
			Text:    body.String(),
		}
		if rng.IntN(5) == 0 {
			p.Parts = []Part{{Index: 2, ContentType: "application/pdf", Filename: fmt.Sprintf("Dokument_%d.pdf", i), Size: 50000, Attachment: true}}
		}
		sha := sha256.Sum256([]byte(fmt.Sprint(i)))
		if _, err := w.add(ctx, source{sha: sha, size: int64(2000 + rng.IntN(100000))}, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.flush(ctx); err != nil {
		t.Fatal(err)
	}
	ix.db.Exec(`INSERT INTO folders (id, name) VALUES (1, 'INBOX'), (2, 'Archiv')`)
	ix.db.Exec(`INSERT INTO locations (doc_id, folder_id, uid_validity, uid) SELECT id, 1 + (id % 2), 1, id FROM docs`)
	t.Logf("indexed %d mails in %s (%.0f/s, excluding MIME parsing); index size %.0f MB",
		n, time.Since(start).Round(time.Millisecond), float64(n)/time.Since(start).Seconds(), float64(FileSize(dir))/(1<<20))

	queries := map[string]Query{
		"everything, newest first": {},
		"common word":              {Text: "rechnung"},
		"two words":                {Text: "rechnung termin"},
		"rare word + prefix":       {Text: "kündig"},
		"substring":                {Text: "rson42"},
		"from (partial)":           {From: "person42"},
		"to (exact)":               {To: "person7@domain7.de"},
		"date range":               {After: time.Now().AddDate(-3, 0, 0), Before: time.Now().AddDate(-2, 0, 0)},
		"word + date + attachment": {Text: "vertrag", After: time.Now().AddDate(-5, 0, 0), HasAttachments: true},
		"folder + word":            {Text: "urlaub", FolderIDs: []int64{2}},
		"attachment name":          {File: "dokument_12"},
		"subject field":            {Subject: "versicherung"},
		"no result":                {Text: "xylophonkonzert"},
		"typical word (~1-5 %)":    {Text: words[400]},
		"typical word + folder":    {Text: words[400], FolderIDs: []int64{2}},
		"two typical words":        {Text: words[300] + " " + words[900]},
		"typical word, prefix":     {Text: words[400][:len(words[400])-2]},
	}
	names := make([]string, 0, len(queries))
	for k := range queries {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		q := queries[name]
		var best time.Duration = time.Hour
		var r Result
		for i := 0; i < 3; i++ {
			s := time.Now()
			r, err = ix.Search(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			best = min(best, time.Since(s))
		}
		// Second page via cursor.
		var p2 time.Duration
		if r.Next != "" {
			q2 := q
			q2.Cursor = r.Next
			s := time.Now()
			ix.Search(ctx, q2)
			p2 = time.Since(s)
		}
		t.Logf("%-28s %8d hits  first page %6.1f ms  next page %5.1f ms", name, r.Total, float64(best.Microseconds())/1000, float64(p2.Microseconds())/1000)
	}
	for _, sc := range []StatsScope{{}, {Year: time.Now().Year() - 3}, {FolderID: 2}} {
		st, err := ix.Stats(ctx, sc)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%-28s %8d mails     %6d ms", fmt.Sprintf("statistics %+v", sc), st.Total, st.TookMs)
	}
	s := time.Now()
	sug, _ := ix.Suggest(ctx, "person4", "from", 8)
	t.Logf("%-28s %8d      %6.1f ms", "address suggestions", len(sug), float64(time.Since(s).Microseconds())/1000)
}
