package web

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"

	"github.com/uncleeugene/ftnkit/charset"
	"github.com/uncleeugene/ftnkit/compose"
	"github.com/uncleeugene/moread/config"
	"github.com/uncleeugene/moread/search"
	"github.com/uncleeugene/moread/store"
	"github.com/uncleeugene/motoss/msgbase"
	"github.com/uncleeugene/motoss/msgbase/sqlitebase"
)

func cp866(s string) []byte {
	b, err := charmap.CodePage866.NewEncoder().Bytes([]byte(s))
	if err != nil {
		panic(err)
	}
	return b
}

type fixture struct {
	t       *testing.T
	srv     *httptest.Server
	client  *http.Client
	base    *sqlitebase.Base
	idx     *search.Index
	app     *Server
	cfg     *config.Config
	dir     string
	echoID  int64
	netID   int64
	origID  int64
	netmail int64
}

func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "msgbase.sqlite")
	base, err := sqlitebase.Open(path, sqlitebase.Options{Create: true, SystemAddress: "2:5083/85", CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { base.Close() })
	f := &fixture{t: t, base: base, dir: dir}

	net := &msgbase.Area{Tag: "NETMAIL", Kind: msgbase.Netmail, CreatedAt: time.Now()}
	echo := &msgbase.Area{Tag: "RU.TEST", Kind: msgbase.Echo, DefaultCharset: "CP866", Description: "Тесты", CreatedAt: time.Now()}
	bad := &msgbase.Area{Tag: "BAD", Kind: msgbase.Bad, CreatedAt: time.Now()}
	for _, a := range []*msgbase.Area{net, echo, bad} {
		if err := base.CreateArea(a); err != nil {
			t.Fatal(err)
		}
	}
	f.echoID, f.netID = echo.ID, net.ID

	// An echomail message as tossed: CP866 without CHRS (the area's default
	// covers it), with a quote, tearline, origin, SEEN-BY and PATH.
	text := bytes.Join([][]byte{
		[]byte("\x01MSGID: 2:5020/1 0badf00d"),
		[]byte("\x01TZUTC: 0300"),
		cp866("Привет, All!"),
		cp866(" ЕЕ> старая цитата"),
		[]byte(""),
		[]byte("--- GoldED+/W32 1.1.5"),
		cp866(" * Origin: Где-то в Москве (2:5020/1)"),
		[]byte("SEEN-BY: 5020/1 5083/85"),
		[]byte("\x01PATH: 5020/1"),
		nil,
	}, []byte("\r"))
	tz := 180
	orig := &msgbase.Message{
		AreaID: echo.ID, From: cp866("Иван Петров"), To: []byte("All"), Subject: cp866("Проверка"),
		OrigAddr: "2:5020/1", WrittenAt: time.Date(2026, 11, 27, 11, 2, 0, 0, time.UTC), TZOffset: &tz,
		Text: text, MsgID: "2:5020/1 0badf00d", State: msgbase.Received, FromLink: "2:5020/1",
	}
	if err := base.Add(orig); err != nil {
		t.Fatal(err)
	}
	f.origID = orig.ID

	nm := &msgbase.Message{
		AreaID: net.ID, From: []byte("Ivan Petrov"), To: []byte("Eugene Erokhin"), Subject: []byte("hi"),
		OrigAddr: "2:5020/1", DestAddr: "2:5083/85", WrittenAt: time.Now(), Attr: 0x0001,
		Text: []byte("\x01INTL 2:5083/85 2:5020/1\r\x01MSGID: 2:5020/1 0000beef\rhello\r"), MsgID: "2:5020/1 0000beef",
		State: msgbase.Received,
	}
	if err := base.Add(nm); err != nil {
		t.Fatal(err)
	}
	f.netmail = nm.ID

	hash, err := HashPassword("secret-password")
	if err != nil {
		t.Fatal(err)
	}
	margin := 72
	cfg := &config.Config{
		MessageBase: path, Name: "Eugene Erokhin", Reader: "Eugene Erokhin", Origin: "Jazz Station",
		Charset: "CP866", QuoteMargin: &margin, PasswordHash: hash, SessionDays: 1,
		Flags: config.Flags{Poke: filepath.Join(dir, "poke.flag"), NewMail: filepath.Join(dir, "newmail.flag")},
	}
	f.cfg = cfg
	st, err := store.Open(path, "", cfg.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	tpl, _ := compose.LoadTemplate("")
	dec := func(b []byte, msgCS, areaCS string) string {
		if msgCS == "" {
			msgCS = areaCS
		}
		return charset.Decode(b, msgCS, cfg.Charset)
	}
	if f.idx, err = search.Open(filepath.Join(dir, "search.sqlite"), st, dec, cfg.Charset); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.idx.Close() })
	if err := f.idx.Sync(); err != nil {
		t.Fatal(err)
	}
	if f.app, err = New(cfg, st, f.idx, tpl, "test"); err != nil {
		t.Fatal(err)
	}
	// Short timeouts, as a real server has (longer), to show that the
	// event stream outlives them.
	f.srv = httptest.NewUnstartedServer(f.app.Handler())
	f.srv.Config.ReadTimeout = 2 * time.Second
	f.srv.Config.WriteTimeout = 2 * time.Second // more than a failed login's 1 s pause
	f.srv.Start()
	t.Cleanup(f.srv.Close)
	jar, _ := cookiejar.New(nil)
	f.client = &http.Client{Jar: jar}
	return f
}

// do sends a request and decodes the JSON answer into out.
func (f *fixture) do(method, path string, body any, out any, header bool) int {
	f.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, f.srv.URL+path, rd)
	if header {
		req.Header.Set("X-Moread", "1")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			f.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
	return resp.StatusCode
}

func (f *fixture) login() {
	f.t.Helper()
	if code := f.do("POST", "/api/login", map[string]string{"password": "secret-password"}, nil, true); code != 200 {
		f.t.Fatalf("login: %d", code)
	}
}

