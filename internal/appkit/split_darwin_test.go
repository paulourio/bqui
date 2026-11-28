//go:build darwin

package appkit

import (
	"slices"
	"testing"
)

func TestDividerPositions(t *testing.T) {
	// Frames as NSSplitView autosaves them (from a real bqui run).
	editor := []string{
		"0.000000, 0.000000, 770.000000, 210.000000, NO, NO",
		"0.000000, 211.000000, 770.000000, 481.000000, NO, NO",
	}
	main := []string{
		"0.000000, 0.000000, 180.000000, 692.000000, NO, NO",
		"180.000000, 0.000000, 770.000000, 692.000000, NO, NO",
		"950.000000, 0.000000, 330.000000, 692.000000, NO, NO",
	}
	folded := []string{main[0], main[1], "950.000000, 0.000000, 330.000000, 692.000000, YES, NO"}

	for _, tc := range []struct {
		name     string
		frames   []string
		vertical bool
		want     []float64
		ok       bool
	}{
		{"horizontal split", editor, false, []float64{210}, true},
		{"vertical split", main, true, []float64{180, 950}, true},
		{"collapsed inspector", folded, true, []float64{180, -1}, true},
		{"one pane", main[:1], true, nil, false},
		{"garbage", []string{"a, b", "c"}, true, nil, false},
	} {
		got, ok := DividerPositions(tc.frames, tc.vertical)
		if ok != tc.ok || !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v %v, want %v %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
