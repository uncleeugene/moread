// Package charset converts FTN message bytes to and from UTF-8 using the
// FTS-5003 CHRS identifiers (CP866, KOI8-R, LATIN-1, ...).
package charset

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
)

// lookup maps a CHRS identifier (upper case, "_" as "-") to its encoding
// and to the CHRS kludge value written for it. A nil encoding means UTF-8.
func lookup(name string) (enc encoding.Encoding, chrs string, ok bool) {
	switch strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(name), "_", "-")) {
	case "CP866", "IBM866", "+7-FIDO", "+7", "CP848", "RUSSIAN":
		return charmap.CodePage866, "CP866 2", true
	case "CP437", "IBMPC":
		return charmap.CodePage437, "CP437 2", true
	case "CP850":
		return charmap.CodePage850, "CP850 2", true
	case "CP852":
		return charmap.CodePage852, "CP852 2", true
	case "CP1250", "WINDOWS-1250":
		return charmap.Windows1250, "CP1250 2", true
	case "CP1251", "WINDOWS-1251":
		return charmap.Windows1251, "CP1251 2", true
	case "CP1252", "WINDOWS-1252":
		return charmap.Windows1252, "CP1252 2", true
	case "CP10000", "MAC":
		return charmap.Macintosh, "CP10000 2", true
	case "KOI8-R", "KOI8":
		return charmap.KOI8R, "KOI8-R 2", true
	case "KOI8-U":
		return charmap.KOI8U, "KOI8-U 2", true
	case "LATIN-1", "ISO-8859-1", "LATIN1", "ASCII":
		return charmap.ISO8859_1, "LATIN-1 2", true
	case "LATIN-2", "ISO-8859-2":
		return charmap.ISO8859_2, "LATIN-2 2", true
	case "LATIN-5", "ISO-8859-5":
		return charmap.ISO8859_5, "LATIN-5 2", true
	case "LATIN-9", "ISO-8859-15":
		return charmap.ISO8859_15, "LATIN-9 2", true
	case "UTF-8", "UTF8":
		return nil, "UTF-8 4", true
	}
	return nil, "", false
}

// Known reports whether name is a character set this package converts.
func Known(name string) bool {
	_, _, ok := lookup(name)
	return ok
}

// Decode turns bytes in the named character set into UTF-8. An unknown or
// empty name falls back to fallback; bytes that are valid UTF-8 in a
// message that says nothing about its charset are taken as UTF-8.
func Decode(b []byte, name, fallback string) string {
	if name == "" {
		if isASCII(b) {
			return string(b)
		}
		name = fallback
	}
	enc, _, ok := lookup(name)
	if !ok {
		if utf8.Valid(b) {
			return string(b)
		}
		enc, _, ok = lookup(fallback)
		if !ok {
			enc = charmap.ISO8859_1
		}
	}
	if enc == nil { // UTF-8
		return strings.ToValidUTF8(string(b), "�")
	}
	s, err := enc.NewDecoder().Bytes(b)
	if err != nil {
		return string(b)
	}
	return string(s)
}

// Encoder converts the parts of one message to a single character set.
type Encoder struct {
	enc  encoding.Encoding
	chrs string
}

// For returns the encoder for a CHRS identifier. ok is false for names it
// does not know.
func For(name string) (e Encoder, ok bool) {
	enc, chrs, ok := lookup(name)
	return Encoder{enc: enc, chrs: chrs}, ok
}

// Encode converts every part with e. If any part cannot be represented,
// all parts are returned as UTF-8 and chrs is "UTF-8 4". chrs is "" when
// everything is plain ASCII.
func (e Encoder) Encode(parts ...string) (out [][]byte, chrs string) {
	out = make([][]byte, len(parts))
	ascii := true
	for i, p := range parts {
		out[i] = []byte(p)
		if !isASCII(out[i]) {
			ascii = false
		}
	}
	if ascii {
		return out, ""
	}
	if e.enc == nil {
		return out, "UTF-8 4"
	}
	conv := make([][]byte, len(parts))
	for i, p := range parts {
		b, err := e.enc.NewEncoder().Bytes([]byte(p))
		if err != nil {
			return out, "UTF-8 4"
		}
		conv[i] = b
	}
	return conv, e.chrs
}

// Ident returns the identifier part of a CHRS value ("CP866" of "CP866 2").
func Ident(chrs string) string {
	f := strings.Fields(chrs)
	if len(f) == 0 {
		return ""
	}
	return strings.ToUpper(f[0])
}

func isASCII(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}
