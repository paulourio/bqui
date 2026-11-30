package ui

// fitRow is how many of the leading items, of the given widths, fit in
// one row of avail points, gap points apart. When they do not all fit,
// the row also keeps room for an overflow control moreW wide after the
// ones that do, which holds the rest. O(items).
func fitRow(widths []float64, avail, gap, moreW float64) int {
	total := 0.0
	for i, w := range widths {
		if i > 0 {
			total += gap
		}

		total += w
	}

	if total <= avail {
		return len(widths)
	}

	room := avail - moreW // the overflow control and its gap follow the items
	at := 0.0

	for i, w := range widths {
		if at+w+gap > room {
			return i
		}

		at += w + gap
	}

	return len(widths)
}
