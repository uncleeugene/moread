package search

import (
	"sort"
	"strings"
	"unicode"

	"github.com/uncleeugene/moread/store"
	"github.com/uncleeugene/motoss/msgtext"
)

// searchShared searches the tosser's index in the message base (spec
// Section 5.6). The tosser indexes your own messages only when it exports
// them, so unsent ones are looked through here. The index is contentless:
// excerpts come from the messages.
func searchShared(st *store.Store, dec Decoder, q string, areaID int64, limit int) ([]Hit, error) {
	expr, words := Parse(q)
	if expr == "" {
		return nil, ErrEmpty
	}
	ids, err := st.SearchShared(expr, areaID, limit)
	if err != nil {
		return nil, err
	}
	local, err := matchUnsent(st, dec, words, areaID)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	for _, id := range local {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
	if len(ids) > limit {
		ids = ids[:limit]
	}
	rows, err := st.RowsByID(ids)
	if err != nil {
		return nil, err
	}
	snip := map[int64]string{}
	for _, r := range rows {
		snip[r.ID] = excerpt(bodyText(r, dec), words)
	}
	out := make([]Hit, 0, len(ids))
	for _, id := range ids {
		out = append(out, Hit{ID: id, Snippet: snip[id]})
	}
	return out, nil
}

// matchUnsent finds the unsent messages that contain every word (at the
// start of a word, as the index matches). Fields named in the query are not
// told apart here: there are only ever a few such messages.
func matchUnsent(st *store.Store, dec Decoder, words []string, areaID int64) ([]int64, error) {
	ids, err := st.LocalIDs()
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	rows, err := st.RowsByID(ids)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, r := range rows {
		if areaID != 0 && r.AreaID != areaID {
			continue
		}
		d := func(b []byte) string { return dec(b, r.Charset, r.AreaCharset) }
		text := strings.ToLower(Normalize(d(r.Subject) + "\n" + d(r.From) + "\n" + d(r.To) + "\n" + bodyText(r, dec)))
		all := true
		for _, w := range words {
			if wordAt(text, w) < 0 {
				all = false
				break
			}
		}
		if all {
			out = append(out, r.ID)
		}
	}
	return out, nil
}

// bodyText is a message's body and origin, decoded, one line each.
func bodyText(r store.IndexRow, dec Decoder) string {
	var b strings.Builder
	for _, l := range msgtext.Parse(r.Text).Lines {
		if l.Kind != msgtext.Body && l.Kind != msgtext.Origin {
			continue
		}
		raw := l.Raw
		if len(raw) > 0 && raw[0] == '\n' {
			raw = raw[1:]
		}
		b.WriteString(dec(raw, r.Charset, r.AreaCharset))
		b.WriteByte('\n')
	}
	return b.String()
}

// wordAt is the byte offset where w begins a word in text, or -1.
func wordAt(text, w string) int {
	for from := 0; ; {
		i := strings.Index(text[from:], w)
		if i < 0 {
			return -1
		}
		i += from
		if i == 0 {
			return 0
		}
		prev := []rune(text[:i])
		if p := prev[len(prev)-1]; !unicode.IsLetter(p) && !unicode.IsNumber(p) {
			return i
		}
		from = i + len(w)
	}
}

// excerpt is a short piece of text around the first word found, as the
// index's snippets look.
func excerpt(text string, words []string) string {
	runes := []rune(text)
	lower := []rune(strings.ToLower(Normalize(text)))
	if len(lower) != len(runes) { // lower-casing changed the length: no positions
		lower = runes
	}
	low := string(lower)
	at := -1
	for _, w := range words {
		if i := wordAt(low, w); i >= 0 {
			r := len([]rune(low[:i]))
			if at < 0 || r < at {
				at = r
			}
		}
	}
	if at < 0 {
		at = 0
	}
	start, end := at-50, at+110
	prefix, suffix := "…", "…"
	if start <= 0 {
		start, prefix = 0, ""
	}
	if end >= len(runes) {
		end, suffix = len(runes), ""
	}
	return prefix + strings.Join(strings.Fields(string(runes[start:end])), " ") + suffix
}
