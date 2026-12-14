package chart

import (
	"math"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/numfmt"
)

func labelsOf(a Axis) string {
	out := make([]string, len(a.Ticks))
	for i, tk := range a.Ticks {
		out[i] = tk.Label
	}

	return strings.Join(out, ", ")
}

func TestDurationAxis(t *testing.T) {
	t.Parallel()

	cases := []struct {
		d     Domain
		unit  numfmt.TimeUnit
		ext   float64
		steps []float64 // acceptable steps in the unit
		want  string    // labels, when one layout is expected
	}{
		{Domain{0, 90000}, numfmt.Millis, 600, []float64{10000, 15000}, "0s, 10s, 20s, 30s, 40s, 50s, 1m, 1m 10s, 1m 20s, 1m 30s"},
		{Domain{0, 90}, numfmt.Seconds, 300, []float64{30}, "0s, 30s, 1m, 1m 30s"},
		{Domain{0, 7200}, numfmt.Seconds, 600, []float64{600, 900}, ""},
		{Domain{0, 0.8}, numfmt.Millis, 600, []float64{0.1, 0.2}, ""},
		{Domain{0, 3e6}, numfmt.Nanos, 300, []float64{5e5}, "0s, 500µs, 1ms, 1.5ms, 2ms, 2.5ms, 3ms"},
		{Domain{0, 3e6}, numfmt.Nanos, 150, []float64{1e6}, "0s, 1ms, 2ms, 3ms"},
		{Domain{0, 10}, numfmt.Days, 300, []float64{2, 5}, ""},
		{Domain{0, 2}, numfmt.Hours, 300, []float64{0.5}, "0s, 30m, 1h, 1h 30m, 2h"},
		{Domain{0, 1e6}, numfmt.Days, 300, []float64{200000, 500000}, ""},
	}

	for _, c := range cases {
		a := DurationAxis(c.d, c.unit, Space{ExtentPx: c.ext}, LinearOptions{})
		checkTicks(t, a)

		ok := false
		for _, s := range c.steps {
			ok = ok || math.Abs(a.Step-s) <= 1e-9*s
		}

		if !ok {
			t.Errorf("%+v unit %d: step %v, want one of %v (labels %s)", c.d, c.unit, a.Step, c.steps, labelsOf(a))
		}

		if c.want != "" && labelsOf(a) != c.want {
			t.Errorf("%+v unit %d: labels %q, want %q", c.d, c.unit, labelsOf(a), c.want)
		}
	}
}

func TestDurationAxisLabels(t *testing.T) {
	t.Parallel()

	a := DurationAxis(Domain{0, 90000}, numfmt.Millis, Space{ExtentPx: 400}, LinearOptions{})
	if got := labelsOf(a); got != "0s, 15s, 30s, 45s, 1m, 1m 15s, 1m 30s" {
		t.Errorf("labels %q", got)
	}

	n := DurationAxis(Domain{3, 87}, numfmt.Seconds, Space{ExtentPx: 300}, LinearOptions{Nice: true})
	if n.Scale.Domain != (Domain{0, 90}) {
		t.Errorf("nice domain %+v", n.Scale.Domain)
	}

	z := DurationAxis(Domain{60, 60}, numfmt.Seconds, Space{ExtentPx: 300}, LinearOptions{})
	checkTicks(t, z)

	if len(z.Ticks) == 0 {
		t.Error("single value: no ticks")
	}

	if e := DurationAxis(Domain{0, 1}, numfmt.Seconds, Space{}, LinearOptions{}); len(e.Ticks) != 0 {
		t.Error("zero extent: ticks")
	}

	huge := DurationAxis(Domain{-math.MaxFloat64, math.MaxFloat64}, numfmt.Nanos, Space{ExtentPx: 300}, LinearOptions{Nice: true})
	checkTicks(t, huge)
}

