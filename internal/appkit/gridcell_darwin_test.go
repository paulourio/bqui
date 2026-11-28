//go:build darwin

package appkit

import (
	"runtime"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// gridAllocBudget is the most Go heap allocations a grid cell may cost while
// scrolling (row gutter, plain, number and null cells mixed). It keeps
// the bridge work per cell from creeping back up.
const gridAllocBudget = 109.0

const (
	allocCols     = 8
	allocRows     = 100_000
	allocDistinct = 1000
)

// countingSrc serves precomputed cells, so CellText itself allocates nothing,
// and counts the calls to measure allocations per cell.
type countingSrc struct {
	ids   []string
	cells map[string][]CellText
	calls int
}

func newCountingSrc() *countingSrc {
	s := &countingSrc{cells: make(map[string][]CellText, allocCols)}
	color := objc.Retain(RGB(0.1, 0.5, 0.8, 1.0))

	for c := range allocCols {
		id := "c" + strconv.Itoa(c)
		s.ids = append(s.ids, id)
		vals := make([]CellText, allocDistinct)

		for i := range vals {
			n := strconv.Itoa(i * 7919)

			switch c {
			case 0:
				vals[i] = CellText{Text: strconv.Itoa(i + 1), Secondary: true, Right: true}
			case 4:
				vals[i] = CellText{Text: n, Right: true, Color: color}
			case 5:
				vals[i] = CellText{Text: "null", Secondary: true, Italic: true}
			case 6:
				vals[i] = CellText{Text: "mono-" + n, Mono: true}
			default:
				vals[i] = CellText{Text: "value " + n + " in column " + id}
			}
		}

		s.cells[id] = vals
	}

	return s
}

func (*countingSrc) NumberOfRows() int { return allocRows }

func (s *countingSrc) CellText(row int, column string) CellText {
	s.calls++

	return s.cells[column][row%allocDistinct]
}

func (*countingSrc) RowSeparator(row int) bool { return row%3 == 2 }

// TestGridCellAllocs measures Go allocations per grid cell over far scroll
// jumps, where every visible cell is prepared again.
func TestGridCellAllocs(t *testing.T) {
	onMain(t, func() {
		src := newCountingSrc()
		tbl := NewTable(src, TableOptions{})
		win := NewWindow("grid-allocs", MakeRect(0, 0, 900, 500))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

		cols := make([]TableColumn, 0, allocCols)
		for _, id := range src.ids {
			cols = append(cols, TableColumn{ID: id, Title: id, Width: 100})
		}

		tbl.SetColumns(cols)
		tbl.Reload()
		objc.Msg(win, "orderFront:", objc.Nil)

		jump := func(row int) {
			objc.Msg(tbl.View, "scrollRowToVisible:", int64(row))
			objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
			objc.Msg(win, "displayIfNeeded")
		}

		// Warm up: fill the reuse queue and every lazy cache.
		for i := range 10 {
			jump((i + 1) * 4999)
		}

		var before, after runtime.MemStats

		calls0 := src.calls

		runtime.ReadMemStats(&before)

		for i := range 40 {
			jump((i*37_123 + 11_000) % allocRows)
		}

		runtime.ReadMemStats(&after)

		cells := src.calls - calls0
		if cells == 0 {
			// Errorf, not Fatal: Goexit on the main thread hangs the suite.
			t.Error("scroll jumps prepared no cells")

			return
		}

		perCell := float64(after.Mallocs-before.Mallocs) / float64(cells)
		t.Logf("grid cells=%d mallocs=%d allocs/cell=%.1f", cells, after.Mallocs-before.Mallocs, perCell)

		if perCell > gridAllocBudget {
			t.Errorf("allocs per grid cell = %.1f, budget %.1f", perCell, gridAllocBudget)
		}
	})
}
