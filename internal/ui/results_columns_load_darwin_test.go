//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// TestClearStylesDropsLoad: Reset Interface while a key's styles load
// leaves the pane unstyled when the load arrives.
func TestClearStylesDropsLoad(t *testing.T) {
	run := styledRun(t, 3, 6)
	keeper := app.NewColumnStyles(nil, nil, nil)

	saved, _, _ := colstyle.Styles{}.With("ok", colstyle.Style{Format: colstyle.Format{Kind: colstyle.FormatYesNo}})
	if err := keeper.Save("k", saved); err != nil {
		t.Fatal(err)
	}

	var p *ResultsPane

	onMain(t, func() {
		var win objc.ID

		p, win = styledPane(run, keeper)
		t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

		p.SetStyleKey("k")
		p.ClearStyles() // before the load posts back
	})

	time.Sleep(100 * time.Millisecond) // let the load post back

	onMain(t, func() {
		if got := p.Table.VisibleText(0, colKey(colOK)).Text; got != "true" {
			t.Errorf("a load dropped by ClearStyles still applied: %q", got)
		}
	})
}

// TestSavedFormatItalicTitle: a query run again shows its saved formats
// with italic titles; a saved format that no longer suits the column's
// type (the query changed) leaves the raw values and an upright title.
func TestSavedFormatItalicTitle(t *testing.T) {
	run := styledRun(t, 3, 6)
	keeper := app.NewColumnStyles(nil, nil, nil)

	saved, _, _ := colstyle.Styles{}.With("ok", colstyle.Style{Format: colstyle.Format{Kind: colstyle.FormatYesNo}})
	saved, _, _ = saved.With("name", colstyle.Style{Format: colstyle.Format{Kind: colstyle.FormatCurrency}})
	saved, _, _ = saved.With("id", colstyle.Style{Align: colstyle.AlignCenter})

	if err := keeper.Save("k", saved); err != nil {
		t.Fatal(err)
	}

	var p *ResultsPane

	onMain(t, func() {
		var win objc.ID

		p, win = styledPane(run, keeper)
		t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

		p.SetStyleKey("k")
	})

	if !pumpUntil(t, func() bool { return p.style.loaded }) {
		t.Fatal("styles never loaded")
	}

	onMain(t, func() {
		for _, c := range []struct {
			col    int
			italic bool
		}{
			{colOK, true},    // Yes/No suits BOOL
			{colName, false}, // Currency does not suit STRING
			{0, false},       // aligned only: the values are raw
			{colSize, false}, // unstyled (control)
		} {
			if got := p.Table.ColumnItalic(colKey(c.col)); got != c.italic {
				t.Errorf("column %d title italic %v, want %v", c.col, got, c.italic)
			}
		}
	})
}

// TestFailedLoadDoesNotSave: when a key's styles cannot be loaded, a
// change applies but is not saved, so it cannot replace the saved record
// with a partial one.
func TestFailedLoadDoesNotSave(t *testing.T) {
	run := styledRun(t, 3, 6)

	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	keeper := app.NewColumnStyles(db, nil, nil)
	_ = db.Close() // every read fails from now on

	var (
		p     *ResultsPane
		notes []string
		errs  []string
	)

	onMain(t, func() {
		var win objc.ID

		p, win = styledPane(run, keeper)
		t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

		p.Notify = func(msg string) { notes = append(notes, msg) }
		p.NotifyError = func(msg string) { errs = append(errs, msg) }
		p.SetStyleKey("k")
	})

	if !pumpUntil(t, func() bool { return len(errs) > 0 }) {
		t.Fatal("no error message about the failed load")
	}

	if len(notes) != 0 {
		t.Errorf("Notify was called on failed column-style load: %q", notes)
	}

	onMain(t, func() {
		p.RunHeaderMenuItem(colOK, "Format", "Yes/No")

		if got := p.Table.VisibleText(0, colKey(colOK)).Text; got != "Yes" {
			t.Errorf("change not applied: %q", got)
		}
	})

	// Saving would have put the change in the keeper's memory; a Load
	// would return it instead of failing on the closed database.
	if s, err := keeper.Load(context.Background(), "k"); err == nil {
		t.Errorf("the change was saved: %+v", s.Entries())
	}
}

// TestApplyStylesTouchesChangedTitles: after the first pass for a grid,
// a change re-aligns only the titles whose alignment changed; the others
// keep what they were given (a title set by hand behind the pane's back
// is left alone, which shows they were not touched).
func TestApplyStylesTouchesChangedTitles(t *testing.T) {
	run := styledRun(t, 3, 40)

	onMain(t, func() {
		p, win := styledPane(run, app.NewColumnStyles(nil, nil, nil))
		defer objc.Msg(win, "close")

		p.applyStyles() // the first pass sets every title

		// Behind the pane's back: an untouched title keeps this.
		p.Table.SetColumnAlign(colKey(5), appkit.AlignRight)

		p.RunHeaderMenuItem(30, "Align", "Center")

		if got := p.Table.ColumnAlign(colKey(30)); got != appkit.TextAlignmentCenter {
			t.Errorf("changed title: %d", got)
		}

		if got := p.Table.ColumnAlign(colKey(5)); got != appkit.TextAlignmentRight {
			t.Errorf("an unchanged title was re-aligned: %d", got)
		}

		// A new grid sets every title again (control).
		p.style.titleGrid = nil
		p.applyStyles()

		if got := p.Table.ColumnAlign(colKey(5)); got == appkit.TextAlignmentRight {
			t.Error("the first pass for a grid skipped a title")
		}
	})
}
