package compose

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/uncleeugene/motoss/ftn"
	"github.com/uncleeugene/motoss/msgbase"
)

func TestInitials(t *testing.T) {
	for in, want := range map[string]string{
		"Eugene Erokhin":       "EE",
		"Alexander N. Skovpen": "ANS",
		"Евгений Ерохин":       "ЕЕ",
		"  sysop  ":            "s",
		"A B C D":              "ABC",
		"":                     "",
	} {
		if got := Initials(in); got != want {
			t.Errorf("Initials(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQuote(t *testing.T) {
	body := []string{
		"",
		"Hello All!",
		" AB> earlier quote",
		" AB>> deeper",
		"",
		"Some text with a < sign > here",
		"",
	}
	got := Quote(body, "Eugene Erokhin", 0)
	want := []string{
		" EE> Hello All!",
		" AB>> earlier quote",
		" AB>>> deeper",
		"",
		" EE> Some text with a < sign > here",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Quote:\n got %q\nwant %q", got, want)
	}
}

func TestQuoteWraps(t *testing.T) {
	long := strings.Repeat("word ", 30)
	got := Quote([]string{long}, "Eugene Erokhin", 40)
	if len(got) < 4 {
		t.Fatalf("not wrapped: %q", got)
	}
	for _, l := range got {
		if !strings.HasPrefix(l, " EE> ") || len([]rune(l)) > 40 {
			t.Errorf("bad wrapped line %q", l)
		}
	}
}

func TestQuoteLevel(t *testing.T) {
	for in, want := range map[string]int{
		" EE> text":     1,
		" AB>> text":    2,
		">>> text":      3,
		"plain text":    0,
		"a -> b":        0,
		"some text > b": 0,
	} {
		if got := QuoteLevel(in); got != want {
			t.Errorf("QuoteLevel(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestTemplateReply(t *testing.T) {
	tpl := ParseTemplate(DefaultTemplate)
	lines, cursor := tpl.Render(Reply, Vars{
		CName: "Eugene Erokhin", Pseudo: "Ivan Petrov", DName: "All", OName: "Ivan Petrov",
		ODate: time.Date(2026, 11, 27, 14, 2, 11, 0, time.UTC),
		Quote: []string{" IP> Hi"},
	})
	want := []string{
		"Hello Ivan!",
		"",
		"27 Nov 26 14:02:11, Ivan Petrov wrote to All:",
		"",
		" IP> Hi",
		"",
		"Eugene",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("Render reply:\n got %q\nwant %q", lines, want)
	}
	if cursor != 1 {
		t.Errorf("cursor = %d, want 1", cursor)
	}
}

func TestTemplateNewAndGoldED(t *testing.T) {
	// The template gossiped ships, in GoldED's language with comments and
	// a @LoadLanguage directive.
	tpl := ParseTemplate(";comment\n@LoadLanguage gedlngus.cfg\nHello @pseudo!\n@New\n@Position\n@Quoted@ODate, @OName wrote:\n@Quote\n\n@CFName\n")
	lines, cursor := tpl.Render(New, Vars{CName: "Eugene Erokhin", Pseudo: "All", DName: "All"})
	want := []string{"Hello All!", "", "", "Eugene"}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("Render new:\n got %q\nwant %q", lines, want)
	}
	if cursor != 2 {
		t.Errorf("cursor = %d, want 2", cursor)
	}
}

func TestBuildEcho(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.FixedZone("ALMT", 5*3600))
	m, err := Build(Outgoing{
		AreaID: 7, From: "Eugene Erokhin", To: "All", Subject: "Привет",
		FromAddr: ftn.Addr{Zone: 2, Net: 5083, Node: 85},
		Body:     "Привет всем!\n\nЭто тест.\n\n\n", Origin: "Jazz Station",
		Charset: "CP866", MsgID: "2:5083/85 6a1f00c2", Reply: "2:5020/1 12345678",
		PID: "moread 0.1.0", Tearline: "moread 0.1.0", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(m.Text)
	for _, want := range []string{
		"\x01MSGID: 2:5083/85 6a1f00c2\r",
		"\x01REPLY: 2:5020/1 12345678\r",
		"\x01PID: moread 0.1.0\r",
		"\x01CHRS: CP866 2\r",
		"\x01TZUTC: 0500\r",
		"\r--- moread 0.1.0\r * Origin: Jazz Station (2:5083/85)\r",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%q", want, text)
		}
	}
	if strings.Contains(text, "\n") {
		t.Error("text contains LF")
	}
	if strings.Contains(text, "SEEN-BY") || strings.Contains(text, "PATH") {
		t.Error("text contains SEEN-BY or PATH")
	}
	// CP866: "П" is 0x8F.
	if !bytes.Equal(m.Subject[:1], []byte{0x8F}) {
		t.Errorf("subject not CP866: % x", m.Subject)
	}
	if m.Charset != "CP866" || m.State != msgbase.LocalNew || m.Attr != AttrLocal || m.DestAddr != "" {
		t.Errorf("fields: charset %q state %q attr %x dest %q", m.Charset, m.State, m.Attr, m.DestAddr)
	}
	if m.OrigAddr != "2:5083/85" || *m.TZOffset != 300 || !m.WrittenAt.Equal(now) {
		t.Errorf("orig %q tz %d written %v", m.OrigAddr, *m.TZOffset, m.WrittenAt)
	}
}

func TestBuildNetmailUTF8Fallback(t *testing.T) {
	m, err := Build(Outgoing{
		AreaID: 1, Netmail: true, From: "Eugene Erokhin", To: "Areafix", Subject: "%LIST",
		FromAddr: ftn.Addr{Zone: 2, Net: 5083, Node: 85, Point: 1},
		ToAddr:   ftn.Addr{Zone: 2, Net: 5083, Node: 444},
		Body:     "日本語", Charset: "CP866", MsgID: "2:5083/85.1 00000001",
		Attr: AttrPrivate | AttrCrash,
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(m.Text)
	for _, want := range []string{"\x01INTL 2:5083/444 2:5083/85\r", "\x01FMPT 1\r", "\x01CHRS: UTF-8 4\r", "日本語"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%q", want, text)
		}
	}
	if strings.Contains(text, "TOPT") || strings.Contains(text, "Origin") {
		t.Errorf("unexpected TOPT or origin:\n%q", text)
	}
	if m.DestAddr != "2:5083/444" || m.Attr != AttrLocal|AttrPrivate|AttrCrash || m.Charset != "UTF-8" {
		t.Errorf("dest %q attr %x charset %q", m.DestAddr, m.Attr, m.Charset)
	}
}

func TestBuildASCIIHasNoCHRS(t *testing.T) {
	m, err := Build(Outgoing{AreaID: 1, From: "A", To: "All", Body: "hi", Charset: "CP866", MsgID: "1:1/1 1",
		FromAddr: ftn.Addr{Zone: 1, Net: 1, Node: 1}, Origin: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(m.Text), "CHRS") || m.Charset != "" {
		t.Errorf("ASCII message got a charset: %q", m.Text)
	}
}

func TestReSubject(t *testing.T) {
	for in, want := range map[string]string{"Hello": "Re: Hello", "Re: Hello": "Re: Hello", "RE:x": "RE:x", "": "Re: "} {
		if got := ReSubject(in); got != want {
			t.Errorf("ReSubject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTemplateMoved(t *testing.T) {
	tpl := ParseTemplate(DefaultTemplate)
	v := Vars{CName: "Eugene Erokhin", Pseudo: "Ivan Petrov", DName: "All", OName: "Ivan Petrov",
		OEcho: "RU.TEST", Quote: []string{" IP> Hi"}}
	lines, _ := tpl.Render(Reply, v)
	if strings.Contains(strings.Join(lines, "\n"), "Answering") {
		t.Errorf("an ordinary reply says it moved:\n%s", strings.Join(lines, "\n"))
	}
	v.Moved = true
	lines, cursor := tpl.Render(Reply, v)
	if lines[0] != "* Answering a msg posted in area RU.TEST." || lines[1] != "" || lines[2] != "Hello Ivan!" {
		t.Errorf("moved reply:\n%s", strings.Join(lines, "\n"))
	}
	if cursor != 3 {
		t.Errorf("cursor %d, want 3", cursor)
	}
	// New messages never say it, even with Moved set.
	lines, _ = tpl.Render(New, v)
	if strings.Contains(strings.Join(lines, "\n"), "Answering") {
		t.Error("a new message says it moved")
	}
	// gossiped's own template writes it the GoldED way.
	g := ParseTemplate("@Moved\n@Moved*** Answering a msg posted in area @OEcho.\n@Moved\nHello @pseudo!\n")
	lines, _ = g.Render(Reply, v)
	if strings.Join(lines, "|") != "|*** Answering a msg posted in area RU.TEST.||Hello Ivan!" {
		t.Errorf("gossiped template: %q", lines)
	}
}
