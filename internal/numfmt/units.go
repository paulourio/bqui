package numfmt

import (
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"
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
	// shortCurrencyUnits[p] is the suffix of 10^(3p) for short Currency.
	shortCurrencyUnits = [...]string{"", "k", "M", "B", "T"}
)

const (
	maxBytePower          = len(iecUnits) - 1
	siMaxPower            = len(siPrefixes) / 2
	siDigits              = 3 // automatic significant digits of SI
	maxShortCurrencyPower = len(shortCurrencyUnits) - 1
)

// floorAbs is floor(|d|).
func (d decimal) floorAbs() *big.Int {
	if d.big == nil && d.exp == 0 {
		return new(big.Int).SetUint64(d.small)
	}

	m := d.bigInt()
	if d.exp >= 0 {
		return new(big.Int).Mul(m, pow10(d.exp))
	}

	return new(big.Int).Quo(m, pow10(-d.exp))
}

// bytePower is the largest p ≤ maxBytePower with base^p ≤ |d|.
func bytePower(d decimal, base int64) int {
	if ip, ok := d.floorAbsU64(); ok {
		ubase := uint64(base) //nolint:gosec // base is 1000 or 1024
		lim := ubase
		p := 0

		for p < maxBytePower && ip >= lim {
			p++
			if lim > math.MaxUint64/ubase {
				break
			}

			lim *= ubase
		}

		return p
	}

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

	return decimalFromBig(d.neg, f.Mul(f, d.bigInt()), d.exp-10*p)
}

// divBytesRound computes divBytes(d, iec, p).round(dec), avoiding big.Int
// allocations when d fits in 128-bit integer arithmetic.
func divBytesRound(d decimal, iec bool, p, dec int) decimal {
	if !iec {
		return d.shift(-3 * p).round(dec)
	}

	if p == 0 {
		return d.round(dec)
	}

	if d.big == nil && p <= 6 {
		if q, ok := divPow2Round(d.small, d.exp+dec, uint(10*p)); ok {
			return decimal{neg: d.neg, small: q, exp: -dec}
		}
	}

	return divBytes(d, iec, p).round(dec)
}

// divPow2Round returns small × 10^e / 2^shift rounded half up, for
// 1 <= shift <= 63, when the 128-bit product and the quotient fit.
func divPow2Round(small uint64, e int, shift uint) (uint64, bool) {
	switch {
	case e >= 0 && e < len(pow10U64):
		hi, lo := bits.Mul64(small, pow10U64[e])
		if hi>>shift != 0 {
			return 0, false
		}

		q := (lo >> shift) | (hi << (64 - shift))
		if lo&((uint64(1)<<shift)-1) < uint64(1)<<(shift-1) {
			return q, true
		}

		return q + 1, q != math.MaxUint64
	case e < 0 && -e < len(pow10U64):
		dhi, dlo := bits.Mul64(uint64(1)<<shift, pow10U64[-e])
		if dhi != 0 {
			return 0, false
		}

		q, rem := small/dlo, small%dlo
		if rem >= dlo-rem {
			q++
		}

		return q, true
	default:
		return 0, false
	}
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

		r := divBytesRound(d, iec, p, dec)
		if _, fixed := s.Decimals(); s.trim && !fixed {
			r = r.trimFrac()
			dec = r.fracDigits()
		}

		if !s.pinned && p < maxBytePower {
			if carriesTo(r, base) {
				p++ // rounding carried to the next prefix: 1023.999 KiB
				continue
			}
		}

		return s.posSigned(r, dec, dec, " ", units[p], r.negative())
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
			return s.sci(d, dec), d.negative()
		}

		return s.sci(d.roundSig(siDigits), -1), d.negative()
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

		return s.posSigned(r, dec, dec, "", siPrefixes[k+siMaxPower], r.negative())
	}
}

// shortCurrencyPower is the largest p ≤ maxShortCurrencyPower with
// 10^(3p) ≤ |d|.
func shortCurrencyPower(d decimal) int {
	if d.isZero() {
		return 0
	}

	o := d.order()
	if o < 3 {
		return 0
	}

	return min(o/3, maxShortCurrencyPower)
}

func (s Spec) shortCurrency(d decimal) (string, bool) {
	p := shortCurrencyPower(d)
	if s.pinned {
		p = min(max(s.pin, 0), maxShortCurrencyPower)
	}

	fixedDec, fixed := s.Decimals()

	for {
		m := d.shift(-3 * p)

		var (
			r       decimal
			dec     int
			sciFrac int
		)

		switch {
		case fixed:
			dec, sciFrac = fixedDec, fixedDec
			r = m.round(dec)
		case p == 0:
			r = m.round(0)
		default:
			r = m.round(1).trimFrac()
			dec, sciFrac = r.fracDigits(), 1
		}

		if !s.pinned && p < maxShortCurrencyPower && r.intDigits() > 3 {
			p++ // rounding carried to the next suffix: 999.5 → 1k, 999,950 → 1M
			continue
		}

		return s.currencySigned(r, dec, sciFrac, shortCurrencyUnits[p])
	}
}

