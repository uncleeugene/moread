// Package search keeps moread's full-text index of the message base and
// answers searches across all areas.
//
// The index is moread's own file (message base spec, Section 9): the
// shared messages_fts table of the spec belongs to the tosser, which
// readers must not write. It holds the decoded subject, names and body of
// every message, and follows the base: new messages are added, unsent ones
// are indexed again when they change, and removed ones are dropped.
package search

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	_ "github.com/glebarez/go-sqlite" // the "sqlite" driver

	"github.com/uncleeugene/moread/store"
	"github.com/uncleeugene/motoss/msgtext"
)

// version changes when what is indexed changes; an index of another
// version is built again.
const version = "1"

const schema = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS local (id INTEGER PRIMARY KEY);
CREATE VIRTUAL TABLE IF NOT EXISTS msg USING fts5(
    subject, from_name, to_name, body, area_id UNINDEXED,
    tokenize = 'unicode61 remove_diacritics 2'
);
`

// Decoder turns message bytes into text: the message's charset, else the
// area's, else the configured one.
type Decoder func(b []byte, msgCharset, areaCharset string) string

// Index is the search index.
type Index struct {
	db  *sql.DB
	st  *store.Store
	dec Decoder

	mu        sync.Mutex  // one sync at a time
	ready     atomic.Bool // the first build is done
	lastSweep time.Time
}

// Open opens (creating if needed) the index at path. charset is the
// configured fallback charset: an index built with another one is built
// again, since it decoded messages differently.
func Open(path string, st *store.Store, dec Decoder, charset string) (*Index, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	u := url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; searches wait their turn briefly
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("search index %s: %w", path, err)
	}
	x := &Index{db: db, st: st, dec: dec}
	want := version + " " + strings.ToUpper(charset)
	if have := x.meta("version"); have != want {
		if have != "" {
			log.Printf("search index: rebuilding (%q, was %q)", want, have)
		}
		for _, stmt := range []string{`DELETE FROM msg`, `DELETE FROM local`, `DELETE FROM meta`} {
			if _, err := db.Exec(stmt); err != nil {
				db.Close()
				return nil, err
			}
		}
		x.setMeta("version", want)
	}
	return x, nil
}

// Close closes the index.
func (x *Index) Close() error { return x.db.Close() }

func (x *Index) meta(key string) string {
	var v string
	x.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	return v
}

func (x *Index) setMeta(key, value string) error {
	_, err := x.db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// Ready reports whether the first build has finished.
func (x *Index) Ready() bool { return x.ready.Load() }

// Run keeps the index up to date until stop is closed.
func (x *Index) Run(stop <-chan struct{}) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if err := x.Sync(); err != nil {
			log.Printf("search index: %v", err)
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// Sync brings the index up to date with the base.
func (x *Index) Sync() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	start := time.Now()
	n, err := x.addNew()
	if err != nil {
		return err
	}
	if err := x.refreshLocal(); err != nil {
		return err
	}
	// Removed messages (deleted, purged) are swept now and then: it reads
	// every id.
	if time.Since(x.lastSweep) > time.Hour {
		if err := x.sweep(); err != nil {
			return err
		}
		x.lastSweep = time.Now()
	}
	if !x.ready.Load() && n > 0 {
		log.Printf("search index: %d messages indexed in %s", n, time.Since(start).Round(time.Millisecond))
	}
	x.ready.Store(true)
	return nil
}

// addNew indexes the messages that arrived since the last sync.
func (x *Index) addNew() (int, error) {
	last, _ := strconv.ParseInt(x.meta("last_id"), 10, 64)
	total := 0
	for {
		rows, err := x.st.RowsAfter(last, 500)
		if err != nil {
			return total, err
		}
		if len(rows) == 0 {
			return total, nil
		}
		tx, err := x.db.Begin()
		if err != nil {
			return total, err
		}
		for _, r := range rows {
			if err := x.put(tx, r); err != nil {
				tx.Rollback()
				return total, err
			}
			last = r.ID
		}
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('last_id', ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, strconv.FormatInt(last, 10)); err != nil {
			tx.Rollback()
			return total, err
		}
		if err := tx.Commit(); err != nil {
			return total, err
		}
		total += len(rows)
	}
}

// refreshLocal indexes unsent messages again: they can still be edited or
// deleted. Messages that were unsent at the last sync are looked at too,
// so the last edit before export is not missed.
func (x *Index) refreshLocal() error {
	now, err := x.st.LocalIDs()
	if err != nil {
		return err
	}
	seen := map[int64]bool{}
	ids := append([]int64(nil), now...)
	for _, id := range now {
		seen[id] = true
	}
	rows, err := x.db.Query(`SELECT id FROM local`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if len(ids) == 0 {
		return nil
	}
	current, err := x.st.RowsByID(ids)
	if err != nil {
		return err
	}
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`DELETE FROM msg WHERE rowid = ?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM local`); err != nil {
		return err
	}
	for _, r := range current {
		if err := x.put(tx, r); err != nil {
			return err
		}
		if r.Local {
			if _, err := tx.Exec(`INSERT INTO local (id) VALUES (?)`, r.ID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// sweep drops messages that are no longer in the base.
func (x *Index) sweep() error {
	ids, err := x.st.AllIDs()
	if err != nil {
		return err
	}
	exists := make(map[int64]bool, len(ids))
	for _, id := range ids {
		exists[id] = true
	}
	rows, err := x.db.Query(`SELECT rowid FROM msg`)
	if err != nil {
		return err
	}
	var gone []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		if !exists[id] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	if len(gone) == 0 {
		return nil
	}
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range gone {
		if _, err := tx.Exec(`DELETE FROM msg WHERE rowid = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Forget takes deleted messages out of the index at once, rather than at
