package results

import (
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
)

// decimalScales covers every valid scale plus negative ones (fallback).
func decimalScales(maxScale int32) []int32 {
	s := []int32{-1, -5}
	for i := range maxScale + 1 {
		s = append(s, i)
	}

	return s
}

func check128(t *testing.T, n decimal128.Num, scale int32) {
	t.Helper()

	if got, want := formatDecimal128(n, scale), trimDecimal(n.ToString(scale)); got != want {
		t.Fatalf("formatDecimal128(%s, %d) = %q, want %q", n.BigInt(), scale, got, want)
	}
}

func check256(t *testing.T, n decimal256.Num, scale int32) {
	t.Helper()

	if got, want := formatDecimal256(n, scale), trimDecimal(n.ToString(scale)); got != want {
		t.Fatalf("formatDecimal256(%s, %d) = %q, want %q", n.BigInt(), scale, got, want)
	}
}

// edgeInts returns ±10^k, ±(10^k−1), ±2^63, ±2^64±1 and the type extremes
// below 2^(width-1) in magnitude.
func edgeInts(width uint) []*big.Int {
	var out []*big.Int

	add := func(v *big.Int) { out = append(out, v, new(big.Int).Neg(v)) }

	ten := big.NewInt(10)
	one := big.NewInt(1)

	for k := range int64(78) {
		p := new(big.Int).Exp(ten, big.NewInt(k), nil)
		add(p)
		add(new(big.Int).Sub(p, one))
	}

	for _, e := range []uint{63, 64, 127, 128, 254} {
		p := new(big.Int).Lsh(one, e)
		add(p)
		add(new(big.Int).Add(p, one))
		add(new(big.Int).Sub(p, one))
	}

	add(new(big.Int).Sub(new(big.Int).Lsh(one, width-1), one)) // ±max
	out = append(out, big.NewInt(0))

	// FromBigInt takes |v| < 2^(width-1); the minimum value is tested apart.
	kept := out[:0]

	for _, v := range out {
		if v.BitLen() < int(width) {
			kept = append(kept, v)
		}
	}

	return kept
}

func TestFormatDecimalMatchesArrow(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 17))
	scales128 := decimalScales(decimal128.MaxScale)
	scales256 := decimalScales(decimal256.MaxScale)

	for _, v := range edgeInts(128) {
		for _, s := range scales128 {
			check128(t, decimal128.FromBigInt(v), s)
		}
	}

	for _, v := range edgeInts(256) {
		for _, s := range scales256 {
			check256(t, decimal256.FromBigInt(v), s)
		}
	}

	for _, sc := range scales128 { // minimum values: Negate overflows
		check128(t, decimal128.New(-1<<63, 0), sc)
	}

	for _, sc := range scales256 {
		check256(t, decimal256.New(1<<63, 0, 0, 0), sc)
	}

	randDigits := func(n int) *big.Int {
		v := big.NewInt(int64(1 + rng.IntN(9)))
		for range n - 1 {
			v.Mul(v, big.NewInt(10))
			v.Add(v, big.NewInt(int64(rng.IntN(10))))
		}

		if rng.IntN(2) == 0 {
			v.Neg(v)
		}

		return v
	}

	for range 12_000 {
		check128(t, decimal128.New(int64(rng.Uint64()), rng.Uint64()), scales128[rng.IntN(len(scales128))])
		check128(t, decimal128.FromBigInt(randDigits(1+rng.IntN(38))), scales128[rng.IntN(len(scales128))])
		check256(t, decimal256.New(rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()), scales256[rng.IntN(len(scales256))])
		check256(t, decimal256.FromBigInt(randDigits(1+rng.IntN(76))), scales256[rng.IntN(len(scales256))])
	}
}

func FuzzFormatDecimal128(f *testing.F) {
	f.Add(int64(0), uint64(0), int32(0))
	f.Add(int64(0), uint64(1250), int32(2))
	f.Add(int64(-1), uint64(0), int32(9))
	f.Add(int64(-1<<63), uint64(0), int32(38))
	f.Add(int64(1<<63-1), ^uint64(0), int32(0))
	f.Add(int64(0), uint64(5), int32(-3))

	f.Fuzz(func(t *testing.T, hi int64, lo uint64, scale int32) {
		if scale < -decimal128.MaxScale || scale > decimal128.MaxScale {
			t.Skip()
		}

		check128(t, decimal128.New(hi, lo), scale)
	})
}

func BenchmarkFormatDecimal128(b *testing.B) {
	n := decimal128.FromI64(12_340_000_000)

	b.ReportAllocs()

	for b.Loop() {
		_ = formatDecimal128(n, 9)
	}
}

