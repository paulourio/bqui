package results

import (
	"math/big"
	"math/rand/v2"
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
