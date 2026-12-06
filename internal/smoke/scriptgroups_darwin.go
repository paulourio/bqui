//go:build darwin

package smoke

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// loopHandledDoc runs as the fake's loop-handled fixture: a LOOP with
// BREAK, CONTINUE, RETURN and a SELECT that fails three times, each
// failure caught by an EXCEPTION handler, then a SELECT after the loop.
const loopHandledDoc = "-- fake-fixture: loop-handled\n" +
	"DECLARE i INT64 DEFAULT 0;\nLOOP\n  SET i = i + 1;\n  IF MOD(i, 2) = 0 THEN CONTINUE; END IF;\n" +
	"  SELECT i AS odd;\n  BEGIN\n    SELECT ERROR(CONCAT('boom ', CAST(i AS STRING))) AS e;\n  EXCEPTION WHEN ERROR THEN\n" +
	"    SELECT @@error.message AS handled;\n  END;\n  IF i >= 5 THEN BREAK; END IF;\nEND LOOP;\nSELECT 'after' AS done;\n"

// loop150Doc runs as the fake's loop-150 fixture: a 150-turn FOR loop.
const loop150Doc = "-- fake-fixture: loop-150\n" +
	"FOR r IN (SELECT n FROM UNNEST(GENERATE_ARRAY(1, 150)) AS n) DO\n  SELECT r.n AS i;\n" +
	"  IF (SELECT COUNT(*) FROM UNNEST([r.n])) > 0 THEN SELECT 1; END IF;\nEND FOR;\n\n\nSELECT 'done' AS d;\n"

// scriptGroupsResult captures statements a script runs several times.
type scriptGroupsResult struct {
	Err             string
	Top             []string // the tree's top-level labels after the root
	RootSymbol      string
	ErrorSymbol     string
	ErrorNote       string
	EndPicked       int
	EndShows        string
	GroupListing    int
	GroupStatus     []string
	GroupJSON       int
	GroupChart      string
	GroupInfo       string
	OddRun2         string
	OddRun2Picked   int
	OddRun2Expanded bool
	LoopTop         []string
	LoopRun37       string
	LoopRun37Label  string
}

// topLabels are the tree's labels outside groups, the root first.
func topLabels(s *ui.Shell) []string {
	var out []string

	for _, r := range s.JobList().Rows() {
		if r.InGroup < 0 {
			out = append(out, r.Label)
		}
	}

	return out
}

// firstCell is the first row's text in column col of Results.
func firstCell(s *ui.Shell, col string) string {
	return cell(s.Results, s.Results.ColumnIndex(col)).Text
}

// runEditorWhole runs the whole document text from the editor and waits
// for its end.
func runEditorWhole(s *ui.Shell, text string) *app.Run {
	var before *app.Run

	onMain(func() {
		before = s.Results.Current()
		s.Editor.SetTextAt(text, 0, 0)
	})
	time.Sleep(settleDelay)
	onMain(func() { s.Editor.RequestRun(false) })

	var run *app.Run

	if !waitMain(runTimeout, func() bool { run = s.Results.Current(); return run != nil && run != before }) {
		return nil
	}

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
		return nil
	}

	return run
}

// scriptGroupsFlow runs the loop fixtures: their repeated statements
// group in the tree, a group picks a listing of its runs, a run its own
// rows.
func scriptGroupsFlow(s *ui.Shell) scriptGroupsResult {
	var r scriptGroupsResult

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	q, err := s.Workspace.Library().CreateQuery(orig.Workbook, loopHandledDoc)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer onMain(func() { s.OpenLibraryQuery(orig.Path) })
	onMain(func() { s.OpenLibraryQuery(q.Path); s.SelectTab(ui.TabResults) })

	if runEditorWhole(s, loopHandledDoc) == nil {
		r.Err = "the loop script did not run"

		return r
	}

	// The end picks the last job: SELECT 'after'.
	waitMain(loadTimeout, func() bool { return s.JobList().Picked() == 9 && firstCell(s, "done") == "after" })
	onMain(func() {
		r.Top, r.EndPicked, r.EndShows = topLabels(s), s.JobList().Picked(), firstCell(s, "done")
		r.RootSymbol = s.JobList().Symbol(0)

		for i, row := range s.JobList().Rows() {
			if strings.Contains(row.Label, "ERROR(") && row.Group >= 0 {
				r.ErrorSymbol, r.ErrorNote = s.JobList().Symbol(i), row.Note
			}
		}
	})

	scriptGroupPick(s, &r)
	scriptGroupRun(s, &r)
	scriptLoop150(s, &r)
	settleTargets()

	return r
}

