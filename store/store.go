// Package store is moread's access to the motoss message base and
// nodelist index.
//
// Reads use plain SQL from the message base spec (Section 7) on a
// read-only connection, so that a whole area list with the reader's flags
// comes in one query. Writes go through motoss's sqlitebase, which keeps
// threads linked and transactions short.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	_ "github.com/glebarez/go-sqlite" // the "sqlite" driver

	"github.com/uncleeugene/motoss/ftn"
	"github.com/uncleeugene/motoss/msgbase"
	"github.com/uncleeugene/motoss/msgbase/sqlitebase"
	"github.com/uncleeugene/motoss/nodelist"
)

// Store is an open message base, and nodelist index if there is one.
type Store struct {
	base   *sqlitebase.Base
	db     *sql.DB
	nl     *nodelist.Index
	reader string

	mu         sync.Mutex
	lastSerial uint32
}

// Open opens the message base at path (which motoss must have created)
// and, if nlPath names an existing file, the nodelist index.
func Open(path, nlPath, reader string) (*Store, error) {
	base, err := sqlitebase.Open(path, sqlitebase.Options{})
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "query_only(1)")
	u := url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		base.Close()
		return nil, err
	}
	s := &Store{base: base, db: db, reader: reader}
	if nlPath != "" {
		if _, err := os.Stat(nlPath); err == nil {
			if s.nl, err = nodelist.OpenIndex(nlPath); err != nil {
				s.Close()
				return nil, err
			}
		}
	}
	return s, nil
}

// Close closes everything.
func (s *Store) Close() error {
	if s.nl != nil {
		s.nl.Close()
	}
	s.db.Close()
	return s.base.Close()
}

// HasNodelist reports whether a nodelist index is open.
func (s *Store) HasNodelist() bool { return s.nl != nil }

// SystemAddress is the address recorded when the base was created.
func (s *Store) SystemAddress() string {
	v, _ := s.base.Meta("system_address")
	return v
}

// AreaInfo is an area with its counts for the reader.
type AreaInfo struct {
	msgbase.Area
	Count, Unread int
	LastID        int64
}

