package results

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"
)

const (
	jsonHex = "0123456789abcdef"

	// smallStringThreshold skips the exact-length pre-scan on short strings
	// (field names, small cells) where len(s)+2 fits or grows cheaply.
	smallStringThreshold = 64
)

var plainJSONASCII = func() [utf8.RuneSelf]bool {
	var t [utf8.RuneSelf]bool

	for b := byte(0x20); b < utf8.RuneSelf; b++ {
		if b != '\\' && b != '"' && b != '<' && b != '>' && b != '&' {
			t[b] = true
		}
	}

	return t
}()

var jsonASCIIBytes = func() [utf8.RuneSelf]uint8 {
	var t [utf8.RuneSelf]uint8

	for b := range byte(utf8.RuneSelf) {
		switch {
		case plainJSONASCII[b]:
			t[b] = 1
		case b == '\\' || b == '"' || b == '\b' || b == '\f' || b == '\n' || b == '\r' || b == '\t':
			t[b] = 2
		default:
			t[b] = 6
		}
	}

	return t
}()

// AppendRowJSON appends one row as a JSON object in the BigQuery console's
// JSON encoding: field order preserved, INT64/NUMERIC/BIGNUMERIC as strings,
// BYTES as base64, TIMESTAMP as "YYYY-MM-DD HH:MM:SS[.ffffff] UTC", FLOAT64
// NaN/Infinity as strings, JSON values inlined.
func AppendRowJSON(dst []byte, fields []Field, row []any) []byte {
	out, _ := AppendRowJSONLimit(dst, fields, row, 0)

	return out
}

// AppendRowJSONLimit behaves like AppendRowJSON, aborting as soon as len(dst)
// exceeds maxBytes (when maxBytes > 0). It reports ok=true when the whole row
// fit within maxBytes, and ok=false when aborted early.
func AppendRowJSONLimit(dst []byte, fields []Field, row []any, maxBytes int) ([]byte, bool) {
	return appendStructLimit(dst, fields, row, maxBytes)
}

func appendStructLimit(dst []byte, fields []Field, vals []any, maxBytes int) ([]byte, bool) {
	floor := max(len(dst), maxBytes)

	dst = append(dst, '{')
	if withinLimit(dst, maxBytes) {
		var ok bool

		for i, f := range fields {
			if i > 0 {
				dst = append(dst, ',')
			}

			var v any
			if i < len(vals) {
				v = vals[i]
			}

			if dst, ok = appendFieldLimit(dst, f, v, maxBytes); !ok {
				return clampLimit(dst, maxBytes, floor), false
			}
		}

		dst = append(dst, '}')
		if withinLimit(dst, maxBytes) {
			return dst, true
		}
	}

	return clampLimit(dst, maxBytes, floor), false
}

func clampLimit(dst []byte, maxBytes, floor int) []byte {
	if maxBytes > 0 && len(dst) > floor {
		return dst[:floor]
	}

	return dst
}

func appendFieldLimit(dst []byte, f Field, v any, maxBytes int) ([]byte, bool) {
	var ok bool
	if dst, ok = appendStringLimit(dst, f.Name, maxBytes); !ok {
		return dst, false
	}

	dst = append(dst, ':')
	if !withinLimit(dst, maxBytes) {
		return dst, false
	}

	if !f.Repeated {
		return appendValueLimit(dst, f, v, maxBytes)
	}

	return appendArrayLimit(dst, f, v, maxBytes)
}

func appendArrayLimit(dst []byte, f Field, v any, maxBytes int) ([]byte, bool) {
	items, _ := v.([]any)

	dst = append(dst, '[')
	if !withinLimit(dst, maxBytes) {
		return dst, false
	}

	var ok bool

	for j, it := range items {
		if j > 0 {
			dst = append(dst, ',')
		}

		if dst, ok = appendValueLimit(dst, f, it, maxBytes); !ok {
			return dst, false
		}
	}

	dst = append(dst, ']')

	return dst, withinLimit(dst, maxBytes)
}

func withinLimit(dst []byte, maxBytes int) bool {
	return maxBytes <= 0 || len(dst) <= maxBytes
}

func appendValue(dst []byte, f Field, v any) []byte {
	out, _ := appendValueLimit(dst, f, v, 0)

	return out
}

