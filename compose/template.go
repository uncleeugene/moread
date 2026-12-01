// Package compose prepares drafts (templates, quoting) and turns a written
// message into the bytes the message base stores.
package compose

import (
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// DefaultTemplate is used when no template file is configured. It follows
// GoldED's template language, as gossiped does.
const DefaultTemplate = `@Moved* Answering a msg posted in area @OEcho.
@Moved
Hello @pseudo!
@New
@Position
@Quoted@ODate @OTime, @OName wrote to @DName:
@Quoted
@Quote

@CFName
`

// Template is a parsed template: its lines without comments.
type Template []string

// LoadTemplate reads a GoldED-style template file; an empty path gives
// the default template.
func LoadTemplate(path string) (Template, error) {
	text := DefaultTemplate
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		text = string(b)
	}
	return ParseTemplate(text), nil
}

// ParseTemplate splits a template into lines, leaving out comments.
func ParseTemplate(text string) Template {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var t Template
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if strings.HasPrefix(l, ";") {
			continue
		}
		t = append(t, strings.TrimRight(l, " \t\r"))
	}
	return t
}

// Mode is what a draft is for.
type Mode int

const (
	New Mode = iota
	Reply
	Forward
)

// Vars are the values of the template's tokens.
type Vars struct {
	CName, CAddr string // you
	// Pseudo is whom you are writing to (@pseudo).
	Pseudo string
	// DName is the addressee of the original message in a reply or
	// forward, and of the new message otherwise.
	DName               string
	OName, OAddr, OEcho string // the original message
	ODate               time.Time
	Subject             string
	Now                 time.Time
	Quote, Message      []string // the quoted and the forwarded original
	// Moved is a reply written in another area than the original's
	// (GoldED's move-reply, and netmail replies to echomail): the
	// template's @Moved lines say where the original is.
	Moved bool
}

// sections are the line prefixes that select lines by mode; any other
// line that starts with "@" and is not a token is a directive moread does
// not use (@LoadLanguage...), and is left out.
var sections = []string{"@Quoted", "@Quote", "@Position", "@New", "@Forward", "@Moved", "@Changed", "@Message"}

var tokenRE = regexp.MustCompile(`^@(pseudo|CFName|CLName|CName|CAddr|CDate|CTime|DFName|DLName|DName|OFName|OLName|OName|OAddr|ODate|OTime|OEcho|Subject)`)

// Render fills in the template. It returns the lines and the line where
// the cursor goes (-1 if the template does not say).
func (t Template) Render(mode Mode, v Vars) (lines []string, cursor int) {
	r := strings.NewReplacer(
		"@pseudo", firstName(v.Pseudo),
		"@CFName", firstName(v.CName), "@CLName", lastName(v.CName), "@CName", v.CName,
		"@CAddr", v.CAddr,
		"@CDate", v.Now.Format("02 Jan 06"), "@CTime", v.Now.Format("15:04:05"),
		"@DFName", firstName(v.DName), "@DLName", lastName(v.DName), "@DName", v.DName,
		"@OFName", firstName(v.OName), "@OLName", lastName(v.OName), "@OName", v.OName,
		"@OAddr", v.OAddr, "@OEcho", v.OEcho,
		"@ODate", v.ODate.Format("02 Jan 06"), "@OTime", v.ODate.Format("15:04:05"),
		"@Subject", v.Subject,
	)
	cursor = -1
	emit := func(rest string) {
		if strings.HasPrefix(rest, "@Position") {
			cursor = len(lines)
			rest = strings.TrimPrefix(rest, "@Position")
		}
		lines = append(lines, r.Replace(rest))
	}
	for _, l := range t {
		if !strings.HasPrefix(l, "@") || tokenRE.MatchString(l) {
			emit(l)
			continue
		}
		sec := ""
		for _, s := range sections {
			if strings.HasPrefix(l, s) {
				sec = s
				break
			}
		}
		rest := strings.TrimPrefix(l, sec)
		switch sec {
		case "@Position":
			emit(l)
		case "@New":
			if mode == New {
				emit(rest)
			}
		case "@Moved":
			if mode == Reply && v.Moved {
				emit(rest)
			}
		case "@Quoted":
			if mode == Reply {
				emit(rest)
			}
		case "@Quote":
			if mode == Reply {
				lines = append(lines, v.Quote...)
			}
		case "@Forward":
			if mode == Forward {
				emit(rest)
			}
		case "@Message":
			if mode == Forward {
				lines = append(lines, v.Message...)
			}
		}
	}
	// Collapse runs of empty lines the skipped sections leave behind.
	var out []string
	newCursor := cursor
	for i, l := range lines {
		if l == "" && len(out) > 0 && out[len(out)-1] == "" && i != cursor {
			if i < cursor {
				newCursor--
			}
			continue
		}
		out = append(out, l)
	}
	return out, newCursor
}

func firstName(name string) string {
	f := strings.Fields(name)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

func lastName(name string) string {
	f := strings.Fields(name)
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

// Initials are the quote initials of a name: the first letter of each
// word, at most three ("Eugene Erokhin" → "EE").
func Initials(name string) string {
	var b strings.Builder
	n := 0
	for _, w := range strings.Fields(name) {
		r, _ := utf8.DecodeRuneInString(w)
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			continue
		}
		b.WriteRune(r)
		if n++; n == 3 {
			break
		}
	}
	return b.String()
}
