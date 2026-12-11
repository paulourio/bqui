//go:build darwin

package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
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
		l = newJobList(func(n treeNode) { picked = append(picked, n.stmt); l.SelectNode(n) })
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

// editorViewLine returns the top visible 1-based line from a Monaco view state.
func editorViewLine(state string) int {
	var v struct {
		ViewState struct {
			FirstPosition struct {
				LineNumber int `json:"lineNumber"`
			} `json:"firstPosition"`
		} `json:"viewState"`
	}

	_ = json.Unmarshal([]byte(state), &v)

	return v.ViewState.FirstPosition.LineNumber
}

// flushEditor waits for pending JS view and cursor reports to reach Go.
func flushEditor(t *testing.T, s *Shell) {
	t.Helper()

	done := make(chan struct{})
	onMain(t, func() { s.Editor.Flush(func() { close(done) }) })

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("editor flush timed out")
	}
}

// buildTallScript creates a 4-statement script where each statement spans
// roughly 30 lines so scrolling to statement 2..4 requires real viewport motion.
func buildTallScript() (sql string, startLines [4]int) {
	var b strings.Builder

	line := 1
	for i := range 4 {
		startLines[i] = line

		if i < 3 {
			fmt.Fprintf(&b, "CREATE TEMP TABLE tall_%d AS\nSELECT\n", i+1)
		} else {
			b.WriteString("SELECT\n  0 AS head,\n")
		}

		line += 2

		for k := 1; k <= 27; k++ {
			fmt.Fprintf(&b, "  %d AS c%d,\n", k, k)
			line++
		}

		fmt.Fprintf(&b, "  %d AS last_col;\n", i+1)
		line++
	}

	return b.String(), startLines
}

// Clicking a statement in the job tree scrolls the editor near the top of that
// statement without stealing keyboard focus from the tree; re-clicking scrolls
// back without reloading the statement's run; double-clicking focuses the
// editor; programmatic end-pick, detached Results windows, and edited-away
// queries leave the editor alone.
func TestJobPickRevealsStatementInEditor(t *testing.T) {
	scriptSQL, startLines := buildTallScript()

	s, a, _ := newPanesShell(t, &app.FakeBackend{})
	if err := os.WriteFile(a, []byte(scriptSQL), 0o600); err != nil {
		t.Fatal(err)
	}

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	openOnMain(t, s, a)

	var script *app.Run

	onMain(t, func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.RunSQL(scriptSQL)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.HeldRun() == script && s.JobList().Picked() == 3 })
	settle(t)

	// Programmatic end-pick must not move the editor.
	onMain(t, func() {
		if l, c := s.Editor.LastGoTo(); l != 0 || c != 0 {
			t.Errorf("auto end-pick moved editor to %d:%d, want untouched", l, c)
		}
	})

	// Selecting statement 3 scrolls it near the top while keeping keyboard
	// focus in the job tree.
	onMain(t, func() {
		layoutContent(s)
		s.JobList().Outline().Focus()
		s.JobList().Outline().Select(s.JobList().Item(2))
	})

	waitMain(t, "statement 3 reveal", func() bool {
		l, c := s.Editor.LastGoTo()

		return l == startLines[2] && c == 1
	})
	flushEditor(t, s)

	var stmt3Run *app.Run

	onMain(t, func() {
		stmt3Run = s.Results.Current()

		if !s.JobList().Outline().Focused() {
			t.Error("single click on job tree statement stole focus from the job tree")
		}

		firstLine := editorViewLine(s.Layout().ViewState(s.Workspace.DocKey()))
		if firstLine < startLines[2]-15 || firstLine > startLines[2] {
			t.Errorf("viewport first line = %d after clicking statement 3 (starts line %d), want near top", firstLine, startLines[2])
		}

		// Scroll editor away to line 1, then re-click statement 3.
		s.Editor.Reveal(1, 1)
	})
	flushEditor(t, s)

	var resetFirst int

	onMain(t, func() {
		resetFirst = editorViewLine(s.Layout().ViewState(s.Workspace.DocKey()))
		s.JobList().Outline().Focus()
		appkit.ClickItem(s.JobList().Outline(), s.JobList().Item(2), 1, 0)
	})

	if resetFirst != 1 {
		t.Fatalf("reset scroll failed: first line = %d, want 1", resetFirst)
	}

	waitMain(t, "statement 3 re-click reveal", func() bool {
		l, c := s.Editor.LastGoTo()

		return l == startLines[2] && c == 1
	})
	flushEditor(t, s)

	onMain(t, func() {
		if s.Results.Current() != stmt3Run {
			t.Error("re-clicking statement 3 reloaded its run")
		}

		if !s.JobList().Outline().Focused() {
			t.Error("re-clicking statement 3 stole focus from the job tree")
		}

		firstLine := editorViewLine(s.Layout().ViewState(s.Workspace.DocKey()))
		if firstLine < startLines[2]-15 || firstLine > startLines[2] {
			t.Errorf("viewport first line = %d after re-clicking statement 3 (starts line %d), want near top", firstLine, startLines[2])
		}

		// Double-clicking the script root does nothing; double-clicking
		// statement 2 moves keyboard focus to the editor.
		ov := s.JobList().Outline().View
		if objc.Send[objc.SEL](ov, "doubleAction") == 0 || objc.Msg(ov, "target") == objc.Nil {
			t.Error("job list outline missing doubleAction wiring")
		}

		s.JobList().doubleClicked(s.JobList().Item(-1))
		if s.Editor.HasFirstResponder() {
			t.Error("double-clicking script root focused editor")
		}

		s.JobList().doubleClicked(s.JobList().Item(1))
	})

	waitMain(t, "statement 2 double-click goto", func() bool {
		l, c := s.Editor.LastGoTo()

		return l == startLines[1] && c == 1 && s.Editor.HasFirstResponder()
	})
	flushEditor(t, s)

	onMain(t, func() {
		firstLine := editorViewLine(s.Layout().ViewState(s.Workspace.DocKey()))
		if firstLine < startLines[1]-15 || firstLine > startLines[1] {
			t.Errorf("viewport first line = %d after double-clicking statement 2 (starts line %d), want near top", firstLine, startLines[1])
		}
	})

	// Detached ResultsWindow picks must not move the opener's editor.
	var w *ResultsWindow

	onMain(t, func() {
		w = s.openResultsWindowFor(script, TabResults)
	})

	if w == nil {
		t.Fatal("no results window for script")
	}

	waitMain(t, "results window tree", func() bool { return len(w.JobList().Rows()) == 5 && w.pick.finalLoaded })

	onMain(t, func() { w.JobList().Outline().Select(w.JobList().Item(0)) })
	waitMain(t, "results window pick", func() bool { return w.JobList().Picked() == 0 })
	settle(t)

	onMain(t, func() {
		if l, c := s.Editor.LastGoTo(); l != startLines[1] || c != 1 {
			t.Errorf("detached ResultsWindow pick moved opener editor to %d:%d, want %d:1", l, c, startLines[1])
		}

		w.Close()
	})

	// When the open query no longer holds the script, clicking a statement
	// silently leaves the editor alone without showing an error status.
	onMain(t, func() { s.Editor.ReplaceText(s.Workspace.DocKey(), "SELECT 999;\n") })
	waitMain(t, "edited doc", func() bool { return s.Workspace.Tab().SQL == "SELECT 999;\n" })

	onMain(t, func() {
		s.Editor.Reveal(1, 1)
		s.JobList().Outline().Select(s.JobList().Item(0))
	})
	waitMain(t, "statement 1 picked after edit", func() bool { return s.JobList().Picked() == 0 })
	settle(t)

	onMain(t, func() {
		if l, c := s.Editor.LastGoTo(); l != 1 || c != 1 {
			t.Errorf("edited-away query moved editor to %d:%d, want 1:1", l, c)
		}

		if got := s.Message().Text; got == noStatementHere {
			t.Errorf("clicking statement on edited query showed error status %q", got)
		}
	})
}

