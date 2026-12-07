//go:build darwin

package smoke

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// graphSQLResult is what the Exec Graph tab's statement pane showed for
// the fake plan (internal/app/fixtures/plan.job.json, whose statement the
// fake job carries).
type graphSQLResult struct {
	Err string
	// SQLShown: the pane holds the fixture's statement.
	SQLShown bool
	// S01, S0D, S07 are the boxes after clicking those stages; S07Note
	// is the note for S07, which matches nothing.
	S01, S0D, S07 []string
	S07Note       string
	// Drawn is how many rectangles the overlay drew for S09.
	Drawn int
	// Folded and Unfolded: the header button folds the pane, the unfold
	// button brings it back at its width.
	Folded, Unfolded bool
	Width            float64
	Shot             string
}

func graphSQLFlow(s *ui.Shell, dir string) graphSQLResult {
	var r graphSQLResult

	onMain(func() {
		s.SelectTab(ui.TabGraph)
		layoutWindow(s.Window)

		if s.Graph.Plan() == nil {
			r.Err = "no plan in the graph"
		}
	})

	if r.Err != "" {
		return r
	}

	if !waitMain(loadTimeout, func() bool { return s.Statement.Mapped() }) {
		r.Err = "the statement was never mapped"

		return r
	}

	pick := func(id int64) []string {
		var boxes []string

		onMain(func() {
			s.Graph.SelectStage(id)
			boxes = s.Statement.BoxTexts()
		})

		return boxes
	}

	onMain(func() { r.SQLShown = strings.HasPrefix(s.Statement.SQL(), "WITH w AS (SELECT word") })
	r.S01 = pick(1)
	r.S0D = pick(13)
	r.S07 = pick(7)
	onMain(func() { r.S07Note = s.Statement.Note() })

	pick(9)
	time.Sleep(settleDelay)
	onMain(func() {
		layoutWindow(s.Window)
		r.Drawn = len(s.Statement.Text.BoxRects())

		r.Shot = "pane-graph-sql.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		width := s.GraphTab.StatementWidth()
		objc.Msg(s.Statement.Fold, "performClick:", objc.Nil)
		r.Folded = s.GraphTab.Folded()
		objc.Msg(s.GraphTab.Unfold, "performClick:", objc.Nil)
		layoutWindow(s.Window)
		r.Width = s.GraphTab.StatementWidth()
		r.Unfolded = !s.GraphTab.Folded() && r.Width > width-2 && r.Width < width+2

		s.SelectTab(ui.TabResults)
	})

	return r
}

func graphSQLChecks(rep *Report, r graphSQLResult) {
	if r.Err != "" {
		rep.check("graph-sql-boxes", false, "%s", r.Err)

		return
	}

	s01 := []string{"word", "COUNT(DISTINCT corpus)", "`bigquery-public-data.samples.shakespeare`", "GROUP BY word"}
	rep.check("graph-sql-text", r.SQLShown, "the statement pane shows the job's statement: %v", r.SQLShown)
	rep.check("graph-sql-boxes", slices.Equal(r.S01, s01) && slices.Equal(r.S0D, []string{"ORDER BY shared DESC"}),
		"S01 %q; S0D %q", r.S01, r.S0D)
	rep.check("graph-sql-none", len(r.S07) == 0 && strings.Contains(r.S07Note, "S07"), "S07 %q, note %q", r.S07, r.S07Note)
	rep.check("graph-sql-drawn", r.Drawn > 0, "%d rectangles drawn for S09", r.Drawn)
	rep.check("graph-sql-fold", r.Folded && r.Unfolded, "folded %v, unfolded at %.0f pt: %v", r.Folded, r.Width, r.Unfolded)
	rep.check("graph-sql-shot", !strings.HasPrefix(r.Shot, "✕"), "%s", r.Shot)
}
