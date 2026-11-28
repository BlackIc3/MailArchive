package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Query is a search. All set criteria must match (AND).
type Query struct {
	Text           string    `json:"q"`    // free text; supports operators, see ParseText
	From           string    `json:"from"` // address or part of name/address
	To             string    `json:"to"`   // To/Cc/Bcc
	Subject        string    `json:"subject"`
	Body           string    `json:"body"`
	File           string    `json:"file"` // attachment name
	FolderIDs      []int64   `json:"folders"`
	After          time.Time `json:"after"`  // date >= After
	Before         time.Time `json:"before"` // date <  Before
	HasAttachments bool      `json:"hasAttachments"`
	MinSize        int64     `json:"minSize"`
	MaxSize        int64     `json:"maxSize"`
	Ascending      bool      `json:"asc"`
	Limit          int       `json:"limit"`
	Cursor         string    `json:"cursor"`
}

// Hit is one result row.
type Hit struct {
	ID          int64     `json:"id"`
	Date        time.Time `json:"date"`
	FromAddr    string    `json:"fromAddr"`
	FromName    string    `json:"fromName"`
	To          string    `json:"to"`
	Subject     string    `json:"subject"`
	Snippet     string    `json:"snippet"`
	Size        int64     `json:"size"`
	Attachments int       `json:"attachments"`
	Folders     []int64   `json:"folders"`
	Seen        bool      `json:"seen"`
	Flagged     bool      `json:"flagged"`
}

// Result is a page of hits.
type Result struct {
	Hits   []Hit  `json:"hits"`
	Total  int64  `json:"total"` // only on the first page, -1 otherwise
	Next   string `json:"next,omitempty"`
	TookMs int64  `json:"tookMs"`
	// First page only: matches per folder and in all folders, for the same
	// criteria but ignoring the folder filter (the folder list shows them).
	FolderCounts map[int64]int64 `json:"folderCounts,omitempty"`
	AllCount     int64           `json:"allCount"`
}

// ParseText moves operators from the free text into the query:
// from: to: subject: body: file: has:attachment after:YYYY-MM-DD
// before:YYYY-MM-DD larger:5MB smaller:100KB. Everything else stays text.
func ParseText(q *Query) {
	var rest []string
	for _, tok := range splitTerms(q.Text) {
		key, val, ok := strings.Cut(tok, ":")
		if !ok || val == "" || strings.HasPrefix(tok, "\"") {
			rest = append(rest, tok)
			continue
		}
		val = strings.Trim(val, "\"")
		switch strings.ToLower(key) {
		case "from", "von":
			q.From = val
		case "to", "an":
			q.To = val
		case "subject", "betreff":
			q.Subject = strings.TrimSpace(q.Subject + " " + val)
		case "body", "text":
			q.Body = strings.TrimSpace(q.Body + " " + val)
		case "file", "datei", "anhang":
			q.File = val
		case "has", "hat":
			if v := strings.ToLower(val); v == "attachment" || v == "anhang" {
				q.HasAttachments = true
			} else {
				rest = append(rest, tok)
			}
		case "after", "nach", "since", "seit":
			if t, err := time.ParseInLocation("2006-01-02", val, time.Local); err == nil {
				q.After = t
			} else {
				rest = append(rest, tok)
			}
		case "before", "vor":
			if t, err := time.ParseInLocation("2006-01-02", val, time.Local); err == nil {
				q.Before = t
			} else {
				rest = append(rest, tok)
			}
		case "larger", "größer":
			if n, ok := parseSize(val); ok {
				q.MinSize = n
			} else {
				rest = append(rest, tok)
			}
		case "smaller", "kleiner":
			if n, ok := parseSize(val); ok {
				q.MaxSize = n
			} else {
				rest = append(rest, tok)
			}
		default:
			rest = append(rest, tok) // e.g. a time "10:30" or a URL
		}
	}
	q.Text = strings.Join(rest, " ")
}

