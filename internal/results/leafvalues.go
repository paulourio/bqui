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
	w := leafWalk{yield: yield}
	w.walk(fields, row, c.Path, 0)

	return !w.cut
}

type leafWalk struct {
	yield func(v any) bool
	cut   bool // the MaxLinesPerRow cap was reached
}

func (w *leafWalk) emit(v any, line int) bool {
	if line >= MaxLinesPerRow {
		w.cut = true

		return false
	}

	return w.yield(v)
}

// walk follows path from a STRUCT value (or the row) whose fields are
// fs; it returns false once the walk must stop.
func (w *leafWalk) walk(fs []Field, cur []any, path []int, line int) bool {
	if line >= MaxLinesPerRow {
		w.cut = true

		return false
	}

	i := path[0]
	if i < 0 || i >= len(fs) || i >= len(cur) {
		return true
	}

	f, v := fs[i], cur[i]

	if !f.Repeated {
		return w.value(f, v, path[1:], line)
	}

	elems, ok := v.([]any)
	if !ok {
		return true // a NULL array shows no cell, as an empty one
	}

	curLine := line
	for _, e := range elems {
		if curLine >= MaxLinesPerRow {
			w.cut = true

			return false
		}

		if !w.value(f, e, path[1:], curLine) {
			return false
		}

		if len(path) > 1 {
			curLine += elemLinesCapped(f, e, MaxLinesPerRow-curLine)
		} else {
			curLine++
		}
	}

	return true
}

// value handles one value of field f: the leaf itself, or a STRUCT to
// descend into along rest.
func (w *leafWalk) value(f Field, v any, rest []int, line int) bool {
	if len(rest) == 0 {
		return w.emit(v, line)
	}

	if v == nil {
		return w.emit(nil, line) // a NULL STRUCT: one NULL cell
	}

	sub, ok := v.([]any)
	if !ok {
		return true
	}

	return w.walk(f.Fields, sub, rest, line)
}

func fieldLinesCapped(f Field, v any, limit int) int {
	if limit <= 0 {
		return 0
	}

	if !f.Repeated {
		return elemLinesCapped(f, v, limit)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		return 1
	}

	if !IsStructType(f.Type) || len(f.Fields) == 0 {
		return min(len(items), limit)
	}

	n := 0
	for _, it := range items {
		n += elemLinesCapped(f, it, limit-n)
		if n >= limit {
			return limit
		}
	}

	return n
}

func elemLinesCapped(f Field, v any, limit int) int {
	if limit <= 0 {
		return 0
	}

	if !IsStructType(f.Type) || len(f.Fields) == 0 || v == nil {
		return 1
	}

	s, _ := v.([]any)
	n := 1

	for i, c := range f.Fields {
		var cv any
		if i < len(s) {
			cv = s[i]
		}

		n = max(n, fieldLinesCapped(c, cv, limit))
		if n >= limit {
			return limit
		}
	}

	return n
}
