package bq

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	bigquery "google.golang.org/api/bigquery/v2"
)

// ErrBadRow is returned when a REST row does not match its schema.
var ErrBadRow = errors.New("bq: row does not match schema")

// Decoded values, by BigQuery type:
//
//	NULL                         nil
//	INT64                        int64
//	FLOAT64                      float64 (NaN and ±Inf included)
//	BOOL                         bool
//	BYTES                        []byte
//	TIMESTAMP                    time.Time (UTC, microsecond precision)
//	STRING, NUMERIC, BIGNUMERIC,
//	DATE, TIME, DATETIME,
//	GEOGRAPHY, JSON, INTERVAL,
//	RANGE                        string, exactly as BigQuery sent it
//	STRUCT/RECORD                []any, one value per field, in schema order
//	REPEATED (any type)          []any of the element values (never nil)

// DecodeRows converts REST rows into Go values following fields.
func DecodeRows(fields []*bigquery.TableFieldSchema, rows []*bigquery.TableRow) ([][]any, error) {
	out := make([][]any, len(rows))

	for i, r := range rows {
		if r == nil {
			return nil, fmt.Errorf("row %d: %w: null row", i, ErrBadRow)
		}

		for _, c := range r.F {
			if c == nil {
				return nil, fmt.Errorf("row %d: %w: null cell", i, ErrBadRow)
			}
		}

		vals, err := decodeCells(fields, r.F, func(c *bigquery.TableCell) any { return c.V })
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}

		out[i] = vals
	}

	return out, nil
}

// decodeCells decodes one row or RECORD value: a cell per field, whose raw
// value raw extracts. Reading the cells in place avoids copying them into
// an intermediate slice first.
func decodeCells[C any](fields []*bigquery.TableFieldSchema, cells []C, raw func(C) any) ([]any, error) {
	if len(cells) != len(fields) {
		return nil, fmt.Errorf("%w: %d cells for %d fields", ErrBadRow, len(cells), len(fields))
	}

	vals := make([]any, len(fields))

	for i, f := range fields {
		v, err := decodeField(f, raw(cells[i]))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}

		vals[i] = v
	}

	return vals, nil
}

func decodeField(f *bigquery.TableFieldSchema, raw any) (any, error) {
	if f.Mode != "REPEATED" {
		return decodeValue(f, raw)
	}

	// Repeated values arrive as [{"v": ...}, ...]; NULL arrays arrive as null or [].
	if raw == nil {
		return []any{}, nil
	}

	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: REPEATED is %T", ErrBadRow, raw)
	}

	out := make([]any, 0, len(items))

	for _, it := range items {
		v, err := decodeValue(f, cellValue(it))
		if err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	return out, nil
}

func cellValue(raw any) any {
	if m, ok := raw.(map[string]any); ok {
		return m["v"]
	}

	return raw
}

func decodeValue(f *bigquery.TableFieldSchema, raw any) (any, error) {
	if raw == nil {
		return nil, nil //nolint:nilnil // NULL is a valid value
	}

	if isRecord(f.Type) {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: RECORD is %T", ErrBadRow, raw)
		}

		cells, _ := m["f"].([]any)

		return decodeCells(f.Fields, cells, cellValue)
	}

	s, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("%w: %s value is %T", ErrBadRow, f.Type, raw)
	}

	if f.Type == "RANGE" && f.RangeElementType != nil && f.RangeElementType.Type == "TIMESTAMP" {
		return normalizeTimestampRange(s), nil
	}

	return parseScalar(f.Type, s)
}

// normalizeTimestampRange rewrites "[1704067200000000, UNBOUNDED)" (REST
// applies useInt64Timestamp inside ranges) as readable UTC timestamps:
// "[2024-01-01 00:00:00 UTC, UNBOUNDED)".
func normalizeTimestampRange(s string) string {
	inner, ok := strings.CutPrefix(s, "[")
	if !ok {
		return s
	}

	inner, ok = strings.CutSuffix(inner, ")")
	if !ok {
		return s
	}

	start, end, ok := strings.Cut(inner, ", ")
	if !ok {
		return s
	}

	bound := func(b string) string {
		if us, err := strconv.ParseInt(b, 10, 64); err == nil {
			return FormatTimestamp(time.UnixMicro(us))
		}

		return b
	}

	return "[" + bound(start) + ", " + bound(end) + ")"
}