func parseSize(s string) (int64, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	for suffix, m := range map[string]int64{"KB": 1 << 10, "MB": 1 << 20, "GB": 1 << 30, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30} {
		if strings.HasSuffix(s, suffix) {
			mult = m
			s = strings.TrimSuffix(s, suffix)
			break
		}
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(s, ",", ".")), 64)
	if err != nil || f < 0 {
		return 0, false
	}
	return int64(f * float64(mult)), true
}

// splitTerms splits on whitespace but keeps "quoted phrases" together.
func splitTerms(s string) []string {
	var out []string
	var b strings.Builder
	inQuote := false
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
			b.WriteRune(r)
		case unicode.IsSpace(r) && !inQuote:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

type term struct {
	text    string
	phrase  bool
	exclude bool
}

func terms(s string) []term {
	var out []term
	for _, tok := range splitTerms(s) {
		t := term{}
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			t.exclude = true
			tok = tok[1:]
		}
		if strings.HasPrefix(tok, "\"") {
			t.phrase = true
			tok = strings.Trim(tok, "\"")
		}
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		t.text = tok
		out = append(out, t)
	}
	return out
}

// ftsString quotes a string for an FTS5 query (no operators can leak in).
func ftsString(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// termCond returns SQL matching docs that contain the term in the given
// columns: word/prefix match over everything, plus substring match (≥3
// characters) over the short fields.
func termCond(t term, ftsCols, triCols string) (string, []any) {
	var parts []string
	var args []any
	hasWord := strings.IndexFunc(t.text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0
	if !hasWord {
		ftsCols = "" // the word tokenizer would see nothing at all
	}
	if ftsCols != "" {
		q := ftsString(t.text)
		if !t.phrase {
			q += "*"
		}
		if ftsCols != "*" {
			q = "{" + ftsCols + "} : " + q
		}
		parts = append(parts, `SELECT rowid FROM fts WHERE fts MATCH ?`)
		args = append(args, q)
	}
	if triCols != "" && utf8.RuneCountInString(t.text) >= 3 {
		q := ftsString(t.text)
		if triCols != "*" {
			q = "{" + triCols + "} : " + q
		}
		parts = append(parts, `SELECT rowid FROM tri WHERE tri MATCH ?`)
		args = append(args, q)
	}
	if len(parts) == 0 {
		// Nothing searchable (e.g. "@" or "-"): a required term can't
		// match, so nothing does – never silently "everything".
		if t.exclude {
			return "", nil
		}
		return "0", nil
	}
	op := "IN"
	if t.exclude {
		op = "NOT IN"
	}
	return fmt.Sprintf("d.id %s (%s)", op, strings.Join(parts, " UNION ")), args
}

// addrCond matches docs with an address (exact or partial) in the roles.
// The matching addresses are resolved first (small table), then their
// documents are read via the (addr_id, role, doc_id) primary key.
func addrCond(v string, roles string) (string, []any) {
	v = strings.ToLower(strings.TrimSpace(v))
	if strings.Contains(v, "@") && !strings.ContainsAny(v, " %_") {
		// A complete address (e.g. picked from the suggestions): exact.
		return `d.id IN (SELECT doc_id FROM doc_addresses WHERE role IN (` + roles + `)
			AND addr_id IN (SELECT id FROM addresses WHERE addr = ?))`, []any{v}
	}
	like := "%" + escapeLike(v) + "%"
	return `d.id IN (SELECT doc_id FROM doc_addresses WHERE role IN (` + roles + `)
		AND addr_id IN (SELECT id FROM addresses WHERE addr LIKE ? ESCAPE '\' OR name LIKE ? ESCAPE '\'))`,
		[]any{like, like}
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (q *Query) where() (string, []any) {
	var conds []string
	var args []any
	add := func(c string, a []any) {
		if c != "" {
			conds = append(conds, c)
			args = append(args, a...)
		}
	}
	for _, t := range terms(q.Text) {
		add(termCond(t, "*", "*"))
	}
	for _, t := range terms(q.Subject) {
		add(termCond(t, "subject", "subject"))
	}
	for _, t := range terms(q.Body) {
		add(termCond(t, "body", ""))
	}
	for _, t := range terms(q.File) {
		add(termCond(t, "files", "files"))
	}
	if q.From != "" {
		add(addrCond(q.From, "1"))
	}
	if q.To != "" {
		add(addrCond(q.To, "2,3,4"))
	}
	if len(q.FolderIDs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(q.FolderIDs)), ",")
		var a []any
		for _, id := range q.FolderIDs {
			a = append(a, id)
		}
		add(`EXISTS (SELECT 1 FROM locations l WHERE l.doc_id = d.id AND l.folder_id IN (`+ph+`))`, a)
	}
	if !q.After.IsZero() {
		add(`d.date >= ?`, []any{q.After.Unix()})
	}
	if !q.Before.IsZero() {
		add(`d.date < ?`, []any{q.Before.Unix()})
	}
	if q.HasAttachments {
		add(`d.attachments > 0`, nil)
	}
	if q.MinSize > 0 {
		add(`d.size >= ?`, []any{q.MinSize})
	}
	if q.MaxSize > 0 {
		add(`d.size <= ?`, []any{q.MaxSize})
	}
	if len(conds) == 0 {
		return "1", nil
	}
	return strings.Join(conds, " AND "), args
}

type cursor struct {
	Date int64
	ID   int64
}

func encodeCursor(c cursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:%d", c.Date, c.ID)))
}

func decodeCursor(s string) (cursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursor{}, false
	}
	d, id, ok := strings.Cut(string(b), ":")
	if !ok {
		return cursor{}, false
	}
	dd, err1 := strconv.ParseInt(d, 10, 64)
	ii, err2 := strconv.ParseInt(id, 10, 64)
	return cursor{dd, ii}, err1 == nil && err2 == nil
}

