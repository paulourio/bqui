package chart

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/numfmt"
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

func tickValues(a Axis) []float64 {
	vs := make([]float64, len(a.Ticks))
	for i, tk := range a.Ticks {
		vs[i] = tk.Value
	}

	return vs
}

func tickLabels(a Axis) []string {
	ls := make([]string, len(a.Ticks))
	for i, tk := range a.Ticks {
		ls[i] = tk.Label
	}

	return ls
}

// checkLog asserts the invariants of every log10 axis.
func checkLog(t *testing.T, a Axis) {
	t.Helper()
	checkTicks(t, a)
	checkLabels(t, a)

	if len(a.Ticks) > 0 && (!a.Scale.Log || !(a.Scale.Domain.Min > 0)) {
		t.Fatalf("log axis with scale %+v", a.Scale)
	}

	for _, tk := range a.Ticks {
		if math.IsNaN(tk.Pos) || math.IsInf(tk.Pos, 0) {
			t.Fatalf("tick %v at position %v", tk.Value, tk.Pos)
		}
	}
}

func TestLog10Ticks(t *testing.T) {
	t.Parallel()

	wide := Space{ExtentPx: 2000}
	cases := []struct {
		d     Domain
		sp    Space
		o     LogOptions
		want  []float64
		label []string
	}{
		{Domain{1, 1e6}, Space{ExtentPx: 600}, LogOptions{}, []float64{1, 10, 100, 1e3, 1e4, 1e5, 1e6}, []string{"1", "10", "100", "1,000", "10,000", "100,000", "1,000,000"}},
		{Domain{1, 1e6}, Space{ExtentPx: 600}, LogOptions{Format: numfmt.SI()}, nil, []string{"1", "10", "100", "1k", "10k", "100k", "1M"}},
		{Domain{2, 40}, wide, LogOptions{}, []float64{2, 5, 10, 20}, nil},
		{Domain{2, 40}, wide, LogOptions{Nice: true}, []float64{1, 2, 5, 10, 20, 50, 100}, nil},
		{Domain{0.003, 0.4}, wide, LogOptions{}, []float64{0.005, 0.01, 0.02, 0.05, 0.1, 0.2}, []string{"0.005", "0.01", "0.02", "0.05", "0.1", "0.2"}},
		// Inside one decade: linear ticks.
		{Domain{3, 4}, Space{ExtentPx: 600}, LogOptions{}, []float64{3, 3.1, 3.2, 3.3, 3.4, 3.5, 3.6, 3.7, 3.8, 3.9, 4}, nil},
		// Thinned: every 2nd decade fits on a short axis.
		{Domain{1, 1e8}, Space{ExtentPx: 200, LabelPx: func(string) float64 { return 20 }}, LogOptions{}, []float64{1, 100, 1e4, 1e6, 1e8}, nil},
	}

	for _, c := range cases {
		a := Log10(c.d, c.sp, c.o)
		checkLog(t, a)

		if c.want != nil && !near(tickValues(a), c.want) {
			t.Errorf("Log10(%v, %+v) ticks = %v, want %v", c.d, c.o, tickValues(a), c.want)
		}

		if c.label != nil && !slices.Equal(tickLabels(a), c.label) {
			t.Errorf("Log10(%v, %+v) labels = %q, want %q", c.d, c.o, tickLabels(a), c.label)
		}
	}
}

func TestLog10Extremes(t *testing.T) {
	t.Parallel()

	a := Log10(Domain{1e-300, 1e300}, Space{ExtentPx: 800}, LogOptions{})
	checkLog(t, a)

	if len(a.Ticks) < 2 || a.Step < 2 {
		t.Errorf("1e-300…1e300: %d ticks, stride %v; want thinned decades", len(a.Ticks), a.Step)
	}

	for _, d := range []Domain{{5e-324, 1}, {5e-324, math.MaxFloat64}, {5e-324, 5e-324}, {math.MaxFloat64, math.MaxFloat64}, {7, 7}} {
		for _, nice := range []bool{false, true} {
			a := Log10(d, Space{ExtentPx: 600}, LogOptions{Nice: nice})
			checkLog(t, a)

			if len(a.Ticks) == 0 {
				t.Errorf("Log10(%v, nice %v) has no ticks", d, nice)
			}
		}
	}

	for _, d := range []Domain{{0, 10}, {-1, 10}, {math.NaN(), 10}, {1, math.Inf(1)}, {10, 1}} {
		if a := Log10(d, Space{ExtentPx: 600}, LogOptions{}); len(a.Ticks) != 0 {
			t.Errorf("Log10(%v) = %v, want no ticks", d, a.Ticks)
		}
	}

	for _, e := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if a := Log10(Domain{1, 100}, Space{ExtentPx: e}, LogOptions{}); len(a.Ticks) != 0 {
			t.Errorf("Log10 at extent %v = %v, want no ticks", e, a.Ticks)
		}
	}
}