// ForTicks returns the spec for the labels of axis ticks spaced step
// apart, up to maxAbs in magnitude. Bytes, SI, short Currency and
// Compact durations pin the prefix or unit Format picks for maxAbs, so
// every tick of an axis shares one unit; Units and Clock durations are
// returned unchanged.
//
// The labels keep the step's precision, replacing the spec's own
// decimals: fixed decimals down to the step's last digit (at least two for
// currency, unless the step is whole), or, when the largest value in
// display units is at least 1e21 or below 1e-6 (the grid's rule for
// FLOAT64), scientific notation rounded at that digit. Neighbouring ticks
// therefore never share a label. Non-finite arguments count as 0.
func (s Spec) ForTicks(step, maxAbs float64) Spec {
	step, maxAbs = finite(math.Abs(step)), finite(math.Abs(maxAbs))
	scale := 1.0

	switch s.kind {
	case KindPercent:
		scale = 0.01
	case KindCurrency:
		if s.short {
			s.pinned, s.pin = true, shortCurrencyPower(floatDecimal(maxAbs))
			scale = math.Pow(1000, float64(s.pin))
		}
	case KindBytes:
		base := 1024.0
		if s.bytes == SIBytes {
			base = 1000
		}

		s.pinned, s.pin = true, bytePower(floatDecimal(maxAbs), int64(base))
		scale = math.Pow(base, float64(s.pin))
	case KindSI:
		k := siPower(floatDecimal(maxAbs))
		if k < -siMaxPower || k > siMaxPower {
			k = 0 // beyond the prefixes: plain scientific notation
		}

		s.pinned, s.pin = true, k
		scale = math.Pow(1000, float64(k))
	case KindDuration:
		if s.style != Compact {
			return s // Units and Clock labels need no pinning
		}

		ns := float64(unitNanos[s.unit])
		if maxAbs >= 1e20 || math.IsInf(maxAbs*ns, 0) {
			s.pinned, s.pin = true, ladderDays
		} else {
			s.pinned, s.pin = true, ladderIndex(floatDecimal(maxAbs*ns), ladderDays)
		}

		scale = float64(durLadder[s.pin].ns) / ns
	default:
	}

	place := lastPlace(step / scale)
	if top := maxAbs / scale; top != 0 && (top >= 1e21 || top < 1e-6) {
		s.tickSci, s.tickPlace = true, place

		return s
	}

	dec := max(0, -place)
	if s.kind == KindCurrency && !s.short && dec > 0 {
		dec = max(dec, 2)
	}

	return s.WithDecimals(dec)
}

func finite(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}

	return f
}

// tickSigDigits is the precision a tick step is read with: steps are round
// numbers, so twelve digits clear float noise such as 5.000000000000001.
const tickSigDigits = 12

// lastPlace is the power of ten of the last significant digit of x read
// to tickSigDigits digits (0.25 → -2, 200 → 2); 0 for x = 0.
func lastPlace(x float64) int {
	if x == 0 || math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}

	mant, exp, _ := strings.Cut(strconv.FormatFloat(x, 'e', tickSigDigits-1, 64), "e")
	digits := strings.TrimRight(strings.Replace(mant, ".", "", 1), "0")
	e, _ := strconv.Atoi(exp)

	return e - len(digits) + 1
}

// sciTick renders a tick label in scientific notation rounded at
// s.tickPlace, in the kind's display unit.
func (s Spec) sciTick(d decimal) (string, bool) {
	var suf string

	switch s.kind {
	case KindPercent:
		d, suf = d.shift(2), "%"
	case KindCurrency:
		if s.short {
			d, suf = d.shift(-3*s.pin), shortCurrencyUnits[s.pin]
		}

		r := d.round(-s.tickPlace)

		val := "0"
		if !r.isZero() {
			val = s.sci(r, -1)
		}

		return s.currencyLayout(val+suf, r.negative())
	case KindBytes:
		units := iecUnits
		if s.bytes == SIBytes {
			units = siByteUnits
		}

		d, suf = divBytes(d, s.bytes == IEC, s.pin), " "+units[s.pin]
	case KindSI:
		d, suf = d.shift(-3*s.pin), siPrefixes[s.pin+siMaxPower]
	case KindDuration:
		ns := decimalFromBig(d.neg, new(big.Int).Mul(d.bigInt(), big.NewInt(unitNanos[s.unit])), d.exp)
		r := decimalFromBig(ns.neg, ns.quanta(durLadder[s.pin].ns, s.tickPlace), s.tickPlace)
		if r.isZero() {
			return "0" + durLadder[s.pin].label, false
		}

		return s.sci(r, -1) + durLadder[s.pin].label, r.negative()
	default:
	}

	r := d.round(-s.tickPlace)
	if r.isZero() {
		return "0" + suf, false
	}

	return s.sci(r, -1) + suf, r.negative()
}
