package chart

import (
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/numfmt"
)

func ticksOf(lo, hi float64, n int) []float64 {
	_, _, _, vs := linearLayout(lo, hi, n, false, stepAtMost(math.MaxFloat64))

	return vs
}

func near(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-12*math.Max(1, math.Abs(b[i])) {
			return false
		}
	}

	return true
}

// TestLinearReference uses values of d3-array's ticks (probed).
func TestLinearReference(t *testing.T) {
	t.Parallel()

	tenths := []float64{0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1}
	fifths := []float64{0, 0.2, 0.4, 0.6, 0.8, 1}
	cases := []struct {
		lo, hi float64
		n      int
		want   []float64
	}{
		{0, 1, 10, tenths},
		{0, 1, 8, tenths},
		{0, 1, 7, fifths},
		{0, 1, 4, fifths},
		{0, 1, 3, []float64{0, 0.5, 1}},
		{0, 1, 2, []float64{0, 0.5, 1}},
		{0, 1, 1, []float64{0, 1}},
		{-10, 10, 10, []float64{-10, -8, -6, -4, -2, 0, 2, 4, 6, 8, 10}},
		{105, 543, 5, []float64{200, 300, 400, 500}},
		{-543, -105, 5, []float64{-500, -400, -300, -200}},
		{0.001, 0.0037, 5, []float64{0.001, 0.0015, 0.002, 0.0025, 0.003, 0.0035}},
		{0, 1234567, 6, []float64{0, 200000, 400000, 600000, 800000, 1000000, 1200000}},
	}

	for _, c := range cases {
		if got := ticksOf(c.lo, c.hi, c.n); !near(got, c.want) {
			t.Errorf("ticks(%v, %v, %d) = %v, want %v", c.lo, c.hi, c.n, got, c.want)
		}
	}

	lo, hi, st, _ := linearLayout(105, 543, 5, true, stepAtMost(math.MaxFloat64))
	if lo != 100 || hi != 600 || st.value() != 100 {
		t.Errorf("nice(105, 543, 5) = [%v, %v] step %v, want [100, 600] step 100", lo, hi, st.value())
	}
}

// TestLinearExtremes: exact tick values where d3's float products drift.
func TestLinearExtremes(t *testing.T) {
	t.Parallel()

	// Exact decimals: 3 × 0.1 would be 0.30000000000000004.
	if got, want := ticksOf(0, 1, 10), []float64{0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1}; !slices.Equal(got, want) {
		t.Errorf("ticks(0, 1, 10) = %v, want exactly %v", got, want)
	}

	got := ticksOf(1e-300, 5e-300, 4)
	if want := []float64{1e-300, 2e-300, 3e-300, 4e-300, 5e-300}; !slices.Equal(got, want) {
		t.Errorf("ticks(1e-300, 5e-300) = %v, want %v", got, want)
	}

	if got := ticksOf(1e-315, 5e-315, 4); len(got) == 0 || got[0] != 1e-315 {
		t.Errorf("ticks(1e-315, 5e-315) = %v", got)
	}

	for _, v := range ticksOf(1e300, 1.7e308, 5) {
		if mant, _, _ := strings.Cut(strconv.FormatFloat(v, 'e', -1, 64), "e"); len(mant) > 3 {
			t.Errorf("tick %v is not a round number", v)
		}
	}

	a := Linear(Domain{1e300, 1.7e308}, Space{ExtentPx: 600}, LinearOptions{Nice: true})
	if a.Scale.Domain.Max != 1.7e308 || len(a.Ticks) == 0 {
		t.Errorf("overflowing nice end: domain %+v, %d ticks", a.Scale.Domain, len(a.Ticks))
	}
}

