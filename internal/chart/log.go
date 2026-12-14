package chart

import (
	"math"
	"strings"

	"github.com/paulourio/bqui/internal/numfmt"
)

// LogOptions shape a log10 axis.
type LogOptions struct {
	Nice   bool        // extend the domain to the enclosing decades
	Format numfmt.Spec // labels; the zero value is Number
}

// decadeStrides are the decade strides tried after every decade, up to
// one wider than float64's 633 decades.
var decadeStrides = []int{1, 2, 5, 10, 20, 50, 100, 200, 500, 1000}

// Log10 lays out a log10 axis over d (d.Min > 0) with ticks at decades,
// adding 2× and 5× ticks when few decades show and thinning decades
// (every 2nd, 5th, 10th, …) when their labels do not fit. A domain with
// fewer than two 1-2-5 ticks, or with no decade inside on an axis too
// short for its 1-2-5 ticks, gets linear ticks instead, so a valid
// domain always gets at least one tick. Axis.Scale has Log set; see
// Axis.Step for what Step counts. Each label is formatted at its own
// magnitude, so SI labels read "1k", "10k", "1M". A zero-span
// domain is widened by a decade at each end. A domain with Min ≤ 0, an
// invalid domain or extent gives no ticks. Cheap and bounded like Linear
// (MaxFitPasses × MaxTicks labels).
func Log10(d Domain, sp Space, o LogOptions) Axis {
	ext, ok := sp.extent()
	if !ok || !d.valid() || !(d.Min > 0) {
		return Axis{}
	}

	lo, hi := prepareLog(d, o.Nice)
	w0 := max(sp.labelSize(logLabel(o.Format, lo)), sp.labelSize(logLabel(o.Format, hi)))

	return sp.fit(ext, w0, func(n int) layout {
		l := logLayout(lo, hi, n, o.Format)
		l.log = true

		return l
	})
}

// prepareLog widens a zero-span domain by a decade at each end (as far
// as float64 allows) and, with nice, extends it to the enclosing decades.
func prepareLog(d Domain, nice bool) (float64, float64) {
	lo, hi := d.Min, d.Max
	if hi-lo <= collapseRel*hi {
		if l := lo / 10; l > 0 {
			lo = l
		}

		hi = min(hi*10, math.MaxFloat64)
	}

	if !nice {
		return lo, hi
	}

	if v := decade(floorDecade(lo)); v > 0 {
		lo = v
	}

	k := floorDecade(hi)
	if decade(k) < hi {
		k++
	}

	if v := decade(k); !math.IsInf(v, 0) {
		hi = v
	}

	return lo, hi
}

// decade is 10^k, correctly rounded (0 or +Inf beyond float64).
func decade(k int) float64 { return step{1, k}.value() }

// floorDecade is the largest k with 10^k ≤ v, for v > 0.
func floorDecade(v float64) int {
	k := int(math.Floor(log10(v)))
	for range 4 { // log10 is off by at most one decade at exact powers
		switch {
		case decade(k) > v:
			k--
		case decade(k+1) <= v:
			k++
		default:
			return k
		}
	}

	return k
}

// logLayout picks, for a target count n, the densest of: 1-2-5 ticks
// in every decade, every decade, every 2nd, 5th, 10th, … decade; the
// first with at most n ticks. When none has at most n, the middle tick
// of the sparsest set is kept; when no decade lies in the domain, linear
// ticks are used, so a valid domain always gets a tick.
func logLayout(lo, hi float64, n int, f numfmt.Spec) layout {
	mant, ok := mantissaTicks(lo, hi)
	if ok && len(mant) < 2 {
		return linearInLog(lo, hi, n, f, mant)
	} else if ok && len(mant) <= n {
		return logLabels(lo, hi, mant, 1, f)
	}

	var (
		best   []float64
		stride int
	)

	for _, s := range decadeStrides {
		vs, ok := decadeTicks(lo, hi, s)
		if ok && len(vs) == 0 {
			break
		}

		if ok {
			best, stride = vs, s
			if len(vs) <= n {
				break
			}
		}
	}

	switch {
	case len(best) == 0: // 1-2-5 ticks do not fit and no decade is inside
		return linearInLog(lo, hi, n, f, mant)
	case len(best) > n: // even the widest stride is too dense
		best = best[len(best)/2 : len(best)/2+1]
	}

	return logLabels(lo, hi, best, float64(stride), f)
}

