// Package numfmt formats numeric cell values for display: plain numbers
// with thousands separators, percentages and currency amounts, from the
// values BigQuery delivers (INT64, FLOAT64, and NUMERIC or BIGNUMERIC as
// decimal strings). Arithmetic is exact: INT64 never passes through
// float64 and decimal strings are rounded on their digits, half away from
// zero like BigQuery's ROUND. Format writes en-US separators; FormatIn
// takes a Locale with the decimal and grouping separators and the grouping
// sizes of a region.
//
// Every input is bounded: decimal strings by MaxDecimalBytes and
// MaxExponent, fixed decimals by MaxDecimals, currency symbols by
// MaxSymbolBytes, separators by MaxSeparatorBytes, and the formatted text
// by MaxOutputBytes. A value over a
// bound is an error that names the limit, never a silent cut.
package numfmt

import "errors"

// Limits on inputs and output.
const (
	// MaxDecimalBytes caps a decimal string passed to Decimal. BIGNUMERIC
	// needs at most 79 bytes (77 digits, a sign and a point).
	MaxDecimalBytes = 100
	// MaxExponent caps the magnitude of the exponent in a decimal string
	// ("1e400" parses, "1e401" does not).
	MaxExponent = 400
	// MaxDecimals caps fixed decimals (BIGNUMERIC's scale is 38).
	// WithDecimals clamps to it.
	MaxDecimals = 38
	// MaxIntegerDigits is the longest integer part rendered in positional
	// notation; longer values switch to scientific notation ("1.2e+45").
	MaxIntegerDigits = 40
	// MaxSymbolBytes caps a currency symbol or code.
	MaxSymbolBytes = 16
	// MaxOutputBytes caps formatted text. The formats cannot exceed it by
	// construction; Format returns ErrTooLong rather than a longer string.
	MaxOutputBytes = 160
)

// Errors returned by this package, wrapped with the reason.
var (
	// ErrTooLong reports an input or output over its byte limit.
	ErrTooLong = errors.New("numfmt: too long")
	// ErrBadNumber reports a string that is not a decimal number.
	ErrBadNumber = errors.New("numfmt: not a decimal number")
	// ErrSpec reports an invalid format spec.
	ErrSpec = errors.New("numfmt: invalid format")
)