// TestLinearFullRange: on ±MaxFloat64 the step stays finite (1e308, the
// largest 1-2-5 step float64 holds), and an axis with room for the
// labels keeps more than one tick; a narrow one keeps one. IEC byte
// labels, nice in 1024^8, keep a finite step too.
func TestLinearFullRange(t *testing.T) {
	t.Parallel()

	full := Domain{-math.MaxFloat64, math.MaxFloat64}

	for _, nice := range []bool{false, true} {
		for _, c := range []struct {
			ext      float64
			minTicks int
		}{{80, 1}, {300, 2}, {600, 2}} {
			a := Linear(full, Space{ExtentPx: c.ext}, LinearOptions{Nice: nice})
			checkTicks(t, a)
			checkLabels(t, a)

			if a.Step != 1e308 || len(a.Ticks) < c.minTicks {
				t.Errorf("nice=%v at %v px: step %v, %d ticks %+v; want step 1e308 and at least %d ticks",
					nice, c.ext, a.Step, len(a.Ticks), a.Ticks, c.minTicks)
			}
		}
	}

	if a := Linear(Domain{0, math.MaxFloat64}, Space{ExtentPx: 400}, LinearOptions{}); a.Step != 1e308 || len(a.Ticks) != 2 {
		t.Errorf("[0, MaxFloat64]: step %v, ticks %+v; want step 1e308 and two ticks", a.Step, a.Ticks)
	}

	if s := stepAtMost(math.MaxFloat64); s != (step{1, 308}) {
		t.Errorf("stepAtMost(MaxFloat64) = %+v, want 1e308", s)
	}

	if s := stepAtMost(4.9); s != (step{2, 0}) {
		t.Errorf("stepAtMost(4.9) = %+v, want 2", s)
	}

	for _, d := range []Domain{full, {1e300, 1.7e308}} {
		a := Linear(d, Space{ExtentPx: 102.5}, LinearOptions{Pad: 1.0 / 30, Format: numfmt.Bytes(numfmt.IEC)})
		if len(a.Ticks) == 0 || math.IsInf(a.Step, 0) || !(a.Step > 0) {
			t.Errorf("IEC bytes on %+v: step %v, ticks %+v", d, a.Step, a.Ticks)
		}
	}
}

func TestLinearDomains(t *testing.T) {
	t.Parallel()

	sp := Space{ExtentPx: 400}
	cases := []struct {
		d      Domain
		o      LinearOptions
		lo, hi float64
	}{
		{Domain{0, 0}, LinearOptions{}, -1, 1},
		{Domain{5, 5}, LinearOptions{}, 4.5, 5.5},
		{Domain{5e-324, 5e-324}, LinearOptions{}, -1, 1},
		{Domain{math.MaxFloat64, math.MaxFloat64}, LinearOptions{}, math.MaxFloat64 * 0.9, math.MaxFloat64},
		{Domain{-math.MaxFloat64, -math.MaxFloat64}, LinearOptions{}, -math.MaxFloat64, -math.MaxFloat64 * 0.9},
		{Domain{3, 7}, LinearOptions{IncludeZero: true}, 0, 7},
		{Domain{-7, -3}, LinearOptions{IncludeZero: true}, -7, 0},
		{Domain{0, 10}, LinearOptions{Pad: 0.1}, -1, 11},
		{Domain{0, 10}, LinearOptions{Pad: 9}, -5, 15},
		{Domain{0.3, 9.7}, LinearOptions{Nice: true}, 0, 10},
		{Domain{-3.5, 9.7}, LinearOptions{Nice: true}, -4, 10},
	}

	for _, c := range cases {
		a := Linear(c.d, sp, c.o)
		if d := a.Scale.Domain; math.Abs(d.Min-c.lo) > 1e-9*math.Abs(c.lo) || math.Abs(d.Max-c.hi) > 1e-9*math.Abs(c.hi) {
			t.Errorf("%+v %+v: domain %+v, want [%v, %v]", c.d, c.o, d, c.lo, c.hi)
		}

		checkTicks(t, a)
	}

	full := Linear(Domain{-math.MaxFloat64, math.MaxFloat64}, sp, LinearOptions{Nice: true})
	checkTicks(t, full)

	if len(full.Ticks) == 0 {
		t.Error("full float64 range: no ticks")
	}
}

func TestLinearExtent(t *testing.T) {
	t.Parallel()

	for _, e := range []float64{0, -10, math.NaN(), math.Inf(1)} {
		if a := Linear(Domain{0, 1}, Space{ExtentPx: e}, LinearOptions{}); len(a.Ticks) != 0 {
			t.Errorf("extent %v: %d ticks", e, len(a.Ticks))
		}
	}

	for _, d := range []Domain{{1, 0}, {math.NaN(), 1}, {0, math.Inf(1)}} {
		if a := Linear(d, Space{ExtentPx: 100}, LinearOptions{}); len(a.Ticks) != 0 {
			t.Errorf("domain %+v: %d ticks", d, len(a.Ticks))
		}
	}

	a := Linear(Domain{0, 1}, Space{ExtentPx: 1e9}, LinearOptions{})
	if a.Scale.To != MaxExtentPx || len(a.Ticks) > MaxTicks {
		t.Errorf("huge extent: range to %v, %d ticks", a.Scale.To, len(a.Ticks))
	}
}

