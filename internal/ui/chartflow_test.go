package ui

import "testing"

// The toolbar keeps one row: the leading pickers that fit, with room
// for "⋯" after them when the rest overflow into it.
func TestFitRow(t *testing.T) {
	widths := []float64{60, 150, 150, 120, 80, 100}

	for _, c := range []struct {
		avail float64
		want  int
	}{
		{1000, 6}, // all fit: no "⋯"
		{690, 6},  // exactly: 660 + 5 gaps of 6
		{689, 5},  // Sort no longer fits: it goes into "⋯"
		{400, 2},  // Type, X; Y would leave no room for "⋯"
		{80, 0},   // too narrow: everything in "⋯"
	} {
		got := fitRow(widths, c.avail, 6, 24)
		if got != c.want {
			t.Errorf("avail %v: %d fit, want %d", c.avail, got, c.want)
		}

		// What is shown, plus "⋯" when anything overflows, fits.
		used := 0.0
		for _, w := range widths[:got] {
			used += w + 6
		}

		if got < len(widths) {
			used += 24
		} else {
			used -= 6
		}

		if got > 0 && used > c.avail {
			t.Errorf("avail %v: %d fit but take %v", c.avail, got, used)
		}
	}
}
