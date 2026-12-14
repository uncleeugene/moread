package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/uncleeugene/ftnkit/charset"
	"github.com/uncleeugene/ftnkit/compose"
	"github.com/uncleeugene/moread/search"
	"github.com/uncleeugene/moread/store"
	"github.com/uncleeugene/motoss/ftn"
	"github.com/uncleeugene/motoss/msgbase"
	"github.com/uncleeugene/motoss/msgtext"
)

// ---- helpers --------------------------------------------------------------

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, msgbase.ErrNotFound) {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	if errors.Is(err, msgbase.ErrNotLocal) {
		httpError(w, http.StatusConflict, "the message has been sent already")
		return
	}
	log.Printf("error: %v", err)
	httpError(w, http.StatusInternalServerError, err.Error())
}

// mainAddr is your main address: the configured one, or the base's.
func (s *Server) mainAddr() ftn.Addr {
	if s.cfg.MainAddr.Zone != 0 {
		return s.cfg.MainAddr
	}
	a, _ := ftn.ParseAddr(s.st.SystemAddress())
	return a
}

// addresses are your main address and the AKAs of the areas, main first.
func (s *Server) addresses(areas []store.AreaInfo) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(a string) {
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	if m := s.mainAddr(); m.Zone != 0 {
		add(m.String())
	}
	for _, a := range areas {
		add(a.AKA)
	}
	return out
}

func (s *Server) areaAddr(a *store.AreaInfo) ftn.Addr {
	if a.AKA != "" {
		if addr, err := ftn.ParseAddr(a.AKA); err == nil {
			return addr
		}
	}
	return s.mainAddr()
}

// decoder returns the function that decodes a message's bytes: its own
// charset, else the area's, else the configured one.
func (s *Server) decoder(msgCharset string, area *store.AreaInfo) func([]byte) string {
	name := msgCharset
	if name == "" && area != nil {
		name = area.DefaultCharset
	}
	return func(b []byte) string { return charset.Decode(b, name, s.cfg.Charset) }
}

// charsets are the character sets the reader and the editor offer to
// choose by hand, most used in FidoNet first.
var charsets = []string{"CP866", "CP1251", "KOI8-R", "KOI8-U", "CP437", "CP850", "CP852", "LATIN-1", "LATIN-2", "UTF-8"}

// autoCharset names the character set decoder takes for a message, for
// showing: unknown and unsaid ones as the configured one.
func (s *Server) autoCharset(msgCharset string, area *store.AreaInfo) string {
	name := msgCharset
	if name == "" && area != nil {
		name = area.DefaultCharset
	}
	if name = charset.Resolve(name, s.cfg.Charset); name == "" || !charset.Known(name) {
		name = s.cfg.Charset
	}
	return charset.Ident(name)
}

// viewDecoder is decoder, or with a charset chosen by hand (the request's
// "charset", which must be known) that one instead.
func (s *Server) viewDecoder(r *http.Request, msgCharset string, area *store.AreaInfo) (func([]byte) string, error) {
	if c := strings.TrimSpace(r.URL.Query().Get("charset")); c != "" {
		if !charset.Known(c) {
			return nil, fmt.Errorf("charset %q is not known", c)
		}
		return func(b []byte) string { return charset.Decode(b, c, c) }, nil
	}
	return s.decoder(msgCharset, area), nil
}

// writeCharset is the character set new messages in an area are written
// in: the area's, else the configured one, with IBMPC as the local DOS
// codepage.
func (s *Server) writeCharset(a *store.AreaInfo) string {
	cs := a.DefaultCharset
	if cs == "" {
		cs = s.cfg.Charset
	}
	return charset.Resolve(cs, s.cfg.Charset)
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// ---- who am I ---------------------------------------------------------------

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	areas, err := s.st.Areas()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"name":      s.cfg.Name,
		"reader":    s.cfg.Reader,
		"addresses": s.addresses(areas),
		"origin":    s.cfg.Origin,
		"version":   s.version,
		"nodelist":  s.st.HasNodelist(),
		"scan":      len(s.cfg.ScanCommand) > 0,
		"search":    s.idx != nil && s.idx.Available(),
		"poke":      s.cfg.Flags.Poke != "" || s.mailer != nil,
		"mailer":    s.mailer != nil,
		"toss":      s.tossButtonJSON(),
		"charset":   charset.Ident(s.cfg.Charset),
		"charsets":  charsets,
		// The page offers "Change password" unless it is in moread.yaml.
		"password_in_config": s.cfg.PasswordHash != "",
	})
}

