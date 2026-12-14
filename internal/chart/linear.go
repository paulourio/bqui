package chart

import (
	"math"
	"slices"
	"strconv"

	"github.com/paulourio/bqui/internal/numfmt"
)

// LinearOptions shape a linear axis.
type LinearOptions struct {
	Pad         float64     // fraction of the span added at each end before nicing, clamped to [0, 0.5]
	IncludeZero bool        // extend the domain to 0 (bar charts)
	Nice        bool        // extend the domain to the outer ticks
	Format      numfmt.Spec // labels; the zero value is Number
}

const (
	collapseRel   = 1e-12 // spans this small relative to the magnitude collapse to one value
	tinyMagnitude = 1e-300
	maxNicePasses = 10
	maxTickIndex  = 1e15 // tick indices beyond this cannot occur after collapsing
)

// step is the tick spacing f × 10^p with f in {1, 2, 5}.
type step struct {
	f int64
	p int
}

// tick is i × step, correctly rounded at any magnitude (subnormals
// included): the decimal text is parsed instead of multiplied.
func (s step) tick(i int64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatInt(i*s.f, 10)+"e"+strconv.Itoa(s.p), 64)

	return v // ±Inf beyond float64, filtered by callers
}

func (s step) value() float64 { return s.tick(1) }

// next is the following 1-2-5 step.
func (s step) next() step {
	switch s.f {
	case 1:
		return step{2, s.p}
	case 2:
		return step{5, s.p}
	default:
		return step{1, s.p + 1}
	}
}

// stepAtMost is the largest 1-2-5 step whose value is at most limit
// (limit > 0); stepAtMost(math.MaxFloat64) is 1e308, since 2e308
// overflows.
func stepAtMost(limit float64) step {
	p := int(math.Floor(log10(limit)))
	for range 3 {
		for _, f := range []int64{5, 2, 1} {
			if v := (step{f, p}).value(); v <= limit {
				return step{f, p}
			}
		}

		p-- // log10 rounded up across a power of ten
	}

	return step{1, p}
}

// atMost is s, or most when s is larger, so an axis over a span near
// ±MaxFloat64 keeps a finite step and its ticks.
func (s step) atMost(most step) step {
	if s.value() > most.value() {
		return most
	}

	return s
}

// tickStep is d3-array's tickIncrement: the 1-2-5 step nearest to
// span/n, choosing the factor by the thresholds √50, √10 and √2.
func tickStep(lo, hi float64, n int) (step, bool) {
	var half float64
	if span := hi - lo; !math.IsInf(span, 0) {
		half = span / float64(2*n)
	} else {
		half = (hi/2 - lo/2) / float64(n) // half of span/n: the span may overflow
	}

	if !(half > 0) {
		return step{}, false
	}

	p := int(math.Floor(log10(half) + math.Log10(2)))
	e := half / math.Pow10(p) * 2 // +Inf when Pow10 underflows: factor 10

	switch {
	case e >= math.Sqrt(50):
		return step{1, p + 1}, true
	case e >= math.Sqrt(10):
		return step{5, p}, true
	case e >= math.Sqrt2:
		return step{2, p}, true
	default:
		return step{1, p}, true
	}
}

// log10 is math.Log10, scaled out of the subnormal range where
// math.Log10 is inaccurate (it gives -307.95 for 5e-316).
func log10(x float64) float64 {
	if x < 1e-290 {
		return math.Log10(x*1e300) - 300
	}

	return math.Log10(x)
}

// floorIndex is the largest i with tick(i) ≤ v.
func (s step) floorIndex(v float64) (int64, bool) {
	q := math.Floor(v / s.value())
	if math.IsNaN(q) || math.Abs(q) > maxTickIndex {
		return 0, false
	}

	i := int64(q)
	for range 4 {
		switch {
		case s.tick(i) > v:
			i--
		case s.tick(i+1) <= v:
			i++
		default:
			return i, true
		}
	}

	return i, false // subnormal steps too coarse to index
}

// ceilIndex is the smallest i with tick(i) ≥ v.
func (s step) ceilIndex(v float64) (int64, bool) {
	i, ok := s.floorIndex(v)
	if ok && s.tick(i) < v {
		i++
	}

	return i, ok
}

// ticksIn lists the finite ticks of s inside [lo, hi]; ok is false when
// there are more than MaxTicks.
func (s step) ticksIn(lo, hi float64) ([]float64, bool) {
	i1, ok1 := s.ceilIndex(lo)
	i2, ok2 := s.floorIndex(hi)

	if !ok1 || !ok2 || i2-i1+1 > MaxTicks {
		return nil, false
	}

	var vs []float64

	for i := i1; i <= i2; i++ {
		if v := s.tick(i); v >= lo && v <= hi && (len(vs) == 0 || v > vs[len(vs)-1]) {
			vs = append(vs, v)
		}
	}

	return vs, true
}

// niceTo extends [lo, hi] to multiples of st; an end that would leave
// float64 keeps its value.
func (s step) niceTo(lo, hi float64) (float64, float64) {
	if i, ok := s.floorIndex(lo); ok {
		if v := s.tick(i); !math.IsInf(v, 0) {
			lo = v
		}
	}

	if i, ok := s.ceilIndex(hi); ok {
		if v := s.tick(i); !math.IsInf(v, 0) {
			hi = v
		}
	}

	return lo, hi
}

