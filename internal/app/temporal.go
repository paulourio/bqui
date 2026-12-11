package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/results"
)

// Temporal is a BigQuery type whose values a query plan writes as
// numbers.
//
// Forms: the captured plan corpus (internal/sqlmap/testdata/corpus/
// p36-date-filter.json) writes TIMESTAMP '2020-01-01' as
// 1577836800.000000000, seconds with a nine-digit fraction. Whole days
// for DATE come from a user's report; whole microseconds for TIMESTAMP
// and ZetaSQL's packed DATETIME and TIME encodings are not yet checked
// against BigQuery. Every field of a packed value is validated, so a
// wrong guess shows no tooltip rather than a wrong date.
type Temporal uint8

// Temporal types.
const (
	NotTemporal       Temporal = iota
	TemporalDate               // whole days since 1970-01-01
	TemporalTimestamp          // seconds with a fraction ("1577836800.000000000"), or whole microseconds, since the epoch
	TemporalDatetime           // ZetaSQL's packed 64-bit civil datetime with microseconds
	TemporalTime               // ZetaSQL's packed 64-bit civil time with microseconds
)

// TemporalOf maps a BigQuery type name ("DATE", "timestamp") to its
// Temporal; any other type, ARRAY<DATE> included, is NotTemporal.
func TemporalOf(sqlType string) Temporal {
	switch strings.ToUpper(strings.TrimSpace(sqlType)) {
	case results.TypeDate:
		return TemporalDate
	case results.TypeTimestamp:
		return TemporalTimestamp
	case results.TypeDatetime:
		return TemporalDatetime
	case results.TypeTime:
		return TemporalTime
	}

	return NotTemporal
}

// String is the type's name: "DATE", "TIMESTAMP", "DATETIME", "TIME" (""
// for NotTemporal).
func (t Temporal) String() string {
	switch t {
	case TemporalDate:
		return results.TypeDate
	case TemporalTimestamp:
		return results.TypeTimestamp
	case TemporalDatetime:
		return results.TypeDatetime
	case TemporalTime:
		return results.TypeTime
	case NotTemporal:
	}

	return ""
}

// Ranges of each type, 0001-01-01 to 9999-12-31 (UTC).
const (
	maxLiteralBytes = 32
	minDays         = -719162
	maxDays         = 2932896
	minUnixSec      = -62135596800
	maxUnixSec      = 253402300799
	minUnixMicros   = minUnixSec * 1_000_000
	maxUnixMicros   = maxUnixSec*1_000_000 + 999_999
	packedTimeBits  = 37 // a packed TIME's width; a DATETIME's date sits above it
	packedBits      = 60 // a packed DATETIME's width
)

// DecodePlanLiteral reads lit, a number as a plan step writes it, as a
// value of type t, in the form bqui's results grid shows that type.
// False when lit is not a number of t's form or lies outside t's range.
func DecodePlanLiteral(t Temporal, lit string) (string, bool) {
	if len(lit) > maxLiteralBytes {
		return "", false
	}

	switch t {
	case TemporalDate:
		return decodeDate(lit)
	case TemporalTimestamp:
		return decodeTimestamp(lit)
	case TemporalDatetime:
		return decodeDatetime(lit)
	case TemporalTime:
		return decodeTime(lit)
	case NotTemporal:
	}

	return "", false
}

// LiteralTip is the tooltip of lit read as t: "DATE 2025-02-04".
func LiteralTip(t Temporal, lit string) (string, bool) {
	s, ok := DecodePlanLiteral(t, lit)
	if !ok {
		return "", false
	}

	return t.String() + " " + s, true
}

// allDigits reports whether s is one or more ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}

	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

// parseInt reads -?[0-9]+ as an int64.
func parseInt(s string) (int64, bool) {
	if !allDigits(strings.TrimPrefix(s, "-")) {
		return 0, false
	}

	v, err := strconv.ParseInt(s, 10, 64)

	return v, err == nil
}

func decodeDate(lit string) (string, bool) {
	days, ok := parseInt(lit)
	if !ok || days < minDays || days > maxDays {
		return "", false
	}

	return results.FormatCivil(results.TypeDate, time.Unix(days*86400, 0).UTC())
}

func decodeTimestamp(lit string) (string, bool) {
	whole, frac, dotted := strings.Cut(lit, ".")
	if !dotted {
		us, ok := parseInt(lit)
		if !ok || us < minUnixMicros || us > maxUnixMicros {
			return "", false
		}

		return results.FormatTimestamp(time.UnixMicro(us)), true
	}

	neg := strings.HasPrefix(whole, "-")
	if neg {
		whole = whole[1:]
	}

	if !allDigits(whole) || !allDigits(frac) || len(frac) > 9 {
		return "", false
	}

	sec, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return "", false
	}

	nsec, _ := strconv.ParseInt(frac+strings.Repeat("0", 9-len(frac)), 10, 64)

	// Total nanoseconds would overflow int64 near the bounds; keep
	// seconds and nanoseconds apart, borrowing for a negative fraction.
	if neg {
		sec = -sec
		if nsec > 0 {
			sec--
			nsec = 1_000_000_000 - nsec
		}
	}

	if sec < minUnixSec || sec > maxUnixSec {
		return "", false
	}

	return results.FormatTimestamp(time.Unix(sec, nsec)), true
}

// clock is a packed TIME's fields, checked.
func clock(v uint64) (h, m, s, us int, ok bool) {
	us = int(v & (1<<20 - 1))
	s = int(v >> 20 & (1<<6 - 1))
	m = int(v >> 26 & (1<<6 - 1))
	h = int(v >> 32 & (1<<5 - 1))

	return h, m, s, us, h < 24 && m < 60 && s < 60 && us < 1_000_000
}

// parsePacked reads [0-9]+ below 1<<bits.
func parsePacked(lit string, bits uint) (uint64, bool) {
	if !allDigits(lit) {
		return 0, false
	}

	v, err := strconv.ParseUint(lit, 10, 64)

	return v, err == nil && v < 1<<bits
}

func decodeDatetime(lit string) (string, bool) {
	v, ok := parsePacked(lit, packedBits)
	if !ok {
		return "", false
	}

	h, m, s, us, ok := clock(v)
	day := int(v >> 37 & (1<<5 - 1))
	month := int(v >> 42 & (1<<4 - 1))
	year := int(v >> 46 & (1<<14 - 1))

	if !ok || year < 1 || year > 9999 || month < 1 || month > 12 || day < 1 {
		return "", false
	}

	t := time.Date(year, time.Month(month), day, h, m, s, us*1000, time.UTC)
	if t.Day() != day { // Feb 30 normalizes into March
		return "", false
	}

	return results.FormatCivil(results.TypeDatetime, t)
}

func decodeTime(lit string) (string, bool) {
	v, ok := parsePacked(lit, packedTimeBits)
	if !ok {
		return "", false
	}

	h, m, s, us, ok := clock(v)
	if !ok {
		return "", false
	}

	return results.FormatCivil(results.TypeTime, time.Date(0, 1, 1, h, m, s, us*1000, time.UTC))
}