func isRecord(t string) bool { return t == "RECORD" || t == "STRUCT" }

func parseScalar(typ, s string) (any, error) {
	switch typ {
	case "INTEGER", "INT64":
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: INT64 %q", ErrBadRow, s)
		}

		return v, nil
	case "FLOAT", "FLOAT64":
		return parseFloat(s)
	case "BOOLEAN", "BOOL":
		v, err := strconv.ParseBool(strings.ToLower(s))
		if err != nil {
			return nil, fmt.Errorf("%w: BOOL %q", ErrBadRow, s)
		}

		return v, nil
	case "BYTES":
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("%w: BYTES not base64", ErrBadRow)
		}

		return b, nil
	case "TIMESTAMP":
		return parseTimestamp(s)
	default:
		return s, nil
	}
}

func parseFloat(s string) (float64, error) {
	switch s {
	case "NaN":
		return math.NaN(), nil
	case "Infinity":
		return math.Inf(1), nil
	case "-Infinity":
		return math.Inf(-1), nil
	}

	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: FLOAT64 %q", ErrBadRow, s)
	}

	return v, nil
}

// parseTimestamp accepts int64 microseconds (useInt64Timestamp=true) and the
// legacy decimal-seconds form ("1.5", "1.4057654400E9"), read exactly.
func parseTimestamp(s string) (time.Time, error) {
	if !strings.ContainsAny(s, ".eE") {
		us, err := strconv.ParseInt(s, 10, 64)
		if err == nil {
			return time.UnixMicro(us).UTC(), nil
		}
	}

	us, ok := decimalMicros(s)
	if !ok {
		return time.Time{}, fmt.Errorf("%w: TIMESTAMP %q", ErrBadRow, s)
	}

	return time.UnixMicro(us).UTC(), nil
}

// maxSecondsExp bounds the exponent decimalMicros reads: past it, any
// non-zero value overflows int64 microseconds.
const maxSecondsExp = 64

// decimalMicros reads decimal seconds (an optional sign, digits with an
// optional point, an optional exponent) as whole microseconds without
// float64, which cannot hold 253402300799.999999 exactly. Digits past
// the sixth fraction digit round half away from zero. ok is false for
// any other text or a value outside int64 microseconds.
func decimalMicros(s string) (us int64, ok bool) {
	neg, whole, frac, exp, ok := splitDecimal(s)
	if !ok {
		return 0, false
	}

	all := whole + frac
	digits := strings.TrimLeft(all, "0")
	// The value is 0.digits × 10^point; keep point+6 digits as micros.
	keep := len(whole) + exp - (len(all) - len(digits)) + 6

	var round bool

	switch {
	case digits == "" || keep < 0:
		return 0, true
	case keep < len(digits):
		round = digits[keep] >= '5'
		digits = digits[:keep]
	case keep > len(digits):
		if keep > 19 { // over int64 whatever the digits
			return 0, false
		}

		digits += strings.Repeat("0", keep-len(digits))
	}

	if digits != "" {
		v, err := strconv.ParseInt(digits, 10, 64)
		if err != nil {
			return 0, false
		}

		us = v
	}

	if round {
		if us == math.MaxInt64 {
			return 0, false
		}

		us++
	}

	if neg {
		us = -us
	}

	return us, true
}

