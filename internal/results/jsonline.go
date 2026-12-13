package results

import (
	"encoding/base64"
	"encoding/json"
	"unicode/utf8"
	"unsafe"
)

// RowJSONLine returns the start of one row's compact JSON line: head is
// the first maxRunes runes of AppendRowJSON's output, byte for byte, and
// more is how many runes follow it. The runes after the cut are counted,
// never kept, so a row with a 64 MiB STRING, BYTES or JSON value costs
// one or two passes over it and about 4 × maxRunes bytes. A JSON-typed
// value is validated and compacted in place, never copied.
func RowJSONLine(fields []Field, row []any, maxRunes int) (head []byte, more int64) {
	left := max(maxRunes, 0)
	var out []byte
	if capHint := estimateLineCap(fields, row, left); capHint > 0 {
		out = make([]byte, 0, capHint)
	}

	w := lineWriter{head: out, left: left}
	w.putStruct(fields, row)

	return w.head, w.more
}

// maxPresizeBytes caps RowJSONLine's upfront head allocation so a caller
// passing a huge maxRunes on a short row never over-allocates.
const maxPresizeBytes = 64 << 10

func estimateLineCap(fields []Field, row []any, maxRunes int) int {
	if maxRunes <= 0 {
		return 0
	}

	// Allow 25% UTF-8 headroom over maxRunes when the row's payload exceeds maxRunes.
	limit := min(maxRunes+maxRunes/4+16, maxPresizeBytes)
	est := 2 // '{' and '}'

	for i, f := range fields {
		est += len(f.Name) + 4 // quotes, colon, comma
		if i < len(row) {
			switch x := row[i].(type) {
			case nil:
				est += 4
			case string:
				est += len(x) + 2
			case []byte:
				est += base64.StdEncoding.EncodedLen(len(x)) + 2
			case []any:
				est += 16 * len(x)
			default:
				est += 16
			}
		} else {
			est += 4
		}

		if est >= limit {
			return limit
		}
	}

	return min(est+16, limit)
}

// lineWriter keeps the first runes of a JSON line and counts the rest.
type lineWriter struct {
	head []byte
	left int   // runes head may still take
	more int64 // runes after the cut
}

func (w *lineWriter) putByte(c byte) {
	if w.left > 0 {
		w.head = append(w.head, c)
		w.left--

		return
	}

	w.more++
}

// put adds b's runes to the head while it has room and counts the rest.
// An invalid byte is one rune, written as U+FFFD as AppendRowJSON writes
// it, so the count is the same and nothing past the head is copied.
func (w *lineWriter) put(b []byte) {
	if w.left > 0 {
		i, from := 0, 0
		for i < len(b) && w.left > 0 {
			if b[i] < utf8.RuneSelf {
				i++
			} else {
				r, n := utf8.DecodeRune(b[i:])
				if r == utf8.RuneError && n == 1 {
					w.head = append(append(w.head, b[from:i]...), "�"...)
					from = i + 1
				}

				i += n
			}

			w.left--
		}

		w.head = append(w.head, b[from:i]...)
		b = b[i:]
	}

	if len(b) > 0 {
		// RuneCountInString: RuneCount copies a non-ASCII tail into a string.
		w.more += int64(utf8.RuneCountInString(unsafe.String(unsafe.SliceData(b), len(b))))
	}
}

func (w *lineWriter) putStruct(fields []Field, vals []any) {
	w.putByte('{')

	for i, f := range fields {
		if i > 0 {
			w.putByte(',')
		}

		w.putString(f.Name)
		w.putByte(':')

		var v any
		if i < len(vals) {
			v = vals[i]
		}

		if f.Repeated {
			items, _ := v.([]any)
			w.putByte('[')

			for j, it := range items {
				if j > 0 {
					w.putByte(',')
				}

				w.putValue(f, it)
			}

			w.putByte(']')

			continue
		}

		w.putValue(f, v)
	}

	w.putByte('}')
}

// putValue follows appendValue; the values that can be large (STRING,
// BYTES, JSON, STRUCT) take their own paths, the rest are encoded whole.
func (w *lineWriter) putValue(f Field, v any) {
	switch x := v.(type) {
	case []any:
		if IsStructType(f.Type) {
			w.putStruct(f.Fields, x)

			return
		}
	case []byte:
		w.putBytes(x)

		return
	case string:
		// AppendRowJSON compacts a valid JSON value and quotes any other.
		if f.Type == TypeJSON && json.Valid(stringBytes(x)) {
			w.putCompact(x)

			return
		}

		w.putString(x)

		return
	}

	var scratch [64]byte
	if b, ok := appendScalarJSON(scratch[:0], v); ok {
		w.put(b)

		return
	}

	w.put(appendValue(nil, f, v))
}

