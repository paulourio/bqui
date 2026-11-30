package colorscale

import (
	"math"
	"slices"
	"testing"
)

func approx(a, b float64) bool { return math.Abs(a-b) <= 1e-12*math.Max(1, math.Abs(b)) }

func TestSummarize(t *testing.T) {
	t.Parallel()

	vs := []float64{7, 3, 10, 1, 5, 9, 2, 8, 4, 6} // 1…10, shuffled
	in := slices.Clone(vs)

	s, ok := Summarize(vs)
	if !ok || s.Count != 10 || s.Skipped != 0 || s.Truncated {
		t.Fatalf("Summarize = %+v, %v", s, ok)
	}

	// numpy.percentile([1..10], [10, 50, 90]) = 1.9, 5.5, 9.1.
	got := []float64{s.Min, s.Mean, s.Max, s.P10, s.P50, s.P90}
	exp := []float64{1, 5.5, 10, 1.9, 5.5, 9.1}

	for i := range got {
		if !approx(got[i], exp[i]) {
			t.Errorf("stats = %v, want %v", got, exp)

			break
		}
	}

	if !slices.Equal(vs, in) {
		t.Errorf("input modified: %v", vs)
	}

	if a := s.Anchors(MinAvgMax); a != (Anchors{s.Min, s.Mean, s.Max}) {
		t.Errorf("min-avg-max anchors = %v", a)
	}

	if a := s.Anchors(Percentiles); a != (Anchors{s.P10, s.P50, s.P90}) {
		t.Errorf("percentile anchors = %v", a)
	}
}

func TestSummarizeEdges(t *testing.T) {
	t.Parallel()

	nan, inf := math.NaN(), math.Inf(1)

	s, ok := Summarize([]float64{nan, 4, inf, -inf})
	if !ok || s.Count != 1 || s.Skipped != 3 || s.Min != 4 || s.Mean != 4 || s.Max != 4 || s.P10 != 4 || s.P90 != 4 {
		t.Errorf("one finite value: %+v, %v", s, ok)
	}

	if e, ok := Summarize([]float64{2.5, 2.5, 2.5}); !ok || e.Anchors(Percentiles) != (Anchors{2.5, 2.5, 2.5}) || e.Mean != 2.5 {
		t.Errorf("all equal: %+v, %v", e, ok)
	}

	for _, vs := range [][]float64{nil, {}, {nan, inf}} {
		if e, ok := Summarize(vs); ok || e.Count != 0 {
			t.Errorf("Summarize(%v) = %+v, %v; want not ok", vs, e, ok)
		}
	}

	// Near ±MaxFloat64 the mean stays finite; a naive sum overflows
	// (the control).
	big := []float64{math.MaxFloat64, math.MaxFloat64, math.MaxFloat64}
	if sum := big[0] + big[1] + big[2]; !math.IsInf(sum, 1) {
		t.Fatalf("control: naive sum = %v, want +Inf", sum)
	}

	if e, _ := Summarize(big); e.Mean != math.MaxFloat64 || e.P50 != math.MaxFloat64 {
		t.Errorf("mean of MaxFloat64s = %v, p50 %v", e.Mean, e.P50)
	}

	s, _ = Summarize([]float64{-math.MaxFloat64, math.MaxFloat64})
	if s.Mean != 0 || math.IsInf(s.P10, 0) || math.IsInf(s.P90, 0) || !(s.P10 < s.P50 && s.P50 < s.P90) {
		t.Errorf("±MaxFloat64: %+v", s)
	}
}

// TestSummarizeExactPercentiles: the legend shows these anchors, so they
// match the spreadsheet's PERCENTILE.INC exactly, without rounding noise.
func TestSummarizeExactPercentiles(t *testing.T) {
	t.Parallel()

	cases := []struct {
		vs            []float64
		p10, p50, p90 float64
	}{
		{[]float64{1, 2, 3, 4}, 1.3, 2.5, 3.7},
		{[]float64{0, 0, 0, 0, 0, 0, 0, 0, 100, 1000}, 0, 0, 190},
		{[]float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, 1.9, 5.5, 9.1},
	}

	for _, c := range cases {
		s, _ := Summarize(c.vs)
		if s.P10 != c.p10 || s.P50 != c.p50 || s.P90 != c.p90 {
			t.Errorf("Summarize(%v) = p10 %v, p50 %v, p90 %v; want exactly %v, %v, %v", c.vs, s.P10, s.P50, s.P90, c.p10, c.p50, c.p90)
		}
	}
}

// TestSummarizeMaxValues crosses MaxValues: the control just under it
// reads every value.
func TestSummarizeMaxValues(t *testing.T) {
	t.Parallel()

	vs := make([]float64, MaxValues+1)
	for i := range vs {
		vs[i] = float64(i)
	}

	s, ok := Summarize(vs[:MaxValues])
	if !ok || s.Truncated || s.Count != MaxValues || s.Max != MaxValues-1 {
		t.Errorf("MaxValues values: count %d, max %v, truncated %v", s.Count, s.Max, s.Truncated)
	}

	vs[MaxValues] = 1e300 // past the cap: never read
	s, ok = Summarize(vs)

	if !ok || !s.Truncated || s.Count != MaxValues || s.Max != MaxValues-1 {
		t.Errorf("MaxValues+1 values: count %d, max %v, truncated %v", s.Count, s.Max, s.Truncated)
	}
}

func TestModeText(t *testing.T) {
	t.Parallel()

	if MinAvgMax.Title() != "Gradient Min-Avg-Max" || Percentiles.Title() != "Gradient Percentiles (10-50-90)" {
		t.Errorf("titles %q, %q", MinAvgMax.Title(), Percentiles.Title())
	}

	if Percentiles.AnchorNames() != [3]string{"p10", "p50", "p90"} || Mode(9).AnchorNames() != [3]string{"min", "avg", "max"} {
		t.Errorf("anchor names %v, %v", Percentiles.AnchorNames(), Mode(9).AnchorNames())
	}
}
