package numfmt

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"
)

// decimal is the exact value (-1)^neg × mant × 10^exp, mant ≥ 0. Every
// operation returns a new value; big is never mutated after creation.
// When big is nil, small holds mant with zero heap allocations: all int64,
// all finite float64 (≤17 shortest digits from Go's Ryū), and decimal
// strings up to 19–20 digits fit in small.
type decimal struct {
	neg   bool
	small uint64
	big   *big.Int
	exp   int
}

var (
	bigOne = big.NewInt(1)
	bigTen = big.NewInt(10)

	// pow10U64[k] is 10^k for 0 ≤ k ≤ 19 (10^19 < 2^64).
	pow10U64 = [20]uint64{
		1,
		10,
		100,
		1_000,
		10_000,
		100_000,
		1_000_000,
		10_000_000,
		100_000_000,
		1_000_000_000,
		10_000_000_000,
		100_000_000_000,
		1_000_000_000_000,
		10_000_000_000_000,
		100_000_000_000_000,
		1_000_000_000_000_000,
		10_000_000_000_000_000,
		100_000_000_000_000_000,
		1_000_000_000_000_000_000,
		10_000_000_000_000_000_000,
	}
)

func pow10(n int) *big.Int {
	return new(big.Int).Exp(bigTen, big.NewInt(int64(n)), nil)
}

func decimalFromBig(neg bool, m *big.Int, exp int) decimal {
	if m == nil {
		return decimal{neg: neg, exp: exp}
	}

	if m.IsUint64() {
		return decimal{neg: neg, small: m.Uint64(), exp: exp}
	}

	return decimal{neg: neg, big: m, exp: exp}
}

func (d decimal) bigInt() *big.Int {
	if d.big != nil {
		return d.big
	}

	return new(big.Int).SetUint64(d.small)
}

func intDecimal(v int64) decimal {
	if v < 0 {
		// Works for math.MinInt64 too: uint64(-math.MinInt64) == 1<<63.
		return decimal{neg: true, small: uint64(-v)}
	}

	return decimal{small: uint64(v)}
}

// floatDecimal is the shortest decimal that round-trips to f, the digits
// the grid shows. f must be finite. Uses Go's Ryū (strconv.AppendFloat)
// into a stack buffer with zero heap allocations.
func floatDecimal(f float64) decimal {
	var buf [32]byte

	b := strconv.AppendFloat(buf[:0], f, 'e', -1, 64)

	i, neg := 0, false
	if i < len(b) && b[i] == '-' {
		neg = true
		i++
	}

	var (
		mant  uint64
		nFrac int
		dot   bool
	)

	for ; i < len(b); i++ {
		c := b[i]
		if c == '.' {
			dot = true
			continue
		}

		if c == 'e' || c == 'E' {
			i++
			break
		}

		if !isDigit(c) {
			return decimal{}
		}

		mant = mant*10 + uint64(c-'0')
		if dot {
			nFrac++
		}
	}

	expNeg := false
	if i < len(b) && (b[i] == '+' || b[i] == '-') {
		expNeg = b[i] == '-'
		i++
	}

	exp := 0
	for ; i < len(b); i++ {
		if !isDigit(b[i]) {
			return decimal{}
		}

		exp = exp*10 + int(b[i]-'0')
	}

	if expNeg {
		exp = -exp
	}

	return decimal{neg: neg, small: mant, exp: exp - nFrac}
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
	intPart := s[i:intEnd]
	i = intEnd

	var (
		fracPart string
		nFrac    int
	)

	if i < len(s) && s[i] == '.' {
		fracEnd := scanDigits(s, i+1)
		fracPart = s[i+1 : fracEnd]
		nFrac = len(fracPart)
		i = fracEnd
	}

	if len(intPart)+len(fracPart) == 0 {
		return decimal{}, badNumber(s)
	}

	exp, i, ok := parseExponent(s, i)
	if !ok || i != len(s) {
		return decimal{}, badNumber(s)
	}

	if small, fits := parseUint64Pair(intPart, fracPart); fits {
		return decimal{neg: neg, small: small, exp: exp - nFrac}, nil
	}

	mant, ok := new(big.Int).SetString(intPart+fracPart, 10)
	if !ok {
		return decimal{}, badNumber(s)
	}

	return decimal{neg: neg, big: mant, exp: exp - nFrac}, nil
}

func parseUint64Pair(a, b string) (uint64, bool) {
	const (
		maxMul10 = math.MaxUint64 / 10
		maxRem10 = math.MaxUint64 % 10
	)

	var v uint64

	for _, part := range [...]string{a, b} {
		for j := range len(part) {
			d := uint64(part[j] - '0')
			if v > maxMul10 || (v == maxMul10 && d > maxRem10) {
				return 0, false
			}

			v = v*10 + d
		}
	}

	return v, true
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

func (d decimal) isZero() bool {
	if d.big != nil {
		return d.big.Sign() == 0
	}

	return d.small == 0
}

// negative reports whether the value shows a minus sign: zero never does.
func (d decimal) negative() bool { return d.neg && !d.isZero() }

func digitsU64(v uint64) int {
	for i := 1; i < len(pow10U64); i++ {
		if v < pow10U64[i] {
			return i
		}
	}

	return len(pow10U64)
}

func numDigits(m *big.Int) int {
	if m.Sign() == 0 {
		return 1
	}

	if m.IsUint64() {
		return digitsU64(m.Uint64())
	}

	return len(m.String())
}

func (d decimal) digits() int {
	if d.big != nil {
		return numDigits(d.big)
	}

	return digitsU64(d.small)
}

// order is floor(log10|d|) for a non-zero d.
func (d decimal) order() int { return d.digits() - 1 + d.exp }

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

	if d.big == nil {
		if k >= len(pow10U64) {
			// d.small < 2^64 < 5×10^19 = 10^20/2, so any k ≥ 20 rounds to 0.
			return decimal{neg: d.neg, exp: -places}
		}

		den := pow10U64[k]
		q, r := d.small/den, d.small%den

		if r >= den/2 {
			q++
		}

		return decimal{neg: d.neg, small: q, exp: -places}
	}

	return decimalFromBig(d.neg, divRound(d.big, pow10(k)), -places)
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
	return decimal{neg: d.neg, small: d.small, big: d.big, exp: d.exp + k}
}

