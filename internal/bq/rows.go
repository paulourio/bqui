package bq

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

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

func validFields(fields []*bigquery.TableFieldSchema) bool {
	for _, field := range fields {
		if field == nil || !validFields(field.Fields) {
			return false
		}
	}
	return true
}

// DecodeRows converts REST rows into Go values following fields.
func DecodeRows(fields []*bigquery.TableFieldSchema, rows []*bigquery.TableRow) ([][]any, error) {
	if !validFields(fields) {
		return nil, ErrBadRow
	}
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

// FormatTimestamp renders a TIMESTAMP like the BigQuery console:
// "2024-01-02 03:04:05.123456 UTC", omitting a zero fractional part.
func FormatTimestamp(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02 15:04:05") + " UTC"
	}

	return t.Format("2006-01-02 15:04:05.000000") + " UTC"
}
