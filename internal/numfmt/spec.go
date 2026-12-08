package numfmt

import (
	"fmt"
	"unicode"
	"unicode/utf8"
)

// Kind is what a Spec formats a value as.
type Kind uint8

// Kinds of format.
const (
	KindNumber   Kind = iota // plain number: "1,234.5"
	KindPercent              // fraction as percent: 0.25 → "25%"
	KindCurrency             // amount with a symbol: "$1,234.50"
	KindBytes                // byte count with a binary or decimal prefix: "1.50 KiB"
	KindSI                   // SI prefix: "1.5k", "250µ"
	KindDuration             // duration: "1h 02m 03s"
)

// ByteUnits picks the prefixes of a byte count.
type ByteUnits uint8

// Byte prefixes.
const (
	IEC     ByteUnits = iota // powers of 1024: KiB, MiB, GiB…
	SIBytes                  // powers of 1000: kB, MB, GB…
)

// Negative is how a negative value is marked.
type Negative uint8

// Negative styles.
const (
	Minus  Negative = iota // "-$1.00"
	Parens                 // "($1.00)"
)

// Spec is an immutable, comparable format. The zero value is Number with
// automatic decimals and thousands separators. Build one with a
// constructor and the With methods; each returns a new Spec.
type Spec struct {
	kind    Kind
	dec     int // fixed decimals + 1; 0 means automatic
	maxDec  int // maximum automatic decimals + 1 (KindNumber only); 0 means uncapped
	noGroup bool
	neg     Negative
	symbol  string
	bytes   ByteUnits
	trim    bool // Bytes: drop trailing zeros of automatic decimals
	short   bool // Currency: k/M/B/T suffixes, no cents (< 1,000), at most 1 decimal trimmed when scaled
	unit    TimeUnit
	style   DurStyle
	pinned  bool // pin holds the prefix power (Bytes, SI, short Currency) or ladder step (Compact); see ForTicks
	pin     int
	// tickSci writes scientific notation rounded at 10^tickPlace (in
	// display units); see ForTicks.
	tickSci   bool
	tickPlace int
	// loc is set only on the copy a call to format renders with; specs
	// callers hold keep the zero value, so equal specs compare equal.
	loc Locale
}

// Number formats plain numbers. Automatic decimals show the value
// exactly: INT64 as is, decimal strings without trailing fraction zeros,
// FLOAT64 with its shortest round-trip digits.
func Number() Spec { return Spec{kind: KindNumber} }

// Percent formats a fraction as a percentage (×100) with at most two
// automatic decimals.
func Percent() Spec { return Spec{kind: KindPercent} }

// Currency formats an amount with a leading symbol ("$", "€") or ISO code
// ("USD", followed by a space), two automatic decimals and grouping. The
// symbol is checked by Validate and Format.
func Currency(symbol string) Spec { return Spec{kind: KindCurrency, symbol: symbol} }

// Bytes formats a byte count with the largest prefix not above it, two
// automatic decimals with a prefix and none without ("512 B").
func Bytes(u ByteUnits) Spec { return Spec{kind: KindBytes, bytes: u} }

// SI formats a value with an SI prefix from q (10^-30) to Q (10^30), three
// automatic significant digits: 1500 → "1.5k", 0.00025 → "250µ".
func SI() Spec { return Spec{kind: KindSI} }

// WithDecimals fixes the fraction digits to n, clamped to MaxDecimals;
// n < 0 restores automatic decimals.
func (s Spec) WithDecimals(n int) Spec {
	if n < 0 {
		s.dec = 0
	} else {
		s.dec = min(n, MaxDecimals) + 1
	}

	return s
}

// WithMaxDecimals caps automatic fraction digits to n (clamped to
// MaxDecimals), rounding half away from zero and trimming trailing
// fractional zeros; n < 0 removes the cap. Only Number and Percent take
// it; fixed decimals ignore it.
func (s Spec) WithMaxDecimals(n int) Spec {
	if n < 0 {
		s.maxDec = 0
	} else {
		s.maxDec = min(n, MaxDecimals) + 1
	}

	return s
}

// WithGrouping turns thousands separators on or off.
func (s Spec) WithGrouping(on bool) Spec {
	s.noGroup = !on

	return s
}

// WithNegative sets how negative values are marked.
func (s Spec) WithNegative(n Negative) Spec {
	s.neg = n

	return s
}

