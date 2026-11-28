package results

import "sort"

// lineMarkStride is how many rows share one absolute line mark.
const lineMarkStride = 64

// lineIndex maps a chunk's rows to visual lines without the rows: each row's
// line count (≤ MaxLinesPerRow, so uint16) plus the first line of every
// lineMarkStride-th row. It costs about 2 B per row, and nothing for flat
// chunks where every row takes one line (a nil index).
type lineIndex struct {
	counts []uint16
	marks  []int64 // marks[k] = first line of row k*lineMarkStride
}

// newLineIndex indexes per-row line counts, each clamped to
// [1, MaxLinesPerRow]. It returns nil when every row takes one line.
func newLineIndex(counts []int) *lineIndex {
	flat := true

	for _, n := range counts {
		if n != 1 {
			flat = false

			break
		}
	}

	if flat {
		return nil
	}

	x := &lineIndex{
		counts: make([]uint16, len(counts)),
		marks:  make([]int64, (len(counts)+lineMarkStride-1)/lineMarkStride),
	}

	var acc int64

	for i, n := range counts {
		if i%lineMarkStride == 0 {
			x.marks[i/lineMarkStride] = acc
		}

		n = clampLines(n)
		x.counts[i] = uint16(n) //nolint:gosec // clamped to [1, MaxLinesPerRow]
		acc += int64(n)
	}

	return x
}

func clampLines(n int) int { return min(max(n, 1), MaxLinesPerRow) }

// sumLines is the chunk's line total under newLineIndex's clamping.
func sumLines(counts []int) int64 {
	var n int64
	for _, c := range counts {
		n += int64(clampLines(c))
	}

	return n
}

// firstLine returns the first line of row, relative to the chunk.
func (x *lineIndex) firstLine(row int) int64 {
	if x == nil {
		return int64(row)
	}

	k := row / lineMarkStride
	line := x.marks[k]

	for _, n := range x.counts[k*lineMarkStride : row] {
		line += int64(n)
	}

	return line
}

// locate maps a line relative to the chunk to its row, the line within the
// row and the row's line count. rel must be inside the chunk.
func (x *lineIndex) locate(rel int64) (row, sub, lines int) {
	if x == nil {
		return int(rel), 0, 1
	}

	k := sort.Search(len(x.marks), func(i int) bool { return x.marks[i] > rel }) - 1
	line := x.marks[k]

	for r := k * lineMarkStride; r < len(x.counts); r++ {
		n := int64(x.counts[r])
		if rel < line+n {
			return r, int(rel - line), int(n)
		}

		line += n
	}

	// Unreachable for rel inside the chunk; report the last row.
	last := len(x.counts) - 1

	return last, int(x.counts[last]) - 1, int(x.counts[last])
}
