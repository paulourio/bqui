package numfmt

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxPatternBytes caps a number pattern given to ParseLocale and each
// affix of a Locale.
const MaxPatternBytes = 64

// currencySign is the placeholder for the currency symbol in patterns
// and affixes.
const currencySign = "¤"

// Affixes is the text around a currency amount: Prefix and Suffix, one of
// which holds the symbol placeholder "¤" exactly once. A negative layout
// also holds the minus sign ("-¤", or "(¤" and ")"). The zero value is the
// en-US layout: "¤" before the number, and "-¤" for negatives.
type Affixes struct {
	Prefix string
	Suffix string
}

var (
	enUSCurrency    = Affixes{Prefix: currencySign}
	enUSCurrencyNeg = Affixes{Prefix: "-" + currencySign}
)

func (a Affixes) validate() error {
	if a == (Affixes{}) {
		return nil
	}

	if len(a.Prefix)+len(a.Suffix) > MaxPatternBytes {
		return fmt.Errorf("%w: currency affixes of %d bytes exceed %d", ErrSpec, len(a.Prefix)+len(a.Suffix), MaxPatternBytes)
	}

	if !utf8.ValidString(a.Prefix) || !utf8.ValidString(a.Suffix) {
		return fmt.Errorf("%w: currency affixes are not UTF-8", ErrSpec)
	}

	if n := strings.Count(a.Prefix, currencySign) + strings.Count(a.Suffix, currencySign); n != 1 {
		return fmt.Errorf("%w: currency affixes %q %q hold %d symbols, want 1", ErrSpec, a.Prefix, a.Suffix, n)
	}

	return nil
}

func (l Locale) currency() Affixes {
	if l.Currency == (Affixes{}) {
		return enUSCurrency
	}

	return l.Currency
}

func (l Locale) currencyNeg() Affixes {
	if l.CurrencyNeg == (Affixes{}) {
		return enUSCurrencyNeg
	}

	return l.CurrencyNeg
}

// layout writes a currency amount: body is the formatted number. An ISO
// code ("USD") right next to the number gets a space, as en-US writes it.
func (a Affixes) layout(symbol, body string) string {
	var buf [MaxOutputBytes + 32]byte
	if b, ok := a.appendPrefix(buf[:0], symbol); ok {
		if len(b)+len(body)+len(a.Suffix)+len(symbol)+1 <= cap(buf) {
			b = append(b, body...)
			if b, ok = a.appendSuffix(b, symbol); ok {
				return string(b)
			}
		}
	}

	sym := symbol
	if IsCode(sym) && strings.HasSuffix(a.Prefix, currencySign) {
		sym += " "
	}

	pre := strings.Replace(a.Prefix, currencySign, sym, 1)

	sym = symbol
	if IsCode(sym) && strings.HasPrefix(a.Suffix, currencySign) {
		sym = " " + sym
	}

	return pre + body + strings.Replace(a.Suffix, currencySign, sym, 1)
}

func (a Affixes) appendPrefix(dst []byte, symbol string) ([]byte, bool) {
	before, after, found := strings.Cut(a.Prefix, currencySign)
	need := len(before) + len(after)
	if found {
		need += len(symbol) + 1
	}

	if len(dst)+need > cap(dst) {
		return dst, false
	}

	dst = append(dst, before...)
	if found {
		dst = append(dst, symbol...)
		if after == "" && IsCode(symbol) {
			dst = append(dst, ' ')
		}

		dst = append(dst, after...)
	}

	return dst, true
}

func (a Affixes) appendSuffix(dst []byte, symbol string) ([]byte, bool) {
	before, after, found := strings.Cut(a.Suffix, currencySign)
	need := len(before) + len(after)
	if found {
		need += len(symbol) + 1
	}

	if len(dst)+need > cap(dst) {
		return dst, false
	}

	dst = append(dst, before...)
	if found {
		if before == "" && IsCode(symbol) {
			dst = append(dst, ' ')
		}

		dst = append(dst, symbol...)
		dst = append(dst, after...)
	}

	return dst, true
}