// Kind returns the kind of format.
func (s Spec) Kind() Kind { return s.kind }

// Decimals returns the fixed fraction digits; ok is false when automatic.
func (s Spec) Decimals() (n int, ok bool) { return s.dec - 1, s.dec > 0 }

// MaxDecimals returns the automatic fraction-digit cap; ok is false when
// uncapped.
func (s Spec) MaxDecimals() (n int, ok bool) { return s.maxDec - 1, s.maxDec > 0 }

// Grouping reports whether thousands separators are on.
func (s Spec) Grouping() bool { return !s.noGroup }

// Negative returns how negative values are marked.
func (s Spec) Negative() Negative { return s.neg }

// Symbol returns the currency symbol ("" for other kinds).
func (s Spec) Symbol() string { return s.symbol }

// WithTrimmedZeros drops the trailing fraction zeros of a byte count's
// automatic decimals: "1.5 MiB" and "2 MiB" instead of "1.50 MiB" and
// "2.00 MiB". Only Bytes takes it; fixed decimals ignore it.
func (s Spec) WithTrimmedZeros(on bool) Spec {
	s.trim = on

	return s
}

// TrimmedZeros reports whether WithTrimmedZeros is on.
func (s Spec) TrimmedZeros() bool { return s.trim }

// WithShort abbreviates a Currency amount with k, M, B or T suffixes:
// amounts under 1,000 drop cents (0 decimals), and scaled amounts keep
// at most one trimmed decimal ("$501", "$1k", "$1.2k", "$1.5M"). Only
// Currency takes it; fixed decimals override the automatic precision.
func (s Spec) WithShort(on bool) Spec {
	s.short = on

	return s
}

// Short reports whether WithShort is on.
func (s Spec) Short() bool { return s.short }

// ByteUnits returns the byte prefixes (meaningful for KindBytes).
func (s Spec) ByteUnits() ByteUnits { return s.bytes }

// Validate reports whether s can format values; the error wraps ErrSpec.
func (s Spec) Validate() error {
	if s.kind > KindDuration {
		return fmt.Errorf("%w: unknown kind %d", ErrSpec, s.kind)
	}

	if s.neg > Parens {
		return fmt.Errorf("%w: unknown negative style %d", ErrSpec, s.neg)
	}

	if s.bytes > SIBytes || (s.bytes != IEC && s.kind != KindBytes) {
		return fmt.Errorf("%w: byte units %d on kind %d", ErrSpec, s.bytes, s.kind)
	}

	if s.trim && s.kind != KindBytes {
		return fmt.Errorf("%w: trimmed zeros on kind %d", ErrSpec, s.kind)
	}

	if s.short && s.kind != KindCurrency {
		return fmt.Errorf("%w: short on kind %d", ErrSpec, s.kind)
	}

	if s.maxDec > 0 && s.kind != KindNumber && s.kind != KindPercent {
		return fmt.Errorf("%w: max decimals on kind %d", ErrSpec, s.kind)
	}

	if s.unit > Days || s.style > Compact || (s.kind != KindDuration && (s.unit != Millis || s.style != Units)) {
		return fmt.Errorf("%w: duration unit %d, style %d on kind %d", ErrSpec, s.unit, s.style, s.kind)
	}

	if s.kind != KindCurrency {
		if s.symbol != "" {
			return fmt.Errorf("%w: symbol on a non-currency format", ErrSpec)
		}

		return nil
	}

	return checkSymbol(s.symbol)
}

func checkSymbol(sym string) error {
	switch {
	case sym == "":
		return fmt.Errorf("%w: empty currency symbol", ErrSpec)
	case len(sym) > MaxSymbolBytes:
		return fmt.Errorf("%w: currency symbol of %d bytes exceeds %d", ErrSpec, len(sym), MaxSymbolBytes)
	case !utf8.ValidString(sym):
		return fmt.Errorf("%w: currency symbol is not UTF-8", ErrSpec)
	}

	for _, r := range sym {
		if r == '=' || unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return fmt.Errorf("%w: currency symbol %q has %q", ErrSpec, sym, r)
		}
	}

	return nil
}

// IsCode reports whether a currency symbol is an ISO-style code (ASCII letters
// only), which is followed by a space.
func IsCode(sym string) bool {
	for i := range len(sym) {
		c := sym[i] | 0x20
		if c < 'a' || c > 'z' {
			return false
		}
	}

	return sym != ""
}
