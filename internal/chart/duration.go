package chart

import (
	"math"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/numfmt"
)

const (
	nsPerDay    = 8.64e13
	maxDurSteps = 8 // candidates tried, coarser each time, to stay under MaxTicks
	// subSecondNs is where 500 ms and 1 s are equally near in ratio.
	subSecondNs = 7.0710678118654755e8
)

var unitNs = map[numfmt.TimeUnit]float64{
	numfmt.Nanos: 1, numfmt.Micros: 1e3, numfmt.Millis: 1e6, numfmt.Seconds: 1e9,
	numfmt.Minutes: 6e10, numfmt.Hours: 3.6e12, numfmt.Days: nsPerDay,
}

// durLadder lists the clock steps in nanoseconds from 1 s to 1 day; below
// a second the steps are 1-2-5 decimals, from a day 1-2-5 days.
var durLadder = []float64{
	1e9, 2e9, 5e9, 1e10, 1.5e10, 3e10, // seconds
	6e10, 1.2e11, 3e11, 6e11, 9e11, 1.8e12, // minutes
	3.6e12, 1.08e13, 2.16e13, 4.32e13, // hours
	nsPerDay,
}

// durSteps lists candidate steps in the domain's unit for a raw step of
// raw units, the one closest in ratio first, then coarser ones.
func durSteps(raw, u float64) []float64 {
	var out []float64

	decimals := func(st step, scale float64) {
		for len(out) < maxDurSteps {
			out = append(out, st.value()*scale)
			st = st.next()
		}
	}

	switch {
	case raw < subSecondNs/u:
		st, _ := tickStep(0, raw*u, 1) // 1-2-5 nanosecond decimals below a second
		decimals(st, 1/u)
	case raw >= nsPerDay/u:
		st, _ := tickStep(0, raw*(u/nsPerDay), 1)
		decimals(st, nsPerDay/u)
	default:
		i := closest(durLadder, raw*u)
		for _, c := range durLadder[i:] {
			out = append(out, c/u)
		}

		decimals(step{2, 0}, nsPerDay/u)
	}

	return out[:min(len(out), maxDurSteps)]
}

// closest is the index of the ladder step nearest to x in ratio.
func closest(ladder []float64, x float64) int {
	best, bestErr := 0, math.Inf(1)

	for i, c := range ladder {
		if e := math.Abs(math.Log(c / x)); e < bestErr {
			best, bestErr = i, e
		}
	}

	return best
}

// multiplesIn lists the multiples of st inside [lo, hi]; ok is false when
// there are more than MaxTicks or the indices do not fit.
func multiplesIn(lo, hi, st float64) ([]float64, bool) {
	i1, i2 := math.Ceil(lo/st), math.Floor(hi/st)
	if math.IsNaN(i1) || math.IsNaN(i2) || math.Abs(i1) > maxTickIndex || math.Abs(i2) > maxTickIndex || i2-i1+1 > MaxTicks {
		return nil, false
	}

	var vs []float64

	for i := i1 - 1; i <= i2+1; i++ {
		if v := i * st; v >= lo && v <= hi && (len(vs) == 0 || v > vs[len(vs)-1]) {
			vs = append(vs, v)
		}
	}

	// Rounding of lo/st and hi/st can let a neighbouring index in.
	return vs, len(vs) <= MaxTicks
}

// niceMultiples extends [lo, hi] to multiples of st; an end that would
// leave float64 keeps its value.
func niceMultiples(lo, hi, st float64) (float64, float64) {
	if v := math.Floor(lo/st) * st; !math.IsInf(v, 0) && !math.IsNaN(v) {
		lo = v
	}

	if v := math.Ceil(hi/st) * st; !math.IsInf(v, 0) && !math.IsNaN(v) {
		hi = v
	}

	return lo, hi
}

func durLayout(lo, hi float64, n int, u float64, nice bool) (float64, float64, float64, []float64) {
	steps := func(lo, hi float64) []float64 {
		target := (hi/2 - lo/2) / float64(n) * 2 // the span may overflow
		if span := hi - lo; !math.IsInf(span, 0) {
			target = span / float64(n)
		}

		return durSteps(min(target, math.MaxFloat64), u)
	}

	cands := steps(lo, hi)
	for pass := 0; nice && pass < maxNicePasses && len(cands) > 0; pass++ {
		lo, hi = niceMultiples(lo, hi, cands[0])

		next := steps(lo, hi)
		if len(next) == 0 || next[0] == cands[0] {
			break
		}

		cands = next
	}

	for _, st := range cands {
		if !(st > 0) || math.IsInf(st, 0) {
			continue
		}

		if vs, ok := multiplesIn(lo, hi, st); ok {
			return lo, hi, st, vs
		}
	}

	return lo, hi, 0, nil
}