// TestLog10ShortAxis: a narrow domain without a decade inside keeps a
// tick on a short axis, and a wide one keeps a single label when no
// decade stride fits.
func TestLog10ShortAxis(t *testing.T) {
	t.Parallel()

	v := func(px float64) Space { return Space{ExtentPx: px, Vertical: true} }

	// Control: with room, 20 and 50 show.
	if a := Log10(Domain{11, 99}, v(120), LogOptions{}); !slices.Equal(tickValues(a), []float64{20, 50}) {
		t.Errorf("[11, 99] at 120 px: %v, want [20 50]", tickValues(a))
	}

	for _, c := range []struct {
		d  Domain
		sp Space
	}{
		{Domain{11, 99}, v(60)},
		{Domain{2, 8}, v(40)},
		{Domain{175176, 712983}, Space{ExtentPx: 183}},
	} {
		a := Log10(c.d, c.sp, LogOptions{})
		checkLog(t, a)

		if len(a.Ticks) == 0 {
			t.Errorf("Log10(%v) at %v px has no ticks", c.d, c.sp.ExtentPx)
		}
	}

	a := Log10(Domain{1.86e14, 3.02e42}, Space{ExtentPx: 60}, LogOptions{Format: numfmt.SI()})
	checkLog(t, a)
	checkNoOverlap(t, a, Space{ExtentPx: 60})

	if len(a.Ticks) != 1 {
		t.Errorf("[1.86e14, 3.02e42] at 60 px: labels %q, want one", tickLabels(a))
	}
}

// TestLog10Notation: an axis whose ends need scientific notation writes
// every label in it; one that needs none writes none (the control).
func TestLog10Notation(t *testing.T) {
	t.Parallel()

	sp := Space{ExtentPx: 2000, Vertical: true}
	for _, d := range []Domain{{1e18, 1e24}, {1e-9, 1e-3}, {1e-9, 1e24}} {
		a := Log10(d, sp, LogOptions{})
		checkLog(t, a)

		for _, l := range tickLabels(a) {
			if !strings.Contains(l, "e") {
				t.Errorf("Log10(%v) labels %q switch notation", d, tickLabels(a))

				break
			}
		}
	}

	for _, c := range []struct {
		d Domain
		f numfmt.Spec
	}{{Domain{1, 1e6}, numfmt.Number()}, {Domain{1e-3, 1e3}, numfmt.SI()}} {
		for _, l := range tickLabels(Log10(c.d, sp, LogOptions{Format: c.f})) {
			if strings.Contains(l, "e") {
				t.Errorf("Log10(%v) label %q is scientific", c.d, l)
			}
		}
	}
}

// checkNoOverlap asserts neighbouring labels have their room plus the gap.
func checkNoOverlap(t *testing.T, a Axis, sp Space) {
	t.Helper()

	for i := 1; i < len(a.Ticks); i++ {
		p, q := a.Ticks[i-1], a.Ticks[i]
		if need := (sp.labelSize(p.Label)+sp.labelSize(q.Label))/2 + sp.gap(); math.Abs(q.Pos-p.Pos) < need {
			t.Fatalf("labels %q and %q overlap: %v px apart, need %v", p.Label, q.Label, math.Abs(q.Pos-p.Pos), need)
		}
	}
}

// TestLog10MaxTicks crosses MaxTicks: 50 decades fit as decades, 51 are
// thinned.
func TestLog10MaxTicks(t *testing.T) {
	t.Parallel()

	sp := Space{ExtentPx: MaxExtentPx, LabelPx: func(string) float64 { return 10 }}

	a := Log10(Domain{1, 1e49}, sp, LogOptions{})
	checkLog(t, a)

	if len(a.Ticks) != MaxTicks || a.Step != 1 {
		t.Errorf("50 decades: %d ticks, stride %v; want %d, 1", len(a.Ticks), a.Step, MaxTicks)
	}

	a = Log10(Domain{1, 1e50}, sp, LogOptions{})
	checkLog(t, a)

	if len(a.Ticks) > MaxTicks || a.Step != 2 {
		t.Errorf("51 decades: %d ticks, stride %v; want ≤ %d, 2", len(a.Ticks), a.Step, MaxTicks)
	}
}

func FuzzLog10(f *testing.F) {
	f.Add(1.0, 1e6, 600.0, uint8(0))
	f.Add(2.0, 40.0, 900.0, uint8(1))
	f.Add(3.0, 4.0, 300.0, uint8(4))
	f.Add(1e-300, 1e300, 800.0, uint8(1))
	f.Add(5e-324, math.MaxFloat64, 100.0, uint8(13))
	f.Add(7.0, 7.0, 10.0, uint8(9))

	f.Fuzz(func(t *testing.T, lo, hi, extent float64, opts uint8) {
		if lo > hi {
			lo, hi = hi, lo
		}

		formats := []numfmt.Spec{numfmt.Number(), numfmt.Percent(), numfmt.Bytes(numfmt.IEC), numfmt.SI()}
		a := Log10(Domain{lo, hi}, Space{ExtentPx: extent}, LogOptions{Nice: opts&1 != 0, Format: formats[opts>>2&3]})
		checkLog(t, a)

		if !(lo > 0) && len(a.Ticks) > 0 {
			t.Fatalf("ticks on domain from %v", lo)
		}

		usable := extent > 0 && !math.IsInf(extent, 0) && !math.IsInf(hi, 0)
		if lo > 0 && usable && len(a.Ticks) == 0 {
			t.Fatalf("no tick on [%v, %v] at %v px", lo, hi, extent)
		}
	})
}
