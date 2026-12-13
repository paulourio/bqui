package numfmt

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxSeparatorBytes caps a locale's decimal or grouping separator. The
// longest in CLDR is a few bytes (U+202F, the narrow no-break space, is
// three).
const MaxSeparatorBytes = 8

// Locale is how numbers are written in a region: the decimal separator,
// the grouping separator and the grouping sizes. Primary is the size of
// the group next to the decimal point, Secondary the size of every group
// further left (0 means Primary): en-US groups 3 and 3, hi-IN 3 and 2
// ("1,23,45,678.9"). Currency and CurrencyNeg lay out currency amounts
// (see Affixes); their zero values are the en-US layout. The zero Locale
// is invalid; EnUS is the default.
type Locale struct {
	Decimal     string
	Group       string
	Primary     int
	Secondary   int
	Currency    Affixes
	CurrencyNeg Affixes
}

// EnUS is the locale Format uses: "1,234.5".
var EnUS = Locale{Decimal: ".", Group: ",", Primary: 3, Secondary: 3}

// Validate reports whether l can format numbers; the error wraps ErrSpec.
// An empty Group is valid and writes no separators.
func (l Locale) Validate() error {
	if l.Decimal == "" {
		return fmt.Errorf("%w: empty decimal separator", ErrSpec)
	}

	if l.Decimal == l.Group {
		return fmt.Errorf("%w: decimal and grouping separators are both %q", ErrSpec, l.Decimal)
	}

	for _, sep := range [...]string{l.Decimal, l.Group} {
		if err := checkSeparator(sep); err != nil {
			return err
		}
	}

	if l.Primary < 1 || l.Primary > 9 || l.Secondary < 0 || l.Secondary > 9 {
		return fmt.Errorf("%w: grouping sizes %d and %d are outside 1–9", ErrSpec, l.Primary, l.Secondary)
	}

	for _, a := range [...]Affixes{l.Currency, l.CurrencyNeg} {
		if err := a.validate(); err != nil {
			return err
		}
	}

	// A negative layout must mark the sign, or -5 would read as 5.
	if n := l.CurrencyNeg; n != (Affixes{}) && !strings.ContainsAny(n.Prefix+n.Suffix, "-(−") {
		return fmt.Errorf("%w: negative currency layout %q %q has no sign", ErrSpec, n.Prefix, n.Suffix)
	}

	return nil
}

func checkSeparator(sep string) error {
	if len(sep) > MaxSeparatorBytes {
		return fmt.Errorf("%w: separator of %d bytes exceeds %d", ErrSpec, len(sep), MaxSeparatorBytes)
	}

	if !utf8.ValidString(sep) {
		return fmt.Errorf("%w: separator is not UTF-8", ErrSpec)
	}

	for _, r := range sep {
		if unicode.IsDigit(r) || r == '-' || r == '+' || (!unicode.IsPrint(r) && !unicode.IsSpace(r)) {
			return fmt.Errorf("%w: separator %q has %q", ErrSpec, sep, r)
		}
	}

	return nil
}

// secondary is the size of the groups left of the first one.
func (l Locale) secondary() int {
	if l.Secondary == 0 {
		return l.Primary
	}

	return l.Secondary
}

// group writes the locale's grouping separators into a run of digits.
func (l Locale) group(s string) string {
	if l.Group == "" || len(s) <= l.Primary {
		return s
	}

	var buf [MaxOutputBytes]byte
	if b, ok := l.appendGroupBytes(buf[:0], []byte(s)); ok {
		return string(b)
	}

	var b strings.Builder

	left, sec := len(s)-l.Primary, l.secondary()

	head := left % sec
	if head == 0 {
		head = sec
	}

	b.Grow(len(s) + (left/sec+1)*len(l.Group))
	b.WriteString(s[:head])

	for i := head; i < left; i += sec {
		b.WriteString(l.Group)
		b.WriteString(s[i : i+sec])
	}

	b.WriteString(l.Group)
	b.WriteString(s[left:])

	return b.String()
}

// appendGroupBytes appends digits with l's grouping separators to dst when it
// fits in cap(dst); ok is false otherwise.
func (l Locale) appendGroupBytes(dst, digits []byte) ([]byte, bool) {
	if l.Group == "" || len(digits) <= l.Primary {
		if len(dst)+len(digits) > cap(dst) {
			return dst, false
		}

		return append(dst, digits...), true
	}

	left, sec := len(digits)-l.Primary, l.secondary()

	head := left % sec
	if head == 0 {
		head = sec
	}

	need := len(digits) + ((left-head)/sec+1)*len(l.Group)
	if len(dst)+need > cap(dst) {
		return dst, false
	}

	dst = append(dst, digits[:head]...)

	for i := head; i < left; i += sec {
		dst = append(dst, l.Group...)
		dst = append(dst, digits[i:i+sec]...)
	}

	dst = append(dst, l.Group...)
	dst = append(dst, digits[left:]...)

	return dst, true
}

// FormatIn renders n with the separators of loc. Format(n) is
// FormatIn(EnUS, n). An invalid loc is an ErrSpec error; the caller
// usually falls back to EnUS.
func (s Spec) FormatIn(loc Locale, n Value) (string, error) {
	if err := loc.Validate(); err != nil {
		return "", err
	}

	s.loc = loc

	return s.format(n)
}

// CheckedLocale is a Locale that passed Validate, for callers that format
// many values in one locale (grid cells): FormatChecked skips the check
// FormatIn makes on every call. The zero value is EnUS.
type CheckedLocale struct{ loc Locale }

// Check validates l once; the error wraps ErrSpec.
func (l Locale) Check() (CheckedLocale, error) {
	if err := l.Validate(); err != nil {
		return CheckedLocale{}, err
	}

	return CheckedLocale{loc: l}, nil
}

// Locale returns the checked locale (EnUS for the zero value).
func (c CheckedLocale) Locale() Locale {
	if c.loc == (Locale{}) {
		return EnUS
	}

	return c.loc
}

// FormatChecked is FormatIn for a locale already checked.
func (s Spec) FormatChecked(c CheckedLocale, n Value) (string, error) {
	s.loc = c.Locale()

	return s.format(n)
}
