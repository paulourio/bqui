package results

import (
	"cmp"
	"math/bits"

	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
)

// MaxDecimalBytes caps the decimal text ParseDecimal and
// ParseScientificDecimal accept (BIGNUMERIC's longest plain decimal is 79
// bytes; anything longer is refused).
const MaxDecimalBytes = 100

// MaxDecimalExponent caps the normalized base-10 exponent magnitude
// ParseScientificDecimal accepts for non-zero values.
const MaxDecimalExponent = 1000

// Decimal is an exact, pointer-free normalized base-10^19 decimal value for
// sorting NUMERIC and BIGNUMERIC columns without big.Rat allocations.
// Six uint64 words hold 114 significant decimal digits (> MaxDecimalBytes),
// left-aligned from the most-significant non-zero digit so two same-sign
// values order lexicographically by (exp, w[0], ..., w[5]).
type Decimal struct {
	w    [6]uint64
	exp  int16
	sign int8
}

var pow10Table = [20]uint64{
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

// ParseDecimal parses plain decimal text (optional sign, digits, optional
// decimal point, at most MaxDecimalBytes bytes) into a normalized Decimal with
// zero heap allocations. Scientific notation and strings over MaxDecimalBytes
// return false.
func ParseDecimal(s string) (Decimal, bool) {
	return parseDecimalText(s, false)
}

// ParseScientificDecimal parses plain or scientific-notation decimal text
// (optional sign, digits with optional decimal point, optional [eE][+-]?digits,
// at most MaxDecimalBytes bytes) into a normalized Decimal with zero heap
// allocations. Non-zero values whose normalized base-10 exponent exceeds
// ±MaxDecimalExponent and strings over MaxDecimalBytes return false.
func ParseScientificDecimal(s string) (Decimal, bool) {
	return parseDecimalText(s, true)
}

func parseDecimalText(s string, allowExp bool) (Decimal, bool) {
	if len(s) == 0 || len(s) > MaxDecimalBytes {
		return Decimal{}, false
	}

	s, neg := cutDecimalSign(s)
	if len(s) == 0 {
		return Decimal{}, false
	}

	mant, exp, ok := splitDecimalExp(s, allowExp)
	if !ok {
		return Decimal{}, false
	}

	var p decParser
	if !p.scan(mant) {
		return Decimal{}, false
	}

	return p.finish(neg, exp)
}

func splitDecimalExp(s string, allowExp bool) (string, int, bool) {
	if !allowExp {
		return s, 0, true
	}

	for i := range len(s) {
		if s[i] == 'e' || s[i] == 'E' {
			exp, ok := parseDecimalExp(s[i+1:])

			return s[:i], exp, ok
		}
	}

	return s, 0, true
}

func parseDecimalExp(s string) (int, bool) {
	if len(s) == 0 {
		return 0, false
	}

	s, neg := cutDecimalSign(s)
	if len(s) == 0 {
		return 0, false
	}

	const expCap = MaxDecimalExponent + MaxDecimalBytes + 1

	exp := 0

	for i := range len(s) {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}

		if exp < expCap {
			exp = exp*10 + int(c-'0')
		}
	}

	if neg {
		exp = -exp
	}

	return exp, true
}

func cutDecimalSign(s string) (string, bool) {
	switch s[0] {
	case '-':
		return s[1:], true
	case '+':
		return s[1:], false
	default:
		return s, false
	}
}

type decParser struct {
	d                 Decimal
	seenDot           bool
	seenDigit         bool
	started           bool
	intDigsAfterStart int16
	fracLeadingZeros  int16
	word              int
	posInWord         int
	acc               uint64
}

func (p *decParser) scan(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c == '.' {
			if p.seenDot {
				return false
			}

			p.seenDot = true

			continue
		}

		if c < '0' || c > '9' {
			return false
		}

		p.pushDigit(uint64(c - '0'))
	}

	return p.seenDigit
}

func (p *decParser) pushDigit(dig uint64) {
	p.seenDigit = true

	if !p.started {
		if dig == 0 {
			if p.seenDot {
				p.fracLeadingZeros++
			}

			return
		}

		p.started = true
		if !p.seenDot {
			p.intDigsAfterStart = 1
		} else {
			p.d.exp = -(p.fracLeadingZeros + 1)
		}
	} else if !p.seenDot {
		p.intDigsAfterStart++
	}

	p.acc = p.acc*10 + dig
	p.posInWord++

	if p.posInWord == chunkDigs {
		p.d.w[p.word] = p.acc
		p.word++
		p.acc = 0
		p.posInWord = 0
	}
}

