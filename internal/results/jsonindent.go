package results

import (
	"bytes"
	"slices"
	"unicode/utf8"
)

const (
	// indentSlack is how many compact bytes past the limit are indented:
	// closing a prefix backs off to the last safe point (before a key or
	// an unfinished number), and the slack absorbs that.
	indentSlack = 4 << 10
	// lineBackoff is how far back a cut looks for a line break to end on.
	lineBackoff = 4 << 10
)

// IndentedRow is one row's JSON as IndentRowJSON writes it, cut to a byte
// limit.
type IndentedRow struct {
	Text         string // the row laid out and cut to at most the limit, on a rune boundary
	Cut          bool   // Text stops before the end of the row
	CompactBytes int    // length of the row's AppendRowJSON encoding
}

// IndentRowJSONLimit returns the row laid out at cols columns as
// IndentRowJSON does, cut to at most limit bytes, laying out only about
// limit plus a few KiB of the compact encoding. A cut ends at a line
// break when one lies in the last 4 KiB before the limit, otherwise on a
// rune boundary.
//
// When the compact encoding is within limit plus that slack, Text is a
// prefix of IndentRowJSON's output. A longer row is laid out from a
// prefix of its compact encoding, closed off, so the containers open at
// the cut may be laid out differently than in the whole row (a table's
// columns sized to the rows shown, say). Either way, Text holds the
// row's values in order and differs from a prefix of AppendRowJSON's
// output only in whitespace.
func IndentRowJSONLimit(fields []Field, row []any, limit, cols int) IndentedRow {
	return indentRowJSONLimit(fields, row, limit, cols, indentSlack)
}

func indentRowJSONLimit(fields []Field, row []any, limit, cols, slack int) IndentedRow {
	limit = max(limit, 0)
	compact := AppendRowJSON(nil, fields, row)
	out := IndentedRow{CompactBytes: len(compact)}

	if len(compact) <= limit+slack {
		b, err := formatJSON(compact, cols)
		if err != nil {
			return cutPlain(compact, limit, out) // the encoder emits valid JSON, so only the output bound gets here
		}

		if len(b) <= limit {
			out.Text = string(b)

			return out
		}

		out.Text, out.Cut = string(cutText(b, limit)), true

		return out
	}

	text, ok := indentPrefix(compact[:limit+slack], cols)
	if !ok {
		return cutPlain(compact, limit, out) // unreachable, as above
	}

	// The compact prefix alone is longer than limit, so the row's layout
	// is too: this is always a cut.
	out.Text, out.Cut = string(cutText(text, limit)), true

	return out
}

// cutPlain is the defensive fallback: the compact encoding cut to limit.
func cutPlain(compact []byte, limit int, out IndentedRow) IndentedRow {
	if len(compact) <= limit {
		out.Text = string(compact)

		return out
	}

	n := limit
	for n > 0 && !utf8.RuneStart(compact[n]) {
		n--
	}

	out.Text, out.Cut = string(compact[:n]), true

	return out
}

// cutText cuts b to at most limit bytes on a rune boundary, then at the
// last line break in the final lineBackoff bytes, if there is one.
func cutText(b []byte, limit int) []byte {
	n := min(limit, len(b))
	for n > 0 && n < len(b) && !utf8.RuneStart(b[n]) {
		n--
	}

	from := max(0, n-lineBackoff)
	if i := bytes.LastIndexByte(b[from:n], '\n'); i >= 0 {
		n = from + i
	}

	return b[:n]
}

// completeRunes returns len(p) without a trailing incomplete rune.
func completeRunes(p []byte) int {
	n := len(p)
	for k := n - 1; k >= 0 && k >= n-utf8.UTFMax; k-- {
		if utf8.RuneStart(p[k]) {
			if !utf8.FullRune(p[k:n]) {
				return k
			}

			return n
		}
	}

	return n
}

// indentPrefix lays out a prefix of compact JSON: it closes the prefix,
// lays that out at cols columns, and strips the synthetic closers again.
// The result holds the prefix's values, but the containers open at the
// cut are laid out as though they ended there.
func indentPrefix(p []byte, cols int) ([]byte, bool) {
	n, closers, ok := closeJSONPrefix(p)
	if !ok {
		return nil, false
	}

	in := make([]byte, 0, n+len(closers))
	in = append(append(in, p[:n]...), closers...)

	b, err := formatJSON(in, cols)
	if err != nil {
		return nil, false
	}

	return stripClosers(b, closers), true
}

