package colorscale

import (
	"math"
	"slices"
)

// MaxValues caps the values Summarize reads (8 MiB of float64); the rest
// are ignored and Stats.Truncated says so.
const MaxValues = 1 << 20

// Stats summarize the finite values of a set.
type Stats struct {
	Count     int  // finite values used
	Skipped   int  // NaN and ±Inf skipped
	Truncated bool // more than MaxValues given; the first MaxValues were read

	Min, Mean, Max float64
	// P10, P50 and P90 are Hyndman–Fan type 7 percentiles: numpy's
	// default and the spreadsheet PERCENTILE / PERCENTILE.INC.
	P10, P50, P90 float64
}

// Summarize computes Stats over vs (not modified; percentiles sort a
// copy). ok is false when no value is finite. The mean stays finite for
// values near ±MaxFloat64. O(n log n) for n ≤ MaxValues: call it off the
// main thread.
func Summarize(vs []float64) (s Stats, ok bool) {
	if len(vs) > MaxValues {
		vs, s.Truncated = vs[:MaxValues], true
	}

	sorted := make([]float64, 0, len(vs))

	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			s.Skipped++

			continue
		}

		sorted = append(sorted, v)
		s.Mean = runningMean(s.Mean, v, len(sorted))
	}

	s.Count = len(sorted)
	if s.Count == 0 {
		return s, false
	}

	slices.Sort(sorted)

	s.Min, s.Max = sorted[0], sorted[s.Count-1]
	s.Mean = min(max(s.Mean, s.Min), s.Max) // rounding may step past an end
	s.P10, s.P50, s.P90 = percentile(sorted, 10), percentile(sorted, 50), percentile(sorted, 90)

	return s, true
}

// runningMean is the mean of n values given the mean m of the first n-1
// and the n-th value v. Halves keep v - m from overflowing.
func runningMean(m, v float64, n int) float64 {
	return m + 2*((v/2-m/2)/float64(n))
}

// percentile is the p-th percentile (0 ≤ p ≤ 100) of sorted (non-empty,
// ascending), Hyndman–Fan type 7. The rank p(n-1)/100 is split into its
// integer and fractional parts with integers, so p10 of {1, 2, 3, 4} is
// exactly 1.3 and not 1.2999999999999998.
func percentile(sorted []float64, p int) float64 {
	num := p * (len(sorted) - 1)
	i, f := num/100, float64(num%100)/100

	if f == 0 {
		return sorted[i]
	}

	return lerp(sorted[i], sorted[i+1], f)
}

// lerp is a + f(b - a) for f in [0, 1]. When b - a overflows it takes
// half-differences, which cannot, and each step stays in [a, b].
func lerp(a, b, f float64) float64 {
	if d := b - a; !math.IsInf(d, 0) {
		return a + f*d
	}

	d := f * (b/2 - a/2)

	return a + d + d
}

// Anchors are the low, middle and high values of a scale, non-decreasing.
type Anchors [3]float64

// Anchors picks the three anchors of mode m.
func (s Stats) Anchors(m Mode) Anchors {
	if m == Percentiles {
		return Anchors{s.P10, max(s.P10, s.P50), max(s.P10, s.P50, s.P90)}
	}

	return Anchors{s.Min, s.Mean, s.Max}
}
