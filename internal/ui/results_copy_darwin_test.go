//go:build darwin

package ui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// TestResultsMenuOrder checks the grid's context menu puts the copies used
// most first (the cell's value, its formatted value, the rows), the other
// copies in a Copy submenu, then the view and export items, with one
// separator between non-empty groups and none at either end.
func TestResultsMenuOrder(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	titles := func(items []appkit.MenuItem) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.Title
		}

		return out
	}

	onMain(t, func() {
		s := buttonShell(t)
		p := s.Results
		p.OpenWindow = func() {}
		p.ExportMenu = func() appkit.MenuItem {
			return appkit.MenuItem{Title: "Export Results", Submenu: &appkit.Menu{Items: []appkit.MenuItem{{Title: "CSV…", Run: func() {}}}}}
		}
		p.OpenInExcel = func(bool) {}
		p.Show(r)

		col := func(name string) (int, string) {
			i := slices.IndexFunc(p.cols, func(c results.Column) bool { return c.Name == name })

			return i, colPrefix + strconv.Itoa(i)
		}

		total, totalID := col("total")
		p.setStyle(total, colstyle.Style{Format: colstyle.Format{Kind: colstyle.FormatCurrency}})

		items := p.MenuItems(0, totalID)
		want := []string{
			"Copy Cell Value", copyFormattedTitle, "Copy Rows", copySubmenuTitle, "",
			"Auto-fit Column Widths", openWindowTitle, "",
			"Export Results", openInExcelTitle, openInExcelFormattedTitle,
		}

		if got := titles(items); !slices.Equal(got, want) {
			t.Errorf("menu on a formatted value\n got %q\nwant %q", got, want)
		}

		sub, ok := appkit.FindMenuItem(items, copySubmenuTitle)
		wantSub := []string{"Row as JSON", "Row as Indented JSON", "Rows as NDJSON", "", "All", "All as NDJSON", "", copyTableImageTitle}

		if !ok || sub.Submenu == nil || !slices.Equal(titles(sub.Submenu.Items), wantSub) {
			t.Errorf("Copy submenu %+v, want %q", sub.Submenu, wantSub)
		}

		for _, path := range []string{CopyRowJSONPath, CopyRowIndentedPath, CopyRowsNDJSONPath, CopyAllPath, CopyAllNDJSONPath, CopyTableImagePath} {
			if it, ok := appkit.FindMenuItem(items, path); !ok || it.Run == nil {
				t.Errorf("%q not in the menu", path)
			}
		}

		if _, ok := appkit.FindMenuItem(items, "Copy Row as JSON"); ok {
			t.Error("the flat Copy Row as JSON is still at the top level")
		}

		// Row 3 (line 2) has a NULL customer.tier: no cell copies.
		_, tierID := col("customer.tier")
		if got := titles(p.MenuItems(2, tierID)); len(got) == 0 || got[0] != "Copy Rows" {
			t.Errorf("menu on a NULL cell starts %q, want Copy Rows", got)
		}

		preview := newResultsPane(objc.Main) // no window, export or Excel hooks
		keepView(preview.View)
		preview.Show(r)

		if got, want := titles(preview.MenuItems(0, "")), []string{"Copy Rows", copySubmenuTitle, "", "Auto-fit Column Widths"}; !slices.Equal(got, want) {
			t.Errorf("preview menu %q, want %q", got, want)
		}
	})
}

// gridPane shows g in a results pane without a run (main thread); its
// messages go to notes.
func gridPane(g *results.Grid, notes *[]string) *ResultsPane {
	p := newResultsPane(objc.Main)
	keepView(p.View)

	p.grid, p.cols = g, g.Columns()
	_, p.lines, _ = g.Size()
	p.Table.SetColumns(p.columns())
	p.Table.Reload()
	p.Notify = func(m string) { *notes = append(*notes, m) }

	return p
}

