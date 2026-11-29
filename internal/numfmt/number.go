package numfmt

import "math"

type numKind uint8

const (
	numInt numKind = iota
	numFloat
	numDecimal
)

// Value is a numeric cell value as BigQuery delivers it: INT64, FLOAT64,
// or NUMERIC and BIGNUMERIC as a decimal string. The zero value is Int(0).
type Value struct {
	k numKind
	i int64
	f float64
	d decimal // numDecimal only
}

// Int is an INT64 value, formatted exactly at any magnitude.
func Int(v int64) Value { return Value{k: numInt, i: v} }

// Float is a FLOAT64 value. NaN and ±Inf format as "NaN", "Infinity" and
// "-Infinity" in every kind; finite values round from their shortest
// round-trip decimal, the digits the grid shows.
func Float(v float64) Value { return Value{k: numFloat, f: v} }

// Decimal is a NUMERIC or BIGNUMERIC value given as a decimal string
// ("-12.50", ".5", "1e-7"). The error wraps ErrTooLong over
// MaxDecimalBytes and ErrBadNumber for anything else that is not a
// decimal number.
func Decimal(s string) (Value, error) {
	d, err := parseDecimal(s)
	if err != nil {
		return Value{}, err
	}

	return Value{k: numDecimal, d: d}, nil
}

// special is the text of a non-finite FLOAT64, "" otherwise.
func (n Value) special() string {
	if n.k != numFloat {
		return ""
	}

	switch {
	case math.IsNaN(n.f):
		return "NaN"
	case math.IsInf(n.f, 1):
		return "Infinity"
	case math.IsInf(n.f, -1):
		return "-Infinity"
	}

	return ""
}

// decimal is the exact value; n must be finite.
func (n Value) decimal() decimal {
	switch n.k {
	case numFloat:
		return floatDecimal(n.f)
	case numDecimal:
		return n.d
	default:
		return intDecimal(n.i)
	}
}

// sciFloat reports whether automatic decimals put a FLOAT64 in scientific
// notation, the rule of results.FormatFloat.
func (n Value) sciFloat() bool {
	a := math.Abs(n.f)

	return n.k == numFloat && a != 0 && (a < 1e-6 || a >= 1e21)
}
