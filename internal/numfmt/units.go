package numfmt

import (
	"math"
	"math/big"
)

var (
	iecUnits    = [...]string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB", "ZiB", "YiB"}
	siByteUnits = [...]string{"B", "kB", "MB", "GB", "TB", "PB", "EB", "ZB", "YB"}
	// siPrefixes[k+siMaxPower] is the prefix of 10^(3k). The micro sign is
	// U+00B5, what ⌥M types on macOS.
	siPrefixes = [...]string{
		"q", "r", "y", "z", "a", "f", "p", "n", "µ", "m", "",
		"k", "M", "G", "T", "P", "E", "Z", "Y", "R", "Q",
	}
)

const (
	maxBytePower = len(iecUnits) - 1
	siMaxPower   = len(siPrefixes) / 2
	siDigits     = 3 // automatic significant digits of SI
)

// floorAbs is floor(|d|).
func (d decimal) floorAbs() *big.Int {
	if d.exp >= 0 {
		return new(big.Int).Mul(d.mant, pow10(d.exp))
	}

	return new(big.Int).Quo(d.mant, pow10(-d.exp))
}

// bytePower is the largest p ≤ maxBytePower with base^p ≤ |d|.
func bytePower(d decimal, base int64) int {
	ip := d.floorAbs()
	b := big.NewInt(base)
	lim := new(big.Int).Set(b)
	p := 0

	for p < maxBytePower && ip.Cmp(lim) >= 0 {
		p++

		lim.Mul(lim, b)
	}

	return p
}

// divBytes is d / base^p, exact: 1024^p = 2^(10p) = 10^(10p) / 5^(10p).
func divBytes(d decimal, iec bool, p int) decimal {
	if !iec {
		return d.shift(-3 * p)
	}

	f := new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(10*p)), nil)

	return decimal{neg: d.neg, mant: f.Mul(f, d.mant), exp: d.exp - 10*p}
}

func (s Spec) byteCount(d decimal) (string, bool) {
	iec, base, units := s.bytes == IEC, int64(1024), iecUnits
	if !iec {
		base, units = 1000, siByteUnits
	}

	p := bytePower(d, base)
	if s.pinned {
		p = min(max(s.pin, 0), maxBytePower)
	}

	for {
		dec := 0
		if n, ok := s.Decimals(); ok {
			dec = n
		} else if p > 0 {
			dec = 2
		}

		r := divBytes(d, iec, p).round(dec)
		if !s.pinned && p < maxBytePower && r.floorAbs().Cmp(big.NewInt(base)) >= 0 {
			p++ // rounding carried to the next prefix: 1023.999 KiB
			continue
		}

		return r.positional(dec, dec, s.Grouping()) + " " + units[p], r.negative()
	}
}

// siPower is the SI power k (value 10^(3k)) for d: floor(order/3).
func siPower(d decimal) int {
	if d.isZero() {
		return 0
	}

	o := d.order()
	if o < 0 {
		return -((-o + 2) / 3)
	}

	return o / 3
}

func (s Spec) si(d decimal) (string, bool) {
	k := siPower(d)
	if s.pinned {
		k = s.pin
	}

	dec, fixed := s.Decimals()
	if k < -siMaxPower || k > siMaxPower {
		if fixed {
			return d.sci(dec), d.negative()
		}

		return d.roundSig(siDigits).sci(-1), d.negative()
	}

	for {
		m := d.shift(-3 * k)

		var r decimal
		if fixed {
			r = m.round(dec)
		} else {
			r = m.roundSig(siDigits).trimFrac()
			dec = r.fracDigits()
		}

		if !s.pinned && k < siMaxPower && r.intDigits() > 3 {
			k++ // rounding carried to the next prefix: 999.95 → 1k
			continue
		}

		return r.positional(dec, dec, s.Grouping()) + siPrefixes[k+siMaxPower], r.negative()
	}
}

// ForTicks returns the spec for the labels of axis ticks spaced step
// apart, up to maxAbs in magnitude. Bytes, SI and Compact durations pin
// the prefix or unit Format picks for maxAbs, so every tick of an axis
// shares one unit; Units and Clock durations are returned unchanged. The
// others get the fewest fixed decimals that tell neighbouring ticks apart,
// replacing the spec's own decimals. Non-finite arguments count as 0.
func (s Spec) ForTicks(step, maxAbs float64) Spec {
	step, maxAbs = finite(math.Abs(step)), finite(math.Abs(maxAbs))
	x := step

	switch s.kind {
	case KindPercent:
		x = step * 100
	case KindBytes:
		base := 1024.0
		if s.bytes == SIBytes {
			base = 1000
		}

		s.pinned, s.pin = true, bytePower(floatDecimal(maxAbs), int64(base))
		x = step / math.Pow(base, float64(s.pin))
	case KindSI:
		s.pinned, s.pin = true, min(max(siPower(floatDecimal(maxAbs)), -siMaxPower), siMaxPower)
		x = step / math.Pow(1000, float64(s.pin))
	case KindDuration:
		if s.style != Compact {
			return s // Units and Clock labels need no pinning
		}

		ns := float64(unitNanos[s.unit])
		s.pinned, s.pin = true, ladderIndex(floatDecimal(maxAbs*ns), ladderDays)
		x = step * ns / float64(durLadder[s.pin].ns)
	default:
	}

	return s.WithDecimals(tickDecimals(x))
}

func finite(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}

	return f
}

// tickDecimals is the fewest decimals that show x (a tick step in display
// units) without loss: |round(y) − y| ≤ 1e-9·max(1, |y|) for y = x·10^d.
func tickDecimals(x float64) int {
	if x == 0 {
		return 0
	}

	for d := range MaxDecimals {
		y := x * math.Pow(10, float64(d))
		if math.Abs(math.Round(y)-y) <= 1e-9*math.Max(1, math.Abs(y)) {
			return d
		}
	}

	return MaxDecimals
}
