//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
)

// pickTestScript is three CREATE TEMP TABLE statements and a final query
// (LIMIT 7), each three lines: the fake gives statement i 2+i stages.
const pickTestScript = "CREATE TEMP TABLE a AS\nSELECT 1 AS x\nFROM t;\n" +
	"CREATE TEMP TABLE b AS\nSELECT 2 AS x\nFROM t;\n" +
	"CREATE TEMP TABLE c AS\nSELECT 3 AS x\nFROM t;\n" +
	"WITH w AS (SELECT 1 AS x)\nSELECT x FROM w\nLIMIT 7;\n"

func TestJobListRowsAndFold(t *testing.T) {
	var (
		l      *JobList
		picked []int
	)

	onMain(t, func() {
		// The pick marks the tree, as jobPick.pick does.
		l = newJobList(func(i int) { picked = append(picked, i); l.Select(i) })
		keepView(l.View)

		if !l.Folded() || l.Width() != jobListFoldedWidth {
			t.Errorf("new tree: folded %v width %v", l.Folded(), l.Width())
		}

		l.SetFolded(false)

		if l.Width() != jobListWidth {
			t.Errorf("unfolded width %v", l.Width())
		}

		l.Show([]app.JobListRow{
			{Stmt: -1, Group: -1, InGroup: -1, Label: "Script · 08:41", State: app.StatementRunning},
			{Stmt: 0, Group: -1, InGroup: -1, Label: "1  CREATE TEMP TABLE a", State: app.StatementDone, ToolTip: "CREATE TEMP TABLE a"},
			{Stmt: 1, Group: -1, InGroup: -1, Label: "2  SELECT 1", State: app.StatementFailed},
			{Stmt: 2, Group: -1, InGroup: -1, Label: "3  SELECT 2", State: app.StatementCancelled},
		}, "")

		if n := l.Outline().Rows(); n != 4 {
			t.Errorf("%d rows shown", n)
		}

		for i, want := range []string{"circle.dotted", "checkmark.circle", "xmark.octagon", "slash.circle"} {
			if got := l.Symbol(i); got != want {
				t.Errorf("row %d symbol %q, want %q", i, got, want)
			}
		}

		l.Select(1) // no callback
	})

	time.Sleep(50 * time.Millisecond)

	onMain(t, func() {
		if len(picked) != 0 {
			t.Errorf("Select called back: %v", picked)
		}

		l.Outline().Select(l.Item(2)) // as a click does
	})

	waitMain(t, "the pick callback", func() bool { return len(picked) == 1 })

	onMain(t, func() {
		if picked[0] != 2 || l.Picked() != 2 {
			t.Errorf("picked %v, list %d", picked, l.Picked())
		}

		l.SetFolded(true)

		if l.Width() != jobListFoldedWidth {
			t.Errorf("folded width %v", l.Width())
		}
	})
}

// Picking statements shows a run of each job in every tab; picking the
// script shows the same run as before, and the statements' runs are let
// go.
func TestJobPickShowsStatements(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var script *app.Run

	onMain(t, func() {
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	waitMain(t, "the script run", func() bool { return script.Snapshot().State == app.RunDone })
	waitMain(t, "the end pick", func() bool { return s.JobList().Picked() == 3 })

	onMain(t, func() {
		if s.JobList().Folded() || len(s.JobList().Rows()) != 5 {
			t.Fatalf("tree folded %v, %d rows", s.JobList().Folded(), len(s.JobList().Rows()))
		}

		if s.HeldRun() != script {
			t.Error("the script run is not held while statement 4 shows")
		}

		s.JobList().Outline().Select(s.JobList().Item(1))
	})

	var first *app.Run

	waitMain(t, "statement 2's plan", func() bool {
		first = s.Results.Current()
		snap := first.Snapshot()

		return snap.Kind == app.RunKindJob && snap.State == app.RunDone && s.Plan.Rows() == 3
	})

	onMain(t, func() {
		if got := first.Snapshot().Job.JobID; got != s.StatementJob(1) || got == "" {
			t.Errorf("statement 2 shows job %s", got)
		}

		s.JobList().Outline().Select(s.JobList().Item(2))
	})

	waitMain(t, "statement 3's plan", func() bool {
		r := s.Results.Current()

		return r != first && r.Snapshot().State == app.RunDone && s.Plan.Rows() == 4
	})

	onMain(t, func() {
		if n := first.Owners(); n != 0 {
			t.Errorf("statement 2's run has %d owners", n)
		}

		s.JobList().Outline().Select(s.JobList().Item(-1))
	})

	waitMain(t, "the script back", func() bool { return s.Results.Current() == script })

	onMain(t, func() {
		if s.HeldRun() != nil {
			t.Error("a run is still held with the script picked")
		}

		// A statement, then a new run: the held script run is let go.
		s.JobList().Outline().Select(s.JobList().Item(0))
	})

	waitMain(t, "statement 1", func() bool { return s.HeldRun() == script })

	onMain(t, func() { s.RunSQL("SELECT 1") })

	waitMain(t, "the script run released", func() bool { return script.Owners() == 0 })
}

// Opening another query while a statement shows parks the script's run.
func TestJobPickParksTheScript(t *testing.T) {
	s, a, b := newPanesShell(t, &app.FakeBackend{})
	openOnMain(t, s, a)

	var script *app.Run

	onMain(t, func() {
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.HeldRun() == script && s.JobList().Picked() == 3 })

	openOnMain(t, s, b)

	onMain(t, func() {
		parked := s.ParkedRuns()
		if len(parked) != 1 || parked[0] != script {
			t.Errorf("parked %v, want the script run", parked)
		}
	})

	openOnMain(t, s, a)

	waitMain(t, "the script shown again", func() bool { return s.Results.Current() == script })

	onMain(t, func() {
		if p := s.JobList().Picked(); p != -1 {
			t.Errorf("picked %d after coming back, want the script", p)
		}
	})
}