func appendScalarJSON(dst []byte, v any) ([]byte, bool) {
	switch x := v.(type) {
	case nil:
		return append(dst, "null"...), true
	case int64:
		dst = append(dst, '"')
		dst = strconv.AppendInt(dst, x, 10)

		return append(dst, '"'), true
	case float64:
		switch {
		case math.IsNaN(x):
			dst = append(dst, `"NaN"`...)
		case math.IsInf(x, 1):
			dst = append(dst, `"Infinity"`...)
		case math.IsInf(x, -1):
			dst = append(dst, `"-Infinity"`...)
		default:
			dst = strconv.AppendFloat(dst, x, 'g', -1, 64)
		}

		return dst, true
	case bool:
		return strconv.AppendBool(dst, x), true
	case time.Time:
		return appendTimestampJSON(dst, x), true
	}

	return dst, false
}

func appendValueLimit(dst []byte, f Field, v any, maxBytes int) ([]byte, bool) {
	if out, ok := appendScalarJSON(dst, v); ok {
		return out, maxBytes <= 0 || len(out) <= maxBytes
	}

	switch x := v.(type) {
	case []any:
		if IsStructType(f.Type) {
			return appendStructLimit(dst, f.Fields, x, maxBytes)
		}
	case []byte:
		encLen := base64.StdEncoding.EncodedLen(len(x))
		if maxBytes > 0 && len(dst)+2+encLen > maxBytes {
			return dst, false
		}

		dst = append(dst, '"')
		dst = base64.StdEncoding.AppendEncode(dst, x)
		dst = append(dst, '"')

		return dst, true
	case string:
		if f.Type == TypeJSON {
			if out, ok, handled := appendTypeJSONLimit(dst, x, maxBytes); handled {
				return out, ok
			}
		}

		return appendStringLimit(dst, x, maxBytes)
	}

	b, _ := json.Marshal(v)
	dst = append(dst, b...)

	return dst, maxBytes <= 0 || len(dst) <= maxBytes
}

func appendTimestampJSON(dst []byte, t time.Time) []byte {
	t = t.UTC()
	dst = append(dst, '"')

	if t.Nanosecond() == 0 {
		dst = t.AppendFormat(dst, "2006-01-02 15:04:05")
	} else {
		dst = t.AppendFormat(dst, "2006-01-02 15:04:05.000000")
	}

	return append(dst, ` UTC"`...)
}

// appendTypeJSONLimit compacts valid JSON directly into dst up to maxBytes
// without scanning multi-MiB strings past maxBytes first. When x's compacted
// length exceeds rem, even string-literal fallback (len(x)+2 > compactedLen)
// would exceed maxBytes, so aborting immediately is exact. Invalid UTF-8
// inside the value's strings (which json.Valid accepts) is written as
// U+FFFD, one per byte, as the string path writes it.
func appendTypeJSONLimit(dst []byte, s string, maxBytes int) (out []byte, ok, handled bool) {
	mark := len(dst)

	if maxBytes <= 0 {
		if !json.Valid(stringBytes(s)) {
			return dst, false, false
		}

		out, ok = appendCompactJSONLimit(dst, s, 0)

		return validUTF8From(out, mark), ok, true
	}

	out, ok = appendCompactJSONLimit(dst, s, maxBytes)
	if !ok {
		return out[:mark], false, true
	}

	if !json.Valid(out[mark:]) {
		return out[:mark], false, false
	}

	if out = validUTF8From(out, mark); len(out) > maxBytes {
		return out[:mark], false, true
	}

	return out, true, true
}

// validUTF8From replaces each byte of invalid UTF-8 in dst[mark:] with
// U+FFFD. Valid input (the usual case) is only scanned.
func validUTF8From(dst []byte, mark int) []byte {
	if utf8.Valid(dst[mark:]) {
		return dst
	}

	bad := slices.Clone(dst[mark:])
	dst = dst[:mark]

	for i := 0; i < len(bad); {
		r, size := utf8.DecodeRune(bad[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, "\uFFFD"...)
		} else {
			dst = append(dst, bad[i:i+size]...)
		}

		i += size
	}

	return dst
}

// appendCompactJSONLimit appends valid JSON s with insignificant whitespace
// removed directly into dst, aborting when maxBytes > 0 and len(dst) > maxBytes.
func appendCompactJSONLimit(dst []byte, s string, maxBytes int) ([]byte, bool) {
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
			var ok bool
			if dst, ok = appendCompactSpanLimit(dst, s[start:i], maxBytes); !ok {
				return dst, false
			}

			start = i + 1

			continue
		}

		if maxBytes > 0 && len(dst)+(i-start) >= maxBytes {
			return dst, false
		}
	}

	var ok bool
	if dst, ok = appendCompactSpanLimit(dst, s[start:], maxBytes); !ok {
		return dst, false
	}

	return dst, maxBytes <= 0 || len(dst) <= maxBytes
}