func BenchmarkFormatDecimal128Arrow(b *testing.B) {
	n := decimal128.FromI64(12_340_000_000)

	b.ReportAllocs()

	for b.Loop() {
		_ = trimDecimal(n.ToString(9))
	}
}

func TestParseScientificDecimal(t *testing.T) {
	// Equivalent plain, signed, and scientific representations normalize identically.
	equivClasses := [][]string{
		{"0", "-0", "+0", "0.000", "0e0", "0e5", "-0e2", "+0.00E-100", "0e999999"},
		{"2", "+2", "+2E0", "2.00", "0.2e1", "200e-2", ".02E+2"},
		{"100", "1e2", "1E+2", "+100.0", "0.1e3", "1000e-1"},
		{"-9007199254740993", "-9.007199254740993e15", "-90.07199254740993E+14"},
	}

	for _, cls := range equivClasses {
		first, ok := ParseScientificDecimal(cls[0])
		if !ok {
			t.Fatalf("ParseScientificDecimal(%q) failed", cls[0])
		}

		for _, s := range cls[1:] {
			got, ok := ParseScientificDecimal(s)
			if !ok {
				t.Fatalf("ParseScientificDecimal(%q) failed", s)
			}

			if got != first || got.Compare(first) != 0 {
				t.Errorf("%q normalized to %+v, want %+v (%q)", s, got, first, cls[0])
			}
		}
	}

	// Exact ordering across scientific BIGNUMERIC values sharing a float64.
	ordered := []string{
		"-1e1000",
		"-5.7896044618658097711785492504343953926634992332820282019728792003956564819968e38",
		"-5.7896044618658097711785492504343953926634992332820282019728792003956564819967e38",
		"-9.007199254740993e15",
		"-9.007199254740992e15",
		"-1e-1000",
		"0",
		"1e-1000",
		"9.007199254740992e15",
		"9.007199254740993e15",
		"1e1000",
	}

	for i := range len(ordered) - 1 {
		a, okA := ParseScientificDecimal(ordered[i])
		b, okB := ParseScientificDecimal(ordered[i+1])
		if !okA || !okB {
			t.Fatalf("ParseScientificDecimal failed on %q (%v) or %q (%v)", ordered[i], okA, ordered[i+1], okB)
		}

		if c := a.Compare(b); c >= 0 {
			t.Errorf("Compare(%q, %q) = %d, want < 0", ordered[i], ordered[i+1], c)
		}

		if c := b.Compare(a); c <= 0 {
			t.Errorf("Compare(%q, %q) = %d, want > 0", ordered[i+1], ordered[i], c)
		}
	}

	// Bounds: controls at MaxDecimalExponent and MaxDecimalBytes succeed;
	// inputs crossing either bound or malformed strings fail.
	maxLenControl := "1." + strings.Repeat("0", MaxDecimalBytes-5) + "e10"
	if len(maxLenControl) != MaxDecimalBytes {
		t.Fatalf("control length = %d, want %d", len(maxLenControl), MaxDecimalBytes)
	}

	if _, ok := ParseScientificDecimal(maxLenControl); !ok {
		t.Errorf("ParseScientificDecimal rejected %d-byte control", len(maxLenControl))
	}

	for _, bad := range []string{
		"",
		"+",
		"-",
		".",
		"e5",
		"+e5",
		".e5",
		"-.e5",
		"1e",
		"1e+",
		"1e-",
		"1e1.5",
		"1e2e3",
		"1_000",
		"1e1001",
		"-1e1001",
		"1e-1001",
		"0.1e1002",
		"10e-1002",
		"1e100000000",
		"1." + strings.Repeat("0", MaxDecimalBytes-4) + "e10",
	} {
		if _, ok := ParseScientificDecimal(bad); ok {
			t.Errorf("ParseScientificDecimal(%q) = ok, want false", bad)
		}
	}

	// Plain ParseDecimal continues to reject scientific notation.
	if _, ok := ParseDecimal("1e2"); ok {
		t.Error("ParseDecimal(\"1e2\") = ok, want false")
	}

	// Zero heap allocations for ParseScientificDecimal.
	if allocs := testing.AllocsPerRun(100, func() {
		_, _ = ParseScientificDecimal("-5.7896044618658097711785492504343953926634992332820282019728792003956564819968e38")
		_, _ = ParseScientificDecimal("+2E0")
	}); allocs != 0 {
		t.Errorf("ParseScientificDecimal allocated %v times, want 0", allocs)
	}
}