// Clicking and re-clicking a repeated-statement group row reveals its statement
// without stealing focus, and double-clicking focuses the editor there.
func TestJobPickGroupRevealsStatement(t *testing.T) {
	const loopDoc = "-- fake-fixture: loop-handled\n" +
		"DECLARE i INT64 DEFAULT 0;\nLOOP\n  SET i = i + 1;\n  IF MOD(i, 2) = 0 THEN CONTINUE; END IF;\n" +
		"  SELECT i AS odd;\n  BEGIN\n    SELECT ERROR(CONCAT('boom ', CAST(i AS STRING))) AS e;\n  EXCEPTION WHEN ERROR THEN\n" +
		"    SELECT @@error.message AS handled;\n  END;\n  IF i >= 5 THEN BREAK; END IF;\nEND LOOP;\nSELECT 'after' AS done;\n"

	s, a, _ := newPanesShell(t, &app.FakeBackend{})
	if err := os.WriteFile(a, []byte(loopDoc), 0o600); err != nil {
		t.Fatal(err)
	}

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	openOnMain(t, s, a)

	onMain(t, func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.RunSQL(loopDoc)
	})

	waitMain(t, "loop-handled tree", func() bool { return s.pick.finalLoaded && len(app.GroupStatements(s.pick.script)) == 4 })

	// Group 1 is the repeated statement at line 8, column 5.
	onMain(t, func() {
		layoutContent(s)
		s.JobList().Outline().Focus()
		s.JobList().Outline().Select(s.JobList().GroupItem(1))
	})

	waitMain(t, "group 1 reveal", func() bool {
		l, c := s.Editor.LastGoTo()

		return l == 8 && c == 5
	})

	onMain(t, func() {
		if !s.JobList().Outline().Focused() {
			t.Error("single click on group stole focus from the job tree")
		}

		// Reset and re-click group 1.
		s.Editor.Reveal(1, 1)
		s.JobList().Outline().Focus()
		appkit.ClickItem(s.JobList().Outline(), s.JobList().GroupItem(1), 1, 0)
	})

	waitMain(t, "group 1 re-click reveal", func() bool {
		l, c := s.Editor.LastGoTo()

		return l == 8 && c == 5
	})

	// Double-click group 0 (line 6, col 3) to focus editor.
	onMain(t, func() {
		s.JobList().doubleClicked(s.JobList().GroupItem(0))
	})

	waitMain(t, "group 0 double-click goto", func() bool {
		l, c := s.Editor.LastGoTo()

		return l == 6 && c == 3 && s.Editor.HasFirstResponder()
	})
}
