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
		key := packLegend("", 0, names, widths, tc.w, tc.h, 18, tc.horizontal, textW)
		if len(key.entries) != tc.entries || key.complete != tc.complete || key.width > tc.w || key.height > tc.h {
			t.Errorf("%+v: got %+v", tc, key)
			continue
		}
		if n := len(key.entries); n > 0 && key.entries[n-1].name != tc.last {
			t.Errorf("%+v: last %q", tc, key.entries[n-1].name)
		}
	}
	for _, w := range []float64{25, 300} {
		k := packLegend("", 0, []string{fmt.Sprintf("%0300d", 1)}, []float64{1200}, w, 18, 18, true, textW)
		if len(k.entries) != 1 || k.complete != 0 || k.width > w || k.width > legendTextInset+chartLegendName {
			t.Errorf("clipped one-series key at width %v: %+v", w, k)
		}
	}
}

func TestPackLegendWithTitle(t *testing.T) {
	names := []string{"Gold", "Silver", "Bronze"}
	widths := []float64{16, 24, 24}
	textW := func(s string) float64 { return float64(len([]rune(s))) * 4 }

	// Vertical legend puts title on row 0 and entries below it (tested at scaled rowH=24).
	vert := packLegend("Tier", 20, names, widths, 120, 120, 24, false, textW)
	if vert.title != "Tier" || vert.titleAt.X != 0 || vert.titleAt.Y != 0 || vert.titleAt.W != 20 {
		t.Fatalf("vertical title rect: %+v", vert)
	}
	if len(vert.entries) != 3 || vert.complete != 3 || vert.entries[0].at.Y != 24 || vert.height != 96 {
		t.Fatalf("vertical entries under title: %+v", vert)
	}

	// Vertical legend with only one row omits the title so entries still pack.
	oneRowVert := packLegend("Tier", 20, names, widths, 120, 18, 18, false, textW)
	if oneRowVert.title != "" || len(oneRowVert.entries) == 0 {
		t.Fatalf("one-row vertical should omit title: %+v", oneRowVert)
	}

	// Horizontal legend places title inline on row 0 to the left of the first entry.
	horiz := packLegend("Tier", 20, names, widths, 400, 36, 18, true, textW)
	if horiz.title != "Tier" || horiz.titleAt.X != 0 || horiz.titleAt.Y != 0 || horiz.titleAt.W != 20 {
		t.Fatalf("horizontal title rect: %+v", horiz)
	}
	if len(horiz.entries) != 3 || horiz.complete != 3 || horiz.entries[0].at.Y != 0 || horiz.entries[0].at.X != 20+chartLegendGap || horiz.height != 18 {
		t.Fatalf("horizontal inline entries: %+v", horiz)
	}

	// Horizontal legend with wrap puts wrapped entries flush left on row 1.
	wrap := packLegend("Tier", 20, names, widths, 110, 36, 18, true, textW)
	if wrap.title != "Tier" || len(wrap.entries) != 3 || wrap.entries[0].at.Y != 0 || wrap.entries[1].at.Y != 18 || wrap.entries[1].at.X != 0 {
		t.Fatalf("horizontal wrap: %+v", wrap)
	}

	// Horizontal legend with 1 row and a title too wide for any complete entry drops the title.
	tight := packLegend("Very Long Legend Title", 120, names, widths, 100, 18, 18, true, textW)
	if tight.title != "" || tight.complete == 0 {
		t.Fatalf("tight 1-row horizontal should drop title: %+v", tight)
	}

	// Empty series list never draws an orphaned title.
	if empty := packLegend("Tier", 20, nil, nil, 300, 100, 18, false, textW); empty.title != "" || len(empty.entries) != 0 {
		t.Fatalf("empty series drew title: %+v", empty)
	}
}