func TestAuth(t *testing.T) {
	f := setup(t)
	if code := f.do("GET", "/api/me", nil, nil, true); code != 401 {
		t.Errorf("me without login: %d", code)
	}
	if code := f.do("POST", "/api/login", map[string]string{"password": "secret-password"}, nil, false); code != 403 {
		t.Errorf("login without X-Moread: %d", code)
	}
	if code := f.do("POST", "/api/login", map[string]string{"password": "wrong"}, nil, true); code != 401 {
		t.Errorf("wrong password: %d", code)
	}
	f.login()
	var me map[string]any
	if code := f.do("GET", "/api/me", nil, &me, false); code != 200 || me["name"] != "Eugene Erokhin" {
		t.Errorf("me: %d %v", code, me)
	}
	if code := f.do("POST", "/api/areas/1/read", nil, nil, false); code != 403 {
		t.Errorf("POST without X-Moread after login: %d", code)
	}
	// The page itself is served without a login, with a strict CSP.
	resp, err := http.Get(f.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Errorf("index: %d %q", resp.StatusCode, resp.Header.Get("Content-Security-Policy"))
	}
}

func TestReadAndReply(t *testing.T) {
	f := setup(t)
	f.login()

	var areas []areaJSON
	f.do("GET", "/api/areas", nil, &areas, false)
	var echo areaJSON
	for _, a := range areas {
		if a.ID == f.echoID {
			echo = a
		}
	}
	if echo.Count != 1 || echo.Unread != 1 || echo.Description != "Тесты" {
		t.Fatalf("echo area: %+v", echo)
	}

	var list struct{ Messages []rowJSON }
	f.do("GET", "/api/areas/"+itoa(f.echoID)+"/messages", nil, &list, false)
	if len(list.Messages) != 1 || list.Messages[0].From != "Иван Петров" || list.Messages[0].Subject != "Проверка" {
		t.Fatalf("list: %+v", list.Messages)
	}

	var m messageJSON
	f.do("GET", "/api/messages/"+itoa(f.origID), nil, &m, false)
	kinds := []string{}
	for _, l := range m.Lines {
		kinds = append(kinds, l.Kind)
	}
	wantKinds := "kludge kludge body quote body tearline origin seenby kludge"
	if strings.Join(kinds, " ") != wantKinds {
		t.Errorf("line kinds: %v, want %s", kinds, wantKinds)
	}
	if m.Lines[2].Text != "Привет, All!" || m.Lines[6].Text != " * Origin: Где-то в Москве (2:5020/1)" || m.Lines[0].Text != "MSGID: 2:5020/1 0badf00d" {
		t.Errorf("decoded lines: %+v", m.Lines)
	}
	if m.Read {
		t.Error("message read before it was opened")
	}

	f.do("POST", "/api/messages/"+itoa(f.origID)+"/read", nil, nil, true)
	f.do("GET", "/api/areas", nil, &areas, false)
	for _, a := range areas {
		if a.ID == f.echoID && (a.Unread != 0 || a.LastID != f.origID) {
			t.Errorf("after reading: %+v", a)
		}
	}

	// Reply in the echo.
	var d draftJSON
	f.do("GET", "/api/draft?mode=reply&orig="+itoa(f.origID), nil, &d, false)
	if d.AreaID != f.echoID || d.To != "Иван Петров" || d.Subject != "Re: Проверка" || d.Netmail {
		t.Fatalf("draft: %+v", d)
	}
	for _, want := range []string{"Hello Иван!", " ИП> Привет, All!", " ЕЕ>> старая цитата", "27 Nov 26 14:02:00, Иван Петров wrote to All:"} {
		if !strings.Contains(d.Body, want) {
			t.Errorf("draft body lacks %q:\n%s", want, d.Body)
		}
	}
	if strings.Contains(d.Body, "Origin") || strings.Contains(d.Body, "SEEN-BY") || strings.Contains(d.Body, "GoldED") {
		t.Errorf("draft quotes control lines:\n%s", d.Body)
	}

	var saved struct{ ID, AreaID int64 }
	code := f.do("POST", "/api/messages", saveRequest{
		AreaID: f.echoID, To: d.To, Subject: d.Subject, Body: d.Body + "\nОтвет.", OrigID: f.origID,
	}, &saved, true)
	if code != 200 {
		t.Fatalf("save: %d", code)
	}
	got, err := f.base.Get(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != msgbase.LocalNew || got.Reply != "2:5020/1 0badf00d" || got.ReplyToID != f.origID ||
		got.Charset != "CP866" || got.OrigAddr != "2:5083/85" || !bytes.Equal(got.To, cp866("Иван Петров")) {
		t.Errorf("saved message: state %q reply %q reply_to %d charset %q orig %q to % x",
			got.State, got.Reply, got.ReplyToID, got.Charset, got.OrigAddr, got.To)
	}
	if !bytes.Contains(got.Text, cp866("Ответ.")) || !bytes.Contains(got.Text, []byte(" * Origin: Jazz Station (2:5083/85)\r")) {
		t.Errorf("saved text: %q", got.Text)
	}
	pending, _ := f.base.Pending()
	if len(pending) != 1 || pending[0].ID != saved.ID {
		t.Errorf("pending for export: %d", len(pending))
	}

	// The original now lists the reply.
	f.do("GET", "/api/messages/"+itoa(f.origID), nil, &m, false)
	if len(m.Replies) != 1 || m.Replies[0] != saved.ID {
		t.Errorf("replies: %v", m.Replies)
	}

	// Any message can be deleted: an unsent one, and a received one.
	if code := f.do("DELETE", "/api/messages/"+itoa(saved.ID), nil, nil, true); code != 200 {
		t.Errorf("delete unsent: %d", code)
	}
	if code := f.do("DELETE", "/api/messages/"+itoa(f.origID), nil, nil, true); code != 200 {
		t.Errorf("delete received: %d", code)
	}
	if code := f.do("DELETE", "/api/messages/"+itoa(f.origID), nil, nil, true); code != 404 {
		t.Errorf("delete again: %d", code)
	}
}

func TestNetmail(t *testing.T) {
	f := setup(t)
	f.login()

	// Reading netmail to you sets the received bit.
	f.do("POST", "/api/messages/"+itoa(f.netmail)+"/read", nil, nil, true)
	nm, _ := f.base.Get(f.netmail)
	if nm.Attr&compose.AttrReceived == 0 {
		t.Errorf("received bit not set: %x", nm.Attr)
	}

	// Reply to the echo message by netmail.
	var d draftJSON
	f.do("GET", "/api/draft?mode=reply&netmail=1&orig="+itoa(f.origID), nil, &d, false)
	if d.AreaID != f.netID || !d.Netmail || d.ToAddr != "2:5020/1" {
		t.Fatalf("netmail draft: %+v", d)
	}
	var saved struct{ ID int64 }
	req := saveRequest{AreaID: f.netID, To: d.To, ToAddr: d.ToAddr, Subject: d.Subject, Body: "hi", OrigID: f.origID, Private: true, Crash: true}
	if code := f.do("POST", "/api/messages", req, &saved, true); code != 200 {
		t.Fatalf("save netmail: %d", code)
	}
	got, _ := f.base.Get(saved.ID)
	if got.DestAddr != "2:5020/1" || got.Attr != compose.AttrLocal|compose.AttrPrivate|compose.AttrCrash ||
		!bytes.Contains(got.Text, []byte("\x01INTL 2:5020/1 2:5083/85\r")) || got.ReplyToID != 0 {
		t.Errorf("netmail: dest %q attr %x reply_to %d text %q", got.DestAddr, got.Attr, got.ReplyToID, got.Text)
	}

	// Two messages in the same second get different MSGIDs.
	var second struct{ ID int64 }
	f.do("POST", "/api/messages", req, &second, true)
	g2, _ := f.base.Get(second.ID)
	if g2.MsgID == got.MsgID {
		t.Errorf("MSGID repeated: %q", g2.MsgID)
	}

	// Bad requests.
	bad := req
	bad.ToAddr = "nonsense"
	if code := f.do("POST", "/api/messages", bad, nil, true); code != 400 {
		t.Errorf("bad address: %d", code)
	}
	bad = req
	bad.FromAddr = "1:1/1"
	if code := f.do("POST", "/api/messages", bad, nil, true); code != 400 {
		t.Errorf("foreign from address: %d", code)
	}
	var areas []areaJSON
	f.do("GET", "/api/areas", nil, &areas, false)
	for _, a := range areas {
		if a.Kind == "bad" {
			bad = req
			bad.AreaID = a.ID
			if code := f.do("POST", "/api/messages", bad, nil, true); code != 400 {
				t.Errorf("writing in BAD: %d", code)
			}
		}
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestEditUnsent(t *testing.T) {
	f := setup(t)
	f.login()

	var saved struct{ ID int64 }
	req := saveRequest{AreaID: f.echoID, To: "Иван Петров", Subject: "Re: Проверка", Body: "Первая версия.\n", Origin: "Старый origin", OrigID: f.origID}
	if code := f.do("POST", "/api/messages", req, &saved, true); code != 200 {
		t.Fatalf("save: %d", code)
	}
	before, _ := f.base.Get(saved.ID)

	// The draft gives back what was written: body without tearline and
	// origin, the origin text without its address.
	var d draftJSON
	if code := f.do("GET", "/api/messages/"+itoa(saved.ID)+"/edit", nil, &d, false); code != 200 {
		t.Fatalf("edit draft: %d", code)
	}
	if d.EditID != saved.ID || d.Body != "Первая версия." || d.Origin != "Старый origin" ||
		d.To != "Иван Петров" || d.Subject != "Re: Проверка" || d.AreaID != f.echoID {
		t.Fatalf("edit draft: %+v", d)
	}

	req.Body, req.Origin = "Вторая версия.", "Новый origin"
	if code := f.do("PUT", "/api/messages/"+itoa(saved.ID), req, nil, true); code != 200 {
		t.Fatalf("update: %d", code)
	}
	after, _ := f.base.Get(saved.ID)
	if after.State != msgbase.LocalNew || after.MsgID != before.MsgID || after.Reply != before.Reply ||
		after.ReplyToID != f.origID {
		t.Errorf("update lost identity: state %q msgid %q→%q reply_to %d", after.State, before.MsgID, after.MsgID, after.ReplyToID)
	}
	if !bytes.Contains(after.Text, cp866("Вторая версия.")) || bytes.Contains(after.Text, cp866("Первая")) ||
		!bytes.Contains(after.Text, cp866(" * Origin: Новый origin (2:5083/85)")) {
		t.Errorf("updated text: %q", after.Text)
	}
	// Still exactly one MSGID kludge, one tearline, one origin.
	for _, k := range []string{"\x01MSGID:", "\r--- ", " * Origin: "} {
		if n := bytes.Count(after.Text, []byte(k)); n != 1 {
			t.Errorf("%q appears %d times", k, n)
		}
	}

	// No moving between areas.
	moved := req
	moved.AreaID = f.netID
	moved.ToAddr = "2:5020/1"
	if code := f.do("PUT", "/api/messages/"+itoa(saved.ID), moved, nil, true); code != 400 {
		t.Errorf("move by edit: %d", code)
	}

	// Once motoss has exported it, it can no longer be changed.
	if err := f.base.MarkExported([]int64{saved.ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if code := f.do("GET", "/api/messages/"+itoa(saved.ID)+"/edit", nil, nil, false); code != 409 {
		t.Errorf("edit draft of exported: %d", code)
	}
	if code := f.do("PUT", "/api/messages/"+itoa(saved.ID), req, nil, true); code != 409 {
		t.Errorf("update of exported: %d", code)
	}
	// Received messages neither.
	if code := f.do("PUT", "/api/messages/"+itoa(f.origID), req, nil, true); code != 409 {
		t.Errorf("update of received: %d", code)
	}
}

func TestEditNetmailFlags(t *testing.T) {
	f := setup(t)
	f.login()
	var saved struct{ ID int64 }
	req := saveRequest{AreaID: f.netID, To: "Ivan Petrov", ToAddr: "2:5020/1", Subject: "x", Body: "hi", Private: true, Hold: true}
	f.do("POST", "/api/messages", req, &saved, true)
	var d draftJSON
	f.do("GET", "/api/messages/"+itoa(saved.ID)+"/edit", nil, &d, false)
	if !d.Netmail || d.ToAddr != "2:5020/1" || !d.Private || !d.Hold || d.Crash || d.KillSent {
		t.Fatalf("netmail edit draft: %+v", d)
	}
	req.Hold, req.Crash, req.ToAddr = false, true, "2:5020/2"
	if code := f.do("PUT", "/api/messages/"+itoa(saved.ID), req, nil, true); code != 200 {
		t.Fatalf("update: %d", code)
	}
	m, _ := f.base.Get(saved.ID)
	if m.Attr != compose.AttrLocal|compose.AttrPrivate|compose.AttrCrash || m.DestAddr != "2:5020/2" ||
		!bytes.Contains(m.Text, []byte("\x01INTL 2:5020/2 2:5083/85\r")) {
		t.Errorf("updated netmail: attr %x dest %q text %q", m.Attr, m.DestAddr, m.Text)
	}
}

type searchResult struct {
	Results []hitJSON
	Words   []string
}

func (f *fixture) search(q string) []hitJSON {
	f.t.Helper()
	var r searchResult
	if code := f.do("GET", "/api/search?q="+url.QueryEscape(q), nil, &r, false); code != 200 {
		f.t.Fatalf("search %q: %d", q, code)
	}
	return r.Results
}

func TestSearch(t *testing.T) {
	f := setup(t)
	f.login()

	// Cyrillic, by prefix and in any case; the result says where it is.
	hits := f.search("моск")
	if len(hits) != 1 || hits[0].ID != f.origID || hits[0].AreaTag != "RU.TEST" || hits[0].From != "Иван Петров" {
		t.Fatalf("моск: %+v", hits)
	}
	if !strings.Contains(hits[0].Snippet, "Москве") {
		t.Errorf("snippet: %q", hits[0].Snippet)
	}
	// Every word must match.
	if hits := f.search("привет hello"); len(hits) != 0 {
		t.Errorf("AND: %+v", hits)
	}
	// Latin look-alikes typed in a Russian word still find it.
	if hits := f.search("пpивет"); len(hits) != 1 {
		t.Errorf("look-alike p: %d hits", len(hits))
	}
	// Fields.
	if hits := f.search("from:ivan"); len(hits) != 1 || hits[0].ID != f.netmail {
		t.Errorf("from:ivan: %+v", hits)
	}
	if hits := f.search("subj:hello"); len(hits) != 0 {
		t.Errorf("subj:hello found the body: %+v", hits)
	}
	// Kludges and SEEN-BY are not searched.
	if hits := f.search("0badf00d"); len(hits) != 0 {
		t.Errorf("found a kludge: %+v", hits)
	}
	// One area only.
	var r searchResult
	f.do("GET", "/api/search?q=hello&area="+itoa(f.echoID), nil, &r, false)
	if len(r.Results) != 0 {
		t.Errorf("area filter: %+v", r.Results)
	}

	// New mail, edits to unsent mail, and deletions reach the index.
	var saved struct{ ID int64 }
	req := saveRequest{AreaID: f.echoID, To: "All", Subject: "Арбуз", Body: "Спелый арбуз."}
	f.do("POST", "/api/messages", req, &saved, true)
	f.idx.Sync()
	if hits := f.search("арбуз"); len(hits) != 1 || hits[0].ID != saved.ID || !hits[0].Unsent {
		t.Fatalf("new message: %+v", hits)
	}
	req.Subject, req.Body = "Дыня", "Сладкая дыня."
	f.do("PUT", "/api/messages/"+itoa(saved.ID), req, nil, true)
	f.idx.Sync()
	if hits := f.search("арбуз"); len(hits) != 0 {
		t.Errorf("old text still found: %+v", hits)
	}
	if hits := f.search("дыня"); len(hits) != 1 {
		t.Errorf("edited text not found: %+v", hits)
	}
	f.do("DELETE", "/api/messages/"+itoa(saved.ID), nil, nil, true)
	f.idx.Sync()
	if hits := f.search("дыня"); len(hits) != 0 {
		t.Errorf("deleted message found: %+v", hits)
	}
	// A message removed behind moread's back (a purge) is not shown,
	// even before the sweep drops it from the index.
	if err := f.base.Delete(f.netmail); err != nil {
		t.Fatal(err)
	}
	if hits := f.search("from:ivan"); len(hits) != 0 {
		t.Errorf("purged message shown: %+v", hits)
	}

	if code := f.do("GET", "/api/search?q=%22%22", nil, nil, false); code != 400 {
		t.Errorf("empty query: %d", code)
	}
}

func TestPoke(t *testing.T) {
	f := setup(t)
	f.login()
	flag := f.cfg.Flags.Poke

	var me map[string]any
	f.do("GET", "/api/me", nil, &me, false)
	if me["poke"] != true {
		t.Errorf("me.poke: %v", me["poke"])
	}
	if code := f.do("POST", "/api/poke", nil, nil, true); code != 200 {
		t.Fatalf("poke: %d", code)
	}
	b, err := os.ReadFile(flag)
	if err != nil || !strings.HasPrefix(string(b), "moread request ") {
		t.Fatalf("flag after poke: %q %v", b, err)
	}

	// Saving does not poke unless asked to.
	os.Remove(flag)
	req := saveRequest{AreaID: f.echoID, To: "All", Subject: "x", Body: "y"}
	f.do("POST", "/api/messages", req, nil, true)
	if _, err := os.Stat(flag); err == nil {
		t.Error("save poked without poke_on_save")
	}
	f.cfg.Flags.PokeOnSave = true
	f.do("POST", "/api/messages", req, nil, true)
	if b, _ := os.ReadFile(flag); !strings.HasPrefix(string(b), "moread save ") {
		t.Errorf("flag after save: %q", b)
	}

	// Logging out pokes.
	os.Remove(flag)
	if code := f.do("POST", "/api/logout", nil, nil, true); code != 200 {
		t.Fatalf("logout: %d", code)
	}
	if b, _ := os.ReadFile(flag); !strings.HasPrefix(string(b), "moread logout ") {
		t.Errorf("flag after logout: %q", b)
	}
	// ... and only a logged-in user can poke.
	if code := f.do("POST", "/api/poke", nil, nil, true); code != 401 {
		t.Errorf("poke after logout: %d", code)
	}

	// Without a flag configured.
	f.login()
	f.cfg.Flags.Poke = ""
	if code := f.do("POST", "/api/poke", nil, nil, true); code != 404 {
		t.Errorf("poke without flag: %d", code)
	}
	if code := f.do("POST", "/api/logout", nil, nil, true); code != 200 {
		t.Errorf("logout without flag: %d", code)
	}
}

func TestNewMailFlag(t *testing.T) {
	f := setup(t)
	f.login()
	flag := f.cfg.Flags.NewMail

	// Listen to the event stream, as the page does.
	req, _ := http.NewRequest("GET", f.srv.URL+"/api/events", nil)
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("events content type %q", ct)
	}
	events := make(chan string, 10)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "event: ") {
				events <- strings.TrimPrefix(sc.Text(), "event: ")
			}
		}
		close(events)
	}()
	waitEvent := func(want bool) {
		t.Helper()
		select {
		case ev, ok := <-events:
			if !want {
				t.Fatalf("unexpected event %q (open %v)", ev, ok)
			}
			if !ok || ev != "mail" {
				t.Fatalf("event %q, stream open %v", ev, ok)
			}
		case <-time.After(500 * time.Millisecond):
			if want {
				t.Fatal("no event")
			}
		}
	}
	// Wait until the stream is registered before publishing.
	for i := 0; i < 100 && len(f.app.events.subs) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}

	// No flag: nothing happens.
	last := f.app.checkNewMail(time.Time{})
	waitEvent(false)

	// A new message arrives and the tosser raises the flag: moread indexes
	// it, removes the flag and tells the page.
	tossed := &msgbase.Message{AreaID: f.echoID, From: []byte("Petr"), To: []byte("All"), Subject: []byte("tossed"),
		Text: append(cp866("Свежая почта"), '\r'), State: msgbase.Received} // CP866, as the area is
	if err := f.base.Add(tossed); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(flag, nil, 0o644)
	last = f.app.checkNewMail(last)
	waitEvent(true)
	if _, err := os.Stat(flag); !os.IsNotExist(err) {
		t.Errorf("flag not removed: %v", err)
	}
	if hits := f.search("свежая"); len(hits) != 1 {
		t.Errorf("new mail not searchable at once: %d hits", len(hits))
	}

	// The stream outlives the server's 2 s timeouts.
	time.Sleep(2500 * time.Millisecond)
	os.WriteFile(flag, nil, 0o644)
	last = f.app.checkNewMail(last)
	waitEvent(true)

	// Kept flags count when they are touched, once each time.
	f.cfg.Flags.KeepNewMail = true
	os.WriteFile(flag, nil, 0o644)
	future := time.Now().Add(time.Minute)
	os.Chtimes(flag, future, future)
	last = f.app.checkNewMail(last)
	waitEvent(true)
	last = f.app.checkNewMail(last)
	waitEvent(false)
	if _, err := os.Stat(flag); err != nil {
		t.Errorf("kept flag removed: %v", err)
	}
	later := future.Add(time.Minute)
	os.Chtimes(flag, later, later)
	f.app.checkNewMail(last)
	waitEvent(true)
}

