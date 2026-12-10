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