// linearLayout is d3's ticks and nice for a target count n, with steps
// that would give more than MaxTicks moved up the 1-2-5 ladder, and no
// step larger than most.
func linearLayout(lo, hi float64, n int, nice bool, most step) (float64, float64, step, []float64) {
	st, ok := tickStep(lo, hi, n)
	if !ok {
		return lo, hi, step{}, nil
	}

	st = st.atMost(most)

	if nice {
		for range maxNicePasses {
			nlo, nhi := st.niceTo(lo, hi)
			lo, hi = nlo, nhi

			next, ok := tickStep(lo, hi, n)
			next = next.atMost(most)

			if !ok || next == st {
				break
			}

			st = next
		}
	}

	for range 8 { // a few ladder steps always bring the count under MaxTicks
		vs, ok := st.ticksIn(lo, hi)
		if ok && (len(vs) > 0 || n >= 2) {
			return lo, hi, st, vs
		}

		if ok { // no tick inside: d3 retries with twice the count
			if half, ok := tickStep(lo, hi, 2*n); ok && half.atMost(most) != st {
				st = half.atMost(most)
				continue
			}
		}

		st = st.next().atMost(most)
	}

	return lo, hi, st, nil
}

// prepareLinear collapses a zero-span domain and applies IncludeZero and
// Pad.
func prepareLinear(d Domain, o LinearOptions) (float64, float64) {
	lo, hi := d.Min, d.Max

	var collapsed bool
	if span := hi - lo; !math.IsInf(span, 0) {
		collapsed = span <= collapseRel*max(math.Abs(lo), math.Abs(hi))
	} else {
		collapsed = hi/2-lo/2 <= collapseRel*max(math.Abs(lo), math.Abs(hi))/2
	}

	if collapsed {
		v := lo/2 + hi/2
		if sum := lo + hi; !math.IsInf(sum, 0) {
			v = sum / 2
		}

		h := 1.0
		if math.Abs(v) >= tinyMagnitude {
			h = math.Abs(v) / 10
		}

		lo, hi = clampFinite(v-h), clampFinite(v+h)
	}

	if o.IncludeZero {
		lo, hi = min(lo, 0), max(hi, 0)
	}

	if p := min(max(o.Pad, 0), 0.5); p > 0 {
		var h float64
		if span := hi - lo; !math.IsInf(span, 0) {
			h = span * p
		} else {
			h = (hi/2 - lo/2) * 2 * p
		}

		lo, hi = clampFinite(lo-h), clampFinite(hi+h)
	}

	return lo, hi
}

func clampFinite(v float64) float64 { return min(max(v, -math.MaxFloat64), math.MaxFloat64) }

// Linear lays out a linear axis over d with d3's 1-2-5 nice ticks. A
// zero-span domain is widened by a tenth of its magnitude at each end
// (±1 around zero). An invalid domain or extent gives no ticks.
func Linear(d Domain, sp Space, o LinearOptions) Axis {
	ext, ok := sp.extent()
	if !ok || !d.valid() {
		return Axis{}
	}

	lo, hi := prepareLinear(d, o)
	maxAbs := max(math.Abs(lo), math.Abs(hi))

	stepGuess := (hi/2 - lo/2) / 5
	if span := hi - lo; !math.IsInf(span, 0) {
		stepGuess = span / 10
	}

	guess := o.Format.ForTicks(stepGuess, maxAbs)
	w0 := max(sp.labelSize(label(guess, lo)), sp.labelSize(label(guess, hi)))

	u := tickUnit(o.Format, maxAbs)
	most := stepAtMost(math.MaxFloat64 / u) // the step stays finite back in plain units

	return sp.fit(ext, w0, func(n int) layout {
		nlo, nhi, st, vs := linearLayout(lo/u, hi/u, n, o.Nice, most)
		// Back from display units; a niced end or tick that leaves
		// float64 there is dropped, as linearLayout does in plain units.
		nlo, nhi = keepFinite(nlo*u, lo), keepFinite(nhi*u, hi)
		vs = slices.DeleteFunc(vs, func(v float64) bool { return math.IsInf(v*u, 0) })

		for i := range vs {
			vs[i] *= u
		}

		spec := o.Format.ForTicks(st.value()*u, max(math.Abs(nlo), math.Abs(nhi)))

		labels := make([]string, len(vs))
		for i, v := range vs {
			labels[i] = label(spec, v)
		}

		return layout{lo: nlo, hi: nhi, values: vs, labels: labels, step: st.value() * u}
	})
}

// keepFinite is v, or fallback when v is infinite.
func keepFinite(v, fallback float64) float64 {
	if math.IsInf(v, 0) {
		return fallback
	}

	return v
}

// tickUnit is the factor ticks are nice in: 1024^p for IEC byte labels,
// so ticks read "256 MiB" and not "238.42 MiB"; 1 otherwise.
func tickUnit(s numfmt.Spec, maxAbs float64) float64 {
	if s.Kind() != numfmt.KindBytes || s.ByteUnits() != numfmt.IEC {
		return 1
	}

	u := 1.0
	for range 8 {
		if maxAbs < u*1024 {
			break
		}

		u *= 1024
	}

	return u
}

// label formats v; a format error (an invalid spec) leaves it empty.
func label(s numfmt.Spec, v float64) string {
	out, err := s.Format(numfmt.Float(v))
	if err != nil {
		return ""
	}

	return out
}