// listen subscribes to the event stream as a page does, and returns a
// function that waits for the next event: want says whether one should
// come.
func (f *fixture) listen() func(want bool) {
	f.t.Helper()
	req, _ := http.NewRequest("GET", f.srv.URL+"/api/events", nil)
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { resp.Body.Close() })
	events := make(chan string, 10)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "event: ") {
				events <- strings.TrimPrefix(sc.Text(), "event: ")
			}
		}
		close(events)
	}()
	for i := 0; i < 100 && len(f.app.events.subs) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	return func(want bool) {
		f.t.Helper()
		select {
		case ev, ok := <-events:
			if !want || !ok || ev != "mail" {
				f.t.Fatalf("event %q (stream open %v), want one: %v", ev, ok, want)
			}
		case <-time.After(500 * time.Millisecond):
			if want {
				f.t.Fatal("no event")
			}
		}
	}
}

func TestWatchBase(t *testing.T) {
	f := setup(t)
	f.login()
	wait := f.listen()
	ctx := context.Background()

	w, err := f.app.st.NewWatcher(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	newest, _ := f.app.st.NewestReceived()

	// Nothing happened.
	newest = f.app.checkBase(ctx, w, newest)
	wait(false)

	// Writing and reading change the base, but bring no mail.
	f.do("POST", "/api/messages", saveRequest{AreaID: f.echoID, To: "All", Subject: "mine", Body: "x"}, nil, true)
	f.do("POST", "/api/messages/"+itoa(f.origID)+"/read", nil, nil, true)
	newest = f.app.checkBase(ctx, w, newest)
	wait(false)

	// The tosser stores mail through its own connection.
	m := &msgbase.Message{AreaID: f.echoID, From: []byte("Petr"), To: []byte("All"), Subject: []byte("tossed"),
		Text: append(cp866("Арбузная почта"), '\r'), State: msgbase.Received}
	if err := f.base.Add(m); err != nil {
		t.Fatal(err)
	}
	if n := f.app.checkBase(ctx, w, newest); n != m.ID {
		t.Errorf("newest %d, want %d", n, m.ID)
	}
	wait(true)
	if hits := f.search("арбузная"); len(hits) != 1 {
		t.Errorf("new mail not searchable at once: %d hits", len(hits))
	}

	// The same through the running loop.
	f.app.baseEvery = 20 * time.Millisecond
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	go f.app.Run(runCtx)
	time.Sleep(100 * time.Millisecond)
	m2 := &msgbase.Message{AreaID: f.echoID, From: []byte("Petr"), To: []byte("All"), Subject: []byte("again"),
		Text: []byte("more\r"), State: msgbase.Received}
	if err := f.base.Add(m2); err != nil {
		t.Fatal(err)
	}
	wait(true)
}

// restart starts another server on the same base with cfg, as after a
// restart of moread, with a fresh browser.
func (f *fixture) restart(cfg *config.Config) (*fixture, error) {
	f.t.Helper()
	app, err := New(cfg, f.app.st, f.idx, f.app.tpl, "test")
	if err != nil {
		return nil, err
	}
	g := *f
	g.app, g.cfg = app, cfg
	g.srv = httptest.NewServer(app.Handler())
	f.t.Cleanup(g.srv.Close)
	jar, _ := cookiejar.New(nil)
	g.client = &http.Client{Jar: jar}
	return &g, nil
}

// noPassword is the fixture's configuration with no password set and a
// data folder of its own.
func (f *fixture) noPassword() *config.Config {
	cfg := *f.cfg
	cfg.PasswordHash, cfg.SessionSecret, cfg.DataDir = "", "", f.t.TempDir()
	return &cfg
}

func TestFirstStartSetup(t *testing.T) {
	f := setup(t)
	cfg := f.noPassword()
	g, err := f.restart(cfg)
	if err != nil {
		t.Fatal(err)
	}
	code := g.app.SetupCode()
	if len(code) != 14 || strings.Count(code, "-") != 2 {
		t.Fatalf("setup code %q", code)
	}

	var st struct{ Needed bool }
	g.do("GET", "/api/setup", nil, &st, false)
	if !st.Needed {
		t.Error("setup not needed on first start")
	}
	if c := g.do("POST", "/api/login", map[string]string{"password": "anything at all"}, nil, true); c != 409 {
		t.Errorf("login before setup: %d", c)
	}
	if c := g.do("GET", "/api/me", nil, nil, false); c != 401 {
		t.Errorf("me before setup: %d", c)
	}
	req := map[string]string{"code": code, "password": "a good password"}
	if c := g.do("POST", "/api/setup", req, nil, false); c != 403 {
		t.Errorf("setup without X-Moread: %d", c)
	}
	if c := g.do("POST", "/api/setup", map[string]string{"code": "AAAA-AAAA-AAAA", "password": "a good password"}, nil, true); c != 401 {
		t.Errorf("wrong code: %d", c)
	}
	if c := g.do("POST", "/api/setup", map[string]string{"code": code, "password": "short"}, nil, true); c != 400 {
		t.Errorf("short password: %d", c)
	}
	// The code as someone might type it: lower case, no dashes.
	typed := strings.ToLower(strings.ReplaceAll(code, "-", ""))
	if c := g.do("POST", "/api/setup", map[string]string{"code": typed, "password": "a good password"}, nil, true); c != 200 {
		t.Fatalf("setup: %d", c)
	}
	if c := g.do("GET", "/api/me", nil, nil, false); c != 200 {
		t.Errorf("not logged in after setup: %d", c)
	}
	if c := g.do("POST", "/api/setup", req, nil, true); c != 409 {
		t.Errorf("second setup: %d", c)
	}
	g.do("GET", "/api/setup", nil, &st, false)
	if st.Needed {
		t.Error("setup still needed")
	}

	file := filepath.Join(cfg.DataDir, AuthFile)
	fi, err := os.Stat(file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("login file: %v %v", fi, err)
	}
	b, _ := os.ReadFile(file)
	if !strings.Contains(string(b), `"password_hash": "$2a$`) || !strings.Contains(string(b), `"session_secret"`) {
		t.Errorf("login file: %s", b)
	}

	// After a restart: no setup, the session still valid, the password works.
	u, _ := url.Parse(g.srv.URL)
	cookies := g.client.Jar.Cookies(u)
	h, err := g.restart(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if h.app.SetupCode() != "" {
		t.Error("setup code after restart")
	}
	u2, _ := url.Parse(h.srv.URL)
	h.client.Jar.SetCookies(u2, cookies)
	if c := h.do("GET", "/api/me", nil, nil, false); c != 200 {
		t.Errorf("session lost on restart: %d", c)
	}
	if c := h.do("POST", "/api/login", map[string]string{"password": "a good password"}, nil, true); c != 200 {
		t.Errorf("login after restart: %d", c)
	}
}

func TestChangePassword(t *testing.T) {
	f := setup(t)
	// In moread.yaml: change it there.
	f.login()
	if c := f.do("POST", "/api/password", map[string]string{"current": "secret-password", "new": "another password"}, nil, true); c != 409 {
		t.Errorf("change of a configured password: %d", c)
	}

	cfg := f.noPassword()
	cfg.InitialPassword = "first password"
	g, err := f.restart(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if g.app.SetupCode() != "" {
		t.Error("setup code despite MOREAD_PASSWORD")
	}
	if c := g.do("POST", "/api/login", map[string]string{"password": "first password"}, nil, true); c != 200 {
		t.Fatalf("login with MOREAD_PASSWORD: %d", c)
	}
	if c := g.do("POST", "/api/password", map[string]string{"current": "wrong one", "new": "second password"}, nil, true); c != 401 {
		t.Errorf("wrong current password: %d", c)
	}
	if c := g.do("POST", "/api/password", map[string]string{"current": "first password", "new": "short"}, nil, true); c != 400 {
		t.Errorf("short new password: %d", c)
	}
	if c := g.do("POST", "/api/password", map[string]string{"current": "first password", "new": "second password"}, nil, true); c != 200 {
		t.Fatalf("change password: %d", c)
	}
	g.do("POST", "/api/logout", nil, nil, true)
	if c := g.do("POST", "/api/login", map[string]string{"password": "first password"}, nil, true); c != 401 {
		t.Errorf("old password still works: %d", c)
	}
	if c := g.do("POST", "/api/login", map[string]string{"password": "second password"}, nil, true); c != 200 {
		t.Errorf("new password: %d", c)
	}

	// MOREAD_PASSWORD does not override a password chosen since.
	h, err := g.restart(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if c := h.do("POST", "/api/login", map[string]string{"password": "second password"}, nil, true); c != 200 {
		t.Errorf("chosen password after restart with MOREAD_PASSWORD: %d", c)
	}

	short := f.noPassword()
	short.InitialPassword = "short"
	if _, err := f.restart(short); err == nil {
		t.Error("a short MOREAD_PASSWORD was accepted")
	}
}

func TestReplyInAnotherArea(t *testing.T) {
	f := setup(t)
	f.login()
	// A third area to move the reply to.
	other := &msgbase.Area{Tag: "RU.OTHER", Kind: msgbase.Echo, DefaultCharset: "CP866", CreatedAt: time.Now()}
	if err := f.base.CreateArea(other); err != nil {
		t.Fatal(err)
	}
	const moved = "* Answering a msg posted in area RU.TEST."

	var d draftJSON
	f.do("GET", "/api/draft?mode=reply&orig="+itoa(f.origID), nil, &d, false)
	if strings.Contains(d.Body, "Answering") {
		t.Errorf("ordinary reply says it moved:\n%s", d.Body)
	}

	f.do("GET", "/api/draft?mode=reply&orig="+itoa(f.origID)+"&area="+itoa(other.ID), nil, &d, false)
	if d.AreaID != other.ID || !strings.HasPrefix(d.Body, moved+"\n\nHello Иван!") || d.To != "Иван Петров" {
		t.Fatalf("moved reply draft: area %d to %q\n%s", d.AreaID, d.To, d.Body)
	}
	var saved struct{ ID int64 }
	f.do("POST", "/api/messages", saveRequest{AreaID: other.ID, To: d.To, Subject: d.Subject, Body: d.Body, OrigID: f.origID}, &saved, true)
	m, _ := f.base.Get(saved.ID)
	if m.AreaID != other.ID || m.Reply != "2:5020/1 0badf00d" || !bytes.Contains(m.Text, cp866(moved)) {
		t.Errorf("saved moved reply: area %d reply %q text %q", m.AreaID, m.Reply, m.Text)
	}

	// A netmail reply to echomail says where the original was, too.
	f.do("GET", "/api/draft?mode=reply&netmail=1&orig="+itoa(f.origID), nil, &d, false)
	if !d.Netmail || !strings.HasPrefix(d.Body, moved) {
		t.Errorf("netmail reply:\n%s", d.Body)
	}
}

// sharedIndex builds the tosser's full-text index (spec Section 5.6) in
// the fixture's base, the way motoss does with search_index on, and
// returns a function that indexes one more message.
func (f *fixture) sharedIndex() func(id int64, subject, from, to, body string) {
	f.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.dir, "msgbase.sqlite"))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { db.Close() })
	for _, stmt := range []string{
		`CREATE VIRTUAL TABLE messages_fts USING fts5(subject, from_name, to_name, body,
			content = '', tokenize = 'unicode61 remove_diacritics 2')`,
		`INSERT INTO meta (key, value) VALUES ('fts', '1')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			f.t.Fatal(err)
		}
	}
	return func(id int64, subject, from, to, body string) {
		if _, err := db.Exec(`INSERT INTO messages_fts (rowid, subject, from_name, to_name, body) VALUES (?, ?, ?, ?, ?)`,
			id, subject, from, to, body); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestSharedSearch(t *testing.T) {
	f := setup(t)
	f.login()
	dec := func(b []byte, msgCS, areaCS string) string {
		if msgCS == "" {
			msgCS = areaCS
		}
		return charset.Decode(b, msgCS, f.cfg.Charset)
	}
	ownPath := filepath.Join(t.TempDir(), "own.sqlite")
	auto := search.NewAuto(f.app.st, dec, f.cfg.Charset, ownPath)
	defer auto.Close()

	// Without the tosser's index: moread's own.
	auto.Sync()
	if hits, err := auto.Search("моск", 0, 50); err != nil || len(hits) != 1 {
		t.Fatalf("own index: %v %v", hits, err)
	}

	// The tosser builds its index: used from the next search on. It has
	// the original (as motoss indexes it) and a row of a message deleted
	// by another program, under a word nothing else has.
	put := f.sharedIndex()
	put(f.origID, "Проверка", "Иван Петров", "All", "Привет, All!\n ЕЕ> старая цитата\n * Origin: Где-то в Москве (2:5020/1)\n")
	put(99999, "gone", "nobody", "All", "призрак")
	if !auto.Ready() || !auto.Available() {
		t.Error("shared index not ready")
	}
	hits, err := auto.Search("моск", 0, 50)
	if err != nil || len(hits) != 1 || hits[0].ID != f.origID {
		t.Fatalf("shared search: %v %v", hits, err)
	}
	if !strings.Contains(hits[0].Snippet, "Москве") {
		t.Errorf("excerpt: %q", hits[0].Snippet)
	}
	if hits, _ := auto.Search("призрак", 0, 50); len(hits) != 0 {
		t.Errorf("a deleted message's row was returned: %v", hits)
	}
	if hits, _ := auto.Search("from:иван", f.netID, 50); len(hits) != 0 {
		t.Errorf("area filter: %v", hits)
	}

	// Unsent messages are not in the tosser's index yet, but are found.
	var saved struct{ ID int64 }
	f.do("POST", "/api/messages", saveRequest{AreaID: f.echoID, To: "All", Subject: "Арбуз", Body: "Спелый арбуз из Москвы."}, &saved, true)
	hits, _ = auto.Search("арбуз", 0, 50)
	if len(hits) != 1 || hits[0].ID != saved.ID || !strings.Contains(hits[0].Snippet, "арбуз") {
		t.Errorf("unsent message: %v", hits)
	}
	// Newest first, the unsent one among the tosser's results.
	hits, _ = auto.Search("моск", 0, 50)
	if len(hits) != 2 || hits[0].ID != saved.ID || hits[1].ID != f.origID {
		t.Errorf("merged results: %v", hits)
	}
	if hits, _ := auto.Search("арбуз", f.netID, 50); len(hits) != 0 {
		t.Errorf("unsent message outside the area: %v", hits)
	}

	// While the tosser's index is used, moread's own is not kept up to date.
	before, _ := os.Stat(ownPath)
	auto.Sync()
	if after, _ := os.Stat(ownPath); !after.ModTime().Equal(before.ModTime()) {
		t.Error("own index written while the tosser's is in use")
	}

	// The tosser's index is turned off: back to moread's own, no restart.
	db, _ := sql.Open("sqlite", filepath.Join(f.dir, "msgbase.sqlite"))
	db.Exec(`DELETE FROM meta WHERE key = 'fts'`)
	db.Close()
	auto.Sync()
	if hits, err := auto.Search("арбуз", 0, 50); err != nil || len(hits) != 1 {
		t.Errorf("own index after the tosser's went: %v %v", hits, err)
	}

	// No index of its own, and none from the tosser: search is off.
	none := search.NewAuto(f.app.st, dec, f.cfg.Charset, "")
	if none.Available() {
		t.Error("search available with no index at all")
	}
	if _, err := none.Search("арбуз", 0, 50); !errors.Is(err, search.ErrOff) {
		t.Errorf("search with no index: %v", err)
	}
}

func koi8(s string) []byte {
	b, err := charmap.KOI8R.NewEncoder().Bytes([]byte(s))
	if err != nil {
		panic(err)
	}
	return b
}

// TestCharsetChoice: CHRS IBMPC is read and written as CP866, and a
// charset chosen by hand decodes a mislabelled message, quotes it, and
// writes a new one.
func TestCharsetChoice(t *testing.T) {
	f := setup(t)
	f.login()

	ibm := &msgbase.Area{Tag: "RU.IBMPC", Kind: msgbase.Echo, DefaultCharset: "IBMPC", CreatedAt: time.Now()}
	if err := f.base.CreateArea(ibm); err != nil {
		t.Fatal(err)
	}
	add := func(area int64, cs string, subj, body []byte) int64 {
		m := &msgbase.Message{
			AreaID: area, From: []byte("Ivan Petrov"), To: []byte("All"), Subject: subj,
			OrigAddr: "2:5020/1", WrittenAt: time.Now(), Charset: cs, State: msgbase.Received,
			Text: append([]byte("\x01CHRS: "+cs+" 2\r"), append(body, '\r')...), MsgID: "2:5020/1 " + cs,
		}
		if err := f.base.Add(m); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	ibmID := add(ibm.ID, "IBMPC", cp866("Тема"), cp866("Внешнее ПЗУ"))
	// Says CP866, is KOI8-R.
	koiID := add(f.echoID, "CP866", koi8("Тема"), koi8("Привет из Linux"))

	var me struct {
		Charset  string
		Charsets []string
	}
	f.do("GET", "/api/me", nil, &me, false)
	if me.Charset != "CP866" || len(me.Charsets) == 0 || me.Charsets[0] != "CP866" {
		t.Errorf("me: %+v", me)
	}
	var areas []areaJSON
	f.do("GET", "/api/areas", nil, &areas, false)
	for _, a := range areas {
		if a.ID == ibm.ID && a.WriteCs != "CP866" {
			t.Errorf("IBMPC area writes in %q", a.WriteCs)
		}
	}

	body := func(m messageJSON) string {
		for _, l := range m.Lines {
			if l.Kind == "body" {
				return l.Text
			}
		}
		return ""
	}
	var m messageJSON
	f.do("GET", "/api/messages/"+itoa(ibmID), nil, &m, false)
	if body(m) != "Внешнее ПЗУ" || m.Subject != "Тема" || m.AutoAs != "CP866" {
		t.Errorf("IBMPC message: %q %q auto %q", body(m), m.Subject, m.AutoAs)
	}

	f.do("GET", "/api/messages/"+itoa(koiID), nil, &m, false)
	if body(m) == "Привет из Linux" {
		t.Fatal("the mislabelled message decoded right without a choice")
	}
	m = messageJSON{}
	f.do("GET", "/api/messages/"+itoa(koiID)+"?charset=KOI8-R", nil, &m, false)
	if body(m) != "Привет из Linux" || m.Subject != "Тема" || m.AutoAs != "CP866" {
		t.Errorf("as KOI8-R: %q %q auto %q", body(m), m.Subject, m.AutoAs)
	}
	if code := f.do("GET", "/api/messages/"+itoa(koiID)+"?charset=NOSUCH", nil, nil, false); code != 400 {
		t.Errorf("unknown charset: %d", code)
	}

	// A reply quotes it as it was shown.
	var d draftJSON
	f.do("GET", "/api/draft?mode=reply&orig="+itoa(koiID)+"&charset=KOI8-R", nil, &d, false)
	if !strings.Contains(d.Body, "> Привет из Linux") || d.Subject != "Re: Тема" {
		t.Errorf("reply draft: %q\n%s", d.Subject, d.Body)
	}

	// Writing: the IBMPC area in CP866, a chosen charset as chosen.
	var saved struct{ ID int64 }
	f.do("POST", "/api/messages", saveRequest{AreaID: ibm.ID, To: "All", Subject: "Тема", Body: "Текст"}, &saved, true)
	got, _ := f.base.Get(saved.ID)
	if got.Charset != "CP866" || !bytes.Contains(got.Text, cp866("Текст")) || !bytes.Contains(got.Text, []byte("\x01CHRS: CP866 2\r")) {
		t.Errorf("IBMPC area message: %q %q", got.Charset, got.Text)
	}
	req := saveRequest{AreaID: f.echoID, To: "All", Subject: "Тема", Body: "Текст", Charset: "KOI8-R"}
	f.do("POST", "/api/messages", req, &saved, true)
	got, _ = f.base.Get(saved.ID)
	if got.Charset != "KOI8-R" || !bytes.Contains(got.Text, koi8("Текст")) || !bytes.Equal(got.Subject, koi8("Тема")) {
		t.Errorf("KOI8-R message: %q %q", got.Charset, got.Text)
	}
	f.do("GET", "/api/messages/"+itoa(saved.ID)+"/edit", nil, &d, false)
	if d.Charset != "KOI8-R" || d.Body != "Текст" {
		t.Errorf("edit draft of KOI8-R message: charset %q body %q", d.Charset, d.Body)
	}
	req.Charset = "NOSUCH"
	if code := f.do("POST", "/api/messages", req, nil, true); code != 400 {
		t.Errorf("save in unknown charset: %d", code)
	}
	// A message in the area's own charset keeps no choice.
	req.Charset = ""
	f.do("POST", "/api/messages", req, &saved, true)
	f.do("GET", "/api/messages/"+itoa(saved.ID)+"/edit", nil, &d, false)
	if d.Charset != "" {
		t.Errorf("edit draft in the area's charset: %q", d.Charset)
	}
}
