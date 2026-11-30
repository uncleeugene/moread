package compose

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var quoteMarkRE = regexp.MustCompile(`>+`)

// Quote quotes the body lines of a message from author in the FidoNet way
// (FSC-0032): " EE> text", and a line already quoted as " AB> text"
// becomes " AB>> text". Lines are wrapped to margin characters (0: no
// wrapping); empty lines stay empty.
func Quote(body []string, author string, margin int) []string {
	initials := Initials(author)
	var out []string
	for _, l := range body {
		l = strings.TrimRight(l, " \t")
		ind := quoteMarkRE.FindStringIndex(l)
		if strings.TrimSpace(l) == "" || (ind != nil && strings.TrimSpace(l[ind[1]:]) == "") {
			out = append(out, "")
			continue
		}
		var prefix, text string
		lt := strings.Index(l, "<")
		if ind != nil && utf8.RuneCountInString(l[:ind[0]]) < 6 && (lt == -1 || lt > ind[1]) &&
			!strings.ContainsAny(strings.TrimSpace(l[:ind[0]]), " \t") {
			// Already a quote: add one more level to its marker.
			prefix = " " + strings.TrimLeft(l[:ind[0]], " ") + l[ind[0]:ind[1]] + "> "
			text = strings.TrimPrefix(l[ind[1]:], " ")
		} else {
			prefix = " " + initials + "> "
			text = strings.TrimPrefix(l, " ")
		}
		out = append(out, wrapQuote(prefix, text, margin)...)
	}
	// No empty lines at either end.
	for len(out) > 0 && out[0] == "" {
		out = out[1:]
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// wrapQuote wraps text after prefix to margin characters, at spaces where
// it can.
func wrapQuote(prefix, text string, margin int) []string {
	avail := margin - utf8.RuneCountInString(prefix)
	if margin <= 0 || avail < 10 || utf8.RuneCountInString(text) <= avail {
		return []string{prefix + text}
	}
	runes := []rune(text)
	var out []string
	for len(runes) > avail {
		cut := avail
		if runes[avail] != ' ' {
			for i := avail - 1; i > 0; i-- {
				if runes[i] == ' ' {
					cut = i
					break
				}
			}
		}
		out = append(out, prefix+strings.TrimRight(string(runes[:cut]), " "))
		runes = runes[cut:]
		for len(runes) > 0 && runes[0] == ' ' {
			runes = runes[1:]
		}
	}
	if len(runes) > 0 {
		out = append(out, prefix+string(runes))
	}
	return out
}

// QuoteLevel tells how deep a displayed line is quoted (0: not a quote),
// for colouring quotes by level.
func QuoteLevel(l string) int {
	ind := quoteMarkRE.FindStringIndex(l)
	if ind == nil || utf8.RuneCountInString(l[:ind[0]]) >= 6 {
		return 0
	}
	pre := strings.TrimSpace(l[:ind[0]])
	if strings.ContainsAny(pre, " \t<") {
		return 0
	}
	return ind[1] - ind[0]
}
