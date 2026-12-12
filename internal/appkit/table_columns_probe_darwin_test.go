//go:build darwin

package appkit

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// TestSetColumnsProbe times what a wide grid does when a query runs again:
// replace 449 columns while rows are shown, show the new rows, fit the
// widths, each followed by a frame. It prints medians and asserts
// nothing. Run on the target:
//
//	BQUI_COLS_PROBE=1 ./appkit.test -test.run SetColumnsProbe -test.v
func TestSetColumnsProbe(t *testing.T) {
	if os.Getenv("BQUI_COLS_PROBE") == "" {
		t.Skip("set BQUI_COLS_PROBE=1 to time column replacement")
	}

	onMain(t, func() {
		const cols = 449

		tbl := NewTable(wideGridSrc{rows: 300}, TableOptions{AutoFit: true})
		win := NewWindow("cols-probe", MakeRect(0, 0, 1600, 1000))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		objc.Msg(win, "orderFront:", objc.Nil)

		tc := make([]TableColumn, cols)
		for i := range tc {
			id := fmt.Sprintf("c%d", i)
			tc[i] = TableColumn{ID: id, Title: fmt.Sprintf("metric_%d", i), Width: 60}
		}

		settle := func() {
			objc.Msg(win, "layoutIfNeeded")
			objc.Msg(win, "displayIfNeeded")
			objc.Msg(objc.Cls("CATransaction"), "flush")
		}

		times := map[string][]time.Duration{}
		made := map[string][]int{}
		step := func(name string, fn func()) {
			t0 := time.Now()
			m0, a0 := gridCellsMade, cellViewAsks

			objc.WithPool(func() {
				fn()
				settle()
			})

			times[name] = append(times[name], time.Since(t0))
			made[name] = append(made[name], gridCellsMade-m0, cellViewAsks-a0)
		}

		tbl.SetColumns(tc)
		tbl.Reload()
		settle()

		{
			sel := func() uint64 { return objc.Send[uint64](objc.Msg(tbl.View, "selectedRowIndexes"), "count") }
			tbl.SelectRows(2, 4)
			objc.Msg(tbl.View, "reloadData")
			settle()
			a := sel()
			tbl.SelectRows(2, 4)
			softReload(tbl)
			settle()
			fmt.Fprintf(os.Stderr, "colsprobe selection after reloadData %d, after soft reload %d\n", a, sel())
		}

		repeat := 7
		if n, err := strconv.Atoi(os.Getenv("BQUI_COLS_REPEAT")); err == nil && n > 0 {
			repeat = n
		}

		only := os.Getenv("BQUI_COLS_ONLY") // one step only, for sampling

		for range repeat {
			if only != "" {
				switch only {
				case "set":
					step("set columns (rows shown)", func() { tbl.SetColumns(tc) })
				case "reload":
					step("reload rows", tbl.Reload)
				case "soft":
					step("soft reload", func() { softReload(tbl) })
				}

				continue
			}

			step("set columns (rows shown)", func() { tbl.SetColumns(tc) })
			step("reload rows", tbl.Reload)
			step("soft reload", func() { softReload(tbl) })
			step("fit widths", tbl.fitNow)
			step("set columns via 0 rows", func() {
				src := tbl.src
				tbl.src = wideGridSrc{}
				objc.Msg(tbl.View, "noteNumberOfRowsChanged")
				tbl.SetColumns(tc)
				tbl.src = src
				objc.Msg(tbl.View, "noteNumberOfRowsChanged")
			})
		}

		step("set columns (no rows)", func() {
			tbl.src = wideGridSrc{}
			tbl.Reload()
			tbl.SetColumns(tc)
		})

		for _, name := range []string{"set columns (rows shown)", "reload rows", "soft reload", "fit widths", "set columns via 0 rows", "set columns (no rows)"} {
			d := times[name]
			if len(d) == 0 {
				continue
			}

			slices.Sort(d)
			fmt.Fprintf(os.Stderr, "colsprobe %-26s median %8s  min %8s  cells made/asked %v\n", name,
				d[len(d)/2].Round(100*time.Microsecond), d[0].Round(100*time.Microsecond), made[name][:min(8, len(made[name]))])
		}
	})
}

// softReload reloads the rows on screen in place, as scrolling a wide
// grid does, instead of reloadData.
func softReload(t *Table) {
	objc.Msg(t.View, "noteNumberOfRowsChanged")

	rowRect := unionRect(objc.Send[Rect](t.View, "visibleRect"), objc.Send[Rect](t.View, "preparedContentRect"))
	rows := objc.Send[nsRange](t.View, "rowsInRect:", rowRect)
	cols := nsRange{Location: uint64(t.visColStart), Length: uint64(t.visColEnd - t.visColStart)}

	objc.WithPool(func() {
		objc.Msg(t.View, "reloadDataForRowIndexes:columnIndexes:",
			objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", rows),
			objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", cols))
	})
}
