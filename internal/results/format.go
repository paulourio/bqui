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
func FormatCell(typ string, v any) string {
	s := FormatValue(typ, v)
	if strings.ContainsAny(s, "\n\r\t") {
		s = strings.NewReplacer("\r\n", "⏎", "\n", "⏎", "\r", "⏎", "\t", "⇥").Replace(s)
	}

	if utf8.RuneCountInString(s) > MaxCellRunes {
		r := []rune(s)
		s = string(r[:MaxCellRunes]) + "…"
	}

	return s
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
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02 15:04:05") + " UTC"
	}

	return t.Format("2006-01-02 15:04:05.000000") + " UTC"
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
