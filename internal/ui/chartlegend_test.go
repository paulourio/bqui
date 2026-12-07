package ui

import (
	"fmt"
	"testing"
)

func TestPackLegend(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e", "f"}
	widths := []float64{8, 8, 8, 8, 8, 8}
	textW := func(s string) float64 { return float64(len([]rune(s))) * 4 }
	for _, tc := range []struct {
		w, h              float64
		horizontal        bool
		entries, complete int
		last              string
	}{
		{500, 18, true, 6, 6, "f"},
		{64, 36, true, 4, 3, "+3 more"},
		{64, 54, true, 4, 3, "+3 more"}, // two-row cap
		{90, 90, false, 5, 4, "+2 more"},
		{90, 108, false, 6, 6, "f"},
		{40, 18, false, 1, 0, "+6 more"},
		{10, 120, true, 0, 0, ""},
		{200, 17, false, 0, 0, ""},
	} {
		key := packLegend(names, widths, tc.w, tc.h, 18, tc.horizontal, textW)
		if len(key.entries) != tc.entries || key.complete != tc.complete || key.width > tc.w || key.height > tc.h {
			t.Errorf("%+v: got %+v", tc, key)
			continue
		}
		if n := len(key.entries); n > 0 && key.entries[n-1].name != tc.last {
			t.Errorf("%+v: last %q", tc, key.entries[n-1].name)
		}
	}
	for _, w := range []float64{25, 300} {
		k := packLegend([]string{fmt.Sprintf("%0300d", 1)}, []float64{1200}, w, 18, 18, true, textW)
		if len(k.entries) != 1 || k.complete != 0 || k.width > w || k.width > legendTextInset+chartLegendName {
			t.Errorf("clipped one-series key at width %v: %+v", w, k)
		}
	}
}