// ---- areas ------------------------------------------------------------------

type areaJSON struct {
	ID          int64  `json:"id"`
	Tag         string `json:"tag"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Group       string `json:"group"`
	AKA         string `json:"aka"`
	Charset     string `json:"charset"`
	WriteCs     string `json:"write_charset"`
	ReadOnly    bool   `json:"read_only"`
	Count       int    `json:"count"`
	Unread      int    `json:"unread"`
	LastID      int64  `json:"last_id"`
}

func (s *Server) toAreaJSON(a store.AreaInfo) areaJSON {
	return areaJSON{ID: a.ID, Tag: a.Tag, Kind: string(a.Kind), Description: a.Description, Group: a.Group,
		AKA: a.AKA, Charset: a.DefaultCharset, WriteCs: charset.Ident(s.writeCharset(&a)),
		ReadOnly: a.ReadOnly, Count: a.Count, Unread: a.Unread, LastID: a.LastID}
}

func (s *Server) handleAreas(w http.ResponseWriter, r *http.Request) {
	areas, err := s.st.Areas()
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]areaJSON, 0, len(areas))
	for _, a := range areas {
		out = append(out, s.toAreaJSON(a))
	}
	writeJSON(w, out)
}

type rowJSON struct {
	ID      int64  `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Date    int64  `json:"date"`
	TZ      *int   `json:"tz,omitempty"`
	Read    bool   `json:"read"`
	Marked  bool   `json:"marked"`
	ReplyTo int64  `json:"reply_to,omitempty"`
	Unsent  bool   `json:"unsent,omitempty"`
	Attr    uint16 `json:"attr"`
}

func (s *Server) handleAreaMessages(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad area id")
		return
	}
	area, err := s.st.Area(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	rows, err := s.st.List(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]rowJSON, 0, len(rows))
	for _, m := range rows {
		dec := s.decoder(m.Charset, area)
		out = append(out, rowJSON{
			ID: m.ID, From: dec(m.From), To: dec(m.To), Subject: dec(m.Subject),
			Date: unix(m.WrittenAt), TZ: m.TZOffset, Read: m.Flags&msgbase.FlagRead != 0, Marked: m.Flags&msgbase.FlagMarked != 0,
			ReplyTo: m.ReplyToID, Unsent: m.State == msgbase.LocalNew, Attr: m.Attr,
		})
	}
	writeJSON(w, map[string]any{"area": s.toAreaJSON(*area), "messages": out})
}

func (s *Server) handleAreaRead(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad area id")
		return
	}
	if err := s.st.MarkAreaRead(id); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---- one message --------------------------------------------------------------

type lineJSON struct {
	Kind  string `json:"k"`
	Text  string `json:"t"`
	Level int    `json:"q,omitempty"`
}

type messageJSON struct {
	ID       int64      `json:"id"`
	AreaID   int64      `json:"area_id"`
	AreaTag  string     `json:"area_tag"`
	AreaKind string     `json:"area_kind"`
	From     string     `json:"from"`
	To       string     `json:"to"`
	Subject  string     `json:"subject"`
	OrigAddr string     `json:"orig_addr"`
	DestAddr string     `json:"dest_addr"`
	Date     int64      `json:"date"`
	TZ       *int       `json:"tz"`
	Arrived  int64      `json:"arrived"`
	Attr     uint16     `json:"attr"`
	State    string     `json:"state"`
	Exported int64      `json:"exported,omitempty"`
	MsgID    string     `json:"msgid"`
	Reply    string     `json:"reply"`
	ReplyTo  int64      `json:"reply_to"`
	Replies  []int64    `json:"replies"`
	Charset  string     `json:"charset"`
	AutoAs   string     `json:"auto_as"` // the charset it is read in unless one is chosen
	FromLink string     `json:"from_link,omitempty"`
	OrigArea string     `json:"orig_area,omitempty"`
	Reason   string     `json:"reason,omitempty"`
	Read     bool       `json:"read"`
	Marked   bool       `json:"marked"`
	Lines    []lineJSON `json:"lines"`
}

