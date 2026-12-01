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
	n, ok := NumberValue(typ, v)
	if !ok {
		return "", false
	}

	out, err := s.Format(n)

	return out, err == nil
}

// NumberValue converts a numeric cell value for numfmt. It returns false
// for NULL, for a value whose Go type does not match typ and for a
// NUMERIC or BIGNUMERIC string that does not parse.
func NumberValue(typ string, v any) (numfmt.Value, bool) {
	switch x := v.(type) {
	case int64:
		return numfmt.Int(x), typ == TypeInt64
	case float64:
		return numfmt.Float(x), typ == TypeFloat64
	case string:
		if typ != TypeNumeric && typ != TypeBigNumeric {
			return numfmt.Value{}, false
		}

		n, err := numfmt.Decimal(x)

		return n, err == nil
	default:
		return numfmt.Value{}, false
	}
}
