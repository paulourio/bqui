//go:build darwin

package smoke

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

const copyMarker = "-smoke-marker-"

// copyResult captures the results grid's copy items.
type copyResult struct {
	RowJSON, Indented, NDJSON    string
	HasRow, HasIndent, HasNDJSON bool
	Pasted                       string // after running Copy Row as Indented JSON from the menu
	Ran                          bool

	NDJSONPasted string // Copy Rows as NDJSON from the menu, lines 0-1 selected
	TSV          string // what Copy Rows copies for lines 0-3
	TSVPasted    string // ⌘C (copy:) with lines 0-3 selected

	// Copy Rows as NDJSON of lines 0-9 under a byte limit one byte under
	// the whole copy (Cut*) and at it (Whole*).
	CapFull, CapLimit, CutPasted, CutMsg, WholePasted, WholeMsg string
	CutErr                                                      bool

	// Copy Row as JSON of line 0 under a limit one byte under the row
	// (Over*) and at it (At*).
	RowOverPasted, RowOverMsg, RowAtPasted string
	RowOverErr                             bool

	CellWant, CellPasted string // Copy Cell Value of line 0, column 1

	// Lines 0-3 and 5 selected by real clicks (a click, a shift-click and
	// a ⌘-click), then Copy Rows from a right-click inside the selection
	// (ClickedIn), outside it on line 7 (ClickedOut) and ⌘C (ClickedKey);
	// ClickedWant and OutWant are what those lines copy.
	ClickedSel                        []int
	ClickedRan, OutRan                bool
	ClickedWant, OutWant              string
	ClickedIn, ClickedOut, ClickedKey string
	// A click on cell (1, c1) and ⌘C (OneCell), then Shift-click on
	// (2, c2) and ⌘C (RangeCells); the Want fields are those cells cut
	// from Copy Rows of lines 1 and 2.
	OneCell, OneCellWant       string
	RangeCells, RangeCellsWant string

	// Copy ▸ Row as JSON of line 0 from a real right-click through the
	// submenu (SubRan, SubPasted), and what it copies (SubWant).
	SubRan             bool
	SubPasted, SubWant string

	// Menu is the top-level titles of line 0's menu on a value cell ("-"
	// a separator, see menuTitles), CopyMenu the Copy submenu's.
	Menu, CopyMenu []string
}

// pasteAfter presets the pasteboard to the marker, runs fn on the main
// thread, waits for the copy job to end and returns the pasteboard and
// the last message the results pane posted meanwhile ("" for none).
func pasteAfter(s *ui.Shell, fn func()) (pasted, msg string) {
	pasted, msg, _ = pasteAfterKind(s, fn)

	return pasted, msg
}

// pasteAfterKind is pasteAfter, also reporting whether the last message
// arrived through NotifyError (true) rather than Notify (false).
func pasteAfterKind(s *ui.Shell, fn func()) (pasted, msg string, isErr bool) {
	var orig, origErr func(string)

	onMain(func() {
		orig = s.Results.Notify
		origErr = s.Results.NotifyError
		s.Results.Notify = func(m string) {
			if m != "Copying…" && m != "Copied." {
				msg, isErr = m, false
			}

			if orig != nil {
				orig(m)
			}
		}
		s.Results.NotifyError = func(m string) {
			msg, isErr = m, true

			if origErr != nil {
				origErr(m)
			}
		}

		appkit.CopyToPasteboard(copyMarker)
		fn()
	})
	waitMain(loadTimeout, func() bool { return !s.Results.CopyBusy() })
	onMain(func() {
		pasted = appkit.PasteboardString()
		s.Results.Notify = orig
		s.Results.NotifyError = origErr
	})

	return pasted, msg, isErr
}

