//go:build darwin

package smoke

import (
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// Statement sorts edit the middle statement of this script: its second
// statement spans two lines and returns 40 fake orders, so its edits add
// a pipe step on a new line and move the statements after it down.
const (
	sortScriptHead = "CREATE TEMP TABLE smoke_s AS SELECT 1 AS x;\n"
	sortScriptMid  = "SELECT order_id, total\nFROM orders LIMIT 40"
	sortScriptTail = ";\nSELECT 3 AS y LIMIT 2;\nSELECT 4 AS z LIMIT 2;\n"
	sortScriptDoc  = sortScriptHead + sortScriptMid + sortScriptTail
	// sortServerLimit makes 40 rows too many to sort on this Mac.
	sortServerLimit = 10
)

// scriptSortResult captures sorts of a script statement's result.
type scriptSortResult struct {
	precond

	Err                     string
	AscText, DescText       string
	DescFirst               string
	DescPicked              int
	DescHeld                bool
	Tint                    [2]int
	ServerShown             bool
	ServerFirst             string
	ServerPicked            int
	ServerHeld              bool
	ServerText              string
	JobsModeText, JobsFirst string
	ControlText             string
	ControlSorted           bool
	LoopRefusal             string
	LoopUnedited            bool
}

// scriptSortFlow sorts statement 2's result, on this Mac then on the
// server: the grid sorts, the tree keeps statement 2 and the script, and
// only statement 2's text in the editor changes. With sort edits for
// server sorts only, a local sort leaves the query; a script run not
// from the editor never edits it.
func scriptSortFlow(s *ui.Shell) scriptSortResult {
	var r scriptSortResult

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	q, err := s.Workspace.Library().CreateQuery(orig.Workbook, sortScriptDoc)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer func() {
		onMain(func() {
			s.Results.SetSortLimits(0)
			s.Results.SetSortConfirm(nil)
			s.SetSortEditsMode(app.SortEditsAlways)
			s.OpenLibraryQuery(orig.Path)
		})
	}()

	onMain(func() {
		s.OpenLibraryQuery(q.Path)
		s.SelectTab(ui.TabResults)
		s.SetSortEditsMode(app.SortEditsAlways)
	})

	run := runEditorWhole(s, sortScriptDoc)
	if run == nil {
		r.Err = "the script did not run"

		return r
	}

	r.wait("scriptSortFlow: s.JobList().Picked() == 3", func() bool { return s.JobList().Picked() == 3 })

	if !pickStatement2(s) {
		r.Err = "statement 2 never showed its rows"

		return r
	}

	sqlIs := func(want string) func() bool { return func() bool { return s.Workspace.Tab().SQL == want } }
	sortBy := func(col, item string) {
		onMain(func() { s.Results.RunHeaderMenuItem(s.Results.ColumnIndex(col), item) })
	}

	asc := sortScriptHead + sortScriptMid + "\n|> ORDER BY total" + sortScriptTail
	desc := sortScriptHead + sortScriptMid + "\n|> ORDER BY total DESC" + sortScriptTail

	sortBy("total", "Sort Ascending")
	r.wait("scriptSortFlow wait 1", sqlIs(asc))
	onMain(func() { r.AscText = s.Workspace.Tab().SQL })
	sortBy("total", "Sort Descending")
	r.wait("scriptSortFlow wait 2", sqlIs(desc))
	onMain(func() {
		r.DescText, r.DescFirst = s.Workspace.Tab().SQL, plainNumber(firstCell(s, "total"))
		r.DescPicked, r.DescHeld = s.JobList().Picked(), s.HeldRun() == run
	})

	// Statement 3 moved down a line: its tint follows.
	pickNode(s, 2)
	r.wait("scriptSortFlow: line, _ := s.Editor.LastStatementTint(); return line == 5", func() bool { line, _ := s.Editor.LastStatementTint(); return line == 5 })
	onMain(func() { r.Tint[0], r.Tint[1] = s.Editor.LastStatementTint() })

	scriptSortServer(s, run, &r)
	scriptSortControls(s, &r)
	scriptSortLoop(s, &r)

	return r
}

// pickStatement2 picks statement 2 and waits for its 40 rows.
func pickStatement2(s *ui.Shell) bool {
	pickNode(s, 1)

	return waitMain(loadTimeout, func() bool {
		n, _ := s.Results.LoadedRows()

		return shownDone(s, s.StatementJob(1)) && n == 40
	})
}

// scriptSortServer sorts statement 2 again, past the local limit: the
// server re-sorts its table, statement 2 stays picked, and the query's
// statement 2 takes the new order.
func scriptSortServer(s *ui.Shell, run *app.Run, r *scriptSortResult) {
	if !pickStatement2(s) {
		r.Err = "statement 2 never showed its rows again"

		return
	}

	id := -1

	onMain(func() {
		s.Results.SetSortLimits(sortServerLimit)
		s.Results.SetSortConfirm(func(int64) bool { return true })
		id = s.Results.ColumnIndex("order_id")
		s.Results.RunHeaderMenuItem(id, "Sort Descending")
	})

	r.ServerShown = shownSort(s.Results, results.SortBy(id, true))
	r.wait("scriptSortServer: strings.Contains(s.Workspace.Tab().SQL, \"order_id DESC\")", func() bool { return strings.Contains(s.Workspace.Tab().SQL, "order_id DESC") })
	onMain(func() {
		r.ServerFirst = plainNumber(firstCell(s, "order_id"))
		r.ServerPicked, r.ServerHeld = s.JobList().Picked(), s.HeldRun() == run
		r.ServerText = s.Workspace.Tab().SQL
		s.Results.SetSortLimits(0)
	})
}

// scriptSortControls: sort edits for server sorts only leave the query
// on a local sort; a script run not from the editor never edits it.
func scriptSortControls(s *ui.Shell, r *scriptSortResult) {
	if !pickStatement2(s) {
		return
	}

	var before string

	onMain(func() {
		before = s.Workspace.Tab().SQL
		s.SetSortEditsMode(app.SortEditsJobs)
		s.Results.RunHeaderMenuItem(s.Results.ColumnIndex("total"), "Sort Ascending")
	})
	r.wait("scriptSortControls: key, _ := s.Results.SortState(); return key.On", func() bool { key, _ := s.Results.SortState(); return key.On })
	time.Sleep(settleDelay)
	onMain(func() {
		r.JobsModeText, r.JobsFirst = strings.TrimPrefix(s.Workspace.Tab().SQL, before), plainNumber(firstCell(s, "total"))
		s.SetSortEditsMode(app.SortEditsAlways)
	})

	runQuery(s, sortScriptDoc)
	r.wait("scriptSortControls: s.JobList().Picked() == 3", func() bool { return s.JobList().Picked() == 3 })

	if !pickStatement2(s) {
		return
	}

	onMain(func() {
		before = s.Workspace.Tab().SQL
		s.Results.RunHeaderMenuItem(s.Results.ColumnIndex("total"), "Sort Descending")
	})
	r.wait("scriptSortControls: key, _ := s.Results.SortState(); return key.On && key.Desc", func() bool { key, _ := s.Results.SortState(); return key.On && key.Desc })
	time.Sleep(settleDelay)
	onMain(func() {
		r.ControlText = strings.TrimPrefix(s.Workspace.Tab().SQL, before)
		key, _ := s.Results.SortState()
		r.ControlSorted = key.On && key.Desc
	})
}

// scriptSortLoop sorts a run of a statement the loop fixture runs three
// times: the query is left alone, and the status says why.
func scriptSortLoop(s *ui.Shell, r *scriptSortResult) {
	if runEditorWhole(s, loopHandledDoc) == nil {
		return
	}

	r.wait("scriptSortLoop: s.JobList().Picked() == 9", func() bool { return s.JobList().Picked() == 9 })
	onMain(func() {
		s.JobList().Outline().Expand(s.JobList().GroupItem(0), false)
		s.JobList().Outline().Select(s.JobList().Item(3))
	})
	r.wait("scriptSortLoop: s.JobList().Picked() == 3 && firstCell(s, \"odd\") == \"3\"", func() bool { return s.JobList().Picked() == 3 && firstCell(s, "odd") == "3" })

	var before string

	onMain(func() {
		before = s.Workspace.Tab().SQL
		s.Results.RunHeaderMenuItem(s.Results.ColumnIndex("odd"), "Sort Descending")
	})
	r.wait("scriptSortLoop: strings.HasPrefix(s.Message().Text, \"Query not changed\")", func() bool { return strings.HasPrefix(s.Message().Text, "Query not changed") })
	onMain(func() {
		r.LoopRefusal = s.Message().Text
		r.LoopUnedited = s.Workspace.Tab().SQL == before
	})
}

// plainNumber is a grid value without digit grouping.
func plainNumber(s string) string {
	return strings.NewReplacer(",", "", "\u00a0", "", " ", "").Replace(s)
}

func scriptSortChecks(rep *Report, r scriptSortResult) {
	r.checkPreconditions(rep, "script-sort")

	asc := sortScriptHead + sortScriptMid + "\n|> ORDER BY total" + sortScriptTail
	desc := sortScriptHead + sortScriptMid + "\n|> ORDER BY total DESC" + sortScriptTail

	rep.check("script-sort-local", r.Err == "" && r.AscText == asc && r.DescText == desc && r.DescFirst != "" &&
		r.DescPicked == 1 && r.DescHeld,
		"statement 2 ▲ %q, ▼ %q (first total %q), picked %d, script held %v %s",
		r.AscText, r.DescText, r.DescFirst, r.DescPicked, r.DescHeld, r.Err)
	rep.check("script-sort-tint", r.Tint == [2]int{5, 5}, "statement 3 after the edits tints lines %v (want 5–5)", r.Tint)
	rep.check("script-sort-server", r.ServerShown && r.ServerFirst == "40" && r.ServerPicked == 1 && r.ServerHeld &&
		strings.HasPrefix(r.ServerText, sortScriptHead+sortScriptMid+"\n|> ORDER BY order_id DESC") &&
		strings.HasSuffix(r.ServerText, sortScriptTail),
		"server ▼ order_id: shown %v, first %q, picked %d, script held %v, query %q",
		r.ServerShown, r.ServerFirst, r.ServerPicked, r.ServerHeld, r.ServerText)
	rep.check("script-sort-controls", r.JobsModeText == "" && r.JobsFirst != "" && r.ControlText == "" && r.ControlSorted,
		"jobs mode, local sort: query change %q; a run not from the editor: change %q, sorted %v",
		r.JobsModeText, r.ControlText, r.ControlSorted)
	rep.check("script-sort-loop", r.LoopRefusal == "Query not changed: "+app.ReasonStatementInLoop && r.LoopUnedited,
		"sort of a run in a loop: %q, query unchanged %v", r.LoopRefusal, r.LoopUnedited)
}
