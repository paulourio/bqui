package colstyle

import (
	"fmt"
	"math"
	"time"

	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// Formatter writes cell text for a column's format in one locale and time
// zone. It is immutable and safe for concurrent use.
type Formatter struct {
	loc  numfmt.CheckedLocale // checked once, not per cell
	zone *time.Location
}

// NewFormatter returns a Formatter for loc and zone (nil: time.Local). An
// invalid loc falls back to numfmt.EnUS; the error says why, for the
// caller to log.
func NewFormatter(loc numfmt.Locale, zone *time.Location) (Formatter, error) {
	if zone == nil {
		zone = time.Local
	}

	checked, err := loc.Check()
	if err != nil {
		return Formatter{zone: zone}, fmt.Errorf("number locale: %w", err) // the zero CheckedLocale is EnUS
	}

	return Formatter{loc: checked, zone: zone}, nil
}

// Text returns the text of v (a cell value of a column of type typ) in
// format f. It returns false, and the caller shows the raw
// results.FormatCell text, for FormatDefault, NULL, a value that does not
// suit the format (a 2 in a Yes/No column, NaN or ±Infinity) and any
// format error. It never panics.
func (fm Formatter) Text(f Format, typ string, v any) (string, bool) {
	if v == nil || !Enabled(f.Kind, typ) || f.Kind == FormatDefault {
		return "", false
	}

	switch f.Kind {
	case FormatYesNo:
		return yesNo(typ, v)
	case FormatLocalTime:
		t, ok := v.(time.Time)
		if !ok {
			return "", false
		}

		return fm.localTime(t), true
	default:
	}

	ki, _ := lookup(f.Kind)

	n, ok := results.NumberValue(typ, v)
	if !ok {
		return "", false
	}

	if x, isFloat := v.(float64); isFloat && (math.IsNaN(x) || math.IsInf(x, 0)) {
		return "", false
	}

	out, err := ki.spec.FormatChecked(fm.loc, n)

	return out, err == nil
}

func yesNo(typ string, v any) (string, bool) {
	switch x := v.(type) {
	case bool:
		if typ != results.TypeBool {
			return "", false
		}

		if x {
			return "Yes", true
		}

		return "No", true
	case int64:
		if typ != results.TypeInt64 {
			return "", false
		}

		switch x {
		case 1:
			return "Yes", true
		case 0:
			return "No", true
		}
	}

	return "", false
}

// localTime writes t in the formatter's zone like FormatTimestamp writes
// UTC: the fraction only when it is not zero, then the zone's
// abbreviation.
func (fm Formatter) localTime(t time.Time) string {
	t = t.In(fm.zone)
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02 15:04:05 MST")
	}

	return t.Format("2006-01-02 15:04:05.000000 MST")
}