// tsvOf is what a TSV copy of lines 0..n-1 of g holds under lim.
func tsvOf(g *results.Grid, n int64, lim results.CopyLimits) app.CopyResult {
	return app.BuildCopy(context.Background(), app.CopyRequest{Kind: app.CopyTSV, Grid: g, Lines: gridLines(n), Limits: lim})
}

// TestResultsCopyOffMain checks ⌘C over 200k rows returns at once and
// the pasteboard then holds the first 100,000 lines, with the message.
func TestResultsCopyOffMain(t *testing.T) {
	g := memGrid(t, 200_000, "n")
	_, lines, _ := g.Size()
	want := tsvOf(g, lines, results.CopyLimits{})

	if strings.Count(want.Text, "\n") != app.MaxCopyLines+1 {
		t.Fatalf("expected copy has %d lines", strings.Count(want.Text, "\n"))
	}

	var (
		notes []string
		errs  []string
		p     *ResultsPane
		took  time.Duration
	)

	clearPasteboard(t)
	onMain(t, func() {
		p = gridPane(g, &notes)
		p.NotifyError = func(m string) { errs = append(errs, m) }
		p.Table.SelectRows(0, int(lines)-1)

		start := time.Now()
		objc.Msg(p.Table.View, "copy:", objc.Nil)
		took = time.Since(start)
	})

	if took > 50*time.Millisecond {
		t.Errorf("⌘C over %d lines took %v on the main thread, want under 50 ms", lines, took)
	}

	waitMain(t, "the copy", func() bool { return !copyBusy() })
	onMain(t, func() {
		if got := appkit.PasteboardString(); got != want.Text {
			t.Errorf("pasted %d bytes, want %d", len(got), len(want.Text))
		}

		if len(notes) == 0 || notes[len(notes)-1] != want.Msg || !strings.Contains(want.Msg, "100,000 lines") || len(errs) != 0 {
			t.Errorf("notes %q, errs %q, want %q", notes, errs, want.Msg)
		}
	})
}

// TestResultsCopyCap checks a lowered byte limit cuts ⌘C at a whole
// line, with the message, and the control at the limit copies all.
func TestResultsCopyCap(t *testing.T) {
	t.Cleanup(func() { SetCopyLimits(results.CopyLimits{}) })

	g := memGrid(t, 50, "n")
	three, four := tsvOf(g, 3, results.CopyLimits{}).Text, tsvOf(g, 4, results.CopyLimits{}).Text

	for _, c := range []struct {
		limit int
		want  string
		cut   bool
	}{{len(four) - 1, three, true}, {len(four), four, false}} {
		var notes []string

		SetCopyLimits(results.CopyLimits{Bytes: c.limit})
		clearPasteboard(t)
		onMain(t, func() {
			p := gridPane(g, &notes)
			p.Table.SelectRows(0, 3)
			objc.Msg(p.Table.View, "copy:", objc.Nil)
		})
		waitMain(t, "the copy", func() bool { return !copyBusy() })
		onMain(t, func() {
			got := appkit.PasteboardString()
			cut := len(notes) == 1 && strings.Contains(notes[0], "Copied the first 3 lines") && strings.Contains(notes[0], "Export")

			if got != c.want || cut != c.cut || !c.cut && len(notes) != 0 {
				t.Errorf("limit %d: pasted %q, notes %q", c.limit, got, notes)
			}
		})
	}
}

