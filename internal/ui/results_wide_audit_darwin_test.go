//go:build darwin

package ui

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestResultsWideAudit times the results grid's everyday operations on a
// Storage result of 120 columns and of 449, and prints each one's median
// and how much slower the wide grid is. With 3.7 times the columns, an
// operation more than about 4 times slower grows faster than the width.
// It asserts nothing. Run on the target:
//
//	BQUI_WIDE_AUDIT=1 ./internal_ui.test -test.run ResultsWideAudit -test.v
func TestResultsWideAudit(t *testing.T) {
	if os.Getenv("BQUI_WIDE_AUDIT") == "" {
		t.Skip("set BQUI_WIDE_AUDIT=1 to time wide-grid operations")
	}

	const (
		rows    = 1_200_000
		repeats = 3
	)

	types := []string{"FLOAT", "FLOAT", "INTEGER", "FLOAT", "INTEGER"}
	widths := []int{118, 447}
	results := map[int]map[string]time.Duration{}

	var order []string

	for _, cols := range widths {
		shape := scrollProbeShape{name: "audit-" + strconv.Itoa(cols+2), cols: cols, nullRate: 0.6, storage: true, rows: rows, types: types}

		t0 := time.Now()
		run := scrollProbeStorageRun(t, shape, rows)
		ingest := time.Since(t0)

		var (
			p   *ResultsPane
			win objc.ID
		)

		times := map[string][]time.Duration{}
		add := func(name string, d time.Duration) {
			if _, ok := times[name]; !ok && cols == widths[0] {
				order = append(order, name)
			}

			times[name] = append(times[name], d)
		}

		settle := func() {
			objc.Msg(win, "layoutIfNeeded")
			objc.Msg(win, "displayIfNeeded")
			objc.Msg(objc.Cls("CATransaction"), "flush")
		}

		// timed runs fn and a frame on the main thread.
		timed := func(name string, fn func()) {
			onMain(t, func() {
				t0 := time.Now()

				fn()
				settle()
				add(name, time.Since(t0))
			})
		}

		add("first window (ingest)", ingest)

		onMain(t, func() {
			t0 := time.Now()
			p, win = styledPane(run, app.NewColumnStyles(nil, nil, nil))
			objc.Msg(win, "setFrame:display:", appkit.MakeRect(0, 0, 1400, 900), true)
			objc.Msg(win, "orderFront:", objc.Nil)
			settle()
			add("show result", time.Since(t0))
		})

		for range 3 {
			timed("idle frame", func() {})
		}

		ids := p.Table.ColumnIDs()
		mid := ids[len(ids)/2]

		for range repeats {
			timed("auto-fit columns", p.AutoFit)
			timed("select all rows", func() { objc.Msg(p.Table.View, "selectAll:", objc.Nil) })
			timed("click one row", func() { p.Table.SelectRows(5, 5) })
			timed("select cell range", func() { p.Table.SelectCells(2, ids[2], 30, ids[12]) })
			timed("copy 100 rows", func() {
				lines := make([]int, 100)
				for i := range lines {
					lines[i] = i
				}

				_, _, _ = p.CopyText("Copy Rows", 0, lines)
			})
			timed("jump to last column", func() { p.Table.ScrollToColumn(ids[len(ids)-1]) })
			timed("jump to first column", func() { p.Table.ScrollToColumn(ids[0]) })
			timed("resize a column", func() { p.Table.SetColumnWidth(ids[3], p.Table.ColumnWidth(ids[3])+40) })
			timed("move a column", func() { objc.Msg(p.Table.View, "moveColumn:toColumn:", int64(2), int64(6)) })
			timed("font size 14", func() { p.SetFontSize(14) })
			timed("font size 12", func() { p.SetFontSize(12) })
			timed("header menu", func() { _ = p.HeaderMenuTitles(5) })
			timed("window narrower", func() {
				objc.Msg(win, "setFrame:display:", appkit.MakeRect(0, 0, 1100, 900), true)
			})
			timed("window wider", func() {
				objc.Msg(win, "setFrame:display:", appkit.MakeRect(0, 0, 1400, 900), true)
			})
			timed("redraw cells", p.Table.Redraw)
			timed("copy as image", func() {
				size, draw := p.Table.VisibleImage()
				if img := appkit.RenderImage(size, 2, draw); img != objc.Nil {
					objc.Release(img)
				}
			})
			timed("zebra off", func() { appkit.SetZebraRows(false) })
			timed("zebra on", func() { appkit.SetZebraRows(true) })
			timed("scroll to row 5000", func() { objc.Msg(p.Table.View, "scrollRowToVisible:", int64(5000)) })
			timed("scroll to top", p.Table.ScrollToTop)
			timed("scroll to middle column", func() { p.Table.ScrollToColumn(mid) })
			timed("scroll to first column", func() { p.Table.ScrollToColumn(ids[0]) })
		}

		onMain(t, func() { objc.Msg(win, "close") })

		med := map[string]time.Duration{}
		for k, v := range times {
			slices.Sort(v)
			med[k] = v[len(v)/2]
		}

		results[cols] = med
	}

	fmt.Fprintf(os.Stderr, "wideaudit %-24s %12s %12s %7s\n", "operation", "120 cols", "449 cols", "ratio")

	for _, name := range order {
		a, b := results[widths[0]][name], results[widths[1]][name]
		fmt.Fprintf(os.Stderr, "wideaudit %-24s %12s %12s %7.1f\n", name, a.Round(100*time.Microsecond), b.Round(100*time.Microsecond),
			float64(b)/float64(max(a, time.Microsecond)))
	}
}
