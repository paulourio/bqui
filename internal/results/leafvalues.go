package results

// LeafValues yields the values of leaf column c in a top-level row (from
// Row or ScanRows), in display order, walking every element of the
// repeated fields on c's path: the values the column's grid cells show,
// one per value or NULL cell. An empty or NULL array yields nothing; a
// NULL STRUCT yields one nil, as the grid shows one NULL cell.
// fields is the grid's schema (Grid.Fields).
//
// It yields at most MaxLinesPerRow values, the most lines a row shows,
// and returns false when it stopped there; it also stops, returning
// true, when yield returns false. A path the row does not have yields
// nothing.
func LeafValues(fields []Field, row []any, c Column, yield func(v any) bool) (complete bool) {
	w := leafWalk{yield: yield, left: MaxLinesPerRow}
	w.walk(fields, row, c.Path)

	return !w.cut
}

type leafWalk struct {
	yield func(v any) bool
	left  int  // values still allowed
	cut   bool // the MaxLinesPerRow cap was reached
}

func (w *leafWalk) emit(v any) bool {
	if w.left == 0 {
		w.cut = true

		return false
	}

	w.left--

	return w.yield(v)
}

// walk follows path from a STRUCT value (or the row) whose fields are
// fs; it returns false once the walk must stop.
func (w *leafWalk) walk(fs []Field, cur []any, path []int) bool {
	i := path[0]
	if i < 0 || i >= len(fs) || i >= len(cur) {
		return true
	}

	f, v := fs[i], cur[i]

	if !f.Repeated {
		return w.value(f, v, path[1:])
	}

	elems, ok := v.([]any)
	if !ok {
		return true // a NULL array shows no cell, as an empty one
	}

	for _, e := range elems {
		if !w.value(f, e, path[1:]) {
			return false
		}
	}

	return true
}

// value handles one value of field f: the leaf itself, or a STRUCT to
// descend into along rest.
func (w *leafWalk) value(f Field, v any, rest []int) bool {
	if len(rest) == 0 {
		return w.emit(v)
	}

	if v == nil {
		return w.emit(nil) // a NULL STRUCT: one NULL cell
	}

	sub, ok := v.([]any)
	if !ok {
		return true
	}

	return w.walk(f.Fields, sub, rest)
}