// TestCopyCellLazy checks the menu over a 64 MiB BYTES cell is built
// without encoding it, its copy is refused with the size, and a short
// cell copies exactly FormatValue (control).
func TestCopyCellLazy(t *testing.T) {
	fields := []results.Field{{Name: "b", Type: results.TypeBytes}, {Name: "s", Type: results.TypeString}}

	var m results.MemoryStore

	g := results.NewGrid(fields, &m)
	results.AppendRows(g, &m, [][]any{{make([]byte, 64<<20), "short ✓"}})
	g.Finish(nil)

	var (
		notes []string
		errs  []string
		p     *ResultsPane
		took  time.Duration
		items []appkit.MenuItem
	)

	clearPasteboard(t)
	onMain(t, func() {
		p = gridPane(g, &notes)
		p.NotifyError = func(m string) { errs = append(errs, m) }

		start := time.Now()
		items = p.menu(0, colPrefix+"0")
		took = time.Since(start)
	})

	if took > 5*time.Millisecond {
		t.Errorf("menu over a 64 MiB cell took %v, want under 5 ms", took)
	}

	onMain(t, func() {
		for _, it := range items {
			if it.Title == "Copy Cell Value" {
				it.Run()
			}
		}
	})
	waitMain(t, "the refused copy", func() bool { return !copyBusy() })
	onMain(t, func() {
		if got := appkit.PasteboardString(); got != "-marker-" || len(notes) != 0 || len(errs) != 1 || !strings.Contains(errs[0], "the value is 85.33 MiB") {
			t.Errorf("64 MiB cell: pasted %.20q, notes %q, errs %q", got, notes, errs)
		}

		p.RunMenuItem("Copy Cell Value", 0, colPrefix+"1")
	})
	waitMain(t, "the short cell", func() bool { return appkit.PasteboardString() == "short ✓" })
}

// TestMenuSelectionHuge checks a right-click with 10M lines selected
// builds the menu at once: it no longer lists the selection.
func TestMenuSelectionHuge(t *testing.T) {
	g := memGrid(t, 10, "n")

	var notes []string

	onMain(t, func() {
		p := gridPane(g, &notes)
		p.lines = 10_000_000 // the table's rows; the menu reads only line 5
		p.Table.Reload()
		p.Table.SelectRows(0, 9_999_999)

		start := time.Now()
		items := p.menu(5, colPrefix+"0")

		if took := time.Since(start); took > 20*time.Millisecond || len(items) == 0 {
			t.Errorf("menu with 10M lines selected: %v, %d items", took, len(items))
		}
	})
}

// TestResultsCopyAll checks Copy All and Copy All as NDJSON are in the
// menu and copy every loaded line, without a selection, and that a
// lowered limit cuts them with the message.
func TestResultsCopyAll(t *testing.T) {
	t.Cleanup(func() { SetCopyLimits(results.CopyLimits{}) })

	g := memGrid(t, 50, "n")
	_, lines, _ := g.Size()

	for _, c := range []struct {
		title string
		kind  app.CopyKind
		unit  string
	}{{CopyAllPath, app.CopyTSV, "lines"}, {CopyAllNDJSONPath, app.CopyNDJSON, "rows"}} {
		full := app.BuildCopy(context.Background(), app.CopyRequest{Kind: c.kind, Grid: g, Lines: gridLines(lines)}).Text

		for _, limit := range []int{0, len(full) / 2} {
			var (
				notes []string
				ran   bool
			)

			SetCopyLimits(results.CopyLimits{Bytes: limit})
			clearPasteboard(t)
			onMain(t, func() { ran = gridPane(g, &notes).RunMenuItem(c.title, 0, "") })
			waitMain(t, c.title, func() bool { return !copyBusy() })
			onMain(t, func() {
				got := appkit.PasteboardString()

				switch {
				case !ran:
					t.Errorf("%s: not in the menu", c.title)
				case limit == 0 && (got != full || len(notes) != 0):
					t.Errorf("%s: pasted %d bytes of %d, notes %q", c.title, len(got), len(full), notes)
				case limit > 0 && (len(got) >= len(full) || !strings.HasPrefix(full, got) || len(notes) != 1 ||
					!strings.Contains(notes[0], "Copied the first") || !strings.Contains(notes[0], c.unit) || !strings.Contains(notes[0], "Export")):
					t.Errorf("%s under %d bytes: pasted %d bytes, notes %q", c.title, limit, len(got), notes)
				}
			})
		}
	}
}