// splitDecimal splits decimal text into its sign, the digits before and
// after the point, and the exponent (at most maxSecondsExp either way).
func splitDecimal(s string) (neg bool, whole, frac string, exp int, ok bool) {
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg, s = s[0] == '-', s[1:]
	}

	if i := strings.IndexAny(s, "eE"); i >= 0 {
		e, err := strconv.Atoi(s[i+1:])
		if err != nil || e < -maxSecondsExp || e > maxSecondsExp {
			return false, "", "", 0, false
		}

		s, exp = s[:i], e
	}

	whole, frac, _ = strings.Cut(s, ".")
	ok = (whole != "" || frac != "") && decimalDigits(whole) && decimalDigits(frac)

	return neg, whole, frac, exp, ok
}

// decimalDigits reports whether s holds only ASCII digits ("" too).
func decimalDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

const jsonHex = "0123456789abcdef"

// AppendRowJSON appends one decoded row as a JSON object in the BigQuery
// console's JSON encoding: field order preserved, INT64/NUMERIC/BIGNUMERIC as
// strings, BYTES as base64, TIMESTAMP as "YYYY-MM-DD HH:MM:SS[.ffffff] UTC",
// FLOAT64 NaN/Infinity as strings.
func AppendRowJSON(dst []byte, fields []*bigquery.TableFieldSchema, row []any) []byte {
	out, _ := AppendRowJSONLimit(dst, fields, row, 0)

	return out
}

// AppendRowJSONLimit behaves like AppendRowJSON, aborting as soon as len(dst)
// exceeds maxBytes (when maxBytes > 0). It reports ok=true when the whole row
// fit within maxBytes, and ok=false when aborted early.
func AppendRowJSONLimit(dst []byte, fields []*bigquery.TableFieldSchema, row []any, maxBytes int) ([]byte, bool) {
	return appendStructLimit(dst, fields, row, maxBytes)
}

func appendStructLimit(dst []byte, fields []*bigquery.TableFieldSchema, vals []any, maxBytes int) ([]byte, bool) {
	dst = append(dst, '{')
	if maxBytes > 0 && len(dst) > maxBytes {
		return dst, false
	}

	var ok bool

	for i, f := range fields {
		if i > 0 {
			dst = append(dst, ',')
		}

		dst, ok = appendJSONStringLimit(dst, f.Name, maxBytes)
		if !ok {
			return dst, false
		}

		dst = append(dst, ':')
		if maxBytes > 0 && len(dst) > maxBytes {
			return dst, false
		}

		var v any
		if i < len(vals) {
			v = vals[i]
		}

		dst, ok = appendFieldJSONLimit(dst, f, v, maxBytes)
		if !ok {
			return dst, false
		}
	}

	dst = append(dst, '}')

	return dst, maxBytes <= 0 || len(dst) <= maxBytes
}

func appendFieldJSONLimit(dst []byte, f *bigquery.TableFieldSchema, v any, maxBytes int) ([]byte, bool) {
	if f.Mode == "REPEATED" {
		items, _ := v.([]any)

		dst = append(dst, '[')
		if maxBytes > 0 && len(dst) > maxBytes {
			return dst, false
		}

		var ok bool

		for i, it := range items {
			if i > 0 {
				dst = append(dst, ',')
			}

			dst, ok = appendValueJSONLimit(dst, f, it, maxBytes)
			if !ok {
				return dst, false
			}
		}

		dst = append(dst, ']')

		return dst, maxBytes <= 0 || len(dst) <= maxBytes
	}

	return appendValueJSONLimit(dst, f, v, maxBytes)
}

