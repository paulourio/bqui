package ui

// cutRows chooses which of a hover box's n rows show when only fit rows
// fit: the last tail rows (a stacked bar's Total) always show, and of the
// body rows before them, rows [lo, hi) show. The rows hidden before lo
// and after hi are each counted in one "+N more" row in their place, so
// the box takes (lo > 0) + (hi - lo) + (hi < n - tail) + tail ≤ fit rows;
// with one set, all of them are counted in a single "+N more" row after
// the rows shown instead.
//
// The window keeps row bold in sight (when bold ≥ 0): the first rows
// when it is among them, the last ones when it is among those, else the
// rows around it, or the bold row alone with one marker when only two
// rows are left for the body. With no cut needed, or no room for one
// (fewer than tail + 2 rows fit), it is [0, n - tail). O(1).
func cutRows(n, tail, fit, bold int) (lo, hi int, one bool) {
	body := n - tail
	avail := fit - tail // body rows plus markers

	if n <= fit || avail < 2 {
		return 0, body, false
	}

	switch {
	case bold < avail-1: // among the first rows (or none): "+N more" below
		return 0, avail - 1, false
	case bold >= body-(avail-1): // among the last rows: "+N more" above
		return body - (avail - 1), body, false
	case avail < 3: // no room for a marker on each side: one for both
		return bold, bold + 1, true
	}

	w := avail - 2 // markers above and below
	lo = bold - (w-1)/2

	return lo, lo + w, false
}
