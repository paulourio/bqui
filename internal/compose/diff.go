package compose

import (
	"slices"
	"strings"
)

// MaxDiffDistance caps the edit distance the line diff searches. Past it
// the differing middle becomes one hunk: still a correct diff, only
// coarser, so a pathological pair of texts costs bounded time and memory
// (the search keeps O(MaxDiffDistance²) integers).
const MaxDiffDistance = 1000

// hunk replaces base lines [A0, A1) with other lines [B0, B1).
type hunk struct{ A0, A1, B0, B1 int }

// splitLines splits text into lines that keep their "\n"; the last line
// has none when the text does not end with one. "" has no lines.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}

	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	return lines
}

// diffLines returns the hunks turning a into b, in order. The common
// prefix and suffix are trimmed by comparing lines first, so only the
// differing middle is interned: an edit in a large query hashes a few
// lines, not all of them.
func diffLines(a, b []string) []hunk {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}

	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}

	a, b = a[pre:len(a)-suf], b[pre:len(b)-suf]

	ids := map[string]int{}
	intern := func(ls []string) []int {
		out := make([]int, len(ls))
		for i, l := range ls {
			id, ok := ids[l]
			if !ok {
				id = len(ids)
				ids[l] = id
			}

			out[i] = id
		}

		return out
	}

	mid := myers(intern(a), intern(b))
	for i := range mid {
		mid[i].A0 += pre
		mid[i].A1 += pre
		mid[i].B0 += pre
		mid[i].B1 += pre
	}

	return mid
}

// myers is Myers' O(ND) diff. Past MaxDiffDistance it returns one hunk.
func myers(x, y []int) []hunk {
	n, m := len(x), len(y)

	switch {
	case n == 0 && m == 0:
		return nil
	case n == 0 || m == 0:
		return []hunk{{0, n, 0, m}}
	}

	maxD := min(n+m, MaxDiffDistance)
	off := maxD + 1
	v := make([]int, 2*maxD+3)

	var trace [][]int

	for d := 0; d <= maxD; d++ {
		trace = append(trace, append([]int(nil), v[off-d-1:off+d+2]...))

		for k := -d; k <= d; k += 2 {
			var i int
			if k == -d || k != d && v[off+k-1] < v[off+k+1] {
				i = v[off+k+1]
			} else {
				i = v[off+k-1] + 1
			}

			j := i - k
			for i < n && j < m && x[i] == y[j] {
				i++
				j++
			}

			v[off+k] = i

			if i >= n && j >= m {
				return backtrack(trace, n, m, d)
			}
		}
	}

	return []hunk{{0, n, 0, m}}
}

// move is one non-diagonal step of the edit path, starting at x index i
// and y index j: a deletion of x[i] or an insertion of y[j].
type move struct {
	i, j int
	del  bool
}

// backtrack walks the saved frontiers from (n, m) back to (0, 0) and
// groups the moves into hunks. trace[d] is the frontier before round d,
// indexed by k+d+1.
func backtrack(trace [][]int, n, m, d int) []hunk {
	moves := make([]move, 0, d)

	i, j := n, m
	for ; d > 0; d-- {
		vd := trace[d]
		at := func(k int) int { return vd[k+d+1] }
		k := i - j

		prevK := k - 1
		if k == -d || k != d && at(k-1) < at(k+1) {
			prevK = k + 1
		}

		pi := at(prevK)
		pj := pi - prevK

		moves = append(moves, move{pi, pj, prevK == k-1})
		i, j = pi, pj
	}

	slices.Reverse(moves)

	var out []hunk

	for _, mv := range moves {
		h := hunk{mv.i, mv.i, mv.j, mv.j + 1}
		if mv.del {
			h = hunk{mv.i, mv.i + 1, mv.j, mv.j}
		}

		if len(out) > 0 {
			if last := &out[len(out)-1]; last.A1 == h.A0 && last.B1 == h.B0 {
				last.A1, last.B1 = h.A1, h.B1

				continue
			}
		}

		out = append(out, h)
	}

	return out
}