// Areas returns every area with its message and unread counts.
func (s *Store) Areas() ([]AreaInfo, error) {
	rows, err := s.db.Query(`
		SELECT a.id, a.tag, a.kind, coalesce(a.description, ''), coalesce(a.default_charset, ''),
		       coalesce(a.aka, ''), coalesce(a.grp, ''), a.read_only,
		       (SELECT count(*) FROM messages m WHERE m.area_id = a.id),
		       (SELECT count(*) FROM messages m
		          LEFT JOIN message_flags f ON f.message_id = m.id AND f.reader = ?1
		         WHERE m.area_id = a.id AND coalesce(f.flags, 0) & 1 = 0),
		       coalesce((SELECT last_id FROM lastread WHERE reader = ?1 AND area_id = a.id), 0)
		FROM areas a ORDER BY a.tag COLLATE NOCASE`, s.reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AreaInfo
	for rows.Next() {
		var a AreaInfo
		var kind string
		var ro int
		if err := rows.Scan(&a.ID, &a.Tag, &kind, &a.Description, &a.DefaultCharset,
			&a.AKA, &a.Group, &ro, &a.Count, &a.Unread, &a.LastID); err != nil {
			return nil, err
		}
		a.Kind, a.ReadOnly = msgbase.AreaKind(kind), ro != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

// Area returns one area.
func (s *Store) Area(id int64) (*AreaInfo, error) {
	areas, err := s.Areas()
	if err != nil {
		return nil, err
	}
	for i := range areas {
		if areas[i].ID == id {
			return &areas[i], nil
		}
	}
	return nil, msgbase.ErrNotFound
}

// Row is a message in an area list.
type Row struct {
	ID                int64
	From, To, Subject []byte
	OrigAddr          string
	WrittenAt         time.Time
	TZOffset          *int // minutes east of UTC, if known
	Charset           string
	Attr              uint16
	Flags             uint32
	ReplyToID         int64
	State             msgbase.State
}

// List returns every message of an area in order, with the reader's
// flags.
func (s *Store) List(areaID int64) ([]Row, error) {
	rows, err := s.db.Query(`
		SELECT m.id, m.from_name, m.to_name, m.subject, coalesce(m.orig_addr, ''),
		       coalesce(m.written_at, 0), m.tz_offset, coalesce(m.charset, ''), m.attr,
		       coalesce(f.flags, 0), coalesce(m.reply_to_id, 0), m.state
		FROM messages m
		LEFT JOIN message_flags f ON f.message_id = m.id AND f.reader = ?
		WHERE m.area_id = ? ORDER BY m.id`, s.reader, areaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var written int64
		var state string
		var tz sql.NullInt64
		if err := rows.Scan(&r.ID, &r.From, &r.To, &r.Subject, &r.OrigAddr, &written, &tz,
			&r.Charset, &r.Attr, &r.Flags, &r.ReplyToID, &state); err != nil {
			return nil, err
		}
		if written != 0 {
			r.WrittenAt = time.Unix(written, 0).UTC()
		}
		r.State = msgbase.State(state)
		if tz.Valid {
			n := int(tz.Int64)
			r.TZOffset = &n
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Get returns a message.
func (s *Store) Get(id int64) (*msgbase.Message, error) { return s.base.Get(id) }

// Flags returns the reader's flags of a message.
func (s *Store) Flags(id int64) (uint32, error) { return s.base.Flags(s.reader, id) }

// Replies returns the IDs of the replies to a message.
func (s *Store) Replies(id int64) ([]int64, error) { return s.base.Replies(id) }

// MarkRead sets the read flag and moves the area's last-read position to
// the message.
func (s *Store) MarkRead(m *msgbase.Message) error {
	return s.base.Update(func(b msgbase.Base) error {
		if err := b.SetFlags(s.reader, m.ID, msgbase.FlagRead, 0); err != nil {
			return err
		}
		return b.SetLastRead(s.reader, m.AreaID, m.ID)
	})
}

// SetFlags sets and clears flag bits of a message.
func (s *Store) SetFlags(id int64, set, clear uint32) error {
	return s.base.SetFlags(s.reader, id, set, clear)
}

// SetAttr changes a message's FTS-0001 attributes.
func (s *Store) SetAttr(id int64, attr uint16) error { return s.base.SetAttr(id, attr) }

// MarkAreaRead marks every message of an area read.
func (s *Store) MarkAreaRead(areaID int64) error { return s.base.MarkAreaRead(s.reader, areaID) }

// Add stores a new local message.
func (s *Store) Add(m *msgbase.Message) error { return s.base.Add(m) }

// UpdateLocal changes a message that has not been exported yet.
func (s *Store) UpdateLocal(m *msgbase.Message) error { return s.base.UpdateLocal(m) }

// Delete deletes messages, whatever their state: unsent ones of yours,
// and received ones (a flood, say). The tosser's duplicate check does not
// rely on the messages table, so deleted echomail does not come back
// (spec, Section 8.4). Ids that are already gone are skipped. It returns
// how many it deleted.
func (s *Store) Delete(ids []int64) (int, error) {
	n := 0
	for _, id := range ids {
		switch err := s.base.Delete(id); {
		case err == nil:
			n++
		case errors.Is(err, msgbase.ErrNotFound):
		default:
			return n, err
		}
	}
	return n, nil
}

// NewMsgID returns a MSGID for a message from addr that no message in the
// base has. The serial number follows the clock but never repeats one
// handed out before, and skips any that motoss or another editor used.
func (s *Store) NewMsgID(addr string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := uint32(time.Now().Unix())
	if n <= s.lastSerial {
		n = s.lastSerial + 1
	}
	for range 1000 {
		id := fmt.Sprintf("%s %08x", addr, n)
		var exists int
		err := s.db.QueryRow(`SELECT count(*) FROM messages WHERE msgid = ?`, id).Scan(&exists)
		if err != nil {
			return "", err
		}
		if exists == 0 {
			s.lastSerial = n
			return id, nil
		}
		n++
	}
	return "", errors.New("store: no free MSGID")
}

// Node is a nodelist entry, as the address book shows it.
type Node struct {
	Address  string `json:"address"`
	Sysop    string `json:"sysop"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Status   string `json:"status,omitempty"`
}

// FindNodes looks up q in the nodelist: an address if it parses as one,
// otherwise a part of a sysop's name.
func (s *Store) FindNodes(q string, limit int) ([]Node, error) {
	if s.nl == nil {
		return nil, nil
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	var entries []nodelist.Entry
	if a, err := ftn.ParseAddr(q); err == nil {
		e, err := s.nl.Lookup(a)
		if err != nil {
			return nil, err
		}
		if e != nil {
			entries = append(entries, *e)
		}
	} else {
		var err error
		if entries, err = s.nl.FindSysop(q, limit); err != nil {
			return nil, err
		}
	}
	out := make([]Node, 0, len(entries))
	for _, e := range entries {
		out = append(out, Node{Address: e.Addr.String(), Sysop: e.Sysop, Name: e.Name, Location: e.Location, Status: e.Status})
	}
	return out, nil
}

// IndexRow is a message as the search index needs it.
type IndexRow struct {
	ID, AreaID           int64
	From, To, Subject    []byte
	Text                 []byte
	Charset, AreaCharset string
	Local                bool
}

const indexColumns = `m.id, m.area_id, m.from_name, m.to_name, m.subject, m.text,
	coalesce(m.charset, ''), coalesce(a.default_charset, ''), m.state = 'local'`

func scanIndexRows(rows *sql.Rows) ([]IndexRow, error) {
	defer rows.Close()
	var out []IndexRow
	for rows.Next() {
		var r IndexRow
		if err := rows.Scan(&r.ID, &r.AreaID, &r.From, &r.To, &r.Subject, &r.Text, &r.Charset, &r.AreaCharset, &r.Local); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RowsAfter returns up to limit messages with an id above after, in order.
func (s *Store) RowsAfter(after int64, limit int) ([]IndexRow, error) {
	rows, err := s.db.Query(`SELECT `+indexColumns+` FROM messages m JOIN areas a ON a.id = m.area_id
		WHERE m.id > ? ORDER BY m.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	return scanIndexRows(rows)
}

// RowsByID returns the messages with these ids that still exist.
func (s *Store) RowsByID(ids []int64) ([]IndexRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT `+indexColumns+` FROM messages m JOIN areas a ON a.id = m.area_id
		WHERE m.id IN (`+placeholders(len(ids))+`)`, int64Args(ids)...)
	if err != nil {
		return nil, err
	}
	return scanIndexRows(rows)
}

// LocalIDs returns the ids of the messages waiting for export.
func (s *Store) LocalIDs() ([]int64, error) {
	return s.ids(`SELECT id FROM messages WHERE state = 'local'`)
}

// AllIDs returns the id of every message.
func (s *Store) AllIDs() ([]int64, error) { return s.ids(`SELECT id FROM messages`) }

func (s *Store) ids(query string, args ...any) ([]int64, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// FoundRow is a search result as the list shows it.
type FoundRow struct {
	Row
	AreaID      int64
	AreaTag     string
	AreaCharset string
}

// Found returns the list rows of these messages, in the order of ids,
// leaving out any that no longer exist.
func (s *Store) Found(ids []int64) ([]FoundRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := append([]any{s.reader}, int64Args(ids)...)
	rows, err := s.db.Query(`
		SELECT m.id, m.from_name, m.to_name, m.subject, coalesce(m.orig_addr, ''),
		       coalesce(m.written_at, 0), m.tz_offset, coalesce(m.charset, ''), m.attr,
		       coalesce(f.flags, 0), coalesce(m.reply_to_id, 0), m.state,
		       a.id, a.tag, coalesce(a.default_charset, '')
		FROM messages m
		JOIN areas a ON a.id = m.area_id
		LEFT JOIN message_flags f ON f.message_id = m.id AND f.reader = ?
		WHERE m.id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[int64]FoundRow{}
	for rows.Next() {
		var r FoundRow
		var written int64
		var tz sql.NullInt64
		var state string
		if err := rows.Scan(&r.ID, &r.From, &r.To, &r.Subject, &r.OrigAddr, &written, &tz,
			&r.Charset, &r.Attr, &r.Flags, &r.ReplyToID, &state, &r.AreaID, &r.AreaTag, &r.AreaCharset); err != nil {
			return nil, err
		}
		if written != 0 {
			r.WrittenAt = time.Unix(written, 0).UTC()
		}
		if tz.Valid {
			n := int(tz.Int64)
			r.TZOffset = &n
		}
		r.State = msgbase.State(state)
		byID[r.ID] = r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]FoundRow, 0, len(byID))
	for _, id := range ids {
		if r, ok := byID[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func int64Args(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// Watcher notices when the message base changes, from any program. It
// keeps one connection open: SQLite's data_version counts the commits of
// other connections as that one connection sees them.
type Watcher struct {
	conn    *sql.Conn
	version int64
}

// NewWatcher opens a watcher. Close it when done.
func (s *Store) NewWatcher(ctx context.Context) (*Watcher, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	w := &Watcher{conn: conn}
	if _, err := w.Changed(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return w, nil
}

// Changed reports whether anything was committed to the base since the
// last call.
func (w *Watcher) Changed(ctx context.Context) (bool, error) {
	var v int64
	if err := w.conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&v); err != nil {
		return false, err
	}
	changed := v != w.version
	w.version = v
	return changed, nil
}

// Close closes the watcher's connection.
func (w *Watcher) Close() error { return w.conn.Close() }

// NewestReceived is the id of the newest message that came from the
// network (0 if none): it grows when the tosser stores new mail, and not
// when you write or read.
func (s *Store) NewestReceived() (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM messages WHERE state = 'received' ORDER BY id DESC LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// SharedFTS reports whether the base has the tosser's complete full-text
// index (message base spec, Section 5.6).
func (s *Store) SharedFTS() bool {
	var v string
	s.db.QueryRow(`SELECT value FROM meta WHERE key = 'fts'`).Scan(&v)
	return v == "1"
}

// SearchShared runs an FTS5 query on the tosser's index, newest first,
// joined with messages: rows the index keeps for messages deleted by other
// programs drop out there. areaID 0 searches every area.
func (s *Store) SearchShared(expr string, areaID int64, limit int) ([]int64, error) {
	q := `SELECT m.id FROM messages_fts JOIN messages m ON m.id = messages_fts.rowid
		WHERE messages_fts MATCH ?`
	args := []any{expr}
	if areaID != 0 {
		q += ` AND m.area_id = ?`
		args = append(args, areaID)
	}
	q += ` ORDER BY m.id DESC LIMIT ?`
	args = append(args, limit)
	return s.ids(q, args...)
}