func TestLinearLabels(t *testing.T) {
	t.Parallel()

	a := Linear(Domain{0, 1234567}, Space{ExtentPx: 600}, LinearOptions{Nice: true})

	var labels []string
	for _, tk := range a.Ticks {
		labels = append(labels, tk.Label)
	}

	if got := strings.Join(labels, " "); got != "0 200,000 400,000 600,000 800,000 1,000,000 1,200,000 1,400,000" {
		t.Errorf("labels: %s", got)
	}

	wide := Space{ExtentPx: 400, LabelPx: func(string) float64 { return 200 }}
	if a := Linear(Domain{0, 1}, wide, LinearOptions{}); len(a.Ticks) > 2 {
		t.Errorf("200 pt labels on 400 pt: %d ticks", len(a.Ticks))
	}

	vert := Linear(Domain{0, 100}, Space{ExtentPx: 300, Vertical: true}, LinearOptions{})
	if vert.Scale.From != 300 || vert.Scale.To != 0 || vert.Ticks[0].Pos != 300 {
		t.Errorf("vertical scale %+v, first tick %+v", vert.Scale, vert.Ticks[0])
	}

	bad := Linear(Domain{0, 1}, Space{ExtentPx: 300}, LinearOptions{Format: numfmt.Currency("")})
	if len(bad.Ticks) == 0 || bad.Ticks[0].Label != "" {
		t.Errorf("invalid format: %+v", bad.Ticks)
	}

	mib := float64(1 << 20)

	bytes := Linear(Domain{0, 1000 * mib}, Space{ExtentPx: 600}, LinearOptions{Format: numfmt.Bytes(numfmt.IEC)})
	labels = labels[:0]

	for _, tk := range bytes.Ticks {
		labels = append(labels, tk.Label)
	}

	if got := strings.Join(labels, ", "); got != "0 MiB, 200 MiB, 400 MiB, 600 MiB, 800 MiB, 1,000 MiB" {
		t.Errorf("byte labels: %s", got)
	}
}

func TestScale(t *testing.T) {
	t.Parallel()

	s := Scale{Domain: Domain{10, 20}, From: 100, To: 0}
	if s.Pos(10) != 100 || s.Pos(20) != 0 || s.Pos(15) != 50 || s.Value(50) != 15 {
		t.Errorf("flipped scale: %v %v %v %v", s.Pos(10), s.Pos(20), s.Pos(15), s.Value(50))
	}

	z := Scale{Domain: Domain{3, 3}, From: 0, To: 10}
	if z.Pos(3) != 5 || z.Pos(100) != 5 {
		t.Error("zero span does not map to the middle")
	}

	full := Scale{Domain: Domain{-math.MaxFloat64, math.MaxFloat64}, From: 0, To: 10}
	if full.Pos(0) != 5 || full.Value(5) != 0 {
		t.Errorf("full range: %v, %v", full.Pos(0), full.Value(5))
	}
}

// TestScaleOverflowingSpan: on a domain whose span overflows, Value stays
// finite inside the domain and inverts Pos.
func TestScaleOverflowingSpan(t *testing.T) {
	t.Parallel()

	s := Scale{Domain: Domain{-math.MaxFloat64, math.MaxFloat64}, From: 0, To: 100}

	if got, want := s.Value(80), 0.6*math.MaxFloat64; math.IsInf(got, 0) || math.Abs(got-want) > 1e-12*want {
		t.Errorf("Value(80) = %v, want about %v", got, want)
	}

	if got := s.Value(100); got != math.MaxFloat64 {
		t.Errorf("Value(100) = %v, want MaxFloat64", got)
	}

	if got := s.Value(0); got != -math.MaxFloat64 {
		t.Errorf("Value(0) = %v, want -MaxFloat64", got)
	}

	for _, v := range []float64{-math.MaxFloat64, -1e308, -1, 0, 1, 0.6 * math.MaxFloat64, math.MaxFloat64} {
		if got := s.Value(s.Pos(v)); math.Abs(got/2-v/2) > 1e-12*math.MaxFloat64 {
			t.Errorf("Value(Pos(%v)) = %v", v, got)
		}
	}
}

// TestScaleZeroExtent: a scale with no pixel extent maps every value,
// infinite ones included, to From, never NaN.
func TestScaleZeroExtent(t *testing.T) {
	t.Parallel()

	for _, d := range []Domain{{0, 1}, {3, 3}, {-math.MaxFloat64, math.MaxFloat64}} {
		s := Scale{Domain: d, From: 42, To: 42}
		for _, v := range []float64{math.Inf(1), math.Inf(-1), math.NaN(), 0, d.Min, d.Max} {
			if got := s.Pos(v); got != 42 {
				t.Errorf("%+v: Pos(%v) = %v, want 42", d, v, got)
			}
		}

		if got := s.Value(42); got != d.Min {
			t.Errorf("%+v: Value(42) = %v, want %v", d, got, d.Min)
		}
	}
}

