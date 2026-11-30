package ui

import (
	"slices"

	"github.com/paulourio/bqui/internal/chartdata"
)

// stackTopDown is the order a stacked bar's segments read from top to
// bottom: segs come bottom-up in stack order (chartdata.Chart.Stack), the
// positives stacking up from zero and the negatives down from it, so the
// positives come last first and the negatives follow in stack order. It
// appends the indexes into segs to dst[:0]. O(len(segs)).
func stackTopDown(segs []chartdata.Segment, dst []int) []int {
	dst = dst[:0]

	for i, s := range slices.Backward(segs) {
		if s.Lo >= 0 {
			dst = append(dst, i)
		}
	}

	for i, s := range segs {
		if s.Lo < 0 {
			dst = append(dst, i)
		}
	}

	return dst
}

// stackHit is the index into segs of the segment holding value v (data
// units), -1 when none does. A value on the boundary of two segments
// belongs to the upper one above zero and the lower one below it, as the
// pointer reads the segment it is over. O(len(segs)).
func stackHit(segs []chartdata.Segment, v float64) int {
	hit := -1

	for i, s := range segs {
		if v < s.Lo || v > s.Hi || s.Hi == s.Lo {
			continue
		}

		// Later segments lie further from zero: keep the last one that
		// holds v, which on a boundary is the one away from zero.
		hit = i
	}

	return hit
}
