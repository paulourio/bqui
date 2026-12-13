package numfmt

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestFormatDuration(t *testing.T) {
	t.Parallel()

	ms, sec := Duration(Millis, Units), Duration(Seconds, Units)
	cases := []struct {
		spec Spec
		in   Value
		want string
	}{
		{ms, Int(0), "0s"},
		{ms, Int(250), "250ms"},
		{Duration(Micros, Units), Float(12.5), "12.5µs"},
		{Duration(Nanos, Units), Int(800), "800ns"},
		{Duration(Nanos, Units), Float(0.25), "0.25ns"},
		{Duration(Seconds, Units), Float(1e-200), "1e-191ns"},
		{ms, Int(999), "999ms"},
		{ms, Float(999.9), "1s"},
		{ms, Int(1000), "1s"},
		{ms, Int(4250), "4.25s"},
		{ms, Int(42500), "42.5s"},
		{ms, Int(59999), "1m"},
		{ms, Int(60000), "1m"},
		{ms, Int(65000), "1m 05s"},
		{ms, Int(307000), "5m 07s"},
		{ms, Int(3723000), "1h 02m 03s"},
		{ms, Int(3603000), "1h 00m 03s"},
		{ms, Int(5400000), "1h 30m"},
		{ms, Int(-65000), "-1m 05s"},
		{sec, Float(3599.5), "1h"},
		{sec, Int(86400), "1d"},
		{sec, Float(86399.7), "1d"},
		{sec, Int(2*86400 + 3*3600 + 4*60 + 5), "2d 03h 04m"},
		{sec, Int(86400 + 60), "1d 00h 01m"},
		{Duration(Days, Units), Float(1.5), "1d 12h"},
		{ms, Int(math.MaxInt64), "106,751,991,167d 07h 13m"},
		{ms, Int(math.MinInt64), "-106,751,991,167d 07h 13m"},
		{ms.WithDecimals(2), Int(65250), "1m 05.25s"},
		{ms.WithDecimals(2), Int(60000), "1m"},
		{ms.WithDecimals(1), Int(4250), "4.3s"},
		{ms.WithDecimals(1), Int(250), "250.0ms"},
		{ms.WithDecimals(1), Int(0), "0.0s"},
		{ms.WithDecimals(1), Int(86400000 + 1500), "1d"},
		{ms, Float(math.Inf(1)), "Infinity"},
	}

	for _, c := range cases {
		if got := mustFormat(t, c.spec, c.in); got != c.want {
			t.Errorf("%+v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestFormatDurationClockCompact(t *testing.T) {
	t.Parallel()

	clock, compact := Duration(Millis, Clock), Duration(Millis, Compact)
	cases := []struct {
		spec Spec
		in   Value
		want string
	}{
		{clock, Int(3723000), "1:02:03"},
		{Duration(Seconds, Clock), Int(26*3600 + 3*60 + 4), "26:03:04"},
		{clock, Int(250), "0:00:00.25"},
		{clock, Int(0), "0:00:00"},
		{clock, Float(999.9996), "0:00:01"},
		{clock, Int(-61000), "-0:01:01"},
		{clock.WithDecimals(2), Int(1000), "0:00:01.00"},
		{clock.WithDecimals(0), Int(1500), "0:00:02"},
		{Duration(Seconds, Compact), Int(3708), "1.03h"},
		{Duration(Hours, Compact), Int(60), "2.5d"},
		{compact, Int(250), "250ms"},
		{Duration(Seconds, Compact), Float(59.99), "1m"},
		{Duration(Seconds, Compact), Float(59.9), "59.9s"},
		{Duration(Seconds, Compact), Float(59.95), "1m"},
		{Duration(Seconds, Compact), Float(59.96), "1m"},
		{Duration(Minutes, Compact), Float(59.95), "1h"},
		{Duration(Minutes, Compact), Float(59.96), "1h"},
		{Duration(Hours, Compact), Float(23.96), "1d"},
		{Duration(Millis, Compact), Float(999.96), "1s"},
		{Duration(Seconds, Units), Float(0.99996), "1s"},
		{compact, Int(0), "0s"},
		{compact.WithDecimals(1), Int(1500), "1.5s"},
		{Duration(Days, Compact), Int(12345), "12,300d"},
	}

	for _, c := range cases {
		if got := mustFormat(t, c.spec, c.in); got != c.want {
			t.Errorf("%+v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestDurationForTicks(t *testing.T) {
	t.Parallel()

	s := Duration(Millis, Compact).ForTicks(500, 3000)

	var got []string
	for _, v := range []int64{0, 500, 1000, 3000} {
		got = append(got, mustFormat(t, s, Int(v)))
	}

	if want := "0.0s 0.5s 1.0s 3.0s"; strings.Join(got, " ") != want {
		t.Errorf("compact ticks: %q, want %q", got, want)
	}

	if u := Duration(Millis, Units); u.ForTicks(500, 3000) != u {
		t.Error("ForTicks changed a Units duration")
	}
}

var unitNs = map[string]int64{"ns": 1, "µs": 1e3, "ms": 1e6, "s": 1e9, "m": 6e10, "h": 3.6e12, "d": 8.64e13}

// parseUnits reads a Units duration back into nanoseconds and returns the
// half-quantum of its last digit.
func parseUnits(t *testing.T, s string) (total, half *big.Rat) {
	t.Helper()

	total, half = new(big.Rat), new(big.Rat)
	neg := strings.HasPrefix(s, "-")

	for tok := range strings.FieldsSeq(strings.TrimPrefix(s, "-")) {
		i := strings.IndexFunc(tok, func(r rune) bool { return (r < '0' || r > '9') && r != '.' && r != ',' })
		num, unit := strings.ReplaceAll(tok[:i], ",", ""), tok[i:]

		v, ok := new(big.Rat).SetString(num)
		if !ok || unitNs[unit] == 0 {
			t.Fatalf("token %q of %q", tok, s)
		}

		total.Add(total, v.Mul(v, new(big.Rat).SetInt64(unitNs[unit])))

		frac := 0
		if _, f, ok := strings.Cut(num, "."); ok {
			frac = len(f)
		}

		half.SetFrac(big.NewInt(unitNs[unit]), new(big.Int).Mul(big.NewInt(2), pow10(frac)))
	}

	if neg {
		total.Neg(total)
	}

	return total, half
}

func TestDurationReadBack(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(5, 6))
	spec := Duration(Nanos, Units)

	for range 20000 {
		v := int64(r.Uint64() >> r.IntN(64))
		if r.IntN(2) == 0 {
			v = -v
		}

		out := mustFormat(t, spec, Int(v))
		got, half := parseUnits(t, out)

		diff := new(big.Rat).Sub(got, new(big.Rat).SetInt64(v))
		if diff.Abs(diff).Cmp(half) > 0 {
			t.Fatalf("%d ns → %q reads back as %s", v, out, got.FloatString(0))
		}
	}
}

func TestDurationOutputBound(t *testing.T) {
	t.Parallel()

	huge := mustDecimal(t, "7"+strings.Repeat("0", 94))
	edge := mustDecimal(t, "9"+strings.Repeat("9", 39)) // 40 integer digits of ns

	for _, st := range []DurStyle{Units, Clock, Compact} {
		for _, v := range []Value{huge, edge} {
			out := mustFormat(t, Duration(Nanos, st), v)
			if len(out) > MaxOutputBytes {
				t.Errorf("style %d: %d bytes", st, len(out))
			}
		}
	}

	if got := mustFormat(t, Duration(Nanos, Units), huge); got != "8.1e+80d" {
		t.Errorf("huge duration: %q", got)
	}
}

// decRat is d's exact value.
func decRat(d decimal) *big.Rat {
	r := new(big.Rat).SetInt(d.bigInt())
	if d.neg {
		r.Neg(r)
	}

	if d.exp >= 0 {
		return r.Mul(r, new(big.Rat).SetInt(pow10(d.exp)))
	}

	return r.Quo(r, new(big.Rat).SetInt(pow10(-d.exp)))
}

// TestU64PathsMatchBig checks the uint64 fast paths of the duration and
// byte formats against the big.Int paths they shortcut, across the 2^64
// boundaries: a divisor at or above 2^64 (where 2|d| may still reach it)
// and products that overflow 64 bits.
func TestU64PathsMatchBig(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 5))
	qs := []int64{1, 1e3, 1e6, 1e9, 6e10, 3.6e12, 8.64e13, 1_844_674_408}
	smalls := []uint64{0, 1, 5, 9_223_372_040_000_000_000, 9_223_372_039_999_999_999, math.MaxUint64, 1e6}

	for range 200_000 {
		var small uint64
		if rng.IntN(4) == 0 {
			small = smalls[rng.IntN(len(smalls))]
		} else {
			small = rng.Uint64() >> rng.IntN(64)
		}

		d := decimal{neg: rng.IntN(2) == 0, small: small, exp: rng.IntN(91) - 45}
		q, qexp := qs[rng.IntN(len(qs))], rng.IntN(51)-25

		if got, ok := d.quantaU64(q, qexp); ok {
			if want := d.quanta(q, qexp); !want.IsUint64() || want.Uint64() != got {
				t.Fatalf("quantaU64(%+v, %d, %d) = %d, want %s", d, q, qexp, got, want)
			}
		}

		if got, ok := d.floorAbsU64(); ok {
			if want := d.floorAbs(); !want.IsUint64() || want.Uint64() != got {
				t.Fatalf("floorAbsU64(%+v) = %d, want %s", d, got, want)
			}
		}

		p, dec, iec := rng.IntN(9), rng.IntN(6), rng.IntN(2) == 0
		if got, want := divBytesRound(d, iec, p, dec), divBytes(d, iec, p).round(dec); decRat(got).Cmp(decRat(want)) != 0 {
			t.Fatalf("divBytesRound(%+v, %v, %d, %d) = %+v, want %+v", d, iec, p, dec, got, want)
		}
	}

	// The case that once rounded up: a divisor of at least 2^64 and |d|
	// far below half of it.
	if got, ok := (decimal{small: 1_000_000, exp: -20}).quantaU64(1e6, -5); !ok || got != 0 {
		t.Fatalf("quantaU64 of 1e-14 in 1e-5 steps = %d, %v; want 0", got, ok)
	}
}