type facetResult struct {
	counts map[int64]int64
	all    int64
	err    error
}

// facets counts matches per folder for the query without its folder filter.
func (ix *Index) facets(ctx context.Context, q Query) facetResult {
	nf := q
	nf.FolderIDs = nil
	where, args := nf.where()
	r := facetResult{counts: map[int64]int64{}}
	rows, err := ix.db.QueryContext(ctx, `SELECT l.folder_id, COUNT(*) FROM locations l
		WHERE l.doc_id IN (SELECT d.id FROM docs d WHERE `+where+`) GROUP BY l.folder_id`, args...)
	if err != nil {
		r.err = err
		return r
	}
	defer rows.Close()
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			r.err = err
			return r
		}
		r.counts[id] = n
	}
	if r.err = rows.Err(); r.err != nil {
		return r
	}
	if len(q.FolderIDs) > 0 {
		r.err = ix.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM docs d WHERE `+where, args...).Scan(&r.all)
	}
	return r
}

// Search runs a query. Results are ordered by date (newest first unless
// Ascending) and paged with a cursor, so deep pages stay fast.
func (ix *Index) Search(ctx context.Context, q Query) (Result, error) {
	start := time.Now()
	ParseText(&q)
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	where, args := q.where()
	res := Result{Total: -1, Hits: []Hit{}} // never null in JSON

	// The total is counted on a second connection while the page is read.
	type countResult struct {
		n   int64
		err error
	}
	var countCh chan countResult
	var facetCh chan facetResult
	if q.Cursor == "" {
		countCh = make(chan countResult, 1)
		facetCh = make(chan facetResult, 1)
		go func() {
			var n int64
			err := ix.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM docs d WHERE `+where, args...).Scan(&n)
			countCh <- countResult{n, err}
		}()
		go func() { facetCh <- ix.facets(ctx, q) }()
	}
	order := "DESC"
	cmp := "<"
	if q.Ascending {
		order, cmp = "ASC", ">"
	}
	pageWhere, pageArgs := where, append([]any{}, args...)
	if c, ok := decodeCursor(q.Cursor); ok && q.Cursor != "" {
		pageWhere += fmt.Sprintf(` AND (d.date %s ? OR (d.date = ? AND d.id %s ?))`, cmp, cmp)
		pageArgs = append(pageArgs, c.Date, c.Date, c.ID)
	}
	rows, err := ix.db.QueryContext(ctx, `
SELECT d.id, d.date, d.from_addr, d.from_name, d.to_summary, d.subject, d.snippet, d.size, d.attachments
FROM docs d WHERE `+pageWhere+fmt.Sprintf(` ORDER BY d.date %s, d.id %s LIMIT ?`, order, order),
		append(pageArgs, q.Limit+1)...)
	if err != nil {
		return res, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()
	byID := map[int64]int{}
	for rows.Next() {
		var (
			h    Hit
			date int64
		)
		if err := rows.Scan(&h.ID, &date, &h.FromAddr, &h.FromName, &h.To, &h.Subject, &h.Snippet, &h.Size, &h.Attachments); err != nil {
			return res, err
		}
		h.Date = time.Unix(date, 0).UTC()
		byID[h.ID] = len(res.Hits)
		res.Hits = append(res.Hits, h)
	}
	if err := rows.Err(); err != nil {
		return res, err
	}
	if len(res.Hits) > q.Limit {
		res.Hits = res.Hits[:q.Limit]
		last := res.Hits[len(res.Hits)-1]
		res.Next = encodeCursor(cursor{last.Date.Unix(), last.ID})
	}
	if err := ix.fillLocations(ctx, res.Hits, byID); err != nil {
		return res, err
	}
	if countCh != nil {
		c := <-countCh
		if c.err != nil {
			return res, fmt.Errorf("search: %w", c.err)
		}
		res.Total = c.n
		f := <-facetCh
		if f.err != nil {
			return res, fmt.Errorf("search: %w", f.err)
		}
		res.FolderCounts, res.AllCount = f.counts, f.all
		if len(q.FolderIDs) == 0 {
			res.AllCount = res.Total
		}
	}
	res.TookMs = time.Since(start).Milliseconds()
	return res, nil
}

