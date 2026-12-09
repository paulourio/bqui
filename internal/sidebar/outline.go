package sidebar

// Outline gives the tree shape of display-ordered rows as Build returns them.
// roots lists the indices of the depth-0 rows in order; children[i] lists the
// indices of row i's direct children in order. Rows that are not shown at a
// depth their parent has not reached are attached to the nearest shallower row.
func Outline[K comparable](rows []Row[K]) (roots []int, children [][]int) {
	children = make([][]int, len(rows))

	var stack []int // open ancestors: stack[d] is the last row at depth d

	for i, r := range rows {
		if r.Depth < 0 {
			r.Depth = 0
		}

		if r.Depth > len(stack) {
			r.Depth = len(stack)
		}

		stack = stack[:r.Depth]
		if r.Depth == 0 {
			roots = append(roots, i)
		} else {
			parent := stack[r.Depth-1]
			children[parent] = append(children[parent], i)
		}

		stack = append(stack, i)
	}

	return roots, children
}
