package ui

import (
	"slices"
	"testing"
)

func TestFlowRows(t *testing.T) {
	widths := []float64{60, 150, 150, 120, 80, 100}

	cases := []struct {
		avail float64
		rows  []int
	}{
		{1000, []int{0, 0, 0, 0, 0, 0}}, // all fit
		{660, []int{0, 0, 0, 0, 0, 1}},  // Sort wraps
		{400, []int{0, 0, 0, 1, 1, 1}},
		{100, []int{0, 1, 2, 3, 4, 5}}, // too narrow: one a row, none lost
	}

	for _, c := range cases {
		rows, xs := flowRows(widths, c.avail, 6)
		if !slices.Equal(rows, c.rows) {
			t.Errorf("avail %v: rows %v, want %v", c.avail, rows, c.rows)
		}

		for i := range widths {
			if xs[i]+widths[i] > c.avail && xs[i] != 0 {
				t.Errorf("avail %v: item %d at %v overflows", c.avail, i, xs[i])
			}
		}
	}
}
