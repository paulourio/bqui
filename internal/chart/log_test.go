package chart

import (
	"math"
	"testing"
)

func TestScaleLog(t *testing.T) {
	t.Parallel()

	s := Scale{Domain: Domain{1, 1e6}, From: 0, To: 600, Log: true}
	for _, c := range []struct{ v, px float64 }{{1, 0}, {10, 100}, {1e3, 300}, {1e6, 600}} {
		if got := s.Pos(c.v); math.Abs(got-c.px) > 1e-9 {
			t.Errorf("Pos(%v) = %v, want %v", c.v, got, c.px)
		}

		if got := s.Value(c.px); math.Abs(got-c.v) > 1e-9*c.v {
			t.Errorf("Value(%v) = %v, want %v", c.px, got, c.v)
		}
	}

	for _, v := range []float64{0, -1, math.Inf(-1), math.NaN()} {
		if got := s.Pos(v); !math.IsNaN(got) {
			t.Errorf("Pos(%v) = %v, want NaN", v, got)
		}
	}

	// A flipped vertical axis over a subnormal domain round-trips.
	v := Scale{Domain: Domain{5e-324, 1e300}, From: 400, To: 0, Log: true}
	for _, x := range []float64{5e-324, 1e-320, 1e-300, 1, 3.7e150, 1e300} {
		px := v.Pos(x)
		if math.IsNaN(px) || math.IsInf(px, 0) || px < 0 || px > 400 {
			t.Fatalf("Pos(%v) = %v, want inside [0, 400]", x, px)
		}

		if got := v.Value(px); math.Abs(log10(got)-log10(x)) > 1e-9 {
			t.Errorf("Value(Pos(%v)) = %v", x, got)
		}
	}

	if got := (Scale{Domain: Domain{10, 10}, From: 0, To: 100, Log: true}).Pos(10); got != 50 {
		t.Errorf("zero-span Pos = %v, want 50", got)
	}

	if got := (Scale{Domain: Domain{0, 10}, From: 0, To: 100, Log: true}).Pos(5); !math.IsNaN(got) {
		t.Errorf("Pos on a domain from 0 = %v, want NaN", got)
	}

	// Control: the zero value stays linear.
	if got := (Scale{Domain: Domain{0, 10}, From: 0, To: 100}).Pos(5); got != 50 {
		t.Errorf("linear Pos(5) = %v, want 50", got)
	}
}