// trimFrac drops trailing zeros of the fraction.
func (d decimal) trimFrac() decimal {
	if d.big == nil {
		if d.small == 0 {
			return decimal{neg: d.neg}
		}

		m, exp := d.small, d.exp
		for exp < 0 && m%10 == 0 {
			m /= 10
			exp++
		}

		return decimal{neg: d.neg, small: m, exp: exp}
	}

	m, exp := d.big, d.exp
	if m.Sign() == 0 {
		return decimal{neg: d.neg}
	}

	r := new(big.Int)
	for exp < 0 {
		q, rem := new(big.Int).QuoRem(m, bigTen, r)
		if rem.Sign() != 0 {
			break
		}

		m, exp = q, exp+1
	}

	return decimalFromBig(d.neg, m, exp)
}

// fracDigits is the count of fraction digits d carries.
func (d decimal) fracDigits() int { return max(0, -d.exp) }

// floorAbsU64 returns floor(|d|) in uint64 when d fits without big.Int.
func (d decimal) floorAbsU64() (uint64, bool) {
	if d.big != nil {
		return 0, false
	}

	if d.small == 0 || d.exp == 0 {
		return d.small, true
	}

	if d.exp > 0 {
		if d.exp >= len(pow10U64) {
			return 0, false
		}

		hi, lo := bits.Mul64(d.small, pow10U64[d.exp])
		if hi != 0 {
			return 0, false
		}

		return lo, true
	}

	if -d.exp >= len(pow10U64) {
		return 0, true
	}

	return d.small / pow10U64[-d.exp], true
}

// fixed renders |d| with exactly decimals fraction digits in loc; d must
// already be rounded to at most that many.
func (d decimal) fixed(decimals int, loc Locale, group bool) string {
	if d.big == nil {
		var out [MaxOutputBytes]byte
		if b, ok := d.appendFixedSmall(out[:0], decimals, &loc, group); ok {
			return string(b)
		}
	}

	m := d.bigInt()
	if e := d.exp + decimals; e > 0 {
		m = new(big.Int).Mul(m, pow10(e))
	}

	s := m.String()
	if len(s) <= decimals {
		s = strings.Repeat("0", decimals-len(s)+1) + s
	}

	ip, fp := s[:len(s)-decimals], s[len(s)-decimals:]
	if group {
		ip = loc.group(ip)
	}

	if decimals == 0 {
		return ip
	}

	return ip + loc.Decimal + fp
}

// appendFixedSmall appends |d| formatted to decimals fraction digits onto dst
// without heap allocations when dst has enough capacity.
func (d decimal) appendFixedSmall(dst []byte, decimals int, loc *Locale, group bool) ([]byte, bool) {
	var (
		raw    [20]byte
		digits [128]byte
	)

	b := strconv.AppendUint(raw[:0], d.small, 10)

	zeros := 0
	if d.small != 0 {
		if e := d.exp + decimals; e > 0 {
			zeros = e
		}
	}

	total := len(b) + zeros
	lead := 0
	if total <= decimals {
		lead = decimals - total + 1
	}

	if lead+total > len(digits) {
		return dst, false
	}

	pos := 0
	for range lead {
		digits[pos] = '0'
		pos++
	}

	pos += copy(digits[pos:], b)

	for range zeros {
		digits[pos] = '0'
		pos++
	}

	ipLen := pos - decimals

	var ok bool
	if group {
		dst, ok = loc.appendGroupBytes(dst, digits[:ipLen])
		if !ok {
			return dst, false
		}
	} else {
		if len(dst)+ipLen > cap(dst) {
			return dst, false
		}

		dst = append(dst, digits[:ipLen]...)
	}

	if decimals == 0 {
		return dst, true
	}

	if len(dst)+len(loc.Decimal)+decimals > cap(dst) {
		return dst, false
	}

	dst = append(dst, loc.Decimal...)
	dst = append(dst, digits[ipLen:pos]...)

	return dst, true
}

// sci renders |d| in scientific notation with frac mantissa fraction
// digits, or the significant digits (at most MaxDecimals+1) when frac < 0,
// with point as the decimal separator. The exponent has at least two
// digits, as strconv writes it.
func (d decimal) sci(frac int, point string) string {
	sig := frac + 1
	if frac < 0 {
		sig = MaxDecimals + 1
	}

	r := d.roundSig(sig)

	var (
		raw    [20]byte
		digits string
	)

	if r.big == nil {
		digits = string(strconv.AppendUint(raw[:0], r.small, 10))
	} else {
		digits = r.big.String()
	}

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
		mantissa += point + digits[1:]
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
// notation in loc, or in scientific notation with sciFrac mantissa digits
// when the integer part is longer than MaxIntegerDigits.
func (d decimal) positional(decimals, sciFrac int, loc Locale, group bool) string {
	if d.intDigits() > MaxIntegerDigits {
		return d.sci(sciFrac, loc.Decimal)
	}

	return d.fixed(decimals, loc, group)
}
