package results

import (
	"errors"
	"fmt"

	"github.com/paulourio/bqui/internal/numfmt"
)

// ErrNotNumeric reports a number format applied to a non-numeric column.
var ErrNotNumeric = errors.New("not a numeric column")

// CheckFormat reports whether s can format a column of type typ: nil for
// INT64, FLOAT64, NUMERIC and BIGNUMERIC with a valid spec.
func CheckFormat(s numfmt.Spec, typ string) error {
	switch typ {
	case TypeInt64, TypeFloat64, TypeNumeric, TypeBigNumeric:
		return s.Validate()
	}

	return fmt.Errorf("%w: %s", ErrNotNumeric, typ)
}

// FormatNumber renders a numeric cell value with s. It returns false for
// NULL, for a value whose Go type does not match typ, and for any format
// error; the caller then shows FormatCell's text. It never panics.
func FormatNumber(s numfmt.Spec, typ string, v any) (string, bool) {
	var (
		n   numfmt.Value
		err error
	)

	switch x := v.(type) {
	case int64:
		if typ != TypeInt64 {
			return "", false
		}

		n = numfmt.Int(x)
	case float64:
		if typ != TypeFloat64 {
			return "", false
		}

		n = numfmt.Float(x)
	case string:
		if typ != TypeNumeric && typ != TypeBigNumeric {
			return "", false
		}

		n, err = numfmt.Decimal(x)
	default:
		return "", false
	}

	if err != nil {
		return "", false
	}

	out, err := s.Format(n)

	return out, err == nil
}
