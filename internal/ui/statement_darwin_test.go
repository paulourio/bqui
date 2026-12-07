//go:build darwin

package ui

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

func planFixture(t *testing.T) (*bigquery.Job, *plan.Plan) {
	t.Helper()

	data, err := os.ReadFile("../app/fixtures/plan.job.json")
	if err != nil {
		t.Fatal(err)
	}

	var j bigquery.Job
	if err := json.Unmarshal(data, &j); err != nil {
		t.Fatal(err)
	}

	return &j, plan.FromJob(&j)
}

// TestStatementPaneBoxes: the pane shows the job's statement, and a stage
// boxes what it computes (the same boxes the overlay draws), says when it
// matches nothing, and scrolls its boxes into view.
func TestStatementPaneBoxes(t *testing.T) {
	job, pl := planFixture(t)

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
		tab = newGraphTab(newStatementPane(nil), appkit.NewView(), nil)
		objc.Msg(win, "setContentView:", tab.View)
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(tab.View, "layoutSubtreeIfNeeded")
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	near := func(a, b float64) bool { return math.Abs(a-b) < 2 }

	onMain(t, func() {
		if tab.Folded() || !near(tab.StatementWidth(), app.StatementWidth) {
			t.Fatalf("start: folded %v width %v", tab.Folded(), tab.StatementWidth())
		}

		objc.Msg(tab.stmt.Fold, "performClick:", objc.Nil)

		if !tab.Folded() || objc.Send[bool](tab.Unfold, "isHidden") || !objc.Send[bool](tab.stmt.View, "isHidden") {
			t.Fatal("the fold button did not fold the pane")
		}

		objc.Msg(tab.Unfold, "performClick:", objc.Nil)
		objc.Msg(tab.View, "layoutSubtreeIfNeeded")

		if tab.Folded() || !objc.Send[bool](tab.Unfold, "isHidden") || !near(tab.StatementWidth(), app.StatementWidth) {
			t.Errorf("unfolded: folded %v width %v", tab.Folded(), tab.StatementWidth())
		}
	})
}
