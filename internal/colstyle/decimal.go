package colstyle

import (
	"strings"
	"unicode"
	"unicode/utf8"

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
//
// It knows no formatter, so it takes only currency symbols of class Sc
// or three upper-case letters, and the usual grouping separators;
// Formatter.DecimalFraction knows the symbol and separator the text was
// formatted with.
func DecimalFraction(text, sep string) (frac int, hasSep, ok bool) {
	return decimalFraction(text, sep, "", "")
}

// DecimalFraction is the package's DecimalFraction for text fm formatted:
// fm's currency symbol (kr, zł, 円, USDT) is a valid affix and its
// locale's grouping separator (٬, ·, ", ") a valid separator.
func (fm Formatter) DecimalFraction(text, sep string) (frac int, hasSep, ok bool) {
	return decimalFraction(text, sep, fm.Symbol(), fm.loc.Locale().Group)
}

// decimalFraction is DecimalFraction where symbol (when not "") may be
// the currency affix and group (when not "") separates digit groups.
func decimalFraction(text, sep, symbol, group string) (frac int, hasSep, ok bool) {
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
	if symbol != "" { // the package function passes none: no call per cell
		pre, suf = stripSymbol(pre, suf, symbol)
	}

	if strings.HasSuffix(pre, sep) || strings.HasPrefix(suf, sep) {
		return 0, false, false
	}

	if group != "" {
		core = plainGroups(core, sep, group)
	}

	preSym, preSign, preOK := splitAffixSign(pre)
	if !preOK || !validCurrencyAffix(preSym) {
		return 0, false, false
	}

	if !validSuffix(suf, preSign) {
		return 0, false, false
	}

	if intPart, fracPart, found := strings.CutLast(core, sep); found {
		if len(fracPart) == 0 || !allASCIIDigits(fracPart) || !validIntPart(intPart, sep) {
			return 0, false, false
		}

		return len(fracPart), true, true
	}

	if !validIntPart(core, sep) {
		return 0, false, false
	}

	return 0, false, true
}

// stripSymbol drops the formatter's currency symbol from the affix that
// holds it (the prefix first), so only signs and spaces are left to
// check there.
func stripSymbol(pre, suf, symbol string) (string, string) {
	if symbol == "" {
		return pre, suf
	}

	if i := strings.Index(pre, symbol); i >= 0 {
		return cutAt(pre, i, len(symbol)), suf
	}

	if i := strings.Index(suf, symbol); i >= 0 {
		return pre, cutAt(suf, i, len(symbol))
	}

	return pre, suf
}

// cutAt is s without its n bytes at i; it copies only when text other
// than blanks lies on both sides.
func cutAt(s string, i, n int) string {
	left, right := s[:i], s[i+n:]

	switch {
	case strings.TrimSpace(right) == "":
		return left
	case strings.TrimSpace(left) == "":
		return right
	default:
		return left + right
	}
}

// plainGroups rewrites a grouping separator validIntPart does not know
// (٬, ·, ", ") as "_", which it does; the common ones pass unchanged and
// cost no allocation.
func plainGroups(core, sep, group string) string {
	if group == "" || group == sep || knownGroup(group) || !strings.Contains(core, group) {
		return core
	}

	return strings.ReplaceAll(core, group, "_")
}

// knownGroup reports a separator validIntPart takes as it is.
func knownGroup(group string) bool {
	r, size := utf8.DecodeRuneInString(group)

	return size == len(group) && isGroupingRune(r)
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

func splitAffixSign(s string) (sym string, hasSign, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false, true
	}

	if n := signPrefix(s); n > 0 {
		hasSign = true
		s = strings.TrimSpace(s[n:])
	}

	if n := signSuffix(s); n > 0 {
		if hasSign {
			return "", false, false
		}

		hasSign = true
		s = strings.TrimSpace(s[:len(s)-n])
	}

	if hasSignByte(s) {
		return "", false, false
	}

	return s, hasSign, true
}

// minusSign is U+2212, the minus sign CLDR negative patterns write;
// minusLead is its first UTF-8 byte. The ASCII signs are tested byte by
// byte first, so text without that byte pays nothing for it.
const (
	minusSign = "\u2212"
	minusLead = 0xE2
)

// hasSignByte reports a sign (-, + or U+2212) anywhere in s, in one pass
// over the short affix.
func hasSignByte(s string) bool {
	for i := range len(s) {
		switch s[i] {
		case '-', '+':
			return true
		case minusLead:
			if strings.HasPrefix(s[i:], minusSign) {
				return true
			}
		}
	}

	return false
}

// signPrefix is the length of the sign s starts with (-, +, U+2212), or 0.
func signPrefix(s string) int {
	switch {
	case s[0] == '-' || s[0] == '+':
		return 1
	case s[0] == minusLead && strings.HasPrefix(s, minusSign):
		return len(minusSign)
	default:
		return 0
	}
}

// signSuffix is the length of the sign s ends with (-, +, U+2212), or 0.
func signSuffix(s string) int {
	switch {
	case s == "":
		return 0
	case s[len(s)-1] == '-' || s[len(s)-1] == '+':
		return 1
	case len(s) >= len(minusSign) && s[len(s)-len(minusSign)] == minusLead && strings.HasSuffix(s, minusSign):
		return len(minusSign)
	default:
		return 0
	}
}

func validSuffix(suf string, preSign bool) bool {
	if suf == "" || suf == "%" {
		return true
	}

	sufSym, sufSign, ok := splitAffixSign(suf)
	if !ok || (preSign && sufSign) {
		return false
	}

	return validCurrencyAffix(sufSym)
}

func validCurrencyAffix(sym string) bool {
	if sym == "" {
		return true
	}

	if hasCurrencySymbol(sym) {
		for _, r := range sym {
			if unicode.IsSpace(r) || strings.ContainsRune("-+:()[]{}=,", r) {
				return false
			}
		}

		return true
	}

	return len(sym) == 3 && isAllUpperASCII(sym)
}

func validIntPart(s, sep string) bool {
	if s == "" || strings.Contains(s, sep) {
		return false
	}

	if !isASCIIDigit(s[0]) || !isASCIIDigit(s[len(s)-1]) {
		return false
	}

	prevSep := false
	for _, r := range s {
		if isASCIIByteRune(r) {
			prevSep = false

			continue
		}

		if prevSep || !isGroupingRune(r) {
			return false
		}

		prevSep = true
	}

	return true
}

func isASCIIByteRune(r rune) bool { return '0' <= r && r <= '9' }

func isGroupingRune(r rune) bool {
	return r == ',' || r == '.' || r == '\'' || r == '’' || r == '_' || unicode.IsSpace(r)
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
