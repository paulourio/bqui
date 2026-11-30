//go:build darwin

package appkit

import (
	"reflect"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// countSrc is a table of rows rows with empty cells.
type countSrc struct{ rows int }

func (s countSrc) NumberOfRows() int           { return s.rows }
func (countSrc) CellText(int, string) CellText { return CellText{} }
func (countSrc) RowSeparator(int) bool         { return false }

// selectRanges selects the given [from, to] row ranges.
func selectRanges(tbl *Table, ranges ...[2]int) {
	set := objc.Msg(objc.Msg(objc.Cls("NSMutableIndexSet"), "alloc"), "init")
	defer objc.Release(set)

	for _, r := range ranges {
		objc.Msg(set, "addIndexesInRange:", nsRange{Location: uint64(r[0]), Length: uint64(r[1] - r[0] + 1)})
	}

	objc.Msg(tbl.View, "selectRowIndexes:byExtendingSelection:", set, false)
}

func newCountTable(t *testing.T, rows int, opts TableOptions) *Table {
	t.Helper()

	tbl := NewTable(countSrc{rows: rows}, opts)
	tbl.SetColumns([]TableColumn{{ID: "a", Width: 80}})
	tbl.Reload()

	return tbl
}

// readAll pages through a selection from a goroutine.
func readAll(s *Selection) []int {
	out := make(chan []int)

	go func() {
		var all []int

		buf := make([]int, 0, 1000)
		for from := 0; ; {
			buf = s.Rows(from, buf)
			if len(buf) == 0 {
				break
			}

			all = append(all, buf...)
			from = buf[len(buf)-1] + 1
		}

		out <- all
	}()

	return <-out
}

// TestSelectionHuge checks copying a 10M-row selection on the main
// thread is cheap (it depends on ranges, not rows) and that a goroutine
// can then page through every index.
func TestSelectionHuge(t *testing.T) {
	const rows = 10_000_000

	var (
		sel     *Selection
		took    time.Duration
		allocs  float64
		counted int
	)

	onMain(t, func() {
		tbl := newCountTable(t, rows, TableOptions{})
		tbl.SelectRows(0, rows-1)

		start := time.Now()
		sel = tbl.Selection()
		took = time.Since(start)

		allocs = testing.AllocsPerRun(5, func() { tbl.Selection().Close() })
	})

	defer sel.Close()

	if took > 5*time.Millisecond || allocs > 50 {
		t.Errorf("Selection of %d rows on the main thread: %v, %.0f allocations; want under 5 ms and no row list", rows, took, allocs)
	}

	if sel.Count() != rows {
		t.Fatalf("count = %d", sel.Count())
	}

	// Page from a goroutine: every index, in order.
	done := make(chan struct{})

	go func() {
		defer close(done)

		buf := make([]int, 0, selectionBatch)
		next := 0

		for from := 0; ; {
			buf = sel.Rows(from, buf)
			if len(buf) == 0 {
				break
			}

			for _, r := range buf {
				if r != next {
					t.Errorf("row %d, want %d", r, next)

					return
				}

				next++
			}

			from = buf[len(buf)-1] + 1
		}

		counted = next
	}()
	<-done

	if counted != rows {
		t.Errorf("paged %d rows, want %d", counted, rows)
	}
}

// TestSelectionRanges checks gaps between ranges come back exactly, and
// Contains.
func TestSelectionRanges(t *testing.T) {
	var sel *Selection

	onMain(t, func() {
		tbl := newCountTable(t, 10_000, TableOptions{})
		selectRanges(tbl, [2]int{2, 4}, [2]int{4000, 4100}, [2]int{9998, 9999})
		sel = tbl.Selection()

		// Reloading or changing the table's selection does not change
		// the copied set.
		tbl.SelectRows(0, 0)
		tbl.Reload()
	})

	defer sel.Close()

	want := []int{2, 3, 4}
	for r := 4000; r <= 4100; r++ {
		want = append(want, r)
	}

	want = append(want, 9998, 9999)

	if got := readAll(sel); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v…, want %v…", got[:min(len(got), 8)], want[:8])
	}

	if sel.Count() != len(want) {
		t.Errorf("count = %d, want %d", sel.Count(), len(want))
	}

	for _, c := range []struct {
		row  int
		want bool
	}{{2, true}, {4, true}, {5, false}, {3999, false}, {4000, true}, {4101, false}, {9999, true}, {-1, false}} {
		if got := sel.Contains(c.row); got != c.want {
			t.Errorf("Contains(%d) = %v", c.row, got)
		}
	}

	// From a goroutine too, and with a buffer without capacity.
	ch := make(chan []int)

	go func() { ch <- sel.Rows(4099, nil) }()

	if got := <-ch; !reflect.DeepEqual(got, []int{4099, 4100, 9998, 9999}) {
		t.Errorf("Rows(4099) = %v", got)
	}

	sel.Close()
	sel.Close() // idempotent

	if got := sel.Rows(0, nil); len(got) != 0 || sel.Contains(2) {
		t.Errorf("after Close: rows %v, contains %v", got, sel.Contains(2))
	}
}

// TestTableCopyAction checks ⌘C (copy:) calls CopyAction when it is set,
// and Copy otherwise (control).
func TestTableCopyAction(t *testing.T) {
	onMain(t, func() {
		var action, copied int

		tbl := newCountTable(t, 10, TableOptions{
			Copy:       func([]int) string { copied++; return "x" },
			CopyAction: func() { action++ },
		})
		tbl.SelectRows(1, 2)
		objc.Msg(tbl.View, "copy:", objc.Nil)

		if action != 1 || copied != 0 {
			t.Errorf("with CopyAction: action %d, copy %d", action, copied)
		}

		plain := newCountTable(t, 10, TableOptions{Copy: func([]int) string { copied++; return "" }})
		plain.SelectRows(1, 2)
		objc.Msg(plain.View, "copy:", objc.Nil)

		if copied != 1 {
			t.Errorf("without CopyAction: copy %d", copied)
		}
	})
}
