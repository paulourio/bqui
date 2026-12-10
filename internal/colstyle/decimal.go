package colstyle

import (
	"strings"
	"unicode"

	"github.com/paulourio/bqui/internal/numfmt"
)

// DecimalAlignMaxDecimals is the default fractional-digit cap when a
// numeric column uses AlignDecimal with an uncapped format (Default or
// Ratio) and Automatic precision. Values are rounded half away from
// zero (0.15 → 0.2) with trailing fractional zeros trimmed; Copy, Export
// and the Inspector keep raw values.
const DecimalAlignMaxDecimals = MaxPrecision

// DecimalAlignSeparator returns the decimal separator used to vertically
// align a column of type typ in format f and locale loc, and whether the
// format supports decimal-point alignment. Formats with variable-width
// suffixes (Data Size, Short Currency, Compact SI, Duration) or
// non-decimal values return ok = false and fall back to plain right
// alignment.
func DecimalAlignSeparator(f Format, typ string, loc numfmt.Locale) (sep string, ok bool) {
	if !AlignEnabled(AlignDecimal, typ) {
		return "", false
	}

	kind := f.Kind
	if kind != FormatDefault && !Enabled(kind, typ) {
		kind = FormatDefault
	}

	switch kind {
	case FormatDefault:
		return ".", true
	case FormatNumber, FormatQuantity, FormatPercent, FormatCurrency, FormatRatio:
		if loc.Decimal == "" {
			return ".", true
		}

		return loc.Decimal, true
	default:
		return "", false
	}
}

// DecimalSeparator returns the decimal separator for vertically aligning a
// column of type typ in format f under fm's locale, and whether the format
// supports decimal-point alignment.
func (fm Formatter) DecimalSeparator(f Format, typ string) (string, bool) {
	return DecimalAlignSeparator(f, typ, fm.loc.Locale())
}

// CellText returns the display text of v for a column with style st and
// type typ. When st.Align is AlignDecimal on a numeric column with an
// uncapped format (Default or Ratio) and Automatic precision, it caps
// fractional digits to DecimalAlignMaxDecimals (rounded half away from
// zero, trailing zeros trimmed). Otherwise it delegates to Text.
func (fm Formatter) CellText(st Style, typ string, v any) (string, bool) {
	f := st.Format
	if st.Align == AlignDecimal && AlignEnabled(AlignDecimal, typ) && f.Precision.IsAuto() {
		kind := f.Kind
		if kind != FormatDefault && !Enabled(kind, typ) {
			kind = FormatDefault
		}

		switch kind {
		case FormatDefault:
			return fm.defaultText(DecimalAlignMaxDecimals, typ, v)
		case FormatRatio:
			return fm.numberText(ratio.WithMaxDecimals(DecimalAlignMaxDecimals), true, typ, v)
		default:
		}
	}

	return fm.Text(f, typ, v)
}

// DecimalFraction inspects rendered cell text for decimal-point alignment
// around sep. It returns the fractional digit count after sep, whether sep
// is present, and whether text is an alignable decimal number (ignoring an
// optional trailing "%" suffix, outer negative parentheses, and currency
// prefixes/suffixes). Scientific notation ("1.5e-07", "1e+21"),
// non-numeric text ("NaN", "Infinity", "null", "") and values with unit
// suffixes ("512 B", "1.5 MiB", "1.5k") return ok = false.
func DecimalFraction(text, sep string) (frac int, hasSep, ok bool) {
	if text == "" || sep == "" {
		return 0, false, false
	}

	s := text
	if len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		s = s[1 : len(s)-1]
	}

	first, last := digitBounds(s)
	if first < 0 {
		return 0, false, false
	}

	pre, core, suf := s[:first], s[first:last+1], s[last+1:]
	if strings.HasSuffix(pre, sep) || strings.HasPrefix(suf, sep) {
		return 0, false, false
	}

	if containsASCIILetter(core) || !validSuffix(suf) {
		return 0, false, false
	}

	if intPart, fracPart, found := strings.CutLast(core, sep); found {
		if len(fracPart) == 0 || !allASCIIDigits(fracPart) || !hasASCIIDigit(intPart) {
			return 0, false, false
		}

		return len(fracPart), true, true
	}

	return 0, false, true
}

// DecimalPad returns how many digit widths and whether one decimal
// separator width must be added as trailing inset so text's decimal point
// lines up with a column whose widest fraction has maxFrac digits. Returns
// (0, false) when maxFrac ≤ 0 or text does not align (scientific notation,
// NaN, Infinity, null, or more than maxFrac fractional digits).
func DecimalPad(text, sep string, maxFrac int) (digits int, needSep bool) {
	if maxFrac <= 0 {
		return 0, false
	}

	frac, hasSep, ok := DecimalFraction(text, sep)
	if !ok || frac > maxFrac {
		return 0, false
	}

	return maxFrac - frac, !hasSep
}

func digitBounds(s string) (first, last int) {
	first = -1

	for i := range len(s) {
		if isASCIIDigit(s[i]) {
			if first < 0 {
				first = i
			}

			last = i
		}
	}

	return first, last
}

func validSuffix(suf string) bool {
	if suf == "" || suf == "%" || !containsASCIILetter(suf) {
		return true
	}

	trimmed := strings.TrimSpace(suf)

	return hasCurrencySymbol(trimmed) || (len(trimmed) == 3 && isAllUpperASCII(trimmed))
}

func hasCurrencySymbol(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Sc, r) {
			return true
		}
	}

	return false
}

func isAllUpperASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}

	return s != ""
}

func isASCIIDigit(c byte) bool { return '0' <= c && c <= '9' }

func allASCIIDigits(s string) bool {
	for i := range len(s) {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}

	return true
}

func hasASCIIDigit(s string) bool {
	for i := range len(s) {
		if isASCIIDigit(s[i]) {
			return true
		}
	}

	return false
}

func containsASCIILetter(s string) bool {
	for i := range len(s) {
		c := s[i]
		if ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') {
			return true
		}
	}

	return false
}
