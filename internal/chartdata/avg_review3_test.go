package chartdata

import (
	"math"
	"testing"
)

// TestBigNumericAverageNoAlloc: a BIGNUMERIC mean past nine digits costs
// no allocation per group, and its float stays within float64 rounding
// of the exact mean (1/3, and a sum near 2^62 units); an exact mean is
// still exact (control).
func TestBigNumericAverageNoAlloc(t *testing.T) {
	a := acc{i: 1_000_000_000, n: 3} // 1 / 3

	if n := testing.AllocsPerRun(100, func() { _ = a.average(yBigDec) }); n != 0 {
		t.Errorf("average allocates %v per call", n)
	}

	for _, c := range []struct {
		a    acc
		want float64
	}{
		{acc{i: 1_000_000_000, n: 3}, 1.0 / 3},
		{acc{i: 1 << 62, n: 7}, float64(1<<62) / 7 / 1e9},
	} {
		got := c.a.average(yBigDec)
		if got.state != stApprox || math.Abs(got.f-c.want) > 4*math.Abs(c.want)*0x1p-52 {
			t.Errorf("average(%d/%d) = %+v, want ≈%v", c.a.i, c.a.n, got, c.want)
		}
	}

	exact := acc{i: 3_000_000_000, n: 2}
	if got := exact.average(yBigDec); got.state != stExact || got.i != 1_500_000_000 {
		t.Errorf("control: exact mean = %+v", got)
	}
}
