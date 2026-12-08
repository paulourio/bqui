//go:build darwin

package smoke

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// tempTablesScript creates stage, then looped inside a FOR loop (line 3,
// column 3), and ends with a query: the Temp Tables group lists stage,
// looped and <Result>. The fake backend runs it as a script whose child
// jobs create _script<job>.stage and return _script<job>.anon3.
const tempTablesScript = "CREATE TEMP TABLE stage AS SELECT 1 AS x;\n" +
	"FOR r IN (SELECT 1 AS n) DO\n" +
	"  CREATE OR REPLACE TEMP TABLE looped AS SELECT r.n;\n" +
	"END FOR;\n" +
	"SELECT x FROM stage;\n"

// tempTablesResult captures the Temp Tables group.
type tempTablesResult struct {
	Roots, Rows         []string
	GoTo                [2]int // where selecting looped sent the editor
	EditorFocused       bool
	Menu, ResultMenu    []string
	Copy, ResultCopy    string
	NoRun               string // the status after Preview before any run
	StageSchema         string // the inspector's object after Show Schema of stage
	StageSchemaSeg      int    // the inspector's segment after Show Schema of stage
	StagePreview        string // the inspector's object after Preview of stage
	ResultPreview       string // … of <Result>
	WantStage, WantAnon string
	ResultOnly          []string // SELECT 1: only its result
	Shot, Err           string
}

// tempTablesFlow opens a script with temp tables, clicks and previews its
// rows before and after a run.
func tempTablesFlow(s *ui.Shell, dir string) tempTablesResult {
	var r tempTablesResult

	w := s.Workbooks

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	lib := s.Workspace.Library()

	q, err := lib.CreateQuery(orig.Workbook, tempTablesScript)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	other, err := lib.CreateQuery(orig.Workbook, "SELECT 1;\n")
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer onMain(func() { s.OpenLibraryQuery(orig.Path) })

	want := []string{"stage", "looped", app.ResultTitle}

	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.OpenLibraryQuery(q.Path)
	})

	if !waitMain(loadTimeout, func() bool { return slices.Equal(w.TableGroup("temp"), want) }) {
		onMain(func() { r.Rows = w.TableGroup("temp") })
		r.Err = "the Temp Tables group never listed " + strings.Join(want, ", ")

		return r
	}

	var stage, looped, result uint64

	onMain(func() {
		r.Roots, r.Rows = w.RootTitles(), w.TableGroup("temp")
		stage, _ = w.TableRowID("temp", "stage")
		looped, _ = w.TableRowID("temp", "looped")
		result, _ = w.TableRowID("temp", app.ResultTitle)
		r.Menu, r.ResultMenu = menuTitles(w.TablesMenu(stage)), menuTitles(w.TablesMenu(result))
		r.Copy, r.ResultCopy = w.CopyRow(stage), w.CopyRow(result)

		r.Shot = "temp-tables.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		// A click on looped goes to its CREATE inside the loop.
		w.Outline.Focus()
		w.Outline.Select(looped)
	})
	waitMain(loadTimeout, func() bool {
		line, col := s.Editor.LastGoTo()

		return line == 3 && col == 3 && s.EditorFocused()
	})
	onMain(func() {
		r.GoTo[0], r.GoTo[1] = s.Editor.LastGoTo()
		r.EditorFocused = s.EditorFocused()
	})

	// Preview before any run says to run the query first.
	runTempItem := func(id uint64, title string) {
		onMain(func() {
			for _, it := range w.TablesMenu(id) {
				if it.Title == title {
					it.Run()
				}
			}
		})
	}

	runTempItem(stage, "Preview")
	waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Message().Text, "Run the query first") })
	onMain(func() { r.NoRun = s.Message().Text })

	run := waitRun(s, func() { s.RunSQL(tempTablesScript) })
	if run == nil || run.Snapshot().Job == nil {
		r.Err = "the script did not run"

		return r
	}

	job := run.Snapshot().Job.JobID
	r.WantStage = app.FakeProject + "._script" + job + ".stage"
	r.WantAnon = app.FakeProject + "._script" + job + ".anon3"

	// The run is in the query's history before Preview reads it.
	waitMain(loadTimeout, func() bool {
		runs, _, _ := s.Workspace.FileRuns(context.Background(), "")
		j, err := app.TempRunJob(runs)

		return err == nil && j.JobID == job
	})

	runTempItem(stage, "Show Schema")
	waitMain(loadTimeout, func() bool {
		return s.Inspector.Current().FullID() == r.WantStage && s.Inspector.TableLoaded() && s.Inspector.Segment() == 0
	})
	onMain(func() {
		r.StageSchema = s.Inspector.Current().FullID()
		r.StageSchemaSeg = s.Inspector.Segment()
	})

	runTempItem(stage, "Preview")
	waitMain(loadTimeout, func() bool { return s.Inspector.Current().FullID() == r.WantStage && s.Inspector.Segment() == 2 })
	onMain(func() { r.StagePreview = s.Inspector.Current().FullID() })

	runTempItem(result, "Preview")
	waitMain(loadTimeout, func() bool { return s.Inspector.Current().FullID() == r.WantAnon })
	onMain(func() { r.ResultPreview = s.Inspector.Current().FullID() })

	// A query without temp tables lists only its result.
	onMain(func() { s.OpenLibraryQuery(other.Path) })
	waitMain(loadTimeout, func() bool { return slices.Equal(w.TableGroup("temp"), []string{app.ResultTitle}) })
	onMain(func() { r.ResultOnly = append(w.TableGroup("temp"), w.TableNotes("temp")...) })

	return r
}

func tempTablesChecks(rep *Report, r tempTablesResult) {
	rep.check("temp-tables-rows", r.Err == "" && slices.Contains(r.Roots, "Temp Tables") &&
		slices.Equal(r.Rows, []string{"stage", "looped", app.ResultTitle}),
		"roots %q, Temp Tables rows %q %s", r.Roots, r.Rows, r.Err)
	rep.check("temp-tables-click", r.GoTo == [2]int{3, 3} && r.EditorFocused,
		"selecting looped sent the editor to %d:%d (want 3:3), editor focused %v", r.GoTo[0], r.GoTo[1], r.EditorFocused)
	rep.check("temp-tables-menu",
		slices.Equal(r.Menu, []string{"Show Schema", "Preview", "Go to Statement", "Copy Name"}) &&
			slices.Equal(r.ResultMenu, []string{"Show Schema", "Preview", "Go to Statement"}) && r.Copy == "stage" && r.ResultCopy == "",
		"stage menu %q copy %q; result menu %q copy %q", r.Menu, r.Copy, r.ResultMenu, r.ResultCopy)
	rep.check("temp-tables-no-run", r.NoRun == "Run the query first: stage is read from the last run",
		"Preview before a run: %q", r.NoRun)
	rep.check("temp-tables-schema", r.StageSchema == r.WantStage && r.StageSchemaSeg == 0 && r.WantStage != "",
		"stage schema %q (want %q), segment %d (want 0)", r.StageSchema, r.WantStage, r.StageSchemaSeg)
	rep.check("temp-tables-preview", r.StagePreview == r.WantStage && r.ResultPreview == r.WantAnon && r.WantStage != "",
		"stage previews %q (want %q), <Result> %q (want %q)", r.StagePreview, r.WantStage, r.ResultPreview, r.WantAnon)
	rep.check("temp-tables-result-only", slices.Equal(r.ResultOnly, []string{app.ResultTitle}),
		"SELECT 1 lists %q", r.ResultOnly)
}
