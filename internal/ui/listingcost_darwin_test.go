//go:build darwin

package ui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// The main-thread cost of showing a 1,000-statement script's tree and
// listing (each run update, and each stage read before coalescing),
// logged for the record; it fails only past a generous bound.
func TestListingShowCost(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})
	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	var script *app.Run

	onMain(t, func() {
		objc.Msg(s.Window, "orderFront:", objc.Nil)
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.HeldRun() == script && s.JobList().Picked() == 3 })
	onMain(t, func() { s.JobList().Outline().Select(s.JobList().Item(-1)) })
	waitMain(t, "the listing", func() bool { return s.Listing().Shown() })

	const n, rounds = app.MaxChildJobs, 20

	var per, relist, changed time.Duration

	onMain(t, func() {
		sc := app.Script{Parent: bq.JobRef{JobID: "big"}, Total: n}
		for i := range n {
			sc.Statements = append(sc.Statements, app.Statement{
				Ref: bq.JobRef{JobID: fmt.Sprintf("c%d", i)}, Number: i + 1, State: app.StatementDone,
				Text: fmt.Sprintf("SELECT %d AS x FROM t", i), Pos: app.SQLPos{Line: i + 1, Column: 1},
			})
		}

		cv := objc.Msg(s.Window, "contentView")
		view := s.Listing().Results.View

		s.pick.script = sc
		s.pick.show() // first show sizes the outlines
		objc.Msg(cv, "layoutSubtreeIfNeeded")
		objc.Msg(view, "displayIfNeeded")

		t0 := time.Now()
		for range rounds {
			s.pick.show()
			objc.Msg(cv, "layoutSubtreeIfNeeded")
			objc.Msg(view, "displayIfNeeded")
		}

		per = time.Since(t0) / rounds

		// Every visible row changing (processed bytes / state update) with
		// layout and display on the hosted window.
		t0 = time.Now()
		for range rounds {
			for i := range sc.Statements {
				sc.Statements[i].Processed += 1024
			}

			s.pick.script = sc
			s.pick.show()
			objc.Msg(cv, "layoutSubtreeIfNeeded")
			objc.Msg(view, "displayIfNeeded")
		}

		changed = time.Since(t0) / rounds

		// A new listing (every 2 s while a script runs) rebuilds more.
		t0 = time.Now()
		for range rounds {
			sc.Statements = slices.Clone(sc.Statements)
			s.pick.script = sc
			s.pick.show()
			objc.Msg(cv, "layoutSubtreeIfNeeded")
			objc.Msg(view, "displayIfNeeded")
		}

		relist = time.Since(t0) / rounds
	})

	t.Logf("%d statements: %v per show, %v when every row changes, %v per new listing (%d calls each)",
		n, per, changed, relist, rounds)

	if relist > time.Second {
		t.Errorf("a new listing takes %v", relist)
	}

	if per > 50*time.Millisecond {
		t.Errorf("show takes %v per call", per)
	}

	if changed > 100*time.Millisecond {
		t.Errorf("redraw when every row changes takes %v per call", changed)
	}
}
