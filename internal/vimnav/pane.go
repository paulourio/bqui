package vimnav

import "math"

// PaneRect describes a pane's bounding rectangle in flipped window coordinates
// (origin at top-left, X increasing right, Y increasing down).
type PaneRect struct {
	X, Y, W, H float64
}

const (
	// paneAlignTolerance requires a directional neighbor's center to lie strictly
	// past the current pane's center along the motion axis by at least this
	// distance, preventing jitter ties between co-aligned panes.
	paneAlignTolerance = 2.0

	// paneCrossAxisWeight penalizes perpendicular separation relative to
	// primary-axis distance so aligned neighbors win over closer diagonals.
	paneCrossAxisWeight = 4.0
)

// ParsePaneDir maps a Vim window-motion key ("h", "j", "k", "l", "w", "W", "p")
// to its PaneDir.
func ParsePaneDir(key string) (PaneDir, bool) {
	switch key {
	case "h":
		return DirLeft, true
	case "j":
		return DirDown, true
	case "k":
		return DirUp, true
	case "l":
		return DirRight, true
	case "w":
		return DirNext, true
	case "W", "p":
		return DirPrev, true
	default:
		return 0, false
	}
}

// NextPane selects the target pane index after moving from curIdx in direction
// dir for steps repetitions. Returns -1 when rects is empty.
//
// For DirNext and DirPrev, NextPane wraps around the slice; an out-of-range
// curIdx starts at 0 (DirNext) or len(rects)-1 (DirPrev). For spatial
// directions (DirLeft, DirDown, DirUp, DirRight), an out-of-range curIdx
// selects 0, non-positive steps clamp to 1, and spatial traversal is bounded by
// len(rects) steps. Zero-sized rects (W <= 0 or H <= 0) are skipped during
// spatial scoring.
func NextPane(rects []PaneRect, curIdx int, dir PaneDir, steps int) int {
	n := len(rects)
	if n == 0 {
		return -1
	}

	steps = max(steps, 1)

	switch dir {
	case DirNext:
		if curIdx < 0 || curIdx >= n {
			return 0
		}

		return (curIdx + steps%n) % n
	case DirPrev:
		if curIdx < 0 || curIdx >= n {
			return n - 1
		}

		return (curIdx - steps%n + n) % n
	case DirLeft, DirDown, DirUp, DirRight:
		if curIdx < 0 || curIdx >= n {
			return 0
		}

		idx := curIdx
		for range min(steps, n) {
			next := spatialNeighbor(rects, idx, dir)
			if next < 0 {
				break
			}

			idx = next
		}

		return idx
	default:
		if curIdx < 0 || curIdx >= n {
			return 0
		}

		return curIdx
	}
}

func spatialNeighbor(rects []PaneRect, curIdx int, dir PaneDir) int {
	cur := rects[curIdx]
	if cur.W <= 0 || cur.H <= 0 {
		return -1
	}

	bestIdx := -1
	bestScore := math.MaxFloat64
	bestCross := math.MaxFloat64

	for i, cand := range rects {
		if i == curIdx || cand.W <= 0 || cand.H <= 0 {
			continue
		}

		score, cross, ok := directionalPaneScore(cur, cand, dir)
		if !ok {
			continue
		}

		if score < bestScore || (score == bestScore && cross < bestCross) {
			bestScore = score
			bestCross = cross
			bestIdx = i
		}
	}

	return bestIdx
}

func directionalPaneScore(cur, cand PaneRect, dir PaneDir) (score, crossCenter float64, ok bool) {
	cx := cur.X + cur.W/2
	cy := cur.Y + cur.H/2
	nx := cand.X + cand.W/2
	ny := cand.Y + cand.H/2

	var primary, crossDist float64

	switch dir {
	case DirLeft:
		if nx >= cx-paneAlignTolerance {
			return 0, 0, false
		}

		primary = cx - nx
		crossCenter = math.Abs(ny - cy)
		crossDist = crossAxisDist(cur.Y, cur.Y+cur.H, cand.Y, cand.Y+cand.H, crossCenter)
	case DirRight:
		if nx <= cx+paneAlignTolerance {
			return 0, 0, false
		}

		primary = nx - cx
		crossCenter = math.Abs(ny - cy)
		crossDist = crossAxisDist(cur.Y, cur.Y+cur.H, cand.Y, cand.Y+cand.H, crossCenter)
	case DirUp:
		if ny >= cy-paneAlignTolerance {
			return 0, 0, false
		}

		primary = cy - ny
		crossCenter = math.Abs(nx - cx)
		crossDist = crossAxisDist(cur.X, cur.X+cur.W, cand.X, cand.X+cand.W, crossCenter)
	case DirDown:
		if ny <= cy+paneAlignTolerance {
			return 0, 0, false
		}

		primary = ny - cy
		crossCenter = math.Abs(nx - cx)
		crossDist = crossAxisDist(cur.X, cur.X+cur.W, cand.X, cand.X+cand.W, crossCenter)
	default:
		return 0, 0, false
	}

	return primary + crossDist*paneCrossAxisWeight, crossCenter, true
}

// crossAxisDist returns 0 when intervals [a0, a1] and [b0, b1] strictly
// overlap along the perpendicular axis. When they do not overlap (including
// touching at a shared split border), it returns crossCenter so side-by-side
// panes are penalized rather than treated as aligned.
func crossAxisDist(a0, a1, b0, b1, crossCenter float64) float64 {
	if min(a1, b1) > max(a0, b0) {
		return 0
	}

	return crossCenter
}
