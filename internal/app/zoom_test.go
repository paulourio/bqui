package app

import (
	"math"
	"testing"
)

func TestZoomedSize(t *testing.T) {
	cases := []struct {
		base  float64
		level int
		want  float64
	}{
		{12, 0, 12},
		{12, 3, 15},
		{12, -4, 8},
		{12, -5, 8}, // below the bound
		{12, 20, 32},
		{12, 21, 32}, // above the bound
		{13, 0, 13},
		{40, 0, 32}, // a theme size above the bound
		{0, 5, 0},   // no theme yet
	}

	for _, c := range cases {
		if got := ZoomedSize(c.base, c.level); got != c.want {
			t.Errorf("ZoomedSize(%v, %d) = %v, want %v", c.base, c.level, got, c.want)
		}
	}
}

func TestStepZoom(t *testing.T) {
	cases := []struct {
		name        string
		base        float64
		level, dir  int
		want        int
		wantChanged bool
	}{
		{"in", 12, 0, 1, 1, true},
		{"out", 12, 0, -1, -1, true},
		{"at max", 12, 20, 1, 20, false},
		{"just below max", 12, 19, 1, 20, true},
		{"at min", 12, -4, -1, -4, false},
		{"just above min", 12, -3, -1, -4, true},
		// Saved with a larger theme size: the first step out is felt.
		{"beyond max, out", 20, 19, -1, 11, true},
		{"beyond min, in", 20, -40, 1, -11, true},
		{"no direction", 12, 3, 0, 3, false},
		{"fractional base max", 12.5, 19, 1, 19, false},
		{"fractional base min", 12.5, -4, -1, -4, false},
	}

	for _, c := range cases {
		got := StepZoom(c.base, c.level, c.dir)
		if got != c.want {
			t.Errorf("%s: StepZoom(%v, %d, %d) = %d, want %d", c.name, c.base, c.level, c.dir, got, c.want)
		}

		if changed := ZoomedSize(c.base, got) != ZoomedSize(c.base, c.level); changed != c.wantChanged {
			t.Errorf("%s: size changed = %v, want %v", c.name, changed, c.wantChanged)
		}
	}

	// Every reachable size stays inside the bounds.
	level := 0
	for range 100 {
		level = StepZoom(12, level, 1)
	}

	if s := ZoomedSize(12, level); s != MaxZoomFont || level != 20 {
		t.Errorf("after 100 steps in: level %d, size %v", level, s)
	}
}

func TestZoomLevels(t *testing.T) {
	var z Zoom

	z = z.With(ZoomEditor, 2).With(ZoomResults, -1).With(ZoomPreview, 4).With(ZoomNone, 9)

	if z != (Zoom{Editor: 2, Results: -1, Preview: 4}) {
		t.Fatalf("With = %+v", z)
	}

	for p, want := range map[ZoomPane]int{ZoomEditor: 2, ZoomResults: -1, ZoomPreview: 4, ZoomNone: 0} {
		if got := z.Level(p); got != want {
			t.Errorf("Level(%d) = %d, want %d", p, got, want)
		}
	}
}

func TestZoomWheel(t *testing.T) {
	t.Run("mouse notches", func(t *testing.T) {
		var w ZoomWheel

		for i := range 3 {
			if got := w.Scroll(ZoomLinePoints); got != 1 {
				t.Errorf("notch %d: %d steps, want 1", i, got)
			}
		}

		if got := w.Scroll(-ZoomLinePoints); got != -1 {
			t.Errorf("reverse notch: %d steps, want -1", got)
		}
	})

	t.Run("trackpad accumulates", func(t *testing.T) {
		var w ZoomWheel

		total := 0
		for range 20 {
			total += w.Scroll(5) // 100 points
		}

		if total != 2 {
			t.Errorf("100 points in 5-point deltas: %d steps, want 2", total)
		}
	})

	t.Run("reversal drops the remainder", func(t *testing.T) {
		var w ZoomWheel

		w.Scroll(30)

		if got := w.Scroll(-30); got != 0 {
			t.Errorf("30 back after 30 forward: %d steps, want 0", got)
		}

		if got := w.Scroll(-10); got != -1 {
			t.Errorf("40 back in all: %d steps, want -1", got)
		}
	})

	t.Run("one event is bounded", func(t *testing.T) {
		var w ZoomWheel

		if got := w.Scroll(100 * ZoomWheelPoints); got != maxWheelSteps {
			t.Errorf("huge delta: %d steps, want %d", got, maxWheelSteps)
		}

		if got := w.Scroll(1); got != 0 {
			t.Errorf("after a clamped event: %d steps, want 0 (remainder dropped)", got)
		}

		if got := w.Scroll(-100 * ZoomWheelPoints); got != -maxWheelSteps {
			t.Errorf("huge negative delta: %d steps, want %d", got, -maxWheelSteps)
		}
	})

	t.Run("invalid deltas", func(t *testing.T) {
		var w ZoomWheel

		for _, dy := range []float64{0, math.NaN(), math.Inf(1), math.Inf(-1)} {
			if got := w.Scroll(dy); got != 0 {
				t.Errorf("Scroll(%v) = %d, want 0", dy, got)
			}
		}

		if got := w.Scroll(ZoomWheelPoints); got != 1 {
			t.Errorf("after invalid deltas: %d steps, want 1", got)
		}
	})
}