func appendCompactSpanLimit(dst []byte, span string, maxBytes int) ([]byte, bool) {
	if len(span) == 0 {
		return dst, true
	}

	if maxBytes > 0 && len(dst)+len(span) > maxBytes {
		return dst, false
	}

	return append(dst, span...), true
}

func appendString(dst []byte, s string) []byte {
	out, _ := appendStringLimit(dst, s, 0)

	return out
}

// appendStringLimit writes s as a JSON string literal matching encoding/json's
// Marshal escaping (HTML-safe, U+2028/U+2029, invalid UTF-8 as \ufffd),
// aborting immediately if maxBytes > 0 and len(dst) would exceed maxBytes.
func appendStringLimit(dst []byte, s string, maxBytes int) ([]byte, bool) {
	if maxBytes > 0 {
		rem := maxBytes - len(dst)
		if rem < 2 || len(s) > rem-2 {
			return dst, false
		}

		dst = slices.Grow(dst, len(s)+2)

		return appendStringBounded(dst, s, maxBytes)
	}

	grow := len(s) + 2
	if len(s) > smallStringThreshold {
		grow = stringJSONBytes(s)
	}

	dst = slices.Grow(dst, grow)

	return appendStringUnbounded(dst, s), true
}

func appendStringUnbounded(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0

	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if plainJSONASCII[b] {
				i++

				continue
			}

			dst = append(dst, s[start:i]...)
			dst = appendEscapedASCII(dst, b)
			i++
			start = i

			continue
		}

		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, s[start:i]...)
			dst = append(dst, "\uFFFD"...)
			i++
			start = i

			continue
		}

		if r == '\u2028' || r == '\u2029' {
			dst = append(dst, s[start:i]...)
			dst = append(dst, '\\', 'u', '2', '0', '2', jsonHex[r&0xF])
			i += size
			start = i

			continue
		}

		i += size
	}

	dst = append(dst, s[start:]...)

	return append(dst, '"')
}

func appendStringBounded(dst []byte, s string, maxBytes int) ([]byte, bool) {
	if len(dst)+2 > maxBytes {
		return dst, false
	}

	dst = append(dst, '"')
	start := 0

	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if plainJSONASCII[b] {
				i++

				continue
			}

			var ok bool
			if dst, ok = appendSpanLimit(dst, s[start:i], maxBytes); !ok {
				return dst, false
			}

			if len(dst)+escapedASCIILen(b) > maxBytes {
				return dst, false
			}

			dst = appendEscapedASCII(dst, b)
			i++
			start = i

			continue
		}

		var (
			step int
			ok   bool
		)

		dst, start, step, ok = appendNonASCIIJSON(dst, s, start, i, maxBytes)
		if !ok {
			return dst, false
		}

		i += step
	}

	var ok bool
	if dst, ok = appendSpanLimit(dst, s[start:], maxBytes); !ok {
		return dst, false
	}

	if len(dst)+1 > maxBytes {
		return dst, false
	}

	return append(dst, '"'), true
}

func appendSpanLimit(dst []byte, span string, maxBytes int) ([]byte, bool) {
	if len(span) == 0 {
		return dst, true
	}

	if maxBytes > 0 && len(dst)+len(span) > maxBytes {
		return dst, false
	}

	return append(dst, span...), true
}

func escapedASCIILen(b byte) int {
	switch b {
	case '\\', '"', '\b', '\f', '\n', '\r', '\t':
		return 2
	default:
		return 6
	}
}

func appendEscapedASCII(dst []byte, b byte) []byte {
	switch b {
	case '\\', '"':
		return append(dst, '\\', b)
	case '\b':
		return append(dst, '\\', 'b')
	case '\f':
		return append(dst, '\\', 'f')
	case '\n':
		return append(dst, '\\', 'n')
	case '\r':
		return append(dst, '\\', 'r')
	case '\t':
		return append(dst, '\\', 't')
	default:
		return append(dst, '\\', 'u', '0', '0', jsonHex[b>>4], jsonHex[b&0xF])
	}
}

