package chart

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// AxisKind is the axis a column's values go on.
type AxisKind uint8

// Axis kinds.
const (
	NumberAxis    AxisKind = iota // INT64, FLOAT64, NUMERIC, BIGNUMERIC: Linear
	TimeAxisZoned                 // TIMESTAMP: TimeAxis in the user's zone
	TimeAxisCivil                 // DATE, DATETIME (zone-less): TimeAxis in UTC
	TimeOfDayAxis                 // TIME: TimeAxis with TimeOptions.TimeOfDay
)

// ErrNotPlottable reports a column type with no axis.
var ErrNotPlottable = errors.New("chart: column cannot be plotted")

// maxCivilBytes caps the DATE, DATETIME and TIME text parsed
// ("2006-01-02T15:04:05.999999" is 26 bytes); longer text is a gap.
const maxCivilBytes = 32

// ColumnAxis is the axis for a column of type typ (a results.Type*
// name); other types fail with ErrNotPlottable naming the type.
func ColumnAxis(typ string) (AxisKind, error) {
	switch typ {
	case results.TypeInt64, results.TypeFloat64, results.TypeNumeric, results.TypeBigNumeric:
		return NumberAxis, nil
	case results.TypeTimestamp:
		return TimeAxisZoned, nil
	case results.TypeDate, results.TypeDatetime:
		return TimeAxisCivil, nil
	case results.TypeTime:
		return TimeOfDayAxis, nil
	}

	return 0, fmt.Errorf("%w: %s", ErrNotPlottable, typ)
}

// ColumnValue is a cell value on its column's axis: numbers as float64
// (INT64 beyond ±2^53 rounds, which a picture cannot show anyway),
// TIMESTAMP, DATE and DATETIME as Unix microseconds, TIME as
// microseconds since midnight. NULL, a value of the wrong Go type and
// unparsable or over-long text give NaN, a gap.
func ColumnValue(typ string, v any) float64 {
	switch x := v.(type) {
	case int64:
		if typ == results.TypeInt64 {
			return float64(x)
		}
	case float64:
		if typ == results.TypeFloat64 {
			return x
		}
	case time.Time:
		if typ == results.TypeTimestamp {
			return float64(x.UnixMicro())
		}
	case string:
		return textValue(typ, x)
	}

	return math.NaN()
}

var civilLayouts = map[string]string{
	results.TypeDate:     "2006-01-02",
	results.TypeDatetime: "2006-01-02T15:04:05.999999",
	results.TypeTime:     "15:04:05.999999",
}

func textValue(typ, s string) float64 {
	switch typ {
	case results.TypeNumeric, results.TypeBigNumeric:
		if len(s) > numfmt.MaxDecimalBytes {
			return math.NaN()
		}

		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsInf(f, 0) {
			return math.NaN()
		}

		return f
	}

	layout, ok := civilLayouts[typ]
	if !ok || len(s) > maxCivilBytes {
		return math.NaN()
	}

	if typ == results.TypeDatetime && len(s) > 10 && s[10] == ' ' {
		s = s[:10] + "T" + s[11:]
	}

	t, err := time.Parse(layout, s)
	if err != nil {
		return math.NaN()
	}

	if typ == results.TypeTime {
		return float64(t.Sub(time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)).Microseconds())
	}

	return float64(t.UnixMicro())
}
