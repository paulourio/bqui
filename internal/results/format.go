package results

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxCellRunes caps the characters a grid cell shows; the value inspector
// shows the full value.
const MaxCellRunes = 500

// FormatValue renders a value the way the BigQuery console grid does.
func FormatValue(typ string, v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return FormatFloat(x)
	case bool:
		return strconv.FormatBool(x)
	case []byte:
		return base64.StdEncoding.EncodeToString(x)
	case time.Time:
		return FormatTimestamp(x)
	case []any:
		if IsStructType(typ) && len(x) == 0 {
			return "{}"
		}

		return "[" + strconv.Itoa(len(x)) + " items]"
	}

	return ""
}

// FormatCell renders a value for a single-line grid cell: newlines and tabs
// become visible symbols and long values are truncated with an ellipsis.
// Both BYTES and STRING inputs are truncated in a single bounded pass without
// expanding full values into memory.
func FormatCell(typ string, v any) string {
	if b, ok := v.([]byte); ok {
		return formatBytesCell(b)
	}

	return formatStringCell(FormatValue(typ, v))
}

// formatBytesCell base64-encodes at most the prefix needed for MaxCellRunes
// output characters (375 raw bytes for 500 chars), avoiding multi-MiB encodes.
func formatBytesCell(b []byte) string {
	if base64.StdEncoding.EncodedLen(len(b)) <= MaxCellRunes {
		return base64.StdEncoding.EncodeToString(b)
	}

	const rawTake = ((MaxCellRunes + 3) / 4) * 3 // 375 raw bytes -> 500 base64 chars

	var buf [((rawTake + 2) / 3) * 4]byte

	base64.StdEncoding.Encode(buf[:], b[:rawTake])

	return string(buf[:MaxCellRunes]) + "…"
}

// formatStringCell replaces newlines/tabs with visible symbols and cuts at
// MaxCellRunes output runes in one streaming UTF-8 pass.
func formatStringCell(s string) string {
	var (
		b       strings.Builder
		written int // start of uncopied plain run in s
		runes   int
		dirty   bool
	)

	for i := 0; i < len(s); {
		if runes == MaxCellRunes {
			return finishTruncatedCell(&b, s, written, i, dirty)
		}

		if next, ok := writeControlSymbol(&b, s, written, i, &dirty); ok {
			written, i = next, next
			runes++

			continue
		}

		if s[i] < utf8.RuneSelf {
			i++
		} else {
			_, w := utf8.DecodeRuneInString(s[i:])
			i += w
		}

		runes++
	}

	if !dirty {
		return s
	}

	b.WriteString(s[written:])

	return b.String()
}

func finishTruncatedCell(b *strings.Builder, s string, written, i int, dirty bool) string {
	if !dirty {
		return s[:i] + "…"
	}

	b.WriteString(s[written:i])
	b.WriteString("…")

	return b.String()
}

func writeControlSymbol(b *strings.Builder, s string, written, i int, dirty *bool) (int, bool) {
	c := s[i]
	if c != '\r' && c != '\n' && c != '\t' {
		return i, false
	}

	if !*dirty {
		b.Grow(min(len(s)+8, MaxCellRunes*4))
		*dirty = true
	}

	b.WriteString(s[written:i])

	switch c {
	case '\r':
		b.WriteString("⏎")

		if i+1 < len(s) && s[i+1] == '\n' {
			return i + 2, true
		}

		return i + 1, true
	case '\n':
		b.WriteString("⏎")

		return i + 1, true
	default:
		b.WriteString("⇥")

		return i + 1, true
	}
}

// FormatFloat renders FLOAT64 like the console: shortest round-trip digits,
// plain notation for ordinary magnitudes, NaN and ±Infinity spelled out.
func FormatFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}

	if a := math.Abs(f); a != 0 && (a < 1e-6 || a >= 1e21) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}

	return strconv.FormatFloat(f, 'f', -1, 64)
}

// FormatTimestamp renders a TIMESTAMP like the console:
// "2024-01-02 03:04:05.123456 UTC", omitting a zero fraction.
func FormatTimestamp(t time.Time) string {
	var buf [32]byte

	t = t.UTC()
	if t.Nanosecond() == 0 {
		return string(t.AppendFormat(buf[:0], "2006-01-02 15:04:05 UTC"))
	}

	return string(t.AppendFormat(buf[:0], "2006-01-02 15:04:05.000000 UTC"))
}

// MaxCivilBytes caps the DATE, DATETIME and TIME text ParseCivil reads
// ("2006-01-02T15:04:05.999999" is 26 bytes).
const MaxCivilBytes = 32

var civilLayouts = map[string]string{
	TypeDate:     "2006-01-02",
	TypeDatetime: "2006-01-02T15:04:05.999999",
	TypeTime:     "15:04:05.999999",
}

// ParseCivil reads the text of a DATE, DATETIME or TIME value as a time
// in UTC (a TIME on 0000-01-01). A DATETIME may separate its date and
// time with a space. Other types, text over MaxCivilBytes and text that
// does not parse give false.
func ParseCivil(typ, s string) (time.Time, bool) {
	layout, ok := civilLayouts[typ]
	if !ok || len(s) > MaxCivilBytes {
		return time.Time{}, false
	}

	if typ == TypeDatetime && len(s) > 10 && s[10] == ' ' {
		s = s[:10] + "T" + s[11:]
	}

	t, err := time.Parse(layout, s)

	return t, err == nil
}

// FormatCivil renders t as a DATE, DATETIME or TIME value's text, the
// form ParseCivil reads; other types give false.
func FormatCivil(typ string, t time.Time) (string, bool) {
	layout, ok := civilLayouts[typ]
	if !ok {
		return "", false
	}

	return t.Format(layout), true
}
