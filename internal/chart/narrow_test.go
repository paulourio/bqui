package chart

import (
	"testing"
	"time"
)

// TestNarrowSpaceOneTick: where one label is all that fits, the linear,
// time-of-day and log axes draw one tick, not overlapping ones; with room
// for several they still draw several (control).
func TestNarrowSpaceOneTick(t *testing.T) {
	axes := func(px float64) map[string]Axis {
		sp := Space{ExtentPx: px}

		return map[string]Axis{
			"linear": Linear(Domain{Min: 0, Max: 1}, sp, LinearOptions{}),
			"time":   TimeAxis(Domain{Min: 0, Max: float64(24 * time.Hour)}, time.UTC, sp, TimeOptions{TimeOfDay: true}),
			"log":    Log10(Domain{Min: 3, Max: 4}, sp, LogOptions{}),
		}
	}

	for name, a := range axes(15) {
		if len(a.Ticks) != 1 {
			t.Errorf("%s at 15 px: %d ticks %+v, want 1", name, len(a.Ticks), a.Ticks)
		}
	}

	for name, a := range axes(600) {
		if len(a.Ticks) < 2 {
			t.Errorf("control: %s at 600 px: %d ticks", name, len(a.Ticks))
		}
	}
}
