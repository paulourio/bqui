//go:build darwin

package ui

import (
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// memGrid builds a REST-style grid of n rows: id, a repeated tag list (so
// some rows take several lines) and a name.
func memGrid(t *testing.T, n int, name string) *results.Grid {
	t.Helper()

	fields := []results.Field{
		{Name: "id", Type: results.TypeInt64},
		{Name: "tags", Type: results.TypeString, Repeated: true},
		{Name: "name", Type: results.TypeString},
	}

	rows := make([][]any, n)
	for i := range rows {
		tags := []any{}
		for k := range i % 3 {
			tags = append(tags, "t"+strconv.Itoa(k))
		}

		rows[i] = []any{int64(i), tags, name + strconv.Itoa(i)}
	}

	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)
	results.AppendRows(g, m, rows)

	return g
}

// wantText is what the grid shows at (line, col), read through Grid.Cell.
func wantText(g *results.Grid, cols []results.Column, line int64, col int) string {
	cell, _, err := g.Cell(line, col)
	if err != nil {
		return ""
	}

	switch cell.Kind {
	case results.Value:
		return results.FormatCell(cols[col].Type, cell.V)
	case results.Null:
		return "null"
	case results.Empty:
		return emptyArrayText
	case results.Blank:
	}

	return ""
}

// TestGridSourceLineMemo: the per-line cell memo must return what Grid.Cell
// returns for every access order, and must not leak cells across grids.
func TestGridSourceLineMemo(t *testing.T) {
	g1, g2 := memGrid(t, 50, "first"), memGrid(t, 50, "second")

	onMain(t, func() {
		p := newResultsPane(objc.Main)
		src := &gridSource{p: p}

		use := func(g *results.Grid) {
			p.grid, p.cols = g, g.Columns()
			_, p.lines, _ = g.Size()
		}

		check := func(label string, g *results.Grid, line int64, col int) {
			got := src.CellText(int(line), colPrefix+strconv.Itoa(col)).Text
			if want := wantText(g, g.Columns(), line, col); got != want {
				t.Errorf("%s: line %d col %d = %q, want %q", label, line, col, got, want)
			}
		}

		use(g1)

		_, lines, _ := g1.Size()

		// Row-major (how NSTableView asks), then column-major.
		for line := range lines {
			for col := range len(p.cols) {
				check("row-major", g1, line, col)
			}
		}

		for col := range len(p.cols) {
			for line := range lines {
				check("column-major", g1, line, col)
			}
		}

		// Same line, new grid: the memo must not serve g1's cells. Line 0 is
		// a row's first line, where the names differ ("first0", "second0").
		check("before swap", g1, 0, 2)
		use(g2)
		check("after swap", g2, 0, 2)

		if got := src.CellText(0, colPrefix+"2").Text; got != "second0" {
			t.Errorf("after swap: line 0 name = %q, want second0", got)
		}
	})
}

// TestGridSourceMultiLine: only a grid with a repeated column is drawn
// with record rows. A flat grid draws as a plain table, which is the same
// only if its records band by line parity and rule nothing, in the
// grid's order and sorted.
func TestGridSourceMultiLine(t *testing.T) {
	flatFields := []results.Field{{Name: "id", Type: results.TypeInt64}, {Name: "name", Type: results.TypeString}}
	rows := make([][]any, 9)

	for i := range rows {
		rows[i] = []any{int64(i), "n" + strconv.Itoa(i)}
	}

	m := &results.MemoryStore{}
	flat := results.NewGrid(flatFields, m)
	results.AppendRows(flat, m, rows)
	flat.Finish(nil) // a local sort needs every row

	nested := memGrid(t, 9, "nested")

	onMain(t, func() {
		p := newResultsPane(objc.Main)
		src := &gridSource{p: p}

		use := func(g *results.Grid) {
			p.grid, p.cols = g, g.Columns()
			_, p.lines, _ = g.Size()
		}

		use(nested)

		if !src.MultiLine() {
			t.Error("a grid with a repeated column: MultiLine = false")
		}

		use(flat)

		if src.MultiLine() {
			t.Error("a flat grid: MultiLine = true")
		}

		checkFlat := func(order string) {
			for row := range int(p.lines) {
				if b := src.RecordBand(row); b != row&1 {
					t.Errorf("%s: flat row %d: band %d, want the line parity %d", order, row, b, row&1)
				}

				for c := range len(p.cols) {
					if src.CellRule(row, colPrefix+strconv.Itoa(c)) {
						t.Errorf("%s: flat row %d column %d is ruled", order, row, c)
					}
				}
			}
		}

		checkFlat("grid order")

		v, err := results.SortView(t.Context(), flat, p.cols[0], true, results.DefaultSortLimits)
		if err != nil {
			t.Error(err) // not Fatal: Goexit on the main thread hangs the suite

			return
		}

		p.sort.view = v
		defer func() { p.sort.view = nil }()

		checkFlat("sorted")
	})
}
