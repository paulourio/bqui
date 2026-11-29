package numfmt

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// decimal is the exact value (-1)^neg × mant × 10^exp, mant ≥ 0. Every
// operation returns a new value; mant is never mutated after creation.
type decimal struct {
	neg  bool
	mant *big.Int
	exp  int
}

var (
	bigOne = big.NewInt(1)
	bigTen = big.NewInt(10)
)

func pow10(n int) *big.Int {
	return new(big.Int).Exp(bigTen, big.NewInt(int64(n)), nil)
}

func intDecimal(v int64) decimal {
	m := new(big.Int).SetInt64(v)
	neg := m.Sign() < 0

	return decimal{neg: neg, mant: m.Abs(m)}
}

// floatDecimal is the shortest decimal that round-trips to f, the digits
// the grid shows. f must be finite.
func floatDecimal(f float64) decimal {
	d, err := parseDecimal(strconv.FormatFloat(f, 'e', -1, 64))
	if err != nil {
		return decimal{mant: new(big.Int)}
	}

	return d
}

func badNumber(s string) error { return fmt.Errorf("%w: %q", ErrBadNumber, s) }

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// scanDigits returns the index after the run of digits starting at i.
func scanDigits(s string, i int) int {
	for i < len(s) && isDigit(s[i]) {
		i++
	}

	return i
}

// parseDecimal reads [+-]? (digits [. digits?] | . digits) ([eE] [+-]? d{1,4})?.
func parseDecimal(s string) (decimal, error) {
	if len(s) > MaxDecimalBytes {
		return decimal{}, fmt.Errorf("%w: decimal of %d bytes exceeds %d", ErrTooLong, len(s), MaxDecimalBytes)
	}

	i, neg := 0, false

	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}

	intEnd := scanDigits(s, i)
	digits := s[i:intEnd]
	i = intEnd
	nFrac := 0

	if i < len(s) && s[i] == '.' {
		fracEnd := scanDigits(s, i+1)
		nFrac = fracEnd - i - 1
		digits += s[i+1 : fracEnd]
		i = fracEnd
	}

	if digits == "" {
		return decimal{}, badNumber(s)
	}

	exp, i, ok := parseExponent(s, i)
	if !ok || i != len(s) {
		return decimal{}, badNumber(s)
	}

	mant, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return decimal{}, badNumber(s)
	}

	return decimal{neg: neg, mant: mant, exp: exp - nFrac}, nil
}

// parseExponent reads an optional exponent at s[i:]; ok is false when it
// is malformed or beyond ±MaxExponent.
func parseExponent(s string, i int) (exp, next int, ok bool) {
	if i >= len(s) || (s[i] != 'e' && s[i] != 'E') {
		return 0, i, true
	}

	i++
	neg := false

	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}

	end := scanDigits(s, i)
	if end == i || end-i > 4 {
		return 0, end, false
	}

	n, err := strconv.Atoi(s[i:end])
	if err != nil || n > MaxExponent {
		return 0, end, false
	}

	if neg {
		n = -n
	}

	return n, end, true
}

func (d decimal) isZero() bool { return d.mant.Sign() == 0 }

// negative reports whether the value shows a minus sign: zero never does.
func (d decimal) negative() bool { return d.neg && !d.isZero() }

func numDigits(m *big.Int) int {
	if m.Sign() == 0 {
		return 1
	}

	return len(m.String())
}

// order is floor(log10|d|) for a non-zero d.
func (d decimal) order() int { return numDigits(d.mant) - 1 + d.exp }

// intDigits is the length of the integer part in positional notation.
func (d decimal) intDigits() int {
	if d.isZero() {
		return 1
	}

	return max(1, d.order()+1)
}

// divRound is num/den rounded half away from zero, for num, den ≥ 0.
func divRound(num, den *big.Int) *big.Int {
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if r.Lsh(r, 1).Cmp(den) >= 0 {
		q.Add(q, bigOne)
	}

	return q
}

// round rounds to places fraction digits (negative: to tens, hundreds…),
// half away from zero.
func (d decimal) round(places int) decimal {
	k := -places - d.exp
	if k <= 0 {
		return d
	}

	return decimal{neg: d.neg, mant: divRound(d.mant, pow10(k)), exp: -places}
}

// roundSig rounds to sig significant digits.
func (d decimal) roundSig(sig int) decimal {
	if d.isZero() {
		return d
	}

	return d.round(sig - 1 - d.order())
}

// shift multiplies by 10^k.
func (d decimal) shift(k int) decimal {
	return decimal{neg: d.neg, mant: d.mant, exp: d.exp + k}
}

// trimFrac drops trailing zeros of the fraction.
func (d decimal) trimFrac() decimal {
	m, exp := d.mant, d.exp
	if m.Sign() == 0 {
		return decimal{neg: d.neg, mant: m}
	}

	r := new(big.Int)
	for exp < 0 {
		q, rem := new(big.Int).QuoRem(m, bigTen, r)
		if rem.Sign() != 0 {
			break
		}

		m, exp = q, exp+1
	}

	return decimal{neg: d.neg, mant: m, exp: exp}
}

// fracDigits is the count of fraction digits d carries.
func (d decimal) fracDigits() int { return max(0, -d.exp) }

// fixed renders |d| with exactly decimals fraction digits; d must already
// be rounded to at most that many.
func (d decimal) fixed(decimals int, group bool) string {
	m := d.mant
	if e := d.exp + decimals; e > 0 {
		m = new(big.Int).Mul(m, pow10(e))
	}

	s := m.String()
	if len(s) <= decimals {
		s = strings.Repeat("0", decimals-len(s)+1) + s
	}

	ip, fp := s[:len(s)-decimals], s[len(s)-decimals:]
	if group {
		ip = groupDigits(ip)
	}

	if decimals == 0 {
		return ip
	}

	return ip + "." + fp
}

// groupDigits puts a comma every three digits from the right.
func groupDigits(s string) string {
	if len(s) <= 3 {
		return s
	}

	var b strings.Builder

	b.Grow(len(s) + len(s)/3)

	head := len(s) % 3
	if head == 0 {
		head = 3
	}

	b.WriteString(s[:head])

	for i := head; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}

	return b.String()
}

// sci renders |d| in scientific notation with frac mantissa fraction
// digits, or the significant digits (at most MaxDecimals+1) when frac < 0.
// The exponent has at least two digits, as strconv writes it.
func (d decimal) sci(frac int) string {
	sig := frac + 1
	if frac < 0 {
		sig = MaxDecimals + 1
	}

	r := d.roundSig(sig)
	digits := r.mant.String()
	e := len(digits) - 1 + r.exp

	switch {
	case r.isZero():
		e = 0
	case frac < 0:
		digits = strings.TrimRight(digits, "0")
	case len(digits) > sig:
		digits = digits[:sig] // a carry appended zeros
	default:
		digits += strings.Repeat("0", sig-len(digits))
	}

	mantissa := digits[:1]
	if len(digits) > 1 {
		mantissa += "." + digits[1:]
	}

	sign := "+"
	if e < 0 {
		sign, e = "-", -e
	}

	es := strconv.Itoa(e)
	if len(es) < 2 {
		es = "0" + es
	}

	return mantissa + "e" + sign + es
}

// positional renders |d| (already rounded to decimals) in positional
// notation, or in scientific notation with sciFrac mantissa digits when the
// integer part is longer than MaxIntegerDigits.
func (d decimal) positional(decimals, sciFrac int, group bool) string {
	if d.intDigits() > MaxIntegerDigits {
		return d.sci(sciFrac)
	}

	return d.fixed(decimals, group)
}
