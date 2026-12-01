package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeMailer is momail's API, as much as moread uses of it.
type fakeMailer struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	actions []string    // control requests: "toss", "call_now 2:5083/444"
	stream  chan string // events to send on /api/stream
}

func newFakeMailer(t *testing.T) *fakeMailer {
	m := &fakeMailer{t: t, stream: make(chan string, 10)}
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer mailer-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/api/status", auth(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"address":"2:5083/85","version":"0.4.1-alpha","muted":false,
			"sessions":{"s1":{"remote":"2:5083/444","direction":"OUT","state":"Receiving","current_file":"0000ffff.su0","file_pos":40,"file_size":100,"files_received":1}},
			"outbound_queue":[{"address":"2:5083/444","flavor":"Normal","files":2,"echomail_size":2048}],
			"tosser":{"configured":true,"pending":false,"last":{"reason":"API","ok":true,"summary":{"packets":1,"stored":3,"exported":1,"areas":{"RU.TEST":3}}}}}`)
	}))
	mux.HandleFunc("/api/links", auth(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"address":"2:5083/444","active":true,"stats":{"failed_in_a_row":0}}]`)
	}))
	mux.HandleFunc("/api/control", auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Action, Address string }
		json.NewDecoder(r.Body).Decode(&req)
		m.mu.Lock()
		m.actions = append(m.actions, strings.TrimSpace(req.Action+" "+req.Address))
		m.mu.Unlock()
		if req.Address == "2:5083/999" {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"status":"error","message":"the node is suspended; resume it first"}`)
			return
		}
		fmt.Fprint(w, `{"status":"ok","message":"done"}`)
	}))
	mux.HandleFunc("/api/stream", auth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-m.stream:
				fmt.Fprint(w, ev)
				w.(http.Flusher).Flush()
			}
		}
	}))
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *fakeMailer) done() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.actions...)
}

// withMailer is the fixture's moread working with a fake momail.
func withMailer(t *testing.T) (*fixture, *fakeMailer) {
	f := setup(t)
	m := newFakeMailer(t)
	cfg := *f.cfg
	cfg.Mailer.URL, cfg.Mailer.Token = m.srv.URL, "mailer-token"
	g, err := f.restart(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.login()
	return g, m
}

func TestMailerStatusAndCall(t *testing.T) {
	f, m := withMailer(t)

	var me map[string]any
	f.do("GET", "/api/me", nil, &me, false)
	if me["mailer"] != true || me["poke"] != true {
		t.Errorf("me: mailer %v poke %v", me["mailer"], me["poke"])
	}
	var st struct {
		Configured, Connected bool
		Sessions              []struct {
			Remote      string
			CurrentFile string `json:"current_file"`
		}
		Queue  []struct{ Address string }
		Tosser struct {
			Last struct{ Summary struct{ Stored int } }
		}
		Links []struct{ Address string }
	}
	f.do("GET", "/api/mailer", nil, &st, false)
	if !st.Configured || !st.Connected || len(st.Sessions) != 1 || st.Sessions[0].CurrentFile != "0000ffff.su0" ||
		len(st.Queue) != 1 || st.Tosser.Last.Summary.Stored != 3 || len(st.Links) != 1 {
		t.Errorf("mailer status: %+v", st)
	}

	if c := f.do("POST", "/api/mailer/call", map[string]string{"address": "2:5083/444"}, nil, true); c != 200 {
		t.Errorf("call: %d", c)
	}
	if c := f.do("POST", "/api/mailer/call", map[string]string{"address": "nonsense"}, nil, true); c != 400 {
		t.Errorf("call to a bad address: %d", c)
	}
	// The mailer's refusal comes through in its own words.
	req, _ := http.NewRequest("POST", f.srv.URL+"/api/mailer/call", strings.NewReader(`{"address":"2:5083/999"}`))
	req.Header.Set("X-Moread", "1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var e struct{ Error string }
	json.NewDecoder(resp.Body).Decode(&e)
	resp.Body.Close()
	if resp.StatusCode != 409 || !strings.Contains(e.Error, "suspended") {
		t.Errorf("refused call: %d %q", resp.StatusCode, e.Error)
	}
	if got := m.done(); len(got) != 2 || got[0] != "call_now 2:5083/444" {
		t.Errorf("mailer was asked: %v", got)
	}
}

func TestTossThroughTheMailer(t *testing.T) {
	f, m := withMailer(t)
	var res struct{ Via string }
	if c := f.do("POST", "/api/poke", nil, &res, true); c != 200 || res.Via != "mailer" {
		t.Errorf("toss: %d via %q", c, res.Via)
	}
	if _, err := os.Stat(f.cfg.Flags.Poke); err == nil {
		t.Error("the flag was raised though the mailer answered")
	}
	f.do("POST", "/api/logout", nil, nil, true)
	if got := m.done(); len(got) != 2 || got[0] != "toss" || got[1] != "toss" {
		t.Errorf("mailer was asked: %v", got)
	}

	// The mailer is gone: the flag, as before.
	f.login()
	m.srv.Close()
	if c := f.do("POST", "/api/poke", nil, &res, true); c != 200 || res.Via != "flag" {
		t.Errorf("toss with the mailer down: %d via %q", c, res.Via)
	}
	if _, err := os.Stat(f.cfg.Flags.Poke); err != nil {
		t.Errorf("no flag: %v", err)
	}
	// And without a flag either: the mailer's error.
	cfg := *f.cfg
	cfg.Flags.Poke = ""
	g, _ := f.restart(&cfg)
	g.login()
	if c := g.do("POST", "/api/poke", nil, nil, true); c != 502 {
		t.Errorf("toss with neither: %d", c)
	}
}

func TestMailerEventsReachThePage(t *testing.T) {
	f, m := withMailer(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go f.app.Run(ctx)

	req, _ := http.NewRequest("GET", f.srv.URL+"/api/events", nil)
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	type ev struct{ name, data string }
	events := make(chan ev, 10)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var name string
		for sc.Scan() {
			l := sc.Text()
			if strings.HasPrefix(l, "event: ") {
				name = strings.TrimPrefix(l, "event: ")
			} else if strings.HasPrefix(l, "data: ") && name == "mailer" {
				events <- ev{name, strings.TrimPrefix(l, "data: ")}
			}
		}
	}()
	next := func() string {
		t.Helper()
		select {
		case e := <-events:
			return e.data
		case <-time.After(3 * time.Second):
			t.Fatal("no mailer event")
			return ""
		}
	}
	if d := next(); !strings.Contains(d, `"type":"connection"`) || !strings.Contains(d, `"up":true`) {
		t.Errorf("first event: %s", d)
	}
	m.stream <- `event: toss_finished` + "\n" + `data: {"type":"toss_finished","time":"2026-12-01T15:00:00Z","data":{"reason":"API","ok":true,"summary":{"stored":3}}}` + "\n\n"
	if d := next(); !strings.Contains(d, `"type":"toss_finished"`) || !strings.Contains(d, `"stored":3`) {
		t.Errorf("toss event: %s", d)
	}
	// The mailer goes away: the page is told.
	m.srv.CloseClientConnections()
	if d := next(); !strings.Contains(d, `"up":false`) {
		t.Errorf("lost mailer: %s", d)
	}
}
