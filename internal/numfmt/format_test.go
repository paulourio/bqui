package numfmt

import (
	"errors"
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

func mustDecimal(t testing.TB, s string) Value {
	t.Helper()

	n, err := Decimal(s)
	if err != nil {
		t.Fatalf("Decimal(%q): %v", s, err)
	}

	return n
}

func mustFormat(t testing.TB, s Spec, n Value) string {
	t.Helper()

	out, err := s.Format(n)
	if err != nil {
		t.Fatalf("Format: %v", err)
	}

	in, err := s.FormatIn(EnUS, n)
	if err != nil || in != out {
		t.Fatalf("FormatIn(EnUS) = %q, %v; Format = %q", in, err, out)
	}

	return out
}

func TestFormatNumber(t *testing.T) {
	t.Parallel()

	dec := func(s string) Value { return mustDecimal(t, s) }
	tenth, fifth := 0.1, 0.2
	cases := []struct {
		spec Spec
		in   Value
		want string
	}{
		{Number(), Int(1234567), "1,234,567"},
		{Number(), Int(0), "0"},
		{Number(), Int(math.MinInt64), "-9,223,372,036,854,775,808"},
		{Number(), Int(math.MaxInt64), "9,223,372,036,854,775,807"},
		{Number(), Int(1<<53 + 1), "9,007,199,254,740,993"},
		{Number().WithGrouping(false), Int(1234567), "1234567"},
		{Number(), Float(tenth + fifth), "0.30000000000000004"},
		{Number(), Float(1e21), "1e+21"},
		{Number(), Float(1e20), "100,000,000,000,000,000,000"},
		{Number(), Float(1.5e-7), "1.5e-07"},
		{Number(), Float(math.Copysign(0, -1)), "0"},
		{Number(), Float(5e-324), "5e-324"},
		{Number(), Float(math.MaxFloat64), "1.7976931348623157e+308"},
		{Number(), Float(math.NaN()), "NaN"},
		{Number(), Float(math.Inf(1)), "Infinity"},
		{Number(), Float(math.Inf(-1)), "-Infinity"},
		{Number(), dec("-12.500"), "-12.5"},
		{Number(), dec("-0.000"), "0"},
		{Number(), dec(".5"), "0.5"},
		{Number(), dec("+007"), "7"},
		{Number(), dec("1e-39"), "1e-39"},
		{Number(), dec("1.5e3"), "1,500"},
		{Number(), dec("1e41"), "1e+41"},
		{Number().WithDecimals(2), Float(2.675), "2.68"},
		{Number().WithDecimals(2), Float(math.Copysign(0, -1)), "0.00"},
		{Number().WithDecimals(2), Float(-0.001), "0.00"},
		{Number().WithDecimals(2), dec("9.995"), "10.00"},
		{Number().WithDecimals(0), dec("0.5"), "1"},
		{Number().WithDecimals(0), dec("1.5"), "2"},
		{Number().WithDecimals(0), dec("2.5"), "3"},
		{Number().WithDecimals(0), dec("-2.5"), "-3"},
		{Number().WithDecimals(3), Int(-5), "-5.000"},
		{Number().WithDecimals(2), Float(1e300), "1.00e+300"},
		{
			Number().WithDecimals(37),
			dec("1.23456789012345678901234567890123456785"),
			"1.2345678901234567890123456789012345679",
		},
		{Number().WithDecimals(99), dec("0.1"), "0." + "1" + strings.Repeat("0", MaxDecimals-1)},
		{Number().WithNegative(Parens), Int(-3), "(3)"},
	}

	for _, c := range cases {
		if got := mustFormat(t, c.spec, c.in); got != c.want {
			t.Errorf("%+v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestFormatPercentCurrency(t *testing.T) {
	t.Parallel()

	cases := []struct {
		spec Spec
		in   Value
		want string
	}{
		{Percent(), Float(0.25), "25%"},
		{Percent(), Float(0.123456), "12.35%"},
		{Percent(), Int(1), "100%"},
		{Percent(), Int(-1234), "-123,400%"},
		{Percent().WithDecimals(1), Float(0.5), "50.0%"},
		{Percent(), Float(math.NaN()), "NaN"},
		{Currency("$"), Float(-1234.5), "-$1,234.50"},
		{Currency("$").WithNegative(Parens), Float(-1234.5), "($1,234.50)"},
		{Currency("USD"), Float(1234.5), "USD 1,234.50"},
		{Currency("R$"), Int(3), "R$3.00"},
		{Currency("€").WithDecimals(0), Float(2.5), "€3"},
		{Currency("JPY").WithDecimals(0).WithGrouping(false), Int(1234567), "JPY 1234567"},
		{Currency("$"), Float(-0.001), "$0.00"},
		{Currency("$"), Float(math.Inf(-1)), "-Infinity"},
	}

	for _, c := range cases {
		if got := mustFormat(t, c.spec, c.in); got != c.want {
			t.Errorf("%+v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestSpecValidate(t *testing.T) {
	t.Parallel()

	bad := []Spec{
		Currency(""),
		Currency("U S"),
		Number().WithTrimmedZeros(true),
		Currency("$").WithMaxDecimals(2),
		Bytes(IEC).WithMaxDecimals(2),
		Currency("a=b"),
		Currency("\x01"),
		Currency("\xff"),
		Currency(strings.Repeat("$", MaxSymbolBytes+1)),
		{kind: KindNumber, symbol: "$"},
		Number().WithShort(true),
		{kind: 200},
		{neg: 9},
	}
	for _, s := range bad {
		if err := s.Validate(); !errors.Is(err, ErrSpec) {
			t.Errorf("%+v: Validate = %v, want ErrSpec", s, err)
		}

		if _, err := s.Format(Int(1)); !errors.Is(err, ErrSpec) {
			t.Errorf("%+v: Format error = %v, want ErrSpec", s, err)
		}
	}

	if err := Currency(strings.Repeat("$", MaxSymbolBytes)).Validate(); err != nil {
		t.Errorf("symbol of MaxSymbolBytes: %v", err)
	}

	if n, ok := Number().WithDecimals(-1).Decimals(); ok {
		t.Errorf("WithDecimals(-1) = %d, want automatic", n)
	}

	if n, ok := Number().WithMaxDecimals(-1).MaxDecimals(); ok {
		t.Errorf("WithMaxDecimals(-1) = %d, want uncapped", n)
	}

	if n, ok := Number().WithMaxDecimals(99).MaxDecimals(); !ok || n != MaxDecimals {
		t.Errorf("WithMaxDecimals(99) = %d, %v; want %d, true", n, ok, MaxDecimals)
	}
}

func TestDecimalBounds(t *testing.T) {
	t.Parallel()

	under := "1" + strings.Repeat("0", MaxDecimalBytes-1)
	if _, err := Decimal(under); err != nil {
		t.Errorf("decimal of MaxDecimalBytes: %v", err)
	}

	if _, err := Decimal(under + "0"); !errors.Is(err, ErrTooLong) {
		t.Errorf("decimal over MaxDecimalBytes: %v, want ErrTooLong", err)
	}

	if _, err := Decimal("1e400"); err != nil {
		t.Errorf("exponent 400: %v", err)
	}

	if _, err := Decimal("1e-400"); err != nil {
		t.Errorf("exponent -400: %v", err)
	}

	for _, s := range []string{"1e401", "1e-401", "1e00001", "", "-", ".", "1.2.3", "1e", "1e+", "e5", "0x10", " 1", "1 ", "NaN", "Inf", "١"} {
		if _, err := Decimal(s); !errors.Is(err, ErrBadNumber) {
			t.Errorf("Decimal(%q) = %v, want ErrBadNumber", s, err)
		}
	}
}

// ratString is the reference: big.Rat rounds half away from zero.
func ratString(t *testing.T, s string, d int) string {
	t.Helper()

	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("big.Rat(%q)", s)
	}

	out := r.FloatString(d)
	if strings.Trim(out, "-0.") == "" {
		out = strings.TrimPrefix(out, "-")
	}

	return out
}

func randDigits(r *rand.Rand, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('0' + r.IntN(10))
	}

	return string(b)
}

func TestRoundingOracle(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(1, 2))

	for i := range 20000 {
		var (
			text string
			n    Value
		)

		switch i % 3 {
		case 0:
			v := int64(r.Uint64())
			text, n = strconv.FormatInt(v, 10), Int(v)
		case 1:
			text = randDigits(r, 1+r.IntN(39))
			if scale := r.IntN(39); scale > 0 {
				text += "." + randDigits(r, scale)
			}

			if r.IntN(2) == 0 {
				text = "-" + text
			}

			n = mustDecimal(t, text)
		default:
			f := (r.Float64()*2 - 1) * math.Pow(10, float64(r.IntN(50)-20))
			text, n = strconv.FormatFloat(f, 'e', -1, 64), Float(f)
		}

		d := r.IntN(MaxDecimals + 1)
		got := mustFormat(t, Number().WithDecimals(d).WithGrouping(false), n)

		if want := ratString(t, text, d); got != want {
			t.Fatalf("%s at %d: got %q, want %q", text, d, got, want)
		}
	}
}

// TestFloatAgainstStrconv: strconv rounds the exact binary value, numfmt
// the shortest decimal. They differ only when the shortest digits end in
// a tie at the rounding position, or when they stop before it (numfmt
// pads the shortest digits with zeros, strconv shows binary digits).
func TestFloatAgainstStrconv(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(3, 4))
	spec := Number().WithGrouping(false)

	for range 20000 {
		f := (r.Float64()*2 - 1) * math.Pow(10, float64(r.IntN(30)-10))
		d := r.IntN(12)

		got := mustFormat(t, spec.WithDecimals(d), Float(f))

		want := strconv.FormatFloat(f, 'f', d, 64)
		if strings.Trim(want, "-0.") == "" {
			want = strings.TrimPrefix(want, "-")
		}

		if got == want {
			continue
		}

		// Shortest digits "d.ddde±x": the last one is at 10^(x - k + 1).
		short := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
		mant, e, _ := strings.Cut(short, "e")
		x, _ := strconv.Atoi(e)
		digits := strings.Replace(mant, ".", "", 1)

		last := x - len(digits) + 1
		if last > -d {
			continue // the shortest digits stop before the rounding position
		}

		if last != -d-1 || digits[len(digits)-1] != '5' {
			t.Fatalf("%v at %d: got %q, strconv %q, not a tie", f, d, got, want)
		}
	}
}

func FuzzFormatDecimal(f *testing.F) {
	for _, s := range []string{"0", "-0.005", "1e400", "1e-400", "123456789.987654321", "9.995", "-2.5", ".5e3"} {
		f.Add(s, int8(-1), uint8(0))
		f.Add(s, int8(2), uint8(1))
		f.Add(s, int8(38), uint8(2))
	}

	f.Fuzz(func(t *testing.T, s string, d int8, kind uint8) {
		n, err := Decimal(s)
		if err != nil {
			return
		}

		specs := fuzzSpecs()
		spec := specs[int(kind)%len(specs)].WithDecimals(int(d))

		out, err := spec.Format(n)
		if err != nil {
			t.Fatalf("Format(%q): %v", s, err)
		}

		if len(out) > MaxOutputBytes {
			t.Fatalf("Format(%q) = %d bytes", s, len(out))
		}

		if spec.Kind() == KindNumber {
			checkClose(t, s, out)
		}
	})
}

func fuzzSpecs() []Spec {
	return []Spec{
		Number(), Percent(), Currency("USD").WithNegative(Parens),
		Bytes(IEC), Bytes(SIBytes), SI(),
		Duration(Nanos, Units), Duration(Days, Units), Duration(Millis, Clock), Duration(Seconds, Compact),
	}
}

// checkClose asserts that out reads back within half a unit in its last
// place of the decimal in.
func checkClose(t *testing.T, in, out string) {
	t.Helper()

	want, _ := new(big.Rat).SetString(in)

	plain := strings.ReplaceAll(out, ",", "")

	got, ok := new(big.Rat).SetString(plain)
	if !ok {
		t.Fatalf("output %q of %q does not parse", out, in)
	}

	mant, e, _ := strings.Cut(plain, "e")
	exp, _ := strconv.Atoi(e)

	frac := 0
	if i := strings.IndexByte(mant, '.'); i >= 0 {
		frac = len(mant) - i - 1
	}

	half := new(big.Rat).SetFrac(big.NewInt(5), big.NewInt(10))
	ulp := new(big.Rat).SetInt(pow10(abs(exp - frac)))

	if exp-frac < 0 {
		ulp.Inv(ulp)
	}

	diff := new(big.Rat).Sub(got, want)
	if diff.Abs(diff).Cmp(half.Mul(half, ulp)) > 0 {
		t.Fatalf("output %q of %q is off by %s", out, in, diff.FloatString(10))
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}

	return n
}

func TestFormatMaxDecimals(t *testing.T) {
	t.Parallel()

	dec := func(s string) Value { return mustDecimal(t, s) }
	plain6 := Number().WithGrouping(false).WithMaxDecimals(6)
	plain1 := Number().WithGrouping(false).WithMaxDecimals(1)
	grouped6 := Number().WithMaxDecimals(6)

	cases := []struct {
		spec Spec
		in   Value
		want string
	}{
		// Shortest round-trip decimal rounded half away from zero: 0.15 → 0.2.
		{plain1, Float(0.15), "0.2"},
		{plain1, Float(-0.15), "-0.2"},
		{plain1, Float(0.25), "0.3"},
		{plain1, Float(2.65), "2.7"},
		// Capped at 6 fractional digits with trailing zeros trimmed.
		{plain6, Float(12345.6), "12345.6"},
		{plain6, Float(123.45), "123.45"},
		{plain6, Int(42), "42"},
		{plain6, Int(math.MinInt64), "-9223372036854775808"},
		{plain6, Float(0.1234565), "0.123457"},
		{plain6, Float(-0.1234565), "-0.123457"},
		{plain6, Float(0.1234564), "0.123456"},
		{plain6, Float(0.1500001), "0.15"},
		{plain6, Float(9.9999995), "10"},
		{plain6, Float(0.000001), "0.000001"},
		{plain6, Float(1.5e-7), "1.5e-07"},
		{plain6, Float(1e21), "1e+21"},
		{plain6, Float(math.NaN()), "NaN"},
		{plain6, Float(math.Inf(1)), "Infinity"},
		{plain6, Float(math.Inf(-1)), "-Infinity"},
		// NUMERIC / BIGNUMERIC strings across small/big uint64 boundaries.
		{plain6, dec("0.1234565"), "0.123457"},
		{plain6, dec("-0.0000001"), "0"},
		{plain6, dec("12345678901234567890.1234565"), "12345678901234567890.123457"},
		{plain6, dec("18446744073709551615"), "18446744073709551615"},
		{plain6, dec("18446744073709551616"), "18446744073709551616"},
		{plain6, dec("0.0000000000000000005"), "0"},
		{plain6, dec("18446744073709551615e-19"), "1.844674"},
		{grouped6, Float(12345.1234565), "12,345.123457"},
		// Percent with WithMaxDecimals caps and trims trailing fractional zeros.
		{Percent().WithMaxDecimals(3), Float(0.123455), "12.346%"},
		{Percent().WithMaxDecimals(3), Float(0.125), "12.5%"},
		{Percent().WithMaxDecimals(3), Float(0.5), "50%"},
		{Percent().WithMaxDecimals(1), Float(0.0015), "0.2%"},
		// Fixed decimals take precedence over WithMaxDecimals.
		{Number().WithDecimals(2).WithMaxDecimals(6), Float(1.5), "1.50"},
	}

	for _, c := range cases {
		if got := mustFormat(t, c.spec, c.in); got != c.want {
			t.Errorf("%+v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestSmallDecimalRoundBoundary(t *testing.T) {
	t.Parallel()

	// Exercise k = 18, 19, 20 rounding boundaries near math.MaxUint64.
	cases := []struct {
		s      string
		places int
		want   string
	}{
		{"18446744073709551615e-18", 0, "18"},
		{"18500000000000000000e-18", 0, "19"},
		{"14999999999999999999e-19", 0, "1"},
		{"15000000000000000000e-19", 0, "2"},
		{"18446744073709551615e-19", 0, "2"},
		{"18446744073709551615e-20", 0, "0"},
		{"5000000000000000000e-19", 0, "1"},
		{"4999999999999999999e-19", 0, "0"},
	}

	for _, c := range cases {
		n := mustDecimal(t, c.s)
		if got := mustFormat(t, Number().WithGrouping(false).WithDecimals(c.places), n); got != c.want {
			t.Errorf("round(%q, %d) = %q, want %q", c.s, c.places, got, c.want)
		}
	}
}

func TestSmallDecimalZeroAllocs(t *testing.T) {
	// Not parallel: testing.AllocsPerRun measures process-wide allocations.
	if allocs := testing.AllocsPerRun(100, func() {
		d := floatDecimal(0.1234565)
		d = d.round(6).trimFrac()
		if d.small != 123457 || d.exp != -6 {
			t.Fatalf("unexpected %+v", d)
		}
	}); allocs != 0 {
		t.Errorf("floatDecimal+round+trimFrac allocated %.1f times, want 0", allocs)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		d := intDecimal(math.MinInt64)
		if d.small != 1<<63 || !d.neg {
			t.Fatalf("unexpected %+v", d)
		}
	}); allocs != 0 {
		t.Errorf("intDecimal allocated %.1f times, want 0", allocs)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		d, err := parseDecimal("-123456.789012")
		if err != nil || d.big != nil || d.small != 123456789012 {
			t.Fatalf("unexpected %+v, %v", d, err)
		}
	}); allocs != 0 {
		t.Errorf("parseDecimal (small) allocated %.1f times, want 0", allocs)
	}

	spec := Number().WithGrouping(false).WithMaxDecimals(6)
	val := Float(12345.1234565)
	if allocs := testing.AllocsPerRun(100, func() {
		out, err := spec.Format(val)
		if err != nil || out != "12345.123457" {
			t.Fatalf("unexpected %q, %v", out, err)
		}
	}); allocs > 1 {
		t.Errorf("Format(Float) allocated %.1f times, want ≤1 (output string)", allocs)
	}
}

// TestForTicksExtremeDurationsAndSuffixCurrency: tick formats keep
// neighbouring Compact durations apart at tiny and huge magnitudes, and
// scientific currency ticks follow a suffix-currency locale.
func TestForTicksExtremeDurationsAndSuffixCurrency(t *testing.T) {
	// 1. Tiny Compact duration ticks share identical labels.
	tiny := Duration(Nanos, Compact).ForTicks(1e-40, 5e-39)
	a1, _ := tiny.Format(Float(1e-39))
	a2, _ := tiny.Format(Float(2e-39))
	if a1 == a2 {
		t.Errorf("Duration(Nanos, Compact).ForTicks(1e-40, 5e-39) produced identical labels %q for 1e-39 and 2e-39", a1)
	}

	// 2. Huge Compact duration ticks (>10^40 days) share identical labels.
	huge := Duration(Days, Compact).ForTicks(1e40, 1.4e41)
	b1, _ := huge.Format(Float(1.1e41))
	b2, _ := huge.Format(Float(1.2e41))
	if b1 == b2 {
		t.Errorf("Duration(Days, Compact).ForTicks(1e40, 1.4e41) produced identical labels %q for 1.1e41 and 1.2e41", b1)
	}

	// 3. sciTick ignores suffix currency locale layout (e.g. de-DE "#,##0.00 ¤").
	deDE, err := ParseLocale(",", ".", "#,##0.00 ¤", "-#,##0.00 ¤")
	if err != nil {
		t.Fatal(err)
	}
	curSci := Currency("€").ForTicks(1e23, 5e24)
	got, err := curSci.FormatIn(deDE, Float(1.5e24))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "€") {
		t.Errorf("Currency(€).ForTicks FormatIn(de-DE, 1.5e24) = %q, want trailing ' €' suffix matching locale", got)
	}
	gotNeg, err := curSci.FormatIn(deDE, Float(-1.5e24))
	if err != nil {
		t.Fatal(err)
	}
	if gotNeg != "-1,5e+24 €" {
		t.Errorf("Currency(€).ForTicks FormatIn(de-DE, -1.5e24) = %q, want %q", gotNeg, "-1,5e+24 €")
	}
}
