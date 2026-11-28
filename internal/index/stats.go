package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// StatsScope narrows the statistics (zero values = everything).
type StatsScope struct {
	Year     int
	FolderID int64
	Self     string // the account's own address, left out of top recipients
}

// Bucket is one period of the timeline.
type Bucket struct {
	Key   string `json:"key"` // "2019" or "2019-03"
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes"`
}

// Party is a sender or recipient with its volume.
type Party struct {
	Addr  string `json:"addr"`
	Name  string `json:"name,omitempty"`
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes"`
}

// FolderStat is a folder's volume within the scope.
type FolderStat struct {
	ID    int64 `json:"id"`
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes"`
}

// TypeStat is an attachment type's volume.
type TypeStat struct {
	Type  string `json:"type"` // file extension, e.g. "pdf"
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes"`
}

// Stats are the figures of the statistics tab.
type Stats struct {
	Total           int64        `json:"total"`
	Bytes           int64        `json:"bytes"`
	WithAttachments int64        `json:"withAttachments"`
	AttachmentFiles int64        `json:"attachmentFiles"`
	AttachmentBytes int64        `json:"attachmentBytes"`
	Senders         int64        `json:"senders"`
	First           *time.Time   `json:"first,omitempty"`
	Last            *time.Time   `json:"last,omitempty"`
	Years           []Bucket     `json:"years"`
	Months          []Bucket     `json:"months"`
	TopSenders      []Party      `json:"topSenders"`
	TopRecipients   []Party      `json:"topRecipients"`
	Folders         []FolderStat `json:"folders"`
	Heatmap         [7][24]int64 `json:"heatmap"` // [weekday Monday=0][hour], local time
	AttachmentTypes []TypeStat   `json:"attachmentTypes"`
	Largest         []Hit        `json:"largest"`
	YearsAvailable  []int        `json:"yearsAvailable"` // for the scope selector (ignores the scope)
	TookMs          int64        `json:"tookMs"`
}