func TestDomainOf(t *testing.T) {
	t.Parallel()

	d, ok := DomainOf([]float64{math.NaN(), 3, math.Inf(1), -2, math.Inf(-1), 7})
	if !ok || d != (Domain{-2, 7}) {
		t.Errorf("DomainOf = %+v, %v", d, ok)
	}

	if _, ok := DomainOf([]float64{math.NaN()}); ok {
		t.Error("all NaN: ok")
	}

	vs := make([]float64, MaxInputPoints+1)
	vs[MaxInputPoints] = 99

	if d, _ := DomainOf(vs); d.Max != 0 {
		t.Errorf("read past MaxInputPoints: %+v", d)
	}

	vs[MaxInputPoints-1] = 98
	if d, _ := DomainOf(vs); d.Max != 98 {
		t.Errorf("last point under the cap ignored: %+v", d)
	}
}

// checkTicks asserts the axis invariants.
func checkTicks(t *testing.T, a Axis) {
	t.Helper()

	if len(a.Ticks) > MaxTicks {
		t.Fatalf("%d ticks", len(a.Ticks))
	}

	if len(a.Ticks) > 0 && !a.Scale.Domain.valid() {
		t.Fatalf("ticks on an invalid domain %+v", a.Scale.Domain)
	}

	for i, tk := range a.Ticks {
		if math.IsNaN(tk.Value) || math.IsInf(tk.Value, 0) || tk.Value < a.Scale.Domain.Min || tk.Value > a.Scale.Domain.Max {
			t.Fatalf("tick %v outside %+v", tk.Value, a.Scale.Domain)
		}

		if i > 0 && tk.Value <= a.Ticks[i-1].Value {
			t.Fatalf("ticks not increasing: %v after %v", tk.Value, a.Ticks[i-1].Value)
		}
	}
}

func FuzzLinear(f *testing.F) {
	f.Add(0.0, 1.0, 400.0, uint8(0))
	f.Add(1e-300, 5e-300, 600.0, uint8(1))
	f.Add(1e-315, 5e-315, 600.0, uint8(3))
	f.Add(1e300, 1.7e308, 900.0, uint8(1))
	f.Add(-math.MaxFloat64, math.MaxFloat64, 100.0, uint8(1))
	f.Add(5.0, 5.0, 10.0, uint8(2))
	f.Add(-math.MaxFloat64, math.MaxFloat64, 300.0, uint8(0))
	f.Add(0.0, math.MaxFloat64, 400.0, uint8(0))
	f.Add(0.0, 1.0, 40.666666666666664, uint8('j'))
	f.Add(1e300, 1.7e308, 102.5, uint8(0x1a))

	f.Fuzz(func(t *testing.T, lo, hi, extent float64, opts uint8) {
		if lo > hi {
			lo, hi = hi, lo
		}

		formats := []numfmt.Spec{numfmt.Number(), numfmt.Percent(), numfmt.Bytes(numfmt.IEC), numfmt.SI()}
		o := LinearOptions{Nice: opts&1 != 0, IncludeZero: opts&2 != 0, Pad: float64(opts>>4) / 30, Format: formats[opts>>2&3]}
		a := Linear(Domain{lo, hi}, Space{ExtentPx: extent}, o)
		checkTicks(t, a)
		checkLabels(t, a)

		// Pos and Value invert each other across the whole float range.
		if d := a.Scale.Domain; d.valid() && a.Scale.To != a.Scale.From && !a.Scale.Log {
			for _, v := range []float64{d.Min, d.Max, d.Min/2 + d.Max/2} {
				if got := a.Scale.Value(a.Scale.Pos(v)); math.IsInf(got, 0) || math.IsNaN(got) ||
					math.Abs(got/2-v/2) > 1e-9*max(math.Abs(d.Min/2), math.Abs(d.Max/2)) {
					t.Fatalf("Value(Pos(%v)) = %v on %+v", v, got, d)
				}
			}
		}

		if len(a.Ticks) > 0 && (math.IsInf(a.Step, 0) || !(a.Step > 0)) {
			t.Fatalf("step %v with ticks %v on %+v", a.Step, a.Ticks, a.Scale.Domain)
		}

		// A one-tick axis is the narrow-space fallback: it keeps the tick
		// nearest the middle, not one per step.
		if len(a.Ticks) < 2 || o.Nice {
			return
		}

		// Without Nice the ticks reach within one step of each end.
		d := a.Scale.Domain
		if a.Ticks[0].Value-d.Min > a.Step*(1+1e-9) || d.Max-a.Ticks[len(a.Ticks)-1].Value > a.Step*(1+1e-9) {
			t.Fatalf("ticks %v leave a gap over one step %v in %+v", a.Ticks, a.Step, d)
		}
	})
}