func (p *decParser) finish(neg bool, sciExp int) (Decimal, bool) {
	if !p.started {
		return Decimal{}, true
	}

	if p.posInWord > 0 {
		p.d.w[p.word] = p.acc * pow10Table[chunkDigs-p.posInWord]
	}

	exp := int(p.d.exp)
	if p.intDigsAfterStart > 0 {
		exp = int(p.intDigsAfterStart - 1)
	}

	exp += sciExp
	if exp < -MaxDecimalExponent || exp > MaxDecimalExponent {
		return Decimal{}, false
	}

	p.d.exp = int16(exp)

	if neg {
		p.d.sign = -1
	} else {
		p.d.sign = 1
	}

	return p.d, true
}

// Compare orders d against other numerically (-1, 0, +1).
func (d Decimal) Compare(other Decimal) int {
	if d.sign != other.sign {
		return cmp.Compare(d.sign, other.sign)
	}

	if d.sign == 0 {
		return 0
	}

	c := cmp.Compare(d.exp, other.exp)
	if c == 0 {
		for i := range d.w {
			if c = cmp.Compare(d.w[i], other.w[i]); c != 0 {
				break
			}
		}
	}

	if d.sign < 0 {
		return -c
	}

	return c
}

// Decimal formatting without big.Int: the result is byte-identical to
// trimDecimal(n.ToString(scale)), with one string allocation. Values the
// fast path does not cover (negative scales, more digits than the type's
// precision, the minimum value) take arrow's path.

const (
	pow10x19  = 10_000_000_000_000_000_000 // largest power of ten in a uint64
	chunkDigs = 19
	// maxDecimalDigits bounds a 256-bit magnitude (2^256 has 78 digits).
	maxDecimalDigits = 80
)

func formatDecimal128(n decimal128.Num, scale int32) string {
	neg := n.Sign() < 0
	if neg {
		n = n.Negate()
	}

	if n.Sign() < 0 || scale < 0 || scale > decimal128.MaxScale {
		return trimDecimal(origNum128(n, neg).ToString(scale))
	}

	limbs := [2]uint64{n.LowBits(), uint64(n.HighBits())} //nolint:gosec // two's complement bits of a non-negative value

	var buf [maxDecimalDigits]byte

	digits := magnitudeDigits(&buf, limbs[:])
	if len(digits) > decimal128.MaxPrecision {
		return trimDecimal(origNum128(n, neg).ToString(scale))
	}

	return placePoint(digits, int(scale), neg)
}

func origNum128(n decimal128.Num, neg bool) decimal128.Num {
	if neg {
		return n.Negate()
	}

	return n
}

func formatDecimal256(n decimal256.Num, scale int32) string {
	neg := n.Sign() < 0
	if neg {
		n = n.Negate()
	}

	if n.Sign() < 0 || scale < 0 || scale > decimal256.MaxScale {
		return trimDecimal(origNum256(n, neg).ToString(scale))
	}

	limbs := n.Array()

	var buf [maxDecimalDigits]byte

	digits := magnitudeDigits(&buf, limbs[:])
	if len(digits) > decimal256.MaxPrecision {
		return trimDecimal(origNum256(n, neg).ToString(scale))
	}

	return placePoint(digits, int(scale), neg)
}

func origNum256(n decimal256.Num, neg bool) decimal256.Num {
	if neg {
		return n.Negate()
	}

	return n
}

// magnitudeDigits writes the decimal digits of an unsigned little-endian
// multi-limb integer into the end of buf and returns them ("0" for zero).
// It consumes limbs.
func magnitudeDigits(buf *[maxDecimalDigits]byte, limbs []uint64) []byte {
	pos := len(buf)

	for {
		var rem uint64

		zero := true

		for i := len(limbs) - 1; i >= 0; i-- {
			limbs[i], rem = bits.Div64(rem, limbs[i], pow10x19)
			zero = zero && limbs[i] == 0
		}

		if zero { // most significant chunk: no zero padding
			for rem >= 10 {
				pos--
				buf[pos] = byte('0' + rem%10)
				rem /= 10
			}

			pos--
			buf[pos] = byte('0' + rem)

			return buf[pos:]
		}

		for range chunkDigs {
			pos--
			buf[pos] = byte('0' + rem%10)
			rem /= 10
		}
	}
}

// placePoint renders sign, digits and scale the way trimDecimal(ToString)
// does: the point inserted with zero padding, trailing fraction zeros and
// an empty fraction dropped.
func placePoint(digits []byte, scale int, neg bool) string {
	intLen := len(digits) - scale

	frac := digits[max(intLen, 0):]
	for len(frac) > 0 && frac[len(frac)-1] == '0' {
		frac = frac[:len(frac)-1]
	}

	var out [2*maxDecimalDigits + 3]byte

	b := out[:0]
	if neg {
		b = append(b, '-')
	}

	if intLen > 0 {
		b = append(b, digits[:intLen]...)
	} else {
		b = append(b, '0')
	}

	if len(frac) > 0 {
		b = append(b, '.')
		for range -intLen {
			b = append(b, '0')
		}

		b = append(b, frac...)
	}

	return string(b)
}
