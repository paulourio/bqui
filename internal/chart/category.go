package chart

import "math"

// maxStrideSample caps the labels LabelStride measures.
const maxStrideSample = 1000

// LabelStride is k such that showing every k-th of n category labels
// (labels(0), labels(k), …) keeps them from overlapping along sp, k ≥ 1.
// It measures at most 1000 labels, evenly spaced when n is larger, each
// cut to MaxLabelRunes runes, so the cost grows with neither n nor the
// label length. Without room (an invalid extent) it is n.
func LabelStride(labels func(i int) string, n int, sp Space) int {
	if n <= 1 {
		return 1
	}

	ext, ok := sp.extent()
	if !ok {
		return n
	}

	w := 0.0
	for s := range min(n, maxStrideSample) {
		i := s
		if n > maxStrideSample {
			i = int(int64(s) * int64(n) / maxStrideSample)
		}

		w = max(w, sp.labelSize(labels(i)))
	}

	k := math.Ceil(float64(n) * (w + sp.gap()) / ext)

	return int(min(max(k, 1), float64(n)))
}