func (ix *Index) fillLocations(ctx context.Context, hits []Hit, byID map[int64]int) error {
	if len(hits) == 0 {
		return nil
	}
	ids := make([]any, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, h.ID)
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := ix.db.QueryContext(ctx, `SELECT doc_id, folder_id, flags FROM locations WHERE doc_id IN (`+ph+`) ORDER BY doc_id, folder_id`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			doc, folder int64
			flags       string
		)
		if err := rows.Scan(&doc, &folder, &flags); err != nil {
			return err
		}
		i, ok := byID[doc]
		if !ok || i >= len(hits) {
			continue
		}
		hits[i].Folders = append(hits[i].Folders, folder)
		if strings.Contains(flags, `\Seen`) {
			hits[i].Seen = true
		}
		if strings.Contains(flags, `\Flagged`) {
			hits[i].Flagged = true
		}
	}
	return rows.Err()
}

// Suggestion is an address for autocompletion.
type Suggestion struct {
	Addr     string `json:"addr"`
	Name     string `json:"name,omitempty"`
	Sent     int64  `json:"sent"`
	Received int64  `json:"received"`
}

// Suggest returns addresses matching prefix-first, then anywhere, ranked by
// how often they occur. role: "from", "to" or "" (any).
func (ix *Index) Suggest(ctx context.Context, q string, role string, limit int) ([]Suggestion, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	if limit <= 0 || limit > 50 {
		limit = 8
	}
	rank := "a.sent + a.received"
	switch role {
	case "from":
		rank = "a.sent * 4 + a.received"
	case "to":
		rank = "a.received * 4 + a.sent"
	}
	prefix := escapeLike(q) + "%"
	anywhere := "%" + escapeLike(q) + "%"
	rows, err := ix.db.QueryContext(ctx, `
SELECT a.addr, a.name, a.sent, a.received FROM addresses a
WHERE a.addr LIKE ? ESCAPE '\' OR lower(a.name) LIKE ? ESCAPE '\'
ORDER BY (a.addr LIKE ? ESCAPE '\' OR lower(a.name) LIKE ? ESCAPE '\'
          OR lower(a.name) LIKE ? ESCAPE '\') DESC, `+rank+` DESC
LIMIT ?`, anywhere, anywhere, prefix, prefix, "% "+prefix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Suggestion{}
	for rows.Next() {
		var s Suggestion
		if err := rows.Scan(&s.Addr, &s.Name, &s.Sent, &s.Received); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// FolderCount is a folder with its number of indexed messages.
type FolderCount struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Delimiter  string `json:"delimiter"`
	SpecialUse string `json:"specialUse,omitempty"`
	Count      int64  `json:"count"`
}

// Folders lists folders with message counts (for the explorer sidebar).
func (ix *Index) Folders(ctx context.Context) ([]FolderCount, error) {
	rows, err := ix.db.QueryContext(ctx, `
SELECT f.id, f.name, f.delimiter, f.special_use, (SELECT COUNT(*) FROM locations l WHERE l.folder_id = f.id)
FROM folders f ORDER BY CASE f.special_use WHEN '\Inbox' THEN 0 ELSE 1 END, f.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderCount{}
	for rows.Next() {
		var f FolderCount
		if err := rows.Scan(&f.ID, &f.Name, &f.Delimiter, &f.SpecialUse, &f.Count); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Doc is an indexed document's identity and locations.
type Doc struct {
	ID       int64
	SHA256   [sha256.Size]byte
	Date     time.Time
	Size     int64
	Folders  []int64
	Flags    []string
	Problems string
}

// ErrNotFound means the document isn't in the index.
var ErrNotFound = errors.New("message not found in index")

// Doc loads a document by id.
func (ix *Index) Doc(ctx context.Context, id int64) (Doc, error) {
	var (
		d    Doc
		sha  []byte
		date int64
	)
	err := ix.db.QueryRowContext(ctx, `SELECT id, sha256, date, size, problems FROM docs WHERE id = ?`, id).
		Scan(&d.ID, &sha, &date, &d.Size, &d.Problems)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	copy(d.SHA256[:], sha)
	d.Date = time.Unix(date, 0).UTC()
	rows, err := ix.db.QueryContext(ctx, `SELECT folder_id, flags FROM locations WHERE doc_id = ? ORDER BY folder_id`, id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			f     int64
			flags string
		)
		if err := rows.Scan(&f, &flags); err != nil {
			return d, err
		}
		d.Folders = append(d.Folders, f)
		for _, fl := range strings.Fields(flags) {
			d.Flags = append(d.Flags, fl)
		}
	}
	return d, rows.Err()
}

// VerifyResult is the outcome of Verify.
type VerifyResult struct {
	OK        bool   `json:"ok"`
	Docs      int64  `json:"docs"`
	Missing   int64  `json:"missing"` // archived but not indexed (update the index)
	Orphans   int64  `json:"orphans"` // indexed content no longer intact in the archive
	Integrity string `json:"integrity,omitempty"`
}

// Verify checks the database and full-text structures and compares the
// indexed contents with the archive's intact contents.
func (ix *Index) Verify(ctx context.Context, intact map[[sha256.Size]byte]struct{}) (VerifyResult, error) {
	var r VerifyResult
	var qc string
	if err := ix.db.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&qc); err != nil {
		return r, err
	}
	if qc != "ok" {
		r.Integrity = qc
	}
	for _, t := range []string{"fts", "tri"} {
		if _, err := ix.db.ExecContext(ctx, `INSERT INTO `+t+`(`+t+`, rank) VALUES ('integrity-check', 0)`); err != nil && r.Integrity == "" {
			r.Integrity = t + ": " + err.Error()
		}
	}
	rows, err := ix.db.QueryContext(ctx, `SELECT sha256 FROM docs`)
	if err != nil {
		return r, err
	}
	seen := map[[sha256.Size]byte]bool{}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return r, err
		}
		var k [sha256.Size]byte
		copy(k[:], b)
		seen[k] = true
		r.Docs++
		if _, ok := intact[k]; !ok {
			r.Orphans++
		}
	}
	rows.Close()
	for k := range intact {
		if !seen[k] {
			r.Missing++
		}
	}
	r.OK = r.Integrity == "" && r.Missing == 0
	return r, nil
}