func appendNonASCIIJSON(dst []byte, s string, start, i, maxBytes int) (out []byte, nextStart, step int, ok bool) {
	r, size := utf8.DecodeRuneInString(s[i:])
	if r == utf8.RuneError && size == 1 {
		if dst, ok = appendSpanLimit(dst, s[start:i], maxBytes); !ok {
			return dst, start, 0, false
		}

		if len(dst)+len("\uFFFD") > maxBytes {
			return dst, start, 0, false
		}

		return append(dst, "\uFFFD"...), i + 1, 1, true
	}

	if r == '\u2028' || r == '\u2029' {
		if dst, ok = appendSpanLimit(dst, s[start:i], maxBytes); !ok {
			return dst, start, 0, false
		}

		if len(dst)+6 > maxBytes {
			return dst, start, 0, false
		}

		return append(dst, '\\', 'u', '2', '0', '2', jsonHex[r&0xF]), i + size, size, true
	}

	return dst, start, size, true
}

// RowJSONBytes returns the exact byte length of AppendRowJSON(nil, fields, row)
// without allocating an output buffer.
func RowJSONBytes(fields []Field, row []any) int {
	return structJSONBytes(fields, row)
}

// RowJSONValidUTF8Bytes returns the exact byte length of
// bytes.ToValidUTF8(AppendRowJSON(nil, fields, row), []byte("\uFFFD")) without
// allocating an output buffer. AppendRowJSON writes valid UTF-8 (U+FFFD for
// each invalid byte, in strings and JSON values alike), so it is RowJSONBytes.
func RowJSONValidUTF8Bytes(fields []Field, row []any) int {
	return structJSONBytes(fields, row)
}

func structJSONBytes(fields []Field, vals []any) int {
	n := 2 // '{' and '}'

	for i, f := range fields {
		if i > 0 {
			n++ // ','
		}

		n += stringJSONBytes(f.Name) + 1 // key + ':'

		var v any
		if i < len(vals) {
			v = vals[i]
		}

		if f.Repeated {
			items, _ := v.([]any)
			n += 2 // '[' and ']'

			for j, it := range items {
				if j > 0 {
					n++
				}

				n += valueJSONBytes(f, it)
			}

			continue
		}

		n += valueJSONBytes(f, v)
	}

	return n
}

func valueJSONBytes(f Field, v any) int {
	var scratch [64]byte

	switch x := v.(type) {
	case nil:
		return 4
	case []any:
		if IsStructType(f.Type) {
			return structJSONBytes(f.Fields, x)
		}
	case int64:
		return 2 + len(strconv.AppendInt(scratch[:0], x, 10))
	case float64:
		switch {
		case math.IsNaN(x):
			return 5
		case math.IsInf(x, 1):
			return 10
		case math.IsInf(x, -1):
			return 11
		default:
			return len(strconv.AppendFloat(scratch[:0], x, 'g', -1, 64))
		}
	case bool:
		if x {
			return 4
		}

		return 5
	case []byte:
		return 2 + base64.StdEncoding.EncodedLen(len(x))
	case time.Time:
		return len(appendTimestampJSON(scratch[:0], x))
	case string:
		if f.Type == TypeJSON && json.Valid(stringBytes(x)) {
			return compactJSONBytes(x)
		}

		return stringJSONBytes(x)
	}

	b, _ := json.Marshal(v)

	return len(b)
}

func compactJSONBytes(s string) int {
	inStr, esc, n := false, false, 0

	for i := range len(s) {
		c := s[i]

		switch {
		case esc:
			esc = false
			n++
		case inStr && c == '\\':
			esc = true
			n++
		case inStr:
			inStr = c != '"'
			n++
		case c == '"':
			inStr = true
			n++
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		default:
			n++
		}
	}

	// Each invalid byte (only strings can hold one) becomes U+FFFD.
	if !utf8.ValidString(s) {
		n += (len("\uFFFD") - 1) * invalidBytes(s)
	}

	return n
}

// invalidBytes counts the bytes of s that are no part of a valid UTF-8
// sequence.
func invalidBytes(s string) int {
	n := 0

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			n++
		}

		i += size
	}

	return n
}

func stringJSONBytes(s string) int {
	n := 2 // quotes

	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			n += int(jsonASCIIBytes[b])
			i++

			continue
		}

		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			n += len("\uFFFD")
			i++
		case r == '\u2028' || r == '\u2029':
			n += 6
			i += size
		default:
			n += size
			i += size
		}
	}

	return n
}