// scriptGroupPick picks the failing SELECT's group: the listing narrows
// to its three runs.
func scriptGroupPick(s *ui.Shell, r *scriptGroupsResult) {
	l := s.Listing()

	onMain(func() { s.JobList().Outline().Select(s.JobList().GroupItem(1)) })
	waitMain(loadTimeout, func() bool { return l.Shown() && l.Plan.Rows() == 3 })
	onMain(func() {
		r.GroupListing = l.Plan.Rows()
		for i := range r.GroupListing {
			r.GroupStatus = append(r.GroupStatus, l.Plan.CellText(i, "status").Text)
		}

		r.GroupJSON, r.GroupChart = l.JSONLines(), l.ChartNote()
		r.GroupInfo, _ = s.Job.Value("Runs")
	})
}

// scriptGroupRun picks the odd SELECT's second run (statement 4): its
// own rows.
func scriptGroupRun(s *ui.Shell, r *scriptGroupsResult) {
	onMain(func() {
		s.JobList().Outline().Expand(s.JobList().GroupItem(0), false)
		s.JobList().Outline().Select(s.JobList().Item(3))
	})
	waitMain(loadTimeout, func() bool { return s.JobList().Picked() == 3 && firstCell(s, "odd") == "3" })
	onMain(func() {
		r.OddRun2, r.OddRun2Picked, r.OddRun2Expanded = firstCell(s, "odd"), s.JobList().Picked(), s.JobList().IsExpanded(0)
	})
}

// scriptLoop150 runs the 150-turn loop: two groups of 150 runs, and the
// 37th turn's SELECT shows its own row.
func scriptLoop150(s *ui.Shell, r *scriptGroupsResult) {
	if runEditorWhole(s, loop150Doc) == nil {
		r.Err = "the 150-turn loop did not run"

		return
	}

	waitMain(loadTimeout, func() bool { return len(topLabels(s)) == 5 && s.JobList().Picked() == 301 })
	onMain(func() {
		r.LoopTop = topLabels(s)
		// Statement 2 + 2·36: the 37th turn's SELECT.
		s.JobList().Outline().Expand(s.JobList().GroupItem(1), false)
		s.JobList().Outline().Select(s.JobList().Item(73))
	})
	waitMain(loadTimeout, func() bool { return s.JobList().Picked() == 73 && firstCell(s, "i") == "37" })
	onMain(func() {
		r.LoopRun37 = firstCell(s, "i")
		for _, row := range s.JobList().Rows() {
			if row.Stmt == 73 {
				r.LoopRun37Label = row.Label
			}
		}
	})
}

func scriptGroupsChecks(rep *Report, r scriptGroupsResult) {
	wantTop := []string{
		"×3  SELECT i AS odd", "×3  SELECT ERROR(CONCAT('boom ', CAST(i AS STRING))) AS e",
		"×3  SELECT @@error.message AS handled", "10  SELECT 'after' AS done",
	}
	rep.check("script-groups-tree", r.Err == "" && len(r.Top) == 5 && slices.Equal(r.Top[1:], wantTop) &&
		r.RootSymbol == "checkmark.circle" && r.ErrorSymbol == "exclamationmark.circle" && r.ErrorNote == "3 failed",
		"tree %q, root %q, ERROR group %q %q %s", r.Top, r.RootSymbol, r.ErrorSymbol, r.ErrorNote, r.Err)
	rep.check("script-groups-end", r.EndPicked == 9 && r.EndShows == "after",
		"end pick %d showing %q", r.EndPicked, r.EndShows)
	boom := len(r.GroupStatus) == 3
	for i, st := range r.GroupStatus {
		boom = boom && strings.HasPrefix(st, fmt.Sprintf("#%d of 3", i+1)) && strings.Contains(st, fmt.Sprintf("boom %d", 2*i+1))
	}
	rep.check("script-groups-pick", r.GroupListing == 3 && boom && r.GroupJSON == 3 &&
		r.GroupChart == "Pick a statement to chart its results." && r.GroupInfo == "3",
		"ERROR group: %d listing rows %q, JSON %d lines, Chart %q, Job info runs %q",
		r.GroupListing, r.GroupStatus, r.GroupJSON, r.GroupChart, r.GroupInfo)
	rep.check("script-groups-run", r.OddRun2 == "3" && r.OddRun2Picked == 3 && r.OddRun2Expanded,
		"odd run #2: odd = %q, picked %d, group expanded %v", r.OddRun2, r.OddRun2Picked, r.OddRun2Expanded)
	rep.check("script-groups-loop", len(r.LoopTop) == 5 && strings.HasPrefix(r.LoopTop[2], "×150  ") &&
		strings.HasPrefix(r.LoopTop[3], "×150  ") && r.LoopRun37 == "37" && strings.HasPrefix(r.LoopRun37Label, "#37 of 150"),
		"150 turns: tree %q; turn 37 shows i = %q (%q)", r.LoopTop, r.LoopRun37, r.LoopRun37Label)
}