// mantissaTicks are the values 1, 2 and 5 × 10^k inside [lo, hi]; ok is
// false when there are more than MaxTicks.
func mantissaTicks(lo, hi float64) ([]float64, bool) {
	var vs []float64

	for k := floorDecade(lo); k <= floorDecade(hi); k++ {
		for _, m := range [...]int64{1, 2, 5} {
			v := step{m, k}.value()
			if v < lo || v > hi || (len(vs) > 0 && v <= vs[len(vs)-1]) {
				continue
			}

			if len(vs) == MaxTicks {
				return nil, false
			}

			vs = append(vs, v)
		}
	}

	return vs, true
}

// decadeTicks are the decades 10^k inside [lo, hi] with k a multiple of
// s; ok is false when there are more than MaxTicks.
func decadeTicks(lo, hi float64, s int) ([]float64, bool) {
	a := floorDecade(lo)
	if decade(a) < lo {
		a++
	}

	a = int(math.Ceil(float64(a)/float64(s))) * s

	var vs []float64

	for k := a; k <= floorDecade(hi); k += s {
		v := decade(k)
		if v < lo || v > hi || (len(vs) > 0 && v <= vs[len(vs)-1]) {
			continue
		}

		if len(vs) == MaxTicks {
			return nil, false
		}

		vs = append(vs, v)
	}

	return vs, true
}

// linearInLog is a linear 1-2-5 layout for a domain inside a decade,
// labelled as Linear labels it. Where linear steps cannot index the
// domain (subnormals), it keeps the middle of the 1-2-5 ticks mant, or
// lo when there are none.
func linearInLog(lo, hi float64, n int, f numfmt.Spec, mant []float64) layout {
	_, _, st, vs := linearLayout(lo, hi, n, false, stepAtMost(math.MaxFloat64))
	if len(vs) == 0 {
		one := []float64{lo}
		if len(mant) > 0 {
			one = mant[len(mant)/2 : len(mant)/2+1]
		}

		return logLabels(lo, hi, one, 0, f)
	}

	spec := f.ForTicks(st.value(), hi)

	labels := make([]string, len(vs))
	for i, v := range vs {
		labels[i] = label(spec, v)
	}

	return layout{lo: lo, hi: hi, values: vs, labels: labels, step: st.value()}
}

// logLabels labels vs at their own magnitudes. When some labels need
// scientific notation and others do not, all are written in it, so the
// notation does not switch partway along the axis; SI keeps its prefix
// per tick.
func logLabels(lo, hi float64, vs []float64, stride float64, f numfmt.Spec) layout {
	labels := make([]string, len(vs))
	sci := 0

	for i, v := range vs {
		labels[i] = logLabel(f, v)
		if isSci(labels[i]) {
			sci++
		}
	}

	if sci > 0 && sci < len(vs) && f.Kind() != numfmt.KindSI {
		// The largest magnitude forces it when it is scientific, else
		// the smallest does (ForTicks switches beyond both ends).
		force := vs[0]
		if isSci(labels[len(labels)-1]) {
			force = vs[len(vs)-1]
		}

		for i, v := range vs {
			if !isSci(labels[i]) {
				labels[i] = label(f.ForTicks(v, force), v)
			}
		}
	}

	return layout{lo: lo, hi: hi, values: vs, labels: labels, step: stride}
}

// isSci reports whether a label is in scientific notation ("1e+22",
// "5e-07"); unit and prefix letters are upper case or not followed by a
// sign.
func isSci(s string) bool {
	return strings.Contains(s, "e+") || strings.Contains(s, "e-")
}

// logLabel formats v at its own magnitude.
func logLabel(f numfmt.Spec, v float64) string { return label(f.ForTicks(v, v), v) }