// checkLabels asserts labels are non-empty and tell neighbours apart.
func checkLabels(t *testing.T, a Axis) {
	t.Helper()

	for i, tk := range a.Ticks {
		if tk.Label == "" {
			t.Fatalf("empty label at %v", tk.Value)
		}

		if i > 0 && tk.Label == a.Ticks[i-1].Label {
			t.Fatalf("ticks %v and %v share label %q (step %v)", a.Ticks[i-1].Value, tk.Value, tk.Label, a.Step)
		}
	}
}

// TestLinearLabelPrecision: across float64's whole range, labels are
// distinct and read back to the tick within half a step.
func TestLinearLabelPrecision(t *testing.T) {
	t.Parallel()

	for e := -320; e <= 307; e++ {
		v := math.Pow10(e)
		for _, d := range []Domain{{v, 3 * v}, {-v, v}, {v, v * (1 + 1e-6)}, {0, v}} {
			a := Linear(d, Space{ExtentPx: 600}, LinearOptions{})
			checkTicks(t, a)
			checkLabels(t, a)
			checkReadBack(t, a)
		}
	}

	specs := []numfmt.Spec{numfmt.Percent(), numfmt.Currency("$"), numfmt.Bytes(numfmt.IEC), numfmt.Bytes(numfmt.SIBytes), numfmt.SI()}
	for _, f := range specs {
		for _, d := range []Domain{{0, 1e-10}, {1e41, 3e41}, {1e300, 1.7e308}, {1e-300, 5e-300}, {1e39, 1.2e39}} {
			checkLabels(t, Linear(d, Space{ExtentPx: 600}, LinearOptions{Format: f}))
		}
	}

	if l := Linear(Domain{1e39, 1.2e39}, Space{ExtentPx: 600}, LinearOptions{}).Ticks[0].Label; len(l) > 12 {
		t.Errorf("label %q at 1e39 is positional", l)
	}
}

// checkReadBack asserts each Number label reads back within half a step.
func checkReadBack(t *testing.T, a Axis) {
	t.Helper()

	half := new(big.Rat).SetFloat64(a.Step / 2)
	if a.Step/2 == 0 {
		half = new(big.Rat).SetFloat64(a.Step)
	}

	for _, tk := range a.Ticks {
		got, ok := new(big.Rat).SetString(strings.ReplaceAll(tk.Label, ",", ""))
		if !ok {
			t.Fatalf("label %q does not parse", tk.Label)
		}

		diff := got.Sub(got, new(big.Rat).SetFloat64(tk.Value))
		if diff.Abs(diff).Cmp(half) > 0 {
			t.Fatalf("label %q of tick %v is off by more than half the step %v", tk.Label, tk.Value, a.Step)
		}
	}
}

// TestScaleSubnormalDomain: scales over subnormal domains map their ends
// and midpoint exactly, and Linear keeps such a domain instead of
// collapsing it.
func TestScaleSubnormalDomain(t *testing.T) {
	sub := math.SmallestNonzeroFloat64 // ~5e-324

	s1 := Scale{Domain: Domain{0, sub}, From: 0, To: 100}
	if p0, p1 := s1.Pos(0), s1.Pos(sub); p0 != 0 || p1 != 100 {
		t.Errorf("Scale[0, 5e-324]: Pos(0)=%v, Pos(5e-324)=%v; want 0 and 100", p0, p1)
	}

	s2 := Scale{Domain: Domain{0, 2 * sub}, From: 0, To: 100}
	if pm := s2.Pos(sub); pm != 50 {
		t.Errorf("Scale[0, 1e-323]: Pos(5e-324)=%v; want 50", pm)
	}
	if v := s1.Value(100); v != sub {
		t.Errorf("Scale[0, 5e-324].Value(100)=%v; want %v", v, sub)
	}
	if c := columnOf(sub, Domain{0, 2 * sub}, 10); c != 5 {
		t.Errorf("columnOf(5e-324, [0, 1e-323], 10)=%d; want 5", c)
	}

	ax := Linear(Domain{0, sub}, Space{ExtentPx: 400}, LinearOptions{})
	if ax.Scale.Domain.Min < 0 || ax.Scale.Domain.Max > 1e-300 {
		t.Errorf("Linear([0, 5e-324]) collapsed non-zero domain to %+v", ax.Scale.Domain)
	}
}