// ParseLocale builds a Locale from the decimal and grouping separators
// and the positive and negative currency patterns of a region, as ICU and
// NSNumberFormatter write them: "¤#,##0.00", "#,##0.00 ¤", "-¤ #,##0.00",
// "(¤#,##0.00)", "¤#,##,##0.00". The number part ([#0,.@]) sets the
// grouping sizes; the text around it becomes the currency affixes, with
// quoted literals ('...') unquoted, two apostrophes read as one and "¤¤"
// or "¤¤¤" read as one symbol. A negative pattern that is empty, reads
// as the positive one, or holds no sign ("-", "−" or "(") gets "-" in
// front, as ICU does: NSNumberFormatter reports the positive pattern as
// the negative one in most locales. Each pattern is capped at
// MaxPatternBytes; any error wraps ErrSpec.
func ParseLocale(dec, group, pos, neg string) (Locale, error) {
	p, err := parsePattern(pos)
	if err != nil {
		return Locale{}, err
	}

	l := Locale{Decimal: dec, Group: group, Primary: p.primary, Secondary: p.secondary, Currency: p.affixes}
	l.CurrencyNeg = p.affixes

	if neg != "" {
		n, err := parsePattern(neg)
		if err != nil {
			return Locale{}, err
		}

		l.CurrencyNeg = n.affixes
	}

	// The negative affixes need a sign of their own: a "-" or "(" that the
	// positive pattern also holds is text ("'US-'¤"), not a sign.
	if a := l.CurrencyNeg; a == l.Currency || !strings.ContainsAny(a.Prefix+a.Suffix, "-(−") {
		l.CurrencyNeg.Prefix = "-" + a.Prefix
	}

	if err := l.Validate(); err != nil {
		return Locale{}, err
	}

	return l, nil
}

type pattern struct {
	affixes            Affixes
	primary, secondary int
}

func isPatternNumber(r rune) bool {
	return r == '#' || r == '0' || r == ',' || r == '.' || r == '@' || ('1' <= r && r <= '9')
}

// parsePattern splits one currency pattern into affixes and grouping.
func parsePattern(s string) (pattern, error) {
	if len(s) > MaxPatternBytes {
		return pattern{}, fmt.Errorf("%w: pattern of %d bytes exceeds %d", ErrSpec, len(s), MaxPatternBytes)
	}

	if !utf8.ValidString(s) {
		return pattern{}, fmt.Errorf("%w: pattern is not UTF-8", ErrSpec)
	}

	var pre, num, suf strings.Builder

	part, quoted := &pre, false

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size

		// '' is one apostrophe, quoted or not: literal text.
		apostrophe := r == '\'' && strings.HasPrefix(s[i:], "'")
		if apostrophe {
			i++
		}

		switch {
		case r == '\'' && !apostrophe:
			quoted = !quoted
		case !quoted && isPatternNumber(r) && part != &suf:
			part = &num
			num.WriteRune(r)
		case !quoted && r == ';':
			return pattern{}, fmt.Errorf("%w: pattern %q has a ';'", ErrSpec, s)
		default:
			if part == &num {
				part = &suf
			}

			part.WriteRune(r)
		}
	}

	if quoted || num.Len() == 0 {
		return pattern{}, fmt.Errorf("%w: pattern %q has no number part", ErrSpec, s)
	}

	p := pattern{affixes: Affixes{Prefix: oneSign(pre.String()), Suffix: oneSign(suf.String())}}
	p.primary, p.secondary = grouping(num.String())

	return p, nil
}

// oneSign collapses "¤¤" and "¤¤¤" (ISO code, plural name) into "¤".
func oneSign(s string) string {
	for strings.Contains(s, currencySign+currencySign) {
		s = strings.ReplaceAll(s, currencySign+currencySign, currencySign)
	}

	return s
}

// grouping reads the grouping sizes of a number pattern's integer part:
// "#,##0" is 3, "#,##,##0" is 3 then 2. No separator means 3 (grouping
// itself is the format's choice).
func grouping(num string) (primary, secondary int) {
	ip, _, _ := strings.Cut(num, ".")
	groups := strings.Split(ip, ",")

	if len(groups) < 2 {
		return 3, 0
	}

	primary = len(groups[len(groups)-1])
	if len(groups) > 2 {
		secondary = len(groups[len(groups)-2])
	}

	if secondary == primary {
		secondary = 0
	}

	return primary, secondary
}
