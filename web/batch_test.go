package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uncleeugene/motoss/msgbase"
)

// flood adds n received messages to the echo area, as a flood would.
func (f *fixture) flood(n int) []int64 {
	f.t.Helper()
	ids := make([]int64, 0, n)
	for i := 0; i < n; i++ {
		m := &msgbase.Message{
			AreaID: f.echoID, From: []byte("Flooder"), To: []byte("All"), Subject: []byte("garbage"),
			OrigAddr: "2:5020/666", WrittenAt: time.Now(), Text: []byte("\x01MSGID: 2:5020/666 " + itoa(int64(i)) + "\rgarbage\r"),
			MsgID: "2:5020/666 " + itoa(int64(i)), State: msgbase.Received, FromLink: "2:5020/1",
		}
		if err := f.base.Add(m); err != nil {
			f.t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	return ids
}

func TestDeleteMany(t *testing.T) {
	f := setup(t)
	f.login()
	ids := f.flood(1000)
	if err := f.idx.Sync(); err != nil {
		t.Fatal(err)
	}
	if hits := f.search("garbage"); len(hits) == 0 {
		t.Fatal("the flood is not searchable")
	}

	// Read and marked on many at once.
	var fr struct{ Changed int }
	if c := f.do("POST", "/api/messages/flags", map[string]any{"ids": ids[:10], "read": true, "marked": true}, &fr, true); c != 200 {
		t.Fatalf("flags: %d", c)
	}
	fl, _ := f.app.st.Flags(ids[3])
	if fl&msgbase.FlagRead == 0 || fl&msgbase.FlagMarked == 0 {
		t.Errorf("flags of a selected message: %x", fl)
	}
	f.do("POST", "/api/messages/flags", map[string]any{"ids": ids[:10], "marked": false}, nil, true)
	if fl, _ = f.app.st.Flags(ids[3]); fl&msgbase.FlagRead == 0 || fl&msgbase.FlagMarked != 0 {
		t.Errorf("flags after unmarking: %x", fl)
	}
	if c := f.do("POST", "/api/messages/flags", map[string]any{"ids": []int64{}, "read": true}, nil, true); c != 400 {
		t.Errorf("flags of no messages: %d", c)
	}

	// The whole flood, and the original, in one request; an id that is
	// not there is skipped.
	start := time.Now()
	var res struct{ Deleted int }
	all := append(append([]int64{}, ids...), f.origID, 999999)
	if c := f.do("POST", "/api/messages/delete", map[string]any{"ids": all}, &res, true); c != 200 || res.Deleted != 1001 {
		t.Fatalf("delete: %d, %d deleted", c, res.Deleted)
	}
	t.Logf("deleted 1001 messages in %s", time.Since(start).Round(time.Millisecond))
	if _, err := f.base.Get(ids[500]); err == nil {
		t.Error("a deleted message is still there")
	}
	if _, err := f.base.Get(f.netmail); err != nil {
		t.Errorf("a message not selected went too: %v", err)
	}
	if hits := f.search("garbage"); len(hits) != 0 {
		t.Errorf("deleted messages are still found: %d", len(hits))
	}
	if c := f.do("POST", "/api/messages/delete", map[string]any{"ids": ids[:1]}, &res, true); c != 200 || res.Deleted != 0 {
		t.Errorf("delete again: %d, %d", c, res.Deleted)
	}
	if c := f.do("POST", "/api/messages/delete", map[string]any{"ids": ids[:1]}, nil, false); c != 403 {
		t.Errorf("delete without X-Moread: %d", c)
	}
}

func TestTossButton(t *testing.T) {
	f, m := withMailer(t)

	type button struct {
		Label, From string
		Do          []string
	}
	var b button
	f.do("GET", "/api/toss-button", nil, &b, false)
	if b.From != "default" || b.Label != "⇅ Toss" || len(b.Do) != 1 || b.Do[0] != "toss" {
		t.Errorf("default button: %+v", b)
	}
	// No data folder: nowhere to keep it.
	if c := f.do("PUT", "/api/toss-button", map[string]any{"label": "x", "do": []string{"toss"}}, nil, true); c != 500 {
		t.Errorf("set without a data folder: %d", c)
	}

	// The configuration's button, with a data folder.
	cfg := *f.cfg
	cfg.DataDir = t.TempDir()
	cfg.TossButton.Label = "Poll the boss"
	cfg.TossButton.Do = []string{"toss", "poll 2:5083/444 normal"}
	g, err := f.restart(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.login()
	g.do("GET", "/api/toss-button", nil, &b, false)
	if b.From != "config" || b.Label != "Poll the boss" {
		t.Errorf("configured button: %+v", b)
	}
	var res struct {
		Via  string
		Done []string
	}
	if c := g.do("POST", "/api/poke", nil, &res, true); c != 200 || len(res.Done) != 2 {
		t.Errorf("press: %d %+v", c, res)
	}
	if got := m.done(); len(got) != 2 || got[0] != "toss" || got[1] != "queue_poll 2:5083/444 normal" {
		t.Errorf("the mailer was asked: %v", got)
	}

	// Set on the page: it wins, and outlives a restart.
	if c := g.do("PUT", "/api/toss-button", map[string]any{"label": "Everything", "do": []string{"run backup", " ", "call 2:5083/444", "scan"}}, &b, true); c != 200 || b.From != "page" || len(b.Do) != 3 {
		t.Fatalf("set: %d %+v", c, b)
	}
	if c := g.do("PUT", "/api/toss-button", map[string]any{"label": "Bad", "do": []string{"poll nowhere"}}, nil, true); c != 400 {
		t.Errorf("set a bad step: %d", c)
	}
	h, err := g.restart(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.login()
	var me struct{ Toss button }
	h.do("GET", "/api/me", nil, &me, false)
	if me.Toss.From != "page" || me.Toss.Label != "Everything" {
		t.Errorf("after a restart: %+v", me.Toss)
	}
	h.do("POST", "/api/poke", nil, &res, true)
	if got := m.done(); strings.Join(got[2:], "; ") != "run backup; call_now 2:5083/444; force_scan" {
		t.Errorf("the mailer was asked: %v", got)
	}
	// A failing step stops the rest and says what was done.
	h.do("PUT", "/api/toss-button", map[string]any{"label": "x", "do": []string{"scan", "run nosuch", "toss"}}, nil, true)
	if c := h.do("POST", "/api/poke", nil, nil, true); c != 502 {
		t.Errorf("a failing step: %d", c)
	}
	if got := m.done(); len(got) != 7 || got[6] != "run nosuch" {
		t.Errorf("after a failing step: %v", got)
	}

	// Reset: back to the configuration's.
	if c := h.do("DELETE", "/api/toss-button", nil, &b, true); c != 200 || b.From != "config" {
		t.Errorf("reset: %d %+v", c, b)
	}
	if data, _ := os.ReadFile(filepath.Join(cfg.DataDir, SettingsFile)); strings.Contains(string(data), "toss_button") {
		t.Errorf("settings after reset: %s", data)
	}
}

func TestTossButtonWithoutMailer(t *testing.T) {
	f := setup(t)
	cfg := *f.cfg
	cfg.DataDir = t.TempDir()
	g, err := f.restart(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.login()
	if c := g.do("PUT", "/api/toss-button", map[string]any{"label": "Call", "do": []string{"call 2:5083/444"}}, nil, true); c != 400 {
		t.Errorf("a mailer step without a mailer: %d", c)
	}
	if c := g.do("PUT", "/api/toss-button", map[string]any{"label": "Poke", "do": []string{"toss"}}, nil, true); c != 200 {
		t.Errorf("toss without a mailer: %d", c)
	}
	var res struct{ Via string }
	if c := g.do("POST", "/api/poke", nil, &res, true); c != 200 || res.Via != "flag" {
		t.Errorf("press: %d %q", c, res.Via)
	}
}