// putString encodes s as appendString does. Each input rune encodes to at
// least one output rune, so the head needs at most its first w.left input
// runes; chunking into <= 128 runes keeps scratch on the stack and stops
// encoding as soon as escapes fill w.left.
func (w *lineWriter) putString(s string) {
	w.putByte('"')

	if len(s) > 0 && w.left > 0 {
		var scratch [1024]byte
		for len(s) > 0 && w.left > 0 {
			end := runePrefix(s, min(w.left, 128))
			b := appendString(scratch[:0], s[:end])
			w.put(b[1 : len(b)-1])
			s = s[end:]
		}
	}

	if len(s) > 0 {
		w.more += escapedRunes(s)
	}

	w.putByte('"')
}

// putCompact puts valid JSON text s as json.Compact writes it: the
// whitespace outside strings is dropped, everything else kept byte for
// byte (Compact escapes nothing; put writes U+FFFD for an invalid byte,
// as AppendRowJSON does). The runs between whitespace go to put
// as they are; each split falls on an ASCII byte, a rune boundary.
func (w *lineWriter) putCompact(s string) {
	inStr, esc, start := false, false, 0

	for i := range len(s) {
		c := s[i]

		switch {
		case esc:
			esc = false
		case inStr && c == '\\':
			esc = true
		case inStr:
			inStr = c != '"'
		case c == '"':
			inStr = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			w.put(stringBytes(s[start:i]))
			start = i + 1
		}
	}

	w.put(stringBytes(s[start:]))
}

// stringBytes views s as bytes without copying it, for readers that
// neither write to nor keep the slice (json.Valid, put).
func stringBytes(s string) []byte {
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// putBytes encodes b as standard base64 in quotes, encoding only the
// whole 3-byte groups the head needs in stack-sized chunks.
func (w *lineWriter) putBytes(b []byte) {
	w.putByte('"')

	n := base64.StdEncoding.EncodedLen(len(b))
	if w.left > 0 {
		var scratch [1024]byte
		take := min(len(b), (w.left+3)/4*3)
		rem := b[:take]
		for len(rem) > 0 && w.left > 0 {
			chunk := min(len(rem), 765) // 765 B -> 1020 B base64 <= 1024 B stack scratch
			if chunk < len(rem) {
				chunk = chunk / 3 * 3
			}

			enc := base64.StdEncoding.AppendEncode(scratch[:0], rem[:chunk])
			w.put(enc)
			n -= len(enc)
			rem = rem[chunk:]
		}
	}

	w.more += int64(n)
	w.putByte('"')
}

// runePrefix returns the byte length of s's first n runes.
func runePrefix(s string, n int) int {
	i := 0
	for ; i < len(s) && n > 0; n-- {
		if s[i] < utf8.RuneSelf {
			i++
		} else {
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
		}
	}

	return i
}

// escRunes holds how many runes appendString writes for each input rune
// class.
type escRunes struct {
	ascii    [utf8.RuneSelf]int64
	lineSep  int64 // U+2028 and U+2029
	invalid  int64 // one byte of invalid UTF-8
	nonASCII int64 // any other rune
}

// stringEsc is read from encoding/json itself, so the count follows its
// escapes.
var stringEsc = newEscRunes()

func newEscRunes() (t escRunes) {
	runes := func(s string) int64 {
		return int64(utf8.RuneCount(appendString(nil, s))) - 2
	}

	for c := range utf8.RuneSelf {
		t.ascii[c] = runes(string(rune(c)))
	}

	t.lineSep = runes("\u2028")
	t.invalid = runes("\xff")
	t.nonASCII = runes("é")

	return t
}

// escapedRunes counts the runes appendString writes for s, without the
// quotes.
func escapedRunes(s string) int64 {
	var n int64

	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			n += stringEsc.ascii[c]
			i++

			continue
		}

		r, size := utf8.DecodeRuneInString(s[i:])

		switch {
		case r == '\u2028' || r == '\u2029':
			n += stringEsc.lineSep
		case r == utf8.RuneError && size == 1:
			n += stringEsc.invalid
		default:
			n += stringEsc.nonASCII
		}

		i += size
	}

	return n
}