// closeJSONPrefix finds the longest usable part p[:n] of a prefix of
// compact JSON and the closers that make p[:n]+closers valid JSON. A cut
// inside a value string keeps the string's start; a cut inside a key or a
// number, or after ':' or ',', backs off to the last complete value or
// opener. ok is false when p is not a JSON prefix.
func closeJSONPrefix(p []byte) (n int, closers []byte, ok bool) {
	var s prefixScanner
	if !s.scan(p) {
		return 0, nil, false
	}

	if s.inStr && !s.isKey {
		n = len(p)
		if s.esc > 0 {
			n = s.escStart
		}

		n = completeRunes(p[:n])

		return n, append([]byte{'"'}, s.closers()...), true
	}

	var r prefixScanner
	if !r.scan(p[:s.lastSafe]) {
		return 0, nil, false
	}

	return s.lastSafe, r.closers(), true
}

type prefixFrame struct{ obj, expectKey bool }

// prefixScanner tracks containers and strings over compact JSON.
type prefixScanner struct {
	stack    []prefixFrame
	inStr    bool
	isKey    bool // the open string is an object key
	esc      int  // bytes left in an escape (1 after '\', 4 after "\u")
	escStart int  // index of the open escape's '\'
	lastSafe int  // length of the longest prefix that ends after a whole value or an opener
}

// scan feeds p and reports whether it is a plausible JSON prefix.
func (s *prefixScanner) scan(p []byte) bool {
	for i, c := range p {
		if s.inStr {
			s.stepString(i, c)

			continue
		}

		if !s.step(p, i, c) {
			return false
		}
	}

	return true
}

func (s *prefixScanner) stepString(i int, c byte) {
	if s.esc > 0 {
		if s.esc == 1 && c == 'u' {
			s.esc = 5
		}

		s.esc--

		return
	}

	switch c {
	case '\\':
		s.esc, s.escStart = 1, i
	case '"':
		s.inStr = false
		if !s.isKey {
			s.lastSafe = i + 1
		}
	}
}

func (s *prefixScanner) step(p []byte, i int, c byte) bool {
	switch c {
	case '"':
		s.inStr = true
		top := s.top()
		s.isKey = top != nil && top.obj && top.expectKey
	case '{', '[':
		s.stack = append(s.stack, prefixFrame{obj: c == '{', expectKey: c == '{'})
		s.lastSafe = i + 1
	case '}', ']':
		if len(s.stack) == 0 {
			return false
		}

		s.stack = s.stack[:len(s.stack)-1]
		s.lastSafe = i + 1
	case ':', ',':
		top := s.top()
		if top == nil {
			return false
		}

		top.expectKey = c == ',' && top.obj
	case ' ', '\t', '\n', '\r':
	default: // a number or literal byte: safe when the next byte ends it
		if i+1 < len(p) && isValueEnd(p[i+1]) {
			s.lastSafe = i + 1
		}
	}

	return true
}

func (s *prefixScanner) top() *prefixFrame {
	if len(s.stack) == 0 {
		return nil
	}

	return &s.stack[len(s.stack)-1]
}

func (s *prefixScanner) closers() []byte {
	out := make([]byte, 0, len(s.stack))
	for _, f := range slices.Backward(s.stack) {
		if f.obj {
			out = append(out, '}')
		} else {
			out = append(out, ']')
		}
	}

	return out
}

func isValueEnd(c byte) bool {
	switch c {
	case ',', '}', ']', ' ', '\t', '\n', '\r':
		return true
	}

	return false
}

// stripClosers removes the synthetic closers closeJSONPrefix added (and
// the whitespace the layout put before them) from the end of out. A
// synthetic quote goes last, so a cut string shows as `"abc`.
func stripClosers(out, closers []byte) []byte {
	k, quote := 0, false

	for _, c := range closers {
		if c == '"' {
			quote = true
		} else {
			k++
		}
	}

	n := len(out)
	for n > 0 && k > 0 {
		if c := out[n-1]; c == '}' || c == ']' {
			k--
		}

		n--
	}

	for n > 0 && isSpace(out[n-1]) {
		n--
	}

	if quote && n > 0 {
		n--
	}

	return out[:n]
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