// DurationAxis lays out an elapsed-time axis over d, whose values are in
// unit. Ticks step on the clock (1, 2, 5, 10, 15, 30 s and min; 1, 3, 6,
// 12 h; 1-2-5 days; 1-2-5 decimals below a second) instead of decimals of
// the unit, and are labelled numfmt.Duration(unit, Units): "0s, 30s, 1m,
// 1m 30s". o.Format is ignored, except where the clock steps fail: when
// they give neighbours the same label, or fewer ticks than a Linear axis
// would (spans near ±MaxFloat64, subnormal spans), the axis is Linear's.
func DurationAxis(d Domain, unit numfmt.TimeUnit, sp Space, o LinearOptions) Axis {
	ext, ok := sp.extent()
	if !ok || !d.valid() {
		return Axis{}
	}

	u, ok := unitNs[unit]
	if !ok {
		u = unitNs[numfmt.Millis]
	}

	spec := numfmt.Duration(unit, numfmt.Units)
	lo, hi := prepareLinear(d, o)
	w0 := max(sp.labelSize(label(spec, lo)), sp.labelSize(label(spec, hi)))

	a := sp.fit(ext, w0, func(n int) layout {
		nlo, nhi, st, vs := durLayout(lo, hi, n, u, o.Nice)

		return layout{lo: nlo, hi: nhi, values: vs, labels: durLabels(unit, u, st, vs), step: st}
	})

	if !distinctTicks(a.Ticks) {
		return Linear(d, sp, o)
	}

	if len(a.Ticks) < 2 {
		if lin := Linear(d, sp, o); len(lin.Ticks) > len(a.Ticks) {
			return lin
		}
	}

	return a
}

// distinctTicks reports whether neighbouring ticks have different labels.
func distinctTicks(ticks []Tick) bool {
	for i := 1; i < len(ticks); i++ {
		if ticks[i].Label == ticks[i-1].Label {
			return false
		}
	}

	return true
}

// durLabels labels ticks as Units durations, unless neighbours would share
// a label (Units rounds to whole seconds from a minute, and to minutes
// from a day). Then it tries, in order: Units with the step's decimals of
// a second (below a day), one pinned unit with the step's decimals (below
// a minute: "10.0015s"), and Clock with the step's decimals.
func durLabels(unit numfmt.TimeUnit, u, st float64, vs []float64) []string {
	maxAbs := 0.0
	for _, v := range vs {
		maxAbs = max(maxAbs, math.Abs(v))
	}

	dec := stepDecimals(st * u / 1e9)
	units := numfmt.Duration(unit, numfmt.Units)
	specs := []numfmt.Spec{units}

	switch maxNs := maxAbs * u; {
	case maxNs < 60e9:
		specs = append(specs, numfmt.Duration(unit, numfmt.Compact).ForTicks(st, maxAbs))
	case maxNs < nsPerDay:
		specs = append(specs, units.WithDecimals(dec))
	}

	specs = append(specs, numfmt.Duration(unit, numfmt.Clock).WithDecimals(dec))

	var labels []string

	for _, spec := range specs {
		labels = make([]string, len(vs))
		for i, v := range vs {
			labels[i] = label(spec, v)
		}

		if distinct(labels) {
			break
		}
	}

	return labels
}

func distinct(labels []string) bool {
	for i := 1; i < len(labels); i++ {
		if labels[i] == labels[i-1] {
			return false
		}
	}

	return true
}

// stepDecimals is the fraction digits of x read to twelve significant
// digits (0.25 → 2, 30 → 0).
func stepDecimals(x float64) int {
	if !(x > 0) || math.IsInf(x, 0) {
		return 0
	}

	mant, exp, _ := strings.Cut(strconv.FormatFloat(x, 'e', 11, 64), "e")
	digits := strings.TrimRight(strings.Replace(mant, ".", "", 1), "0")
	e, _ := strconv.Atoi(exp)

	return max(0, len(digits)-1-e)
}