// the next sweep.
func (x *Index) Forget(ids []int64) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`DELETE FROM msg WHERE rowid = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (x *Index) put(tx *sql.Tx, r store.IndexRow) error {
	dec := func(b []byte) string { return x.dec(b, r.Charset, r.AreaCharset) }
	var body strings.Builder
	for _, l := range msgtext.Parse(r.Text).Lines {
		if l.Kind != msgtext.Body && l.Kind != msgtext.Origin {
			continue
		}
		b := l.Raw
		if len(b) > 0 && b[0] == '\n' {
			b = b[1:]
		}
		body.WriteString(dec(b))
		body.WriteByte('\n')
	}
	_, err := tx.Exec(`INSERT INTO msg (rowid, subject, from_name, to_name, body, area_id) VALUES (?, ?, ?, ?, ?, ?)`,
		r.ID, Normalize(dec(r.Subject)), Normalize(dec(r.From)), Normalize(dec(r.To)), Normalize(body.String()), r.AreaID)
	return err
}

// Hit is a message found.
type Hit struct {
	ID      int64
	Snippet string
}

// ErrEmpty is returned for a query with nothing to look for.
var ErrEmpty = errors.New("nothing to search for")

// Search finds messages matching q, newest first. areaID 0 searches every
// area.
func (x *Index) Search(q string, areaID int64, limit int) ([]Hit, error) {
	expr, _ := Parse(q)
	if expr == "" {
		return nil, ErrEmpty
	}
	query := `SELECT rowid, snippet(msg, 3, '', '', '…', 16) FROM msg WHERE msg MATCH ?`
	args := []any{expr}
	if areaID != 0 {
		query += ` AND area_id = ?`
		args = append(args, areaID)
	}
	query += ` ORDER BY rowid DESC LIMIT ?`
	args = append(args, limit)
	rows, err := x.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ID, &h.Snippet); err != nil {
			return nil, err
		}
		h.Snippet = strings.Join(strings.Fields(h.Snippet), " ")
		out = append(out, h)
	}
	return out, rows.Err()
}

// columns are the field prefixes a query may use.
var columns = map[string]string{
	"from": "from_name", "to": "to_name", "subj": "subject", "subject": "subject", "body": "body",
}

// Parse turns what the user typed into an FTS5 query, and returns the
// words to highlight. Words match as prefixes and all must match;
// "quoted words" match as a phrase; from:, to:, subj: and body: limit a
// word or phrase to that field.
func Parse(q string) (expr string, words []string) {
	var parts []string
	rest := strings.TrimSpace(q)
	for rest != "" {
		col := ""
		if i := strings.IndexByte(rest, ':'); i > 0 && !strings.ContainsAny(rest[:i], " \t\"") {
			if c, ok := columns[strings.ToLower(rest[:i])]; ok {
				col, rest = c, rest[i+1:]
			}
		}
		var term string
		phrase := false
		if strings.HasPrefix(rest, `"`) {
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				term, rest = rest[1:], ""
			} else {
				term, rest = rest[1:end+1], rest[end+2:]
			}
			phrase = true
		} else {
			end := strings.IndexAny(rest, " \t")
			if end < 0 {
				term, rest = rest, ""
			} else {
				term, rest = rest[:end], rest[end:]
			}
		}
		rest = strings.TrimSpace(rest)
		// Keep only what the tokenizer would index: letters and digits.
		toks := strings.FieldsFunc(strings.ToLower(Normalize(term)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
		if len(toks) == 0 {
			continue
		}
		words = append(words, toks...)
		p := `"` + strings.Join(toks, " ") + `"`
		if !phrase {
			p += "*"
		}
		if col != "" {
			p = col + " : " + p
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " AND "), words
}

// Normalize prepares text for the index: in words that contain Cyrillic
// letters, the Latin look-alikes H and p, which Russian editors write for
// Н and р, become Cyrillic (spec Section 5.6), so that a word is found
// however it was typed.
func Normalize(s string) string {
	if !strings.ContainsAny(s, "Hp") {
		return s
	}
	r := []rune(s)
	start := -1
	flush := func(end int) {
		cyr := false
		for _, c := range r[start:end] {
			if unicode.Is(unicode.Cyrillic, c) {
				cyr = true
				break
			}
		}
		if cyr {
			for i := start; i < end; i++ {
				switch r[i] {
				case 'H':
					r[i] = 'Н'
				case 'p':
					r[i] = 'р'
				}
			}
		}
	}
	for i, c := range r {
		if unicode.IsLetter(c) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			flush(i)
			start = -1
		}
	}
	if start >= 0 {
		flush(len(r))
	}
	return string(r)
}