// copyFlow reads what the results menu copies for the first rows of the
// current result, then runs the copy items and ⌘C, which build the text
// off the main thread, also under lowered copy limits.
func copyFlow(s *ui.Shell) copyResult {
	var r copyResult

	onMain(func() {
		r.RowJSON, _, r.HasRow = s.Results.CopyText(ui.CopyRowJSONPath, 0, []int{0})
		r.Indented, _, r.HasIndent = s.Results.CopyText(ui.CopyRowIndentedPath, 0, []int{0})
		r.NDJSON, _, r.HasNDJSON = s.Results.CopyText(ui.CopyRowsNDJSONPath, 0, []int{0, 1})
		r.TSV, _, _ = s.Results.CopyText("Copy Rows", 0, []int{0, 1, 2, 3})
		r.CapFull, _, _ = s.Results.CopyText(ui.CopyRowsNDJSONPath, 0, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	})

	r.Pasted, _ = pasteAfter(s, func() { r.Ran = s.Results.RunMenuItem(ui.CopyRowIndentedPath, 0, "") })

	r.NDJSONPasted, _ = pasteAfter(s, func() {
		s.Results.Table.SelectRows(0, 1)
		s.Results.RunMenuItem(ui.CopyRowsNDJSONPath, 0, "")
	})

	r.TSVPasted, _ = pasteAfter(s, func() {
		s.Results.Table.SelectRows(0, 3)
		objc.Msg(s.Results.Table.View, "copy:", objc.Nil)
	})

	// Lowered limits: the NDJSON copy stops before the row that crosses
	// it, and the control at the limit copies everything.
	under := len(r.CapFull) - 1
	r.CapLimit = app.Bytes(int64(under))

	r.CutPasted, r.CutMsg, r.CutErr = pasteAfterKind(s, func() {
		ui.SetCopyLimits(results.CopyLimits{Bytes: under})
		s.Results.Table.SelectRows(0, 9)
		s.Results.RunMenuItem(ui.CopyRowsNDJSONPath, 0, "")
	})
	r.WholePasted, r.WholeMsg = pasteAfter(s, func() {
		ui.SetCopyLimits(results.CopyLimits{Bytes: len(r.CapFull)})
		s.Results.RunMenuItem(ui.CopyRowsNDJSONPath, 0, "")
	})

	r.RowOverPasted, r.RowOverMsg, r.RowOverErr = pasteAfterKind(s, func() {
		ui.SetCopyLimits(results.CopyLimits{Bytes: len(r.RowJSON) - 1})
		s.Results.RunMenuItem(ui.CopyRowJSONPath, 0, "")
	})
	r.RowAtPasted, _ = pasteAfter(s, func() {
		ui.SetCopyLimits(results.CopyLimits{Bytes: len(r.RowJSON)})
		s.Results.RunMenuItem(ui.CopyRowJSONPath, 0, "")
	})

	onMain(func() {
		ui.SetCopyLimits(results.CopyLimits{})

		g := s.Results.Current().Snapshot().Grid
		if cell, _, err := g.Cell(0, 1); err == nil {
			r.CellWant = results.FormatValue(g.Columns()[1].Type, cell.V)
		}
	})

	r.CellPasted, _ = pasteAfter(s, func() { s.Results.RunMenuItem("Copy Cell Value", 0, "c1") })

	clickedCopies(s, &r)
	clickedCellCopies(s, &r)

	onMain(func() { objc.Msg(s.Results.Table.View, "deselectAll:", objc.Nil) })

	return r
}

// clickedCellCopies selects a cell and then a range with real clicks
// and copies each with ⌘C: a cell copies its value, a range its cells
// as TSV without the header.
func clickedCellCopies(s *ui.Shell, r *copyResult) {
	onMain(func() {
		rows, _, _ := s.Results.CopyText("Copy Rows", 1, []int{1, 2})
		lines := strings.Split(strings.TrimSuffix(rows, "\n"), "\n")

		var want []string

		for _, l := range lines[1:] { // past the header
			if f := strings.Split(l, "\t"); len(f) > 2 {
				want = append(want, f[1]+"\t"+f[2])
			}
		}

		if len(want) == 2 {
			r.OneCellWant = strings.SplitN(want[0], "\t", 2)[0]
			r.RangeCellsWant = want[0] + "\n" + want[1] + "\n"
		}

		appkit.ClickRow(s.Results.Table, 1, "c1", 1, 0)
	})

	r.OneCell, _ = pasteAfter(s, func() { objc.Msg(s.Results.Table.View, "copy:", objc.Nil) })

	onMain(func() { appkit.ClickRow(s.Results.Table, 2, "c2", 1, appkit.ModShift) })

	r.RangeCells, _ = pasteAfter(s, func() { objc.Msg(s.Results.Table.View, "copy:", objc.Nil) })
}

// clickedCopies selects lines with real clicks and runs Copy Rows from a
// right-click, through AppKit's own selection and context menu.
func clickedCopies(s *ui.Shell, r *copyResult) {
	onMain(func() {
		t := s.Results.Table
		appkit.ClickRow(t, 0, "c0", 1, 0)
		appkit.ClickRow(t, 3, "c0", 1, appkit.ModShift)
		appkit.ClickRow(t, 5, "c0", 1, appkit.ModCommand)
		r.ClickedSel = t.SelectedRows()
		r.ClickedWant, _, _ = s.Results.CopyText("Copy Rows", 2, []int{0, 1, 2, 3, 5})
		r.OutWant, _, _ = s.Results.CopyText("Copy Rows", 7, []int{7})
	})

	r.ClickedIn, _ = pasteAfter(s, func() { r.ClickedRan = appkit.RunRowMenuItem(s.Results.Table, 2, "c0", "Copy Rows") })
	r.ClickedOut, _ = pasteAfter(s, func() { r.OutRan = appkit.RunRowMenuItem(s.Results.Table, 7, "c0", "Copy Rows") })
	r.ClickedKey, _ = pasteAfter(s, func() { objc.Msg(s.Results.Table.View, "copy:", objc.Nil) })

	onMain(func() {
		items := s.Results.MenuItems(0, "c1")
		r.Menu = menuTitles(items)

		if it, ok := appkit.FindMenuItem(items, "Copy"); ok && it.Submenu != nil {
			r.CopyMenu = menuTitles(it.Submenu.Items)
		}

		r.SubWant, _, _ = s.Results.CopyText(ui.CopyRowJSONPath, 0, nil)
	})

	r.SubPasted, _ = pasteAfter(s, func() { r.SubRan = appkit.RunRowMenuItem(s.Results.Table, 0, "c0", ui.CopyRowJSONPath) })
}

// menuOrderOK reports whether a results menu on a value cell opens with
// Copy Cell Value, ends its first group with Copy Rows and the Copy
// submenu, puts Auto-fit next, and has no separator at an end or twice
// in a row.
func menuOrderOK(m []string) bool {
	sep := slices.Index(m, "-")
	if sep < 3 || sep+1 >= len(m) || m[0] != "Copy Cell Value" || m[sep-2] != "Copy Rows" || m[sep-1] != "Copy" ||
		m[sep+1] != "Auto-fit Column Widths" || m[len(m)-1] == "-" {
		return false
	}

	for i := 1; i < len(m); i++ {
		if m[i] == "-" && m[i-1] == "-" {
			return false
		}
	}

	return true
}

func copyChecks(rep *Report, r copyResult) {
	var obj map[string]any

	oneLine := json.Unmarshal([]byte(r.RowJSON), &obj) == nil && !strings.Contains(r.RowJSON, "\n")
	rep.check("results-copy-row-json", r.HasRow && oneLine, "menu item %v, one-line object %v: %.60q", r.HasRow, oneLine, r.RowJSON)

	// The layout may keep a short row on one line: check that only
	// whitespace differs from the one-line copy.
	var squeezed bytes.Buffer

	laidOut := json.Compact(&squeezed, []byte(r.Indented)) == nil && squeezed.String() == r.RowJSON && r.RowJSON != ""
	rep.check("results-copy-row-indented-json", r.HasIndent && laidOut && r.Ran && r.Pasted == r.Indented,
		"menu item %v, laid-out row %v, ran %v, pasted %.40q", r.HasIndent, laidOut, r.Ran, r.Pasted)

	lines := strings.Split(strings.TrimSuffix(r.NDJSON, "\n"), "\n")
	compact := r.NDJSON != ""

	for _, l := range lines {
		compact = compact && json.Valid([]byte(l)) && !strings.Contains(l, "\n")
	}

	rep.check("results-copy-ndjson", r.HasNDJSON && compact && r.NDJSONPasted == r.NDJSON,
		"menu item %v, %d compact lines, pasted from the menu %v: %.60q", r.HasNDJSON, len(lines), r.NDJSONPasted == r.NDJSON, r.NDJSON)

	rep.check("results-copy-tsv", r.TSV != "" && r.TSVPasted == r.TSV && strings.Count(r.TSV, "\n") == 5,
		"⌘C pasted %.60q, want %.60q (header + 4 lines)", r.TSVPasted, r.TSV)

	fullRows := strings.Count(r.CapFull, "\n")
	cutRows := strings.Count(r.CutPasted, "\n")
	rep.check("results-copy-cap",
		fullRows >= 2 && cutRows == fullRows-1 && strings.HasPrefix(r.CapFull, r.CutPasted) &&
			!r.CutErr && strings.Contains(r.CutMsg, "at most "+r.CapLimit) && strings.Contains(r.CutMsg, "Export") &&
			r.WholePasted == r.CapFull && !strings.Contains(r.WholeMsg, "Copied the first"),
		"%d of %d rows under %s: %q (err=%v); at the limit whole %v (%q)", cutRows, fullRows, r.CapLimit, r.CutMsg, r.CutErr,
		r.WholePasted == r.CapFull, r.WholeMsg)

	size := app.Bytes(int64(len(r.RowJSON)))
	rep.check("results-copy-row-cap",
		r.RowOverPasted == copyMarker && r.RowOverErr && strings.Contains(r.RowOverMsg, "Nothing copied") && strings.Contains(r.RowOverMsg, size) &&
			r.RowAtPasted == r.RowJSON,
		"over: pasted %.20q, %q (err=%v, want size %s); at the cap pasted the row %v", r.RowOverPasted, r.RowOverMsg, r.RowOverErr, size, r.RowAtPasted == r.RowJSON)

	rep.check("results-copy-cell", r.CellWant != "" && r.CellPasted == r.CellWant, "pasted %.40q, want %.40q", r.CellPasted, r.CellWant)

	rep.check("results-copy-clicked-cells",
		r.OneCellWant != "" && r.OneCell == r.OneCellWant && r.RangeCells == r.RangeCellsWant,
		"one cell %q (want %q); range %q (want %q)", r.OneCell, r.OneCellWant, r.RangeCells, r.RangeCellsWant)
	rep.check("results-copy-clicked-rows",
		slices.Equal(r.ClickedSel, []int{0, 1, 2, 3, 5}) && r.ClickedRan && r.OutRan &&
			strings.Count(r.ClickedWant, "\n") == 6 && r.ClickedIn == r.ClickedWant && r.ClickedKey == r.ClickedWant &&
			strings.Count(r.OutWant, "\n") == 2 && r.ClickedOut == r.OutWant,
		"clicks selected %v; right-click inside ran %v, %d lines (want 6); outside ran %v, %d lines (want 2); ⌘C %d lines",
		r.ClickedSel, r.ClickedRan, strings.Count(r.ClickedIn, "\n"), r.OutRan, strings.Count(r.ClickedOut, "\n"),
		strings.Count(r.ClickedKey, "\n"))

	rep.check("results-copy-submenu-click", r.SubRan && r.SubWant != "" && r.SubPasted == r.SubWant,
		"right-click Copy ▸ Row as JSON ran %v, pasted %.60q, want %.60q", r.SubRan, r.SubPasted, r.SubWant)

	wantCopy := []string{"Row as JSON", "Row as Indented JSON", "Rows as NDJSON", "-", "All", "All as NDJSON", "-", "Visible Rows as Image"}
	rep.check("results-menu-order", menuOrderOK(r.Menu) && slices.Equal(r.CopyMenu, wantCopy),
		"menu %q; Copy ▸ %q", r.Menu, r.CopyMenu)
}