func appendValueJSONLimit(dst []byte, f *bigquery.TableFieldSchema, v any, maxBytes int) ([]byte, bool) {
	switch x := v.(type) {
	case nil:
		dst = append(dst, "null"...)

		return dst, maxBytes <= 0 || len(dst) <= maxBytes
	case []any:
		if isRecord(f.Type) {
			return appendStructLimit(dst, f.Fields, x, maxBytes)
		}
	case int64:
		dst = append(dst, '"')
		dst = strconv.AppendInt(dst, x, 10)
		dst = append(dst, '"')

		return dst, maxBytes <= 0 || len(dst) <= maxBytes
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

		return dst, maxBytes <= 0 || len(dst) <= maxBytes
	case bool:
		dst = strconv.AppendBool(dst, x)

		return dst, maxBytes <= 0 || len(dst) <= maxBytes
	case []byte:
		encLen := base64.StdEncoding.EncodedLen(len(x))
		if maxBytes > 0 && len(dst)+2+encLen > maxBytes {
			return dst, false
		}

		dst = append(dst, '"')
		dst = base64.StdEncoding.AppendEncode(dst, x)
		dst = append(dst, '"')

		return dst, true
	case time.Time:
		dst = appendTimestampJSON(dst, x)

		return dst, maxBytes <= 0 || len(dst) <= maxBytes
	case string:
		if f.Type == "JSON" && json.Valid(unsafe.Slice(unsafe.StringData(x), len(x))) {
			return appendCompactJSONLimit(dst, x, maxBytes)
		}

		return appendJSONStringLimit(dst, x, maxBytes)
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
			if start < i {
				if maxBytes > 0 && len(dst)+(i-start) > maxBytes {
					return dst, false
				}

				dst = append(dst, s[start:i]...)
			}

			start = i + 1
		}
	}

	if start < len(s) {
		if maxBytes > 0 && len(dst)+(len(s)-start) > maxBytes {
			return dst, false
		}

		dst = append(dst, s[start:]...)
	}

	return dst, maxBytes <= 0 || len(dst) <= maxBytes
}

func appendJSONStringLimit(dst []byte, s string, maxBytes int) ([]byte, bool) {
	dst = append(dst, '"')
	if !withinJSONLimit(dst, maxBytes) {
		return dst, false
	}

	start := 0

	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if isPlainJSONASCII(b) {
				i++

				continue
			}

			var ok bool
			if dst, ok = appendJSONSpanLimit(dst, s[start:i], maxBytes); !ok {
				return dst, false
			}

			dst = appendEscapedJSONASCII(dst, b)
			if !withinJSONLimit(dst, maxBytes) {
				return dst, false
			}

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
	if dst, ok = appendJSONSpanLimit(dst, s[start:], maxBytes); !ok {
		return dst, false
	}

	dst = append(dst, '"')

	return dst, withinJSONLimit(dst, maxBytes)
}

func withinJSONLimit(dst []byte, maxBytes int) bool {
	return maxBytes <= 0 || len(dst) <= maxBytes
}

func isPlainJSONASCII(b byte) bool {
	return b >= 0x20 && b != '\\' && b != '"' && b != '<' && b != '>' && b != '&'
}

func appendJSONSpanLimit(dst []byte, span string, maxBytes int) ([]byte, bool) {
	if len(span) == 0 {
		return dst, true
	}

	if maxBytes > 0 && len(dst)+len(span) > maxBytes {
		return dst, false
	}

	return append(dst, span...), true
}

func appendEscapedJSONASCII(dst []byte, b byte) []byte {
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
		if dst, ok = appendJSONSpanLimit(dst, s[start:i], maxBytes); !ok {
			return dst, start, 0, false
		}

		dst = append(dst, "\uFFFD"...)

		return dst, i + 1, 1, withinJSONLimit(dst, maxBytes)
	}

	if r == '\u2028' || r == '\u2029' {
		if dst, ok = appendJSONSpanLimit(dst, s[start:i], maxBytes); !ok {
			return dst, start, 0, false
		}

		dst = append(dst, '\\', 'u', '2', '0', '2', jsonHex[r&0xF])

		return dst, i + size, size, withinJSONLimit(dst, maxBytes)
	}

	return dst, start, size, true
}

// FormatTimestamp renders a TIMESTAMP like the BigQuery console:
// "2024-01-02 03:04:05.123456 UTC", omitting a zero fractional part.
func FormatTimestamp(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02 15:04:05") + " UTC"
	}

	return t.Format("2006-01-02 15:04:05.000000") + " UTC"
}
