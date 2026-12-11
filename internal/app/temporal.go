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
// Forms seen in BigQuery's plans (TestLivePlanTemporalLiterals,
// 2026-12-10): TIMESTAMP '2020-01-01 00:00:00.25' as
// 1577836800.250000000, seconds with a nine-digit fraction; DATE
// '2025-02-04' as 20123 and DATE '1959-12-31' as -3654, whole days;
// DATETIME '2024-12-10 08:30:00' as the text 2024-12-10 08:30:00, which
// needs no decoding. TIME was not seen (the plan cut the filter); like
// DATETIME, a TIME number gets no reading. A whole number is no
// TIMESTAMP either: no plan showed microseconds since the epoch, and an
// integer compared with a TIMESTAMP operand (unix_micros, a cast) would
// read as a wrong instant.
type Temporal uint8

// Temporal types.
const (
	NotTemporal       Temporal = iota
	TemporalDate               // whole days since 1970-01-01
	TemporalTimestamp          // seconds since the epoch with a fraction of at most microseconds ("1577836800.250000000")
	TemporalDatetime           // written as text; no number decodes
	TemporalTime               // not seen as a number; none decodes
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
	case NotTemporal, TemporalDatetime, TemporalTime:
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
		return "", false
	}

	neg := strings.HasPrefix(whole, "-")
	if neg {
		whole = whole[1:]
	}

	// BigQuery keeps microseconds: a digit past the sixth is no TIMESTAMP.
	if !allDigits(whole) || !allDigits(frac) || len(frac) > 9 || strings.Trim(frac[min(len(frac), 6):], "0") != "" {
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
