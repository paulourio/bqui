package results

import (
	"reflect"
	"testing"
)

func leafFields() []Field {
	return []Field{
		{Name: "id", Type: TypeInt64},
		{Name: "items", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "sku", Type: TypeString},
			{Name: "qty", Type: TypeInt64},
			{Name: "tags", Type: TypeString, Repeated: true},
		}},
		{Name: "s", Type: TypeStruct, Fields: []Field{{Name: "a", Type: TypeInt64}}},
		{Name: "nums", Type: TypeInt64, Repeated: true},
	}
}

func leafRows() [][]any {
	item := func(sku string, qty any, tags ...any) []any {
		if tags == nil {
			tags = []any{}
		}

		return []any{sku, qty, tags}
	}

	return [][]any{
		{int64(1), []any{item("a", int64(2), "x", "y"), item("b", nil)}, []any{int64(5)}, []any{int64(1), int64(2), int64(3)}},
		{int64(2), []any{}, nil, []any{}},                                        // empty arrays, a NULL STRUCT
		{nil, []any{nil, item("c", int64(7), "z")}, []any{nil}, []any{int64(9)}}, // a NULL element
		{int64(4), []any{item("d", int64(1))}, []any{int64(6)}, nil},             // a NULL array
	}
}

// gridValues lists, per row, the values of column col's non-blank cells
// in line order: what the grid shows.
func gridValues(t *testing.T, g *Grid, col int) map[int64][]any {
	t.Helper()

	out := map[int64][]any{}
	_, lines, _ := g.Size()

	var cells []Cell

	for line := range lines {
		var (
			pos Pos
			err error
		)

		cells, pos, err = g.LineCells(line, cells)
		if err != nil {
			t.Fatal(err)
		}

		switch c := cells[col]; c.Kind {
		case Value:
			out[pos.Row] = append(out[pos.Row], c.V)
		case Null:
			out[pos.Row] = append(out[pos.Row], nil)
		case Blank, Empty:
		}
	}

	return out
}

// TestLeafValuesMatchGridCells: for every leaf column, the values equal
// the column's non-blank grid cells in order, through repeated fields,
// empty arrays, NULL STRUCTs, NULL elements and NULL arrays.
func TestLeafValuesMatchGridCells(t *testing.T) {
	fields, rows := leafFields(), leafRows()
	m := &MemoryStore{}
	g := NewGrid(fields, m)
	AppendRows(g, m, rows)

	for ci, c := range g.Columns() {
		want := gridValues(t, g, ci)

		for ri, row := range rows {
			var got []any

			if !LeafValues(fields, row, c, func(v any) bool { got = append(got, v); return true }) {
				t.Errorf("%s row %d: cut", c.Name, ri)
			}

			if !reflect.DeepEqual(got, want[int64(ri)]) {
				t.Errorf("%s row %d: got %v, want the grid's %v", c.Name, ri, got, want[int64(ri)])
			}
		}
	}
}

func TestLeafValuesCap(t *testing.T) {
	fields := []Field{{Name: "n", Type: TypeInt64, Repeated: true}}
	c := Leaves(fields)[0]

	for _, n := range []int{MaxLinesPerRow, MaxLinesPerRow + 1} {
		elems := make([]any, n)
		for i := range elems {
			elems[i] = int64(i)
		}

		count := 0
		complete := LeafValues(fields, []any{elems}, c, func(any) bool { count++; return true })

		if want := n == MaxLinesPerRow; complete != want || count != MaxLinesPerRow {
			t.Errorf("%d values: complete %v, yielded %d", n, complete, count)
		}
	}

	// Stopping early is not a cut.
	count := 0
	if !LeafValues(fields, []any{[]any{int64(1), int64(2)}}, c, func(any) bool { count++; return false }) || count != 1 {
		t.Errorf("stop: count %d", count)
	}

	// A path the row does not have yields nothing.
	if !LeafValues(fields, []any{}, c, func(any) bool { t.Error("yielded"); return true }) {
		t.Error("short row cut")
	}
}

// TestLeafValuesStopAtMaxLinesPerRow: LeafValues yields the cells the grid
// shows for a row cut at MaxLinesPerRow, and reports itself incomplete.
func TestLeafValuesStopAtMaxLinesPerRow(t *testing.T) {
	fields := []Field{
		{Name: "items", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "pad", Type: TypeInt64, Repeated: true},
			{Name: "sku", Type: TypeString},
		}},
	}
	pad := make([]any, MaxLinesPerRow-1)
	for i := range pad {
		pad[i] = int64(i)
	}
	row := []any{[]any{
		[]any{pad, "sku0"},
		[]any{[]any{int64(1)}, "sku1"},
		[]any{[]any{int64(2)}, "sku2"}, // starts at line 10,000 == MaxLinesPerRow, never shown in grid
	}}

	m := &MemoryStore{}
	g := NewGrid(fields, m)
	AppendRows(g, m, [][]any{row})
	g.Finish(nil)

	want := gridValues(t, g, 1)[0]
	var got []any
	complete := LeafValues(fields, row, g.Columns()[1], func(v any) bool {
		got = append(got, v)
		return true
	})

	if complete {
		t.Fatalf("LeafValues(items.sku) reported complete=true across MaxLinesPerRow truncation")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LeafValues(items.sku) = %v, want grid's displayed cells %v", got, want)
	}
}
