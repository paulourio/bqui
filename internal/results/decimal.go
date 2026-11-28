package results

import (
	"math/bits"

	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
)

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