// Stats computes all statistics for a scope. The queries run in parallel.
// Periods, weekdays and hours are in local time (daylight saving included).
func (ix *Index) Stats(ctx context.Context, sc StatsScope) (Stats, error) {
	start := time.Now()
	var conds []string
	var args []any
	if sc.Year > 0 {
		from := time.Date(sc.Year, 1, 1, 0, 0, 0, 0, time.Local).Unix()
		to := time.Date(sc.Year+1, 1, 1, 0, 0, 0, 0, time.Local).Unix()
		conds = append(conds, "d.date >= ? AND d.date < ?")
		args = append(args, from, to)
	}
	if sc.FolderID > 0 {
		conds = append(conds, "d.id IN (SELECT doc_id FROM locations WHERE folder_id = ?)")
		args = append(args, sc.FolderID)
	}
	where := "1"
	if len(conds) > 0 {
		where = strings.Join(conds, " AND ")
	}
	// docIn restricts a joined table to the scope; unscoped it doesn't touch
	// docs at all (args is empty then).
	docIn := func(col string) string {
		if len(conds) == 0 {
			return "1"
		}
		return col + " IN (SELECT d.id FROM docs d WHERE " + where + ")"
	}

	var (
		st   Stats
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs []error
	)
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}

	// One pass over the scope for the totals, the timeline and the heatmap.
	// Bucketing in Go uses the real local time of each date (daylight saving
	// included) and is faster than several strftime() scans.
	run(func() error {
		rows, err := ix.db.QueryContext(ctx, `SELECT d.date, d.size, d.attachments > 0 FROM docs d WHERE `+where, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		years := map[int]*Bucket{}
		months := map[int]*Bucket{}
		var first, last int64
		for rows.Next() {
			var date, size int64
			var att bool
			if err := rows.Scan(&date, &size, &att); err != nil {
				return err
			}
			st.Total++
			st.Bytes += size
			if att {
				st.WithAttachments++
			}
			if date <= 0 {
				continue
			}
			if first == 0 || date < first {
				first = date
			}
			if date > last {
				last = date
			}
			t := time.Unix(date, 0).In(time.Local)
			y, m := t.Year(), int(t.Month())
			add(years, y, func() string { return fmt.Sprint(y) }, size)
			add(months, y*12+m-1, func() string { return fmt.Sprintf("%04d-%02d", y, m) }, size)
			st.Heatmap[(int(t.Weekday())+6)%7][t.Hour()]++ // Monday-first
		}
		if first > 0 {
			f, l := time.Unix(first, 0), time.Unix(last, 0)
			st.First, st.Last = &f, &l
		}
		st.Years = fillGaps(sorted(years), false)
		st.Months = fillGaps(sorted(months), true)
		return rows.Err()
	})

	// The account's own address would top both lists (all sent and all
	// received mail) and says nothing; it is left out.
	self := strings.ToLower(strings.TrimSpace(sc.Self))
	run(ix.topParties(ctx, "1", self, docIn("da.doc_id"), where, args, &st.TopSenders, &st.Senders))
	run(ix.topParties(ctx, "2,3,4", self, docIn("da.doc_id"), where, args, &st.TopRecipients, nil))

	run(func() error {
		rows, err := ix.db.QueryContext(ctx, `SELECT l.folder_id, COUNT(*), SUM(d.size) FROM locations l JOIN docs d ON d.id = l.doc_id
			WHERE `+where+` GROUP BY l.folder_id ORDER BY 2 DESC`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out := []FolderStat{}
		for rows.Next() {
			var f FolderStat
			if err := rows.Scan(&f.ID, &f.Count, &f.Bytes); err != nil {
				return err
			}
			out = append(out, f)
		}
		st.Folders = out
		return rows.Err()
	})

	run(func() error {
		rows, err := ix.db.QueryContext(ctx, `SELECT a.filename, a.mime, a.size FROM attachments a WHERE `+docIn("a.doc_id"), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		byType := map[string]*TypeStat{}
		var files, bytes int64
		for rows.Next() {
			var name, mime string
			var size int64
			if err := rows.Scan(&name, &mime, &size); err != nil {
				return err
			}
			t := attachmentType(name, mime)
			ts := byType[t]
			if ts == nil {
				ts = &TypeStat{Type: t}
				byType[t] = ts
			}
			ts.Count++
			ts.Bytes += size
			files++
			bytes += size
		}
		list := make([]TypeStat, 0, len(byType))
		for _, ts := range byType {
			list = append(list, *ts)
		}
		sort.Slice(list, func(a, b int) bool {
			if list[a].Count != list[b].Count {
				return list[a].Count > list[b].Count
			}
			return list[a].Type < list[b].Type
		})
		if len(list) > 10 { // fold the tail into "other" – never more slots than readable
			other := TypeStat{Type: ""}
			for _, ts := range list[9:] {
				other.Count += ts.Count
				other.Bytes += ts.Bytes
			}
			list = append(list[:9], other)
		}
		st.AttachmentTypes, st.AttachmentFiles, st.AttachmentBytes = list, files, bytes
		return rows.Err()
	})

	run(func() error {
		rows, err := ix.db.QueryContext(ctx, `SELECT d.id, d.date, d.from_addr, d.from_name, d.to_summary, d.subject, d.snippet, d.size, d.attachments
			FROM docs d WHERE `+where+` ORDER BY d.size DESC LIMIT 10`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out := []Hit{}
		for rows.Next() {
			var h Hit
			var date int64
			if err := rows.Scan(&h.ID, &date, &h.FromAddr, &h.FromName, &h.To, &h.Subject, &h.Snippet, &h.Size, &h.Attachments); err != nil {
				return err
			}
			h.Date = time.Unix(date, 0).UTC()
			out = append(out, h)
		}
		st.Largest = out
		return rows.Err()
	})

	run(func() error {
		var lo, hi *int64
		err := ix.db.QueryRowContext(ctx, `SELECT MIN(date), MAX(date) FROM docs WHERE date > 0`).Scan(&lo, &hi)
		st.YearsAvailable = []int{}
		if err == nil && lo != nil && hi != nil {
			for y := time.Unix(*hi, 0).Year(); y >= time.Unix(*lo, 0).Year(); y-- {
				st.YearsAvailable = append(st.YearsAvailable, y)
			}
		}
		return err
	})

	wg.Wait()
	if len(errs) > 0 {
		return st, fmt.Errorf("stats: %w", errs[0])
	}
	st.TookMs = time.Since(start).Milliseconds()
	return st, nil
}

func add(m map[int]*Bucket, k int, key func() string, size int64) {
	b := m[k]
	if b == nil {
		b = &Bucket{Key: key()}
		m[k] = b
	}
	b.Count++
	b.Bytes += size
}

func sorted(m map[int]*Bucket) []Bucket {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	out := make([]Bucket, 0, len(keys))
	for _, k := range keys {
		out = append(out, *m[k])
	}
	return out
}

// topParties finds the 10 addresses with the most e-mails in the given
// roles (each e-mail counted once, even with the address in To and Cc) and,
// if distinct is set, the number of different addresses.
func (ix *Index) topParties(ctx context.Context, roles, exclude, docIn, where string, args []any, dst *[]Party, distinct *int64) func() error {
	return func() error {
		var skip int64 = -1
		if exclude != "" {
			if err := ix.db.QueryRowContext(ctx, `SELECT id FROM addresses WHERE addr = ?`, exclude).Scan(&skip); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		var scopeArgs []any
		if docIn != "1" {
			scopeArgs = args
		}
		rows, err := ix.db.QueryContext(ctx, `SELECT da.addr_id, COUNT(DISTINCT da.doc_id) FROM doc_addresses da
			WHERE da.role IN (`+roles+`) AND `+docIn+` GROUP BY da.addr_id`, scopeArgs...)
		if err != nil {
			return err
		}
		type top struct{ id, n int64 }
		var best []top
		var groups int64
		for rows.Next() {
			var t top
			if err := rows.Scan(&t.id, &t.n); err != nil {
				rows.Close()
				return err
			}
			groups++
			if t.id == skip {
				continue
			}
			// Keep the 10 largest, ties by id (stable across calls).
			i := sort.Search(len(best), func(i int) bool {
				return best[i].n < t.n || (best[i].n == t.n && best[i].id > t.id)
			})
			if i < 10 {
				best = append(best, top{})
				copy(best[i+1:], best[i:])
				best[i] = t
				if len(best) > 10 {
					best = best[:10]
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if distinct != nil {
			*distinct = groups
		}
		out := make([]Party, 0, len(best))
		for _, t := range best {
			p := Party{Count: t.n}
			err := ix.db.QueryRowContext(ctx, `SELECT a.addr, a.name,
				(SELECT COALESCE(SUM(d.size), 0) FROM docs d WHERE d.id IN
					(SELECT doc_id FROM doc_addresses WHERE addr_id = a.id AND role IN (`+roles+`)) AND `+where+`)
				FROM addresses a WHERE a.id = ?`, append(append([]any{}, args...), t.id)...).Scan(&p.Addr, &p.Name, &p.Bytes)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		*dst = out
		return nil
	}
}

// attachmentType is the lower-case file extension, or the MIME subtype.
func attachmentType(name, mime string) string {
	if ext := strings.TrimPrefix(strings.ToLower(path.Ext(strings.TrimSpace(name))), "."); ext != "" && len(ext) <= 6 {
		switch ext {
		case "jpeg":
			return "jpg"
		case "tif":
			return "tiff"
		}
		return ext
	}
	if _, sub, ok := strings.Cut(strings.ToLower(mime), "/"); ok && sub != "" && sub != "octet-stream" {
		return sub
	}
	return "?"
}

// fillGaps inserts empty periods so the timeline has no holes (a missing
// month must read as zero, not be skipped).
func fillGaps(in []Bucket, monthly bool) []Bucket {
	if len(in) < 2 {
		return in
	}
	have := map[string]Bucket{}
	for _, b := range in {
		have[b.Key] = b
	}
	var out []Bucket
	if monthly {
		t, err1 := time.Parse("2006-01", in[0].Key)
		end, err2 := time.Parse("2006-01", in[len(in)-1].Key)
		if err1 != nil || err2 != nil {
			return in
		}
		for ; !t.After(end); t = t.AddDate(0, 1, 0) {
			k := t.Format("2006-01")
			b, ok := have[k]
			if !ok {
				b = Bucket{Key: k}
			}
			out = append(out, b)
		}
		return out
	}
	var y0, y1 int
	fmt.Sscan(in[0].Key, &y0)
	fmt.Sscan(in[len(in)-1].Key, &y1)
	if y0 == 0 || y1 < y0 {
		return in
	}
	for y := y0; y <= y1; y++ {
		k := fmt.Sprint(y)
		b, ok := have[k]
		if !ok {
			b = Bucket{Key: k}
		}
		out = append(out, b)
	}
	return out
}
