package ui

// flowRows lays items of the given widths out left to right in rows of
// at most avail points, gap points apart, starting a new row when the
// next item does not fit (an item wider than avail gets a row of its
// own). It returns each item's row and x. O(items).
func flowRows(widths []float64, avail, gap float64) (row []int, x []float64) {
	row, x = make([]int, len(widths)), make([]float64, len(widths))
	r, at := 0, 0.0

	for i, w := range widths {
		if at > 0 && at+w > avail {
			r, at = r+1, 0
		}

		row[i], x[i] = r, at
		at += w + gap
	}

	return row, x
}
