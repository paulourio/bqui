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
	P10, P50, P90  float64 // linear interpolation between closest ranks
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
	s.P10, s.P50, s.P90 = quantile(sorted, 0.1), quantile(sorted, 0.5), quantile(sorted, 0.9)

	return s, true
}

// runningMean is the mean of n values given the mean m of the first n-1
// and the n-th value v. Halves keep v - m from overflowing.
func runningMean(m, v float64, n int) float64 {
	return m + 2*((v/2-m/2)/float64(n))
}

// quantile is the q-th quantile of sorted (non-empty, ascending) by
// linear interpolation between closest ranks, numpy's default.
func quantile(sorted []float64, q float64) float64 {
	h := q * float64(len(sorted)-1)
	i := int(h)

	f := h - float64(i)
	if f == 0 || i+1 >= len(sorted) {
		return sorted[i]
	}

	return lerp(sorted[i], sorted[i+1], f)
}

// lerp is a + f(b - a) for f in [0, 1], finite for any finite a and b:
// the half-differences cannot overflow and each step stays in [a, b].
func lerp(a, b, f float64) float64 {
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