// TestDurationAxisDistinct: sub-second steps past a minute, and
// sub-minute steps past a day, keep neighbouring labels apart.
func TestDurationAxisDistinct(t *testing.T) {
	t.Parallel()

	cases := []struct {
		d     Domain
		unit  numfmt.TimeUnit
		first string // expected first label, "" to skip
	}{
		{Domain{1000, 1000.003}, numfmt.Seconds, ""},
		{Domain{3600, 3600.5}, numfmt.Seconds, "1h"},
		{Domain{59000, 61000}, numfmt.Millis, ""},
		{Domain{10.001, 10.003}, numfmt.Seconds, ""},
		{Domain{86400, 86400 + 120}, numfmt.Seconds, ""},
		{Domain{86400, 86400.5}, numfmt.Seconds, ""},
		{Domain{0, 90}, numfmt.Seconds, "0s"}, // ordinary axes keep Units labels
	}

	for _, c := range cases {
		a := DurationAxis(c.d, c.unit, Space{ExtentPx: 600}, LinearOptions{})
		checkTicks(t, a)
		checkLabels(t, a)

		if c.first != "" && a.Ticks[0].Label != c.first {
			t.Errorf("%+v: labels %s", c.d, labelsOf(a))
		}
	}
}

func FuzzDurationAxis(f *testing.F) {
	f.Add(1000.0, 0.003, uint8(3), 600.0)
	f.Add(59000.0, 2000.0, uint8(0), 600.0)
	f.Add(0.0, 90.0, uint8(3), 300.0)
	f.Add(86400.0, 0.5, uint8(3), 900.0)
	f.Add(-1e300, 1e300, uint8(1), 100.0)

	f.Fuzz(func(t *testing.T, lo, span float64, unit uint8, ext float64) {
		u := numfmt.TimeUnit(unit % 7)
		a := DurationAxis(Domain{lo, lo + math.Abs(span)}, u, Space{ExtentPx: ext}, LinearOptions{Nice: unit&8 != 0})
		checkTicks(t, a)
		checkLabels(t, a)
	})
}

// TestDurationAxisFallsBackToLinear: where the clock steps give no ticks
// (±MaxFloat64 on a short axis) or repeated labels (1e41 days), the axis
// is Linear's. A two-ulp subnormal span has no ticks either way: Linear
// finds no 1-2-5 step that small. Ordinary spans, and ±MaxFloat64 with
// room for its labels, keep duration labels (controls).
func TestDurationAxisFallsBackToLinear(t *testing.T) {
	t.Parallel()

	cases := []struct {
		d        Domain
		unit     numfmt.TimeUnit
		ext      float64
		minTicks int
	}{
		{Domain{-math.MaxFloat64, math.MaxFloat64}, numfmt.Days, 80, 1},
		{Domain{5e-324, 1e-323}, numfmt.Nanos, 600, 0},
		{Domain{1e41, 1.005e41}, numfmt.Days, 600, 2},
	}

	for _, c := range cases {
		a := DurationAxis(c.d, c.unit, Space{ExtentPx: c.ext}, LinearOptions{})
		checkTicks(t, a)
		checkLabels(t, a)

		lin := Linear(c.d, Space{ExtentPx: c.ext}, LinearOptions{})
		if len(a.Ticks) < c.minTicks || labelsOf(a) != labelsOf(lin) {
			t.Errorf("%+v %v: labels [%s], want Linear's [%s] with at least %d ticks", c.d, c.unit, labelsOf(a), labelsOf(lin), c.minTicks)
		}
	}

	if a := DurationAxis(Domain{-math.MaxFloat64, math.MaxFloat64}, numfmt.Days, Space{ExtentPx: 300}, LinearOptions{}); len(a.Ticks) < 2 || !strings.HasSuffix(a.Ticks[0].Label, "d") {
		t.Errorf("control ±MaxFloat64 at 300 px: labels %s", labelsOf(a))
	}

	if a := DurationAxis(Domain{0, 90}, numfmt.Seconds, Space{ExtentPx: 600}, LinearOptions{}); len(a.Ticks) < 2 || a.Ticks[0].Label != "0s" {
		t.Errorf("control [0, 90] s: labels %s", labelsOf(a))
	}

	// Narrow: one duration tick, not a Linear number.
	if a := DurationAxis(Domain{0, 90}, numfmt.Seconds, Space{ExtentPx: 15}, LinearOptions{}); len(a.Ticks) != 1 || !strings.HasSuffix(a.Ticks[0].Label, "s") {
		t.Errorf("narrow [0, 90] s: labels %s", labelsOf(a))
	}
}