func kindName(k msgtext.Kind) string {
	switch k {
	case msgtext.Kludge:
		return "kludge"
	case msgtext.Tearline:
		return "tearline"
	case msgtext.Origin:
		return "origin"
	case msgtext.SeenBy:
		return "seenby"
	}
	return "body"
}

// lineText is a line's bytes without the LF of a CR LF and without the
// ^A of a kludge.
func lineText(l msgtext.Line) []byte {
	b := l.Raw
	if len(b) > 0 && b[0] == '\n' {
		b = b[1:]
	}
	if l.Kind == msgtext.Kludge && len(b) > 0 && b[0] == 1 {
		b = b[1:]
	}
	return b
}

func (s *Server) loadMessage(id int64) (*msgbase.Message, *store.AreaInfo, error) {
	m, err := s.st.Get(id)
	if err != nil {
		return nil, nil, err
	}
	area, err := s.st.Area(m.AreaID)
	if err != nil {
		return nil, nil, err
	}
	return m, area, nil
}

func (s *Server) handleMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad message id")
		return
	}
	m, area, err := s.loadMessage(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	flags, err := s.st.Flags(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	replies, err := s.st.Replies(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	dec, err := s.viewDecoder(r, m.Charset, area)
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	out := messageJSON{
		ID: m.ID, AreaID: m.AreaID, AreaTag: area.Tag, AreaKind: string(area.Kind),
		From: dec(m.From), To: dec(m.To), Subject: dec(m.Subject),
		OrigAddr: m.OrigAddr, DestAddr: m.DestAddr,
		Date: unix(m.WrittenAt), TZ: m.TZOffset, Arrived: unix(m.ArrivedAt),
		Attr: m.Attr, State: string(m.State), Exported: unix(m.ExportedAt),
		MsgID: m.MsgID, Reply: m.Reply, ReplyTo: m.ReplyToID, Replies: replies,
		Charset: m.Charset, AutoAs: s.autoCharset(m.Charset, area), FromLink: m.FromLink, OrigArea: m.OrigArea, Reason: m.Reason,
		Read: flags&msgbase.FlagRead != 0, Marked: flags&msgbase.FlagMarked != 0,
	}
	if out.Replies == nil {
		out.Replies = []int64{}
	}
	for _, l := range msgtext.Parse(m.Text).Lines {
		lj := lineJSON{Kind: kindName(l.Kind), Text: dec(lineText(l))}
		if l.Kind == msgtext.Body {
			if q := compose.QuoteLevel(lj.Text); q > 0 {
				lj.Kind, lj.Level = "quote", q
			}
		}
		out.Lines = append(out.Lines, lj)
	}
	writeJSON(w, out)
}

// isOurs reports whether a netmail message is addressed to you.
func (s *Server) isOurs(m *msgbase.Message, to string, areas []store.AreaInfo) bool {
	if !strings.EqualFold(strings.TrimSpace(to), strings.TrimSpace(s.cfg.Name)) {
		return false
	}
	for _, a := range s.addresses(areas) {
		if a == m.DestAddr {
			return true
		}
	}
	return false
}

func (s *Server) handleMessageRead(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad message id")
		return
	}
	m, area, err := s.loadMessage(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.st.MarkRead(m); err != nil {
		s.fail(w, err)
		return
	}
	// Netmail to you: tell the world the addressee has read it.
	if area.Kind == msgbase.Netmail && m.State == msgbase.Received && m.Attr&compose.AttrReceived == 0 {
		areas, err := s.st.Areas()
		if err == nil && s.isOurs(m, s.decoder(m.Charset, area)(m.To), areas) {
			if err := s.st.SetAttr(id, m.Attr|compose.AttrReceived); err != nil {
				log.Printf("set received bit of %d: %v", id, err)
			}
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleMessageFlags(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad message id")
		return
	}
	var req struct {
		Read   *bool `json:"read"`
		Marked *bool `json:"marked"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	set, clear := flagBits(req.Read, req.Marked)
	if err := s.st.SetFlags(id, set, clear); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// flagBits turns "read: true, marked: false" into the bits to set and to
// clear; a missing field leaves its flag alone.
func flagBits(read, marked *bool) (set, clear uint32) {
	apply := func(p *bool, bit uint32) {
		if p == nil {
			return
		}
		if *p {
			set |= bit
		} else {
			clear |= bit
		}
	}
	apply(read, msgbase.FlagRead)
	apply(marked, msgbase.FlagMarked)
	return set, clear
}

// maxBatch is the most messages one request may change or delete.
const maxBatch = 50000

// readIDs reads {"ids": [...], ...} into req (which has an IDs field) and
// checks the ids.
func readIDs(w http.ResponseWriter, r *http.Request, req any, ids *[]int64) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return false
	}
	if len(*ids) == 0 || len(*ids) > maxBatch {
		httpError(w, http.StatusBadRequest, fmt.Sprintf("give between 1 and %d message ids", maxBatch))
		return false
	}
	return true
}

// handleFlagsMany sets or clears read and marked on several messages:
// {"ids": [1, 2], "read": true}.
func (s *Server) handleFlagsMany(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []int64 `json:"ids"`
		Read   *bool   `json:"read"`
		Marked *bool   `json:"marked"`
	}
	if !readIDs(w, r, &req, &req.IDs) {
		return
	}
	set, clear := flagBits(req.Read, req.Marked)
	for _, id := range req.IDs {
		if err := s.st.SetFlags(id, set, clear); err != nil && !errors.Is(err, msgbase.ErrNotFound) {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, map[string]any{"ok": true, "changed": len(req.IDs)})
}

// handleMessageDelete deletes one message: an unsent one of yours, or one
// received.
func (s *Server) handleMessageDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad message id")
		return
	}
	n, err := s.deleteMessages([]int64{id})
	if err != nil {
		s.fail(w, err)
		return
	}
	if n == 0 {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleDeleteMany deletes several messages: {"ids": [1, 2]}.
func (s *Server) handleDeleteMany(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if !readIDs(w, r, &req, &req.IDs) {
		return
	}
	n, err := s.deleteMessages(req.IDs)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "deleted": n})
}

// deleteMessages deletes messages and takes them out of moread's search
// index.
func (s *Server) deleteMessages(ids []int64) (int, error) {
	start := time.Now()
	n, err := s.st.Delete(ids)
	if n > 0 && s.idx != nil {
		if ferr := s.idx.Forget(ids); ferr != nil {
			log.Printf("search index: forgetting deleted messages: %v", ferr)
		}
	}
	if n > 1 {
		log.Printf("deleted %d messages (%s)", n, time.Since(start).Round(time.Millisecond))
	}
	return n, err
}

// ---- writing ------------------------------------------------------------------

type draftJSON struct {
	AreaID    int64    `json:"area_id"`
	AreaTag   string   `json:"area_tag"`
	Netmail   bool     `json:"netmail"`
	From      string   `json:"from"`
	FromAddr  string   `json:"from_addr"`
	Addresses []string `json:"addresses"`
	To        string   `json:"to"`
	ToAddr    string   `json:"to_addr"`
	Subject   string   `json:"subject"`
	Body      string   `json:"body"`
	Cursor    int      `json:"cursor"`
	Origin    string   `json:"origin"`
	OrigID    int64    `json:"orig_id,omitempty"`
	Mode      string   `json:"mode"`
	// For editing an unsent message: its id and netmail flags.
	EditID   int64 `json:"edit_id,omitempty"`
	Private  bool  `json:"private"`
	Crash    bool  `json:"crash"`
	Hold     bool  `json:"hold"`
	KillSent bool  `json:"kill_sent"`
	// Charset is one chosen by hand; "" writes in the area's.
	Charset string `json:"charset"`
}

// originalBody is the text of a message for quoting or forwarding: body
// lines only, or for forwarding also the tearline and origin, defused as
// GoldED does so that tossers do not take them for the new message's own.
func originalBody(m *msgbase.Message, dec func([]byte) string, forward bool) []string {
	var out []string
	for _, l := range msgtext.Parse(m.Text).Lines {
		t := dec(lineText(l))
		switch l.Kind {
		case msgtext.Body:
			out = append(out, t)
		case msgtext.Tearline:
			if forward {
				out = append(out, "-+-"+strings.TrimPrefix(t, "---"))
			}
		case msgtext.Origin:
			if forward {
				out = append(out, " + Origin:"+strings.TrimPrefix(t, " * Origin:"))
			}
		}
	}
	return out
}

func (s *Server) handleDraft(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mode := q.Get("mode")
	areas, err := s.st.Areas()
	if err != nil {
		s.fail(w, err)
		return
	}
	var orig *msgbase.Message
	var origArea *store.AreaInfo
	if v := q.Get("orig"); v != "" {
		id, _ := strconv.ParseInt(v, 10, 64)
		if orig, origArea, err = s.loadMessage(id); err != nil {
			s.fail(w, err)
			return
		}
	}
	if (mode == "reply" || mode == "forward") && orig == nil {
		httpError(w, http.StatusBadRequest, "reply and forward need the original message")
		return
	}

	// The area the new message goes to.
	var target *store.AreaInfo
	if q.Get("netmail") == "1" {
		for i := range areas {
			if areas[i].Kind == msgbase.Netmail {
				target = &areas[i]
				break
			}
		}
		if target == nil {
			httpError(w, http.StatusNotFound, "there is no netmail area")
			return
		}
	} else if v := q.Get("area"); v != "" {
		id, _ := strconv.ParseInt(v, 10, 64)
		for i := range areas {
			if areas[i].ID == id {
				target = &areas[i]
			}
		}
	} else if origArea != nil {
		target = origArea
	}
	if target == nil {
		httpError(w, http.StatusNotFound, "no such area")
		return
	}
	netmail := target.Kind == msgbase.Netmail
	from := s.areaAddr(target)

	d := draftJSON{
		AreaID: target.ID, AreaTag: target.Tag, Netmail: netmail,
		From: s.cfg.Name, FromAddr: from.String(), Addresses: s.addresses(areas),
		Origin: s.cfg.Origin, Mode: mode, Private: true,
	}
	if !netmail {
		d.To = "All"
	}
	vars := compose.Vars{CName: s.cfg.Name, CAddr: from.String(), Pseudo: d.To, DName: d.To, Now: time.Now(), OEcho: target.Tag}
	tmode := compose.New
	if orig != nil {
		dec, err := s.viewDecoder(r, orig.Charset, origArea)
		if err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		vars.OName, vars.OAddr, vars.ODate = dec(orig.From), orig.OrigAddr, orig.WrittenAt
		if orig.TZOffset != nil {
			vars.ODate = orig.WrittenAt.In(time.FixedZone("", *orig.TZOffset*60))
		}
		vars.OEcho, vars.Subject, vars.DName = origArea.Tag, dec(orig.Subject), dec(orig.To)
		d.OrigID = orig.ID
		switch mode {
		case "reply":
			tmode = compose.Reply
			vars.Moved = target.ID != origArea.ID
			d.To, d.Subject = vars.OName, compose.ReSubject(vars.Subject)
			if netmail {
				d.ToAddr = orig.OrigAddr
			}
			vars.Pseudo = d.To
			vars.Quote = compose.Quote(originalBody(orig, dec, false), vars.OName, *s.cfg.QuoteMargin)
		case "forward":
			tmode = compose.Forward
			d.Subject = vars.Subject
			vars.Message = originalBody(orig, dec, true)
		}
	}
	lines, cursor := s.tpl.Render(tmode, vars)
	d.Body, d.Cursor = strings.Join(lines, "\n"), cursor
	writeJSON(w, d)
}

type saveRequest struct {
	AreaID   int64  `json:"area_id"`
	From     string `json:"from"`
	FromAddr string `json:"from_addr"`
	To       string `json:"to"`
	ToAddr   string `json:"to_addr"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
	Origin   string `json:"origin"`
	OrigID   int64  `json:"orig_id"`
	Private  bool   `json:"private"`
	Crash    bool   `json:"crash"`
	Hold     bool   `json:"hold"`
	KillSent bool   `json:"kill_sent"`
	Charset  string `json:"charset"` // "": the area's
}

func (s *Server) handleSave(w http.ResponseWriter, r *http.Request) {
	var req saveRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	s.save(w, req, nil)
}

// handleUpdate saves changes to a message that has not been sent yet.
func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad message id")
		return
	}
	var req saveRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	old, err := s.st.Get(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if old.State != msgbase.LocalNew {
		s.fail(w, msgbase.ErrNotLocal)
		return
	}
	if req.AreaID != old.AreaID {
		httpError(w, http.StatusBadRequest, "a message cannot move to another area")
		return
	}
	s.save(w, req, old)
}

// save stores a new message (old nil) or replaces an unsent one. An edited
// message keeps its MSGID, so replies to it still find it, unless it now
// comes from another of your addresses.
func (s *Server) save(w http.ResponseWriter, req saveRequest, old *msgbase.Message) {
	areas, err := s.st.Areas()
	if err != nil {
		s.fail(w, err)
		return
	}
	var area *store.AreaInfo
	for i := range areas {
		if areas[i].ID == req.AreaID {
			area = &areas[i]
		}
	}
	if area == nil {
		httpError(w, http.StatusNotFound, "no such area")
		return
	}
	switch {
	case area.ReadOnly:
		httpError(w, http.StatusBadRequest, area.Tag+" is read-only")
		return
	case area.Kind == msgbase.Bad || area.Kind == msgbase.Dupe:
		httpError(w, http.StatusBadRequest, "you cannot write in "+area.Tag)
		return
	}
	netmail := area.Kind == msgbase.Netmail

	from := s.areaAddr(area)
	if req.FromAddr != "" {
		known := false
		for _, a := range s.addresses(areas) {
			known = known || a == req.FromAddr
		}
		if !known {
			httpError(w, http.StatusBadRequest, req.FromAddr+" is not one of your addresses")
			return
		}
		from, _ = ftn.ParseAddr(req.FromAddr)
	}
	var to ftn.Addr
	if netmail {
		if to, err = ftn.ParseAddr(strings.TrimSpace(req.ToAddr)); err != nil {
			httpError(w, http.StatusBadRequest, "addressee's address: "+err.Error())
			return
		}
	}
	reply, msgid := "", ""
	var replyTo int64
	if old != nil {
		reply, replyTo = old.Reply, old.ReplyToID
		if old.OrigAddr == from.String() {
			msgid = old.MsgID
		}
	} else if req.OrigID != 0 {
		if orig, err := s.st.Get(req.OrigID); err == nil {
			reply = orig.MsgID
		}
	}
	if msgid == "" {
		if msgid, err = s.st.NewMsgID(from.String()); err != nil {
			s.fail(w, err)
			return
		}
	}
	cs := s.writeCharset(area)
	if c := strings.TrimSpace(req.Charset); c != "" {
		if !charset.Known(c) {
			httpError(w, http.StatusBadRequest, fmt.Sprintf("charset %q is not known", c))
			return
		}
		cs = charset.Resolve(c, s.cfg.Charset)
	}
	fromName := strings.TrimSpace(req.From)
	if fromName == "" {
		fromName = s.cfg.Name
	}
	origin := strings.TrimSpace(req.Origin)
	if origin == "" {
		origin = s.cfg.Origin
	}
	tear := s.cfg.Tearline
	if tear == "" {
		tear = "moread " + s.version
	}
	o := compose.Outgoing{
		AreaID: area.ID, Netmail: netmail,
		From: fromName, To: strings.TrimSpace(req.To), Subject: strings.TrimSpace(req.Subject),
		FromAddr: from, ToAddr: to, Body: req.Body, Origin: origin, Charset: cs,
		MsgID: msgid, Reply: reply, ReplyToID: replyTo,
		PID: "moread " + s.version, Tearline: tear,
	}
	if req.Private {
		o.Attr |= compose.AttrPrivate
	}
	if req.Crash {
		o.Attr |= compose.AttrCrash
	}
	if req.Hold {
		o.Attr |= compose.AttrHold
	}
	if req.KillSent {
		o.Attr |= compose.AttrKillSent
	}
	m, err := compose.Build(o)
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if old != nil {
		// Only if it is still unsent: motoss may have exported it while
		// you were editing.
		m.ID = old.ID
		if err := s.st.UpdateLocal(m); err != nil {
			s.fail(w, err)
			return
		}
		log.Printf("changed message %d in %s", m.ID, area.Tag)
	} else {
		if err := s.st.Add(m); err != nil {
			s.fail(w, err)
			return
		}
		// Your own message counts as read.
		if err := s.st.MarkRead(m); err != nil {
			log.Printf("mark own message %d read: %v", m.ID, err)
		}
		log.Printf("saved message %d in %s to %s", m.ID, area.Tag, o.To)
	}
	s.requestScan()
	if s.cfg.Flags.PokeOnSave {
		if _, err := s.requestToss("save"); err != nil {
			log.Printf("toss after save: %v", err)
		}
	}
	writeJSON(w, map[string]any{"id": m.ID, "area_id": area.ID})
}

// originSuffix is the address at the end of an origin line.
var originSuffix = regexp.MustCompile(`\s*\([^()]*\)\s*$`)

// handleEdit returns an unsent message as a draft to change.
func (s *Server) handleEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusBadRequest, "bad message id")
		return
	}
	m, area, err := s.loadMessage(id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if m.State != msgbase.LocalNew {
		s.fail(w, msgbase.ErrNotLocal)
		return
	}
	areas, err := s.st.Areas()
	if err != nil {
		s.fail(w, err)
		return
	}
	dec := s.decoder(m.Charset, area)
	var body []string
	origin := ""
	for _, l := range msgtext.Parse(m.Text).Lines {
		t := dec(lineText(l))
		switch l.Kind {
		case msgtext.Body:
			body = append(body, t)
		case msgtext.Origin:
			origin = originSuffix.ReplaceAllString(strings.TrimPrefix(t, " * Origin: "), "")
		}
	}
	for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
		body = body[:len(body)-1]
	}
	d := draftJSON{
		AreaID: area.ID, AreaTag: area.Tag, Netmail: area.Kind == msgbase.Netmail,
		From: dec(m.From), FromAddr: m.OrigAddr, Addresses: s.addresses(areas),
		To: dec(m.To), ToAddr: m.DestAddr, Subject: dec(m.Subject),
		Body: strings.Join(body, "\n"), Cursor: -1, Origin: origin, Mode: "edit", EditID: m.ID,
		Private:  m.Attr&compose.AttrPrivate != 0,
		Crash:    m.Attr&compose.AttrCrash != 0,
		Hold:     m.Attr&compose.AttrHold != 0,
		KillSent: m.Attr&compose.AttrKillSent != 0,
	}
	if origin == "" {
		d.Origin = s.cfg.Origin
	}
	// Written in another charset than the area's: chosen by hand, keep it.
	// UTF-8 is also what text that did not fit falls back to; not that.
	if c := charset.Ident(m.Charset); c != "" && c != "UTF-8" && c != charset.Ident(s.writeCharset(area)) {
		d.Charset = c
	}
	writeJSON(w, d)
}

// ---- search -------------------------------------------------------------------

type hitJSON struct {
	rowJSON
	AreaID  int64  `json:"area_id"`
	AreaTag string `json:"area_tag"`
	Snippet string `json:"snippet"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	if s.idx == nil || !s.idx.Available() {
		httpError(w, http.StatusNotFound, "search is off")
		return
	}
	q := r.URL.Query()
	areaID, _ := strconv.ParseInt(q.Get("area"), 10, 64)
	limit := 300
	hits, err := s.idx.Search(q.Get("q"), areaID, limit)
	if errors.Is(err, search.ErrOff) {
		httpError(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, search.ErrEmpty) {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	ids := make([]int64, len(hits))
	snippets := map[int64]string{}
	for i, h := range hits {
		ids[i] = h.ID
		snippets[h.ID] = h.Snippet
	}
	rows, err := s.st.Found(ids)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]hitJSON, 0, len(rows))
	for _, m := range rows {
		name := m.Charset
		if name == "" {
			name = m.AreaCharset
		}
		dec := func(b []byte) string { return charset.Decode(b, name, s.cfg.Charset) }
		out = append(out, hitJSON{
			rowJSON: rowJSON{
				ID: m.ID, From: dec(m.From), To: dec(m.To), Subject: dec(m.Subject),
				Date: unix(m.WrittenAt), TZ: m.TZOffset,
				Read: m.Flags&msgbase.FlagRead != 0, Marked: m.Flags&msgbase.FlagMarked != 0,
				ReplyTo: m.ReplyToID, Unsent: m.State == msgbase.LocalNew, Attr: m.Attr,
			},
			AreaID: m.AreaID, AreaTag: m.AreaTag, Snippet: snippets[m.ID],
		})
	}
	_, words := search.Parse(q.Get("q"))
	writeJSON(w, map[string]any{
		"results":  out,
		"words":    words,
		"limited":  len(hits) == limit,
		"indexing": !s.idx.Ready(),
	})
}

// ---- nodelist -------------------------------------------------------------------

func (s *Server) handleNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.st.FindNodes(r.URL.Query().Get("q"), 20)
	if err != nil {
		s.fail(w, err)
		return
	}
	if nodes == nil {
		nodes = []store.Node{}
	}
	writeJSON(w, nodes)
}
