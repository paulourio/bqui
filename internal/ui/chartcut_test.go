package ui

import "testing"

// Every bold row of every cut box stays in its window, and the box,
// markers and Total included, fits; with no bold row the first rows
// show, as before.
func TestCutRows(t *testing.T) {
	for _, c := range []struct{ n, tail, fit int }{
		{13, 1, 9}, // 12 stacked segments and Total in a 180 pt plot
		{13, 1, 4},
		{30, 1, 9},
		{12, 0, 6}, // a line's box: no tail
		{101, 0, 10},
	} {
		body := c.n - c.tail

		for bold := -1; bold < body; bold++ {
			lo, hi := cutRows(c.n, c.tail, c.fit, bold)
			rows := (hi - lo) + c.tail
			if lo > 0 {
				rows++
			}

			if hi < body {
				rows++
			}

			if lo < 0 || hi > body || lo >= hi || rows > c.fit {
				t.Fatalf("%+v bold %d: [%d, %d) takes %d rows", c, bold, lo, hi, rows)
			}

			if bold >= 0 && (bold < lo || bold >= hi) {
				t.Fatalf("%+v: bold %d outside [%d, %d)", c, bold, lo, hi)
			}

			if bold < 0 && (lo != 0 || hi != c.fit-c.tail-1) {
				t.Fatalf("%+v no bold: [%d, %d)", c, lo, hi)
			}
		}
	}

	// Control: a box that fits is not cut.
	if lo, hi := cutRows(9, 1, 9, 7); lo != 0 || hi != 8 {
		t.Fatalf("no cut: [%d, %d)", lo, hi)
	}
}
