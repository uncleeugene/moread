package compose

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uncleeugene/moread/charset"
	"github.com/uncleeugene/motoss/ftn"
	"github.com/uncleeugene/motoss/msgbase"
)

// FTS-0001 attributes moread sets.
const (
	AttrPrivate  uint16 = 0x0001
	AttrCrash    uint16 = 0x0002
	AttrReceived uint16 = 0x0004
	AttrKillSent uint16 = 0x0080
	AttrLocal    uint16 = 0x0100
	AttrHold     uint16 = 0x0200
)

// Outgoing is a message as written: UTF-8 text, and what goes around it.
type Outgoing struct {
	AreaID  int64
	Netmail bool

	From, To, Subject string
	FromAddr, ToAddr  ftn.Addr
	// Body is the text the user wrote, lines ending in \n.
	Body string
	// Origin is the origin line's text (echomail only).
	Origin string
	// Charset is the CHRS identifier to send in; text that it cannot
	// represent goes out as UTF-8.
	Charset string

	MsgID     string
	Reply     string // MSGID of the message answered
	ReplyToID int64
	// Attr are attributes to set besides local (netmail: private, crash,
	// hold, kill/sent).
	Attr uint16

	PID, Tearline string
	Now           time.Time
}

// Build makes the stored form of a message (spec Section 8.2): kludges,
// body, tearline and origin, lines ending in CR, in the message's
// character set, with state local.
func Build(o Outgoing) (*msgbase.Message, error) {
	if o.MsgID == "" {
		return nil, errors.New("compose: no MSGID")
	}
	if o.Netmail && o.ToAddr.Zone == 0 {
		return nil, errors.New("netmail needs the addressee's address")
	}
	if strings.TrimSpace(o.To) == "" {
		return nil, errors.New("the message needs an addressee")
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}

	body := strings.ReplaceAll(o.Body, "\r\n", "\n")
	body = strings.TrimRight(body, " \t\n")
	enc, _ := charset.For(o.Charset)
	parts, chrs := enc.Encode(o.From, o.To, o.Subject, strings.ReplaceAll(body, "\n", "\r"), o.Origin)
	from, to, subj, text, origin := parts[0], parts[1], parts[2], parts[3], parts[4]

	_, offset := o.Now.Zone()
	tz := offset / 60

	var k bytes.Buffer
	if o.Netmail {
		fmt.Fprintf(&k, "\x01INTL %d:%d/%d %d:%d/%d\r", o.ToAddr.Zone, o.ToAddr.Net, o.ToAddr.Node,
			o.FromAddr.Zone, o.FromAddr.Net, o.FromAddr.Node)
		if o.FromAddr.Point != 0 {
			fmt.Fprintf(&k, "\x01FMPT %d\r", o.FromAddr.Point)
		}
		if o.ToAddr.Point != 0 {
			fmt.Fprintf(&k, "\x01TOPT %d\r", o.ToAddr.Point)
		}
	}
	fmt.Fprintf(&k, "\x01MSGID: %s\r", o.MsgID)
	if o.Reply != "" {
		fmt.Fprintf(&k, "\x01REPLY: %s\r", o.Reply)
	}
	if o.PID != "" {
		fmt.Fprintf(&k, "\x01PID: %s\r", o.PID)
	}
	if chrs != "" {
		fmt.Fprintf(&k, "\x01CHRS: %s\r", chrs)
	}
	fmt.Fprintf(&k, "\x01TZUTC: %s\r", tzutc(tz))
	k.Write(text)
	k.WriteString("\r\r")
	if o.Tearline != "" {
		fmt.Fprintf(&k, "--- %s\r", o.Tearline)
	} else {
		k.WriteString("---\r")
	}
	if !o.Netmail {
		// The origin line may be 79 characters long.
		tail := fmt.Sprintf(" (%s)", o.FromAddr)
		origin = truncate(origin, 79-len(" * Origin: ")-len(tail))
		fmt.Fprintf(&k, " * Origin: %s%s\r", origin, tail)
	}

	m := &msgbase.Message{
		AreaID:    o.AreaID,
		From:      truncate(from, 35),
		To:        truncate(to, 35),
		Subject:   truncate(subj, 71),
		OrigAddr:  o.FromAddr.String(),
		WrittenAt: o.Now.UTC(),
		TZOffset:  &tz,
		ArrivedAt: o.Now,
		Attr:      AttrLocal,
		Text:      k.Bytes(),
		Charset:   charset.Ident(chrs),
		MsgID:     o.MsgID,
		Reply:     o.Reply,
		ReplyToID: o.ReplyToID,
		State:     msgbase.LocalNew,
	}
	if o.Netmail {
		m.DestAddr = o.ToAddr.String()
		m.Attr |= o.Attr & (AttrPrivate | AttrCrash | AttrHold | AttrKillSent)
	}
	return m, nil
}

// ReSubject is the subject of a reply.
func ReSubject(s string) string {
	t := strings.TrimSpace(s)
	if len(t) >= 3 && strings.EqualFold(t[:3], "re:") {
		return t
	}
	return "Re: " + t
}

func tzutc(minutes int) string {
	sign := ""
	if minutes < 0 {
		sign, minutes = "-", -minutes
	}
	return fmt.Sprintf("%s%02d%02d", sign, minutes/60, minutes%60)
}

// truncate cuts b to n bytes without splitting a UTF-8 character.
func truncate(b []byte, n int) []byte {
	if n < 0 {
		n = 0
	}
	if len(b) <= n {
		return b
	}
	if utf8.Valid(b) {
		for n > 0 && !utf8.RuneStart(b[n]) {
			n--
		}
	}
	return b[:n]
}
