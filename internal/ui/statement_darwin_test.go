//go:build darwin

package ui

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// TestStatementPaneBoxes: the pane shows the job's statement, and a stage
// boxes what it computes (the same boxes the overlay draws), says when it
// matches nothing, and scrolls its boxes into view.
func TestStatementPaneBoxes(t *testing.T) {
	job := app.FakePlanJob()
	pl := plan.FromJob(job)

	var (
		p   *StatementPane
		win objc.ID
	)

	onMain(t, func() {
		win = appkit.NewWindow("Statement", appkit.MakeRect(100, 100, 360, 160))
		p = newStatementPane(nil)
		objc.Msg(win, "setContentView:", p.View)
		objc.Msg(win, "orderFront:", objc.Nil)
		p.SetJob(job, pl)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	if !pumpUntil(t, p.Mapped) {
		t.Fatal("the mapping never arrived")
	}

	onMain(t, func() {
		if p.SQL() != app.StatementSQL(job) {
			t.Errorf("SQL = %.40q", p.SQL())
		}

		p.ShowStage(1)

		want := []string{"word", "COUNT(DISTINCT corpus)", "`bigquery-public-data.samples.shakespeare`", "GROUP BY word"}
		if got := p.BoxTexts(); !slices.Equal(got, want) {
			t.Errorf("S01 boxes = %q, want %q", got, want)
		}

		if n := len(p.Text.Boxes()); n != len(want) {
			t.Errorf("the overlay holds %d boxes, want %d", n, len(want))
		}

		p.ShowStage(7)

		if len(p.BoxTexts()) != 0 || !strings.Contains(p.Note(), "S07") {
			t.Errorf("S07: boxes %q, note %q", p.BoxTexts(), p.Note())
		}

		p.ShowStage(13)

		if got := p.BoxTexts(); !slices.Equal(got, []string{"ORDER BY shared DESC"}) || p.Note() != "" {
			t.Errorf("S0D: boxes %q, note %q", got, p.Note())
		}

		objc.Msg(p.View, "layoutSubtreeIfNeeded")

		if !p.Text.BoxInView() {
			t.Error("S0D's box at the statement's end is not scrolled into view")
		}
	})

	// A new job resets the selection; none clears the pane.
	onMain(t, func() {
		p.SetJob(nil, nil)

		if p.SQL() != "" || len(p.BoxTexts()) != 0 || p.Note() != "" {
			t.Errorf("after no job: sql %q, boxes %q, note %q", p.SQL(), p.BoxTexts(), p.Note())
		}
	})
}

// TestGraphTabFold: the header button folds the pane away and shows the
// unfold button; unfolding brings the pane back at its width.
func TestGraphTabFold(t *testing.T) {
	var (
		tab *graphTab
		win objc.ID
	)

	onMain(t, func() {
		win = appkit.NewWindow("Graph tab", appkit.MakeRect(100, 100, 900, 400))
		tab = newGraphTab(newStatementPane(nil), appkit.NewView(), nil, nil)
		objc.Msg(win, "setContentView:", tab.View)
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(tab.View, "layoutSubtreeIfNeeded")
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	near := func(a, b float64) bool { return math.Abs(a-b) < 2 }

	// The saved width applies on the main-loop turn after the first
	// layout.
	if !pumpUntil(t, func() bool { return near(tab.StatementWidth(), app.StatementWidth) }) {
		onMain(t, func() { t.Errorf("start: width %v, want %v", tab.StatementWidth(), app.StatementWidth) })

		return
	}

	onMain(t, func() {
		objc.Msg(tab.stmt.Fold, "performClick:", objc.Nil)

		if !tab.Folded() || objc.Send[bool](tab.Unfold, "isHidden") || !objc.Send[bool](tab.stmt.View, "isHidden") {
			t.Error("the fold button did not fold the pane")
		}

		objc.Msg(tab.Unfold, "performClick:", objc.Nil)
		objc.Msg(tab.View, "layoutSubtreeIfNeeded")

		if tab.Folded() || !objc.Send[bool](tab.Unfold, "isHidden") || !near(tab.StatementWidth(), app.StatementWidth) {
			t.Errorf("unfolded: folded %v width %v", tab.Folded(), tab.StatementWidth())
		}
	})
}

// TestGraphTabNarrow: in a window too narrow for the saved width the pane
// leaves the graph its minimum, keeps the saved width, and still records
// the user's divider moves (review P3).
func TestGraphTabNarrow(t *testing.T) {
	var (
		tab *graphTab
		win objc.ID
	)

	onMain(t, func() {
		win = appkit.NewWindow("Narrow graph tab", appkit.MakeRect(100, 100, 420, 300))
		tab = newGraphTab(newStatementPane(nil), appkit.NewView(), nil, nil)
		objc.Msg(win, "setContentView:", tab.View)
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(tab.View, "layoutSubtreeIfNeeded")
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	want := 420 - statementMinGraphW
	if !pumpUntil(t, func() bool { return math.Abs(tab.StatementWidth()-want) < 3 }) {
		onMain(t, func() { t.Errorf("narrow start: width %v, want about %v", tab.StatementWidth(), want) })

		return
	}

	onMain(t, func() {
		if tab.width != app.StatementWidth {
			t.Errorf("the clamped width replaced the saved one: %v", tab.width)
		}

		objc.Msg(tab.split, "setPosition:ofDividerAtIndex:", 180.0, int64(0))

		if math.Abs(tab.width-180) > 2 {
			t.Errorf("a divider move in a narrow window was not recorded: width %v", tab.width)
		}
	})
}

// TestGraphTabShrinks: when the split narrows after its first size (a job
// tree unfolds beside the tabs, the window shrinks), the pane gives way so
// the graph keeps its minimum, and it takes its saved width back once the
// split widens again. AppKit alone takes the width from the graph.
func TestGraphTabShrinks(t *testing.T) {
	var (
		tab *graphTab
		win objc.ID
	)

	onMain(t, func() {
		win = appkit.NewWindow("Shrinking graph tab", appkit.MakeRect(100, 100, 900, 300))
		tab = newGraphTab(newStatementPane(nil), appkit.NewView(), nil, nil)
		objc.Msg(win, "setContentView:", tab.View)
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(tab.View, "layoutSubtreeIfNeeded")
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	resize := func(w float64) {
		onMain(t, func() {
			objc.Msg(win, "setContentSize:", appkit.Size{Width: w, Height: 300})
			objc.Msg(tab.View, "layoutSubtreeIfNeeded")
		})
	}

	near := func(want float64) func() bool {
		return func() bool { return math.Abs(tab.StatementWidth()-want) < 3 }
	}

	if !pumpUntil(t, near(app.StatementWidth)) {
		onMain(t, func() { t.Errorf("wide start: width %v, want %v", tab.StatementWidth(), app.StatementWidth) })

		return
	}

	resize(420)

	if want := 420 - statementMinGraphW; !pumpUntil(t, near(want)) {
		onMain(t, func() { t.Errorf("after shrinking: width %v, want about %v", tab.StatementWidth(), want) })

		return
	}

	onMain(t, func() {
		if tab.width != app.StatementWidth {
			t.Errorf("the shrink replaced the saved width: %v", tab.width)
		}

		// Folding and unfolding in the narrow split comes back at the
		// width the split has room for, and keeps the saved one.
		before := tab.StatementWidth()
		tab.setFolded(true)
		tab.setFolded(false)
		objc.Msg(tab.View, "layoutSubtreeIfNeeded")

		if got := tab.StatementWidth(); math.Abs(got-before) > 2 || tab.width != app.StatementWidth {
			t.Errorf("unfolded narrow: width %v, want %v; saved %v", got, before, tab.width)
		}
	})

	resize(900)

	if !pumpUntil(t, near(app.StatementWidth)) {
		onMain(t, func() { t.Errorf("after widening: width %v, want %v", tab.StatementWidth(), app.StatementWidth) })
	}
}
