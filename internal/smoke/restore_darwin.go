//go:build darwin

package smoke

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// Restore test phases (bqui --smoke-test=DIR --smoke-restore=PHASE). save
// sets up a layout on fresh state and quits; check relaunches on that state
// and verifies it came back; safe relaunches after a simulated crash at
// launch and verifies the data-loading parts were skipped.
const (
	RestoreSave  = "save"
	RestoreCheck = "check"
	RestoreSafe  = "safe"
)

const (
	restoreExpectFile = "restore-expect.json"
	restoreLines      = 240
	restoreCursorLine = 180 // 1-based
	restoreTable      = "bigquery-public-data.samples.shakespeare"
	lateEditMarker    = "-- typed right before switching"
	editorSplit       = 210.0
	inspectorSplit    = 330.0
	splitTolerance    = 1.5
	restoreSettle     = 1500 * time.Millisecond
)

// restoreExpect is what the save phase left for the later phases.
type restoreExpect struct {
	Query        string  `json:"query"` // the query open at quit
	Other        string  `json:"other"` // another query
	QueryID      string  `json:"queryId"`
	JobID        string  `json:"jobId"` // the results shown at quit
	EditorHeight float64 `json:"editorHeight"`
	Inspector    float64 `json:"inspector"`
}

// quitColumn is where the save phase moves the cursor right before
// quitting (1-based): only the quit-time flush can save it.
const quitColumn = 7

// StartRestore runs a restore test phase (from a worker goroutine) and
// calls done on the main thread.
func StartRestore(s *ui.Shell, dir, phaseName string, done func(error)) {
	rep := &Report{
		GoVersion: runtime.Version(), Arch: runtime.GOARCH, OSVersion: appkit.OSVersion(),
		ObjcSafe: objc.SafeMode(),
	}

	ready := s.Editor.WaitReady(editorReadyTimeout)
	rep.check("restore-editor-ready", ready, "Monaco ready: %v", ready)

	if ready {
		switch phaseName {
		case RestoreSave:
			restoreSave(s, dir, rep)
		case RestoreCheck:
			restoreCheck(s, dir, rep)
		case RestoreSafe:
			restoreSafeCheck(s, dir, rep)
		case RestoreMigrate:
			restoreMigrateCheck(s, dir, rep)
		default:
			rep.check("restore-phase", false, "unknown phase %q", phaseName)
		}
	}

	err := writeJSON(filepath.Join(dir, "report-restore-"+phaseName+".json"), rep)
	if err == nil && rep.Failed > 0 {
		err = fmt.Errorf("%w: %d of %d", ErrChecksFailed, rep.Failed, len(rep.Checks))
	}

	onMain(func() { done(err) })
}

func restoreText() string {
	var b strings.Builder

	for i := 1; i <= restoreLines; i++ {
		fmt.Fprintf(&b, "SELECT %d AS line_%d;\n", i, i)
	}

	// A table for the Referenced Tables group after relaunch.
	b.WriteString("SELECT word FROM `" + restoreTable + "`;\n")

	return b.String()
}

// restoreSave builds the layout the check phase expects, through the same
// calls the UI makes, then quits.
func restoreSave(s *ui.Shell, dir string, rep *Report) {
	var exp restoreExpect

	first, ok := s.Workspace.CurrentQuery()
	if !ok {
		rep.check("restore-save-query", false, "no open query")

		return
	}

	long, err := s.Workspace.Library().CreateQuery(first.Workbook, restoreText())
	if err != nil {
		rep.check("restore-save-query", false, "%v", err)

		return
	}

	exp.Query, exp.Other = long.Path, first.Path

	// Open the long query and scroll to a line near its end.
	onMain(func() { s.OpenLibraryQuery(long.Path) })
	time.Sleep(settleDelay)
	onMain(func() { s.Editor.GoTo(restoreCursorLine, 3) })

	gotCursor := waitMain(loadTimeout, func() bool { return s.Workspace.Tab().CursorLine == restoreCursorLine-1 })
	rep.check("restore-save-cursor", gotCursor, "cursor line %d", s.Workspace.Tab().CursorLine+1)

	exp.QueryID = s.Workspace.FileID()

	// Type and switch away within the edit debounce: the page flushes the
	// edit, tagged with the long query's key, and it is saved there.
	onMain(func() {
		s.Editor.InsertText(lateEditMarker + "\n")
		s.OpenLibraryQuery(first.Path)
	})

	lateSaved := waitMain(loadTimeout, func() bool {
		_, body, err := store.ReadQuery(long.Path)

		return err == nil && strings.Contains(body, lateEditMarker)
	})
	rep.check("restore-late-edit", lateSaved, "keystrokes made just before a switch saved to their query: %v", lateSaved)

	hasView := waitMain(loadTimeout, func() bool { return firstVisibleLine(s.Layout().ViewState(exp.QueryID)) > 1 })
	rep.check("restore-save-view-state", hasView, "view state recorded on switch: %v", hasView)

	// Switching back restores the cursor from the view state (the plain
	// cursor of a freshly opened file would be line 1).
	onMain(func() { s.OpenLibraryQuery(long.Path) })

	back := waitMain(loadTimeout, func() bool { return s.Workspace.Tab().CursorLine == restoreCursorLine })
	rep.check("restore-switch-cursor", back, "cursor after switching back on line %d, want %d (below the inserted line)",
		s.Workspace.Tab().CursorLine+1, restoreCursorLine+1)

	// Moving the cursor alone does not resend the text.
	_, textBefore, _ := s.Editor.Reports()
	onMain(func() { s.Editor.GoTo(10, 1) })
	time.Sleep(settleDelay)
	onMain(func() { s.Editor.GoTo(restoreCursorLine+1, 3) })
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().CursorLine == restoreCursorLine })

	_, textAfter, _ := s.Editor.Reports()
	rep.check("restore-cursor-only-reports", textAfter == textBefore, "cursor moves sent the text %d times", textAfter-textBefore)

	restoreSaveStyles(s, rep)
	restoreSaveLayout(s, rep, &exp)

	time.Sleep(restoreSettle) // let the view state debounce fire

	if err := writeJSON(filepath.Join(dir, restoreExpectFile), exp); err != nil {
		rep.check("restore-save-expect", false, "%v", err)
	}

	// The last move is still inside the page's debounce when the app quits.
	onMain(func() { s.Editor.GoTo(restoreCursorLine+1, quitColumn) })
}

func restoreSaveLayout(s *ui.Shell, rep *Report, exp *restoreExpect) {
	// Results of a past job (fake job IDs from runs do not survive a
	// relaunch; the seeded history does).
	seed := bq.JobRef{Project: app.FakeProject, JobID: "job_seed_001", Location: "US"}

	run := waitRun(s, func() { s.ShowRun(s.Runner.OpenJob(seed)) })
	if run != nil && run.Snapshot().State == app.RunDone {
		exp.JobID = seed.JobID
	}

	rep.check("restore-save-run", exp.JobID != "", "job %q", exp.JobID)

	// Explorer: expand a project and a dataset, inspect a table.
	m, out := s.Explorer.Model, s.Explorer.Outline

	var pub, samples uint64

	onMain(func() {
		s.SelectSidebar(ui.SidebarExplorer)
		pub, _ = m.Find("bigquery-public-data", "", "")
		out.Expand(pub, false)
	})
	waitMain(loadTimeout, func() bool { return m.Loaded(pub) })
	onMain(func() {
		samples, _ = m.Find("bigquery-public-data", "samples", "")
		out.Expand(samples, false)
	})
	waitMain(loadTimeout, func() bool { return m.Loaded(samples) })

	onMain(func() {
		if id, ok := m.Find("bigquery-public-data", "samples", "shakespeare"); ok {
			info, _ := m.Info(id)
			s.Inspector.Show(info)
			s.Inspector.SelectSegment(1) // Details
		}

		// Drag Type to the front: moveColumn posts the same notification
		// as a header drag, which the shell records.
		schema := s.Inspector.SchemaOutline().View
		objc.Msg(schema, "moveColumn:toColumn:", objc.Send[int64](schema, "columnWithIdentifier:", objc.String("type")), int64(0))

		s.SelectSidebar(ui.SidebarWorkbooks)
		s.Workbooks.CollapseTableGroup("reference")
		s.SelectTab(ui.TabJSON)
		s.SetLineageDir(dag.LeftToRight) // not the default
		s.SetSplitPositions(editorSplit, inspectorSplit)
	})
	time.Sleep(settleDelay)
	onMain(func() { exp.EditorHeight, exp.Inspector = s.SplitPositions() })

	keys := strings.Join(m.ExpandedKeys(), ",")
	rep.check("restore-save-expansion", keys == "bigquery-public-data,bigquery-public-data.samples", "expanded %s", keys)

	// Text sizes: the results two ⌘-scroll notches in (the seeded job has
	// no rows, so its grid cannot take focus), the preview one, the editor
	// one step out.
	onMain(func() {
		appkit.SendScroll(s.Results.Table.View, 2, false, appkit.ModCommand)
		appkit.SendScroll(s.Inspector.PreviewPane().Table.View, 1, false, appkit.ModCommand)
		s.Editor.Focus()
	})
	time.Sleep(settleDelay)
	onMain(func() { s.ZoomOut() })

	var z app.Zoom

	onMain(func() { z = s.Zoom() })
	rep.check("restore-save-zoom", z == restoreZoom, "zoom levels %+v, want %+v", z, restoreZoom)

	// The export format picked last (an Export Results menu pick).
	onMain(func() { s.State.SetExportFormat(restoreExportFormat) })
}

// restoreExportFormat is the export format the save phase picks.
const restoreExportFormat = "ndjson"

// restoreZoom is the zoom the save phase leaves.
var restoreZoom = app.Zoom{Editor: -1, Results: 2, Preview: 1}

// restoreZoomCheck verifies the zoom levels came back and were applied.
func restoreZoomCheck(s *ui.Shell, rep *Report) {
	var (
		z                          app.Zoom
		base                       float64
		results, jsonFont, preview float64
		editorBase, editorFont     float64
	)

	onMain(func() {
		z, base, editorBase = s.Zoom(), s.Theme.Fonts.Grid(appkit.UIFontSize()), s.Theme.Fonts.Editor(appkit.UIFontSize())
		results, jsonFont = s.Results.Table.FontSize(), s.JSON.Table.FontSize()
		preview = s.Inspector.PreviewPane().Table.FontSize()
	})

	want := editorBase - 1
	waitEditorFont(s, want)
	editorFont = editorFontSize(s)

	rep.check("restore-zoom", z == restoreZoom && results == base+2 && jsonFont == base+2 && preview == base+1 && editorFont == want,
		"levels %+v; results %v, JSON %v (want %v), preview %v (want %v), editor %v (want %v)",
		z, results, jsonFont, base+2, preview, base+1, editorFont, want)
}

// firstVisibleLine reads the top visible line from a Monaco view state
// (0 if none).
func firstVisibleLine(state string) int {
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

func readExpect(dir string, rep *Report) (restoreExpect, bool) {
	var exp restoreExpect

	b, err := os.ReadFile(filepath.Join(dir, restoreExpectFile))
	if err == nil {
		err = json.Unmarshal(b, &exp)
	}

	rep.check("restore-expect", err == nil, "%s", errText(err))

	return exp, err == nil
}

// restoreCheck verifies a full restore of what the save phase left.
func restoreCheck(s *ui.Shell, dir string, rep *Report) {
	defer onMain(s.ForgetSavedFrames)

	exp, ok := readExpect(dir, rep)
	if !ok {
		return
	}

	rep.check("restore-mode", s.State.Mode() == app.RestoreAll, "mode %d", s.State.Mode())
	restorePanes(s, rep, exp)

	q, _ := s.Workspace.CurrentQuery()
	rep.check("restore-query", q.Path == exp.Query, "open query %s", filepath.Base(q.Path))

	// The title is set during the restore: the query over its workbook,
	// with no edited dot.
	var (
		winTitle, subtitle string
		dot                bool
	)

	onMain(func() {
		winTitle = objc.GoString(objc.Msg(s.Window, "title"))
		subtitle = objc.GoString(objc.Msg(s.Window, "subtitle"))
		dot = objc.Send[bool](s.Window, "isDocumentEdited")
	})
	rep.check("restore-window-title", q.Name != "" && winTitle == q.Name && subtitle == q.Workbook && !dot,
		"title %q subtitle %q edited %v, want %q over %q", winTitle, subtitle, dot, q.Name, q.Workbook)

	// The page reports the restored view state's cursor back.
	cursor := waitMain(loadTimeout, func() bool {
		t := s.Workspace.Tab()

		return t.CursorLine == restoreCursorLine && t.CursorCol == quitColumn-1
	})
	t := s.Workspace.Tab()
	rep.check("restore-cursor", cursor, "cursor at %d:%d, want %d:%d (moved right before quitting)",
		t.CursorLine+1, t.CursorCol+1, restoreCursorLine+1, quitColumn)

	first := firstVisibleLine(s.Layout().ViewState(exp.QueryID))
	rep.check("restore-view-state", first > 1, "saved scroll starts at line %d", first)

	results := waitMain(loadTimeout, func() bool {
		r := s.Results.Current()

		return r != nil && r.Snapshot().Job != nil && r.Snapshot().Job.JobID == exp.JobID && r.Snapshot().State == app.RunDone
	})
	rep.check("restore-results", results, "results of %s reopened: %v", exp.JobID, results)

	// The format picked before the relaunch still names the Export as
	// button. The seeded job has no result rows, so the button stays hidden.
	var (
		title string
		shown bool
	)

	onMain(func() {
		if s.Results.ExportAs != nil {
			title, _ = s.Results.ExportAs()
		}

		_, shown = s.Results.ExportButton()
	})
	rep.check("restore-export-button", !shown && title == "Export as NDJSON…",
		"title %q, shown %v (want hidden: the seeded job has no rows)", title, shown)

	m, out := s.Explorer.Model, s.Explorer.Outline
	expanded := waitMain(loadTimeout, func() bool {
		pub, ok1 := m.Find("bigquery-public-data", "", "")
		samples, ok2 := m.Find("bigquery-public-data", "samples", "")

		return ok1 && ok2 && out.IsExpanded(pub) && out.IsExpanded(samples) && m.Loaded(samples)
	})
	rep.check("restore-explorer-expansion", expanded, "public project and samples expanded: %v", expanded)

	inspected := waitMain(loadTimeout, func() bool {
		return s.Inspector.Current().FullID() == "bigquery-public-data.samples.shakespeare" && s.Inspector.Segment() == 1
	})
	rep.check("restore-inspector", inspected, "inspecting %s on tab %d", s.Inspector.Current().FullID(), s.Inspector.Segment())

	var h, w float64

	onMain(func() { h, w = s.SplitPositions() })
	rep.check("restore-splits", math.Abs(h-exp.EditorHeight) <= splitTolerance && math.Abs(w-exp.Inspector) <= splitTolerance,
		"editor %.0f (want %.0f), inspector %.0f (want %.0f)", h, exp.EditorHeight, w, exp.Inspector)

	// Last: it runs a query and previews a table, which change the panes.
	restoreStylesCheck(s, rep)
}

// restorePanes checks the parts every mode but RestoreNone restores.
func restorePanes(s *ui.Shell, rep *Report, _ restoreExpect) {
	var side, tab int

	waitMain(loadTimeout, func() bool { return s.Workbooks.Outline.Rows() > 0 })
	onMain(func() { side, tab = s.SideTabs().Selected(), s.SelectedTab() })

	rep.check("restore-sidebar", side == ui.SidebarWorkbooks, "sidebar section %d", side)
	rep.check("restore-bottom-tab", tab == ui.TabJSON, "bottom tab %d", tab)

	var dir dag.Dir

	onMain(func() { dir = s.LineageDir() })
	rep.check("restore-lineage-dir", dir == dag.LeftToRight, "lineage direction %v (left to right before quitting)", dir)

	var dstOpen, refOpen bool

	onMain(func() {
		dstOpen, refOpen = s.Workbooks.TableGroupExpanded("destination"), s.Workbooks.TableGroupExpanded("reference")
	})
	rep.check("restore-tables-collapsed", !refOpen && dstOpen,
		"Referenced Tables expanded: %v (folded before quitting), Destination Tables expanded: %v", refOpen, dstOpen)

	want := strings.ReplaceAll(restoreTable, ".", "/")

	var refs []string

	listed := waitMain(loadTimeout, func() bool {
		refs = s.Workbooks.TableGroup("reference")

		return slices.Contains(refs, want)
	})
	rep.check("restore-tables-groups", listed, "Referenced Tables of the restored query: %q", refs)

	var order []string

	onMain(func() { order = s.Inspector.SchemaOutline().ColumnOrder() })
	rep.check("restore-schema-columns", strings.Join(order, ",") == "type,name,attr,description",
		"schema columns %v (Type was dragged first)", order)

	restoreZoomCheck(s, rep)

	format := s.State.ExportFormat()
	rep.check("restore-export-format", format == restoreExportFormat, "export format %q, want %q", format, restoreExportFormat)
}

// restoreSafeCheck verifies the launch after a crashed launch: panes come
// back, the data-loading parts do not.
func restoreSafeCheck(s *ui.Shell, dir string, rep *Report) {
	defer onMain(s.ForgetSavedFrames)

	exp, ok := readExpect(dir, rep)
	if !ok {
		return
	}

	rep.check("restore-safe-mode", s.State.Mode() == app.RestoreSafe, "mode %d", s.State.Mode())
	restorePanes(s, rep, exp)

	time.Sleep(restoreSettle)

	var (
		current *app.Run
		status  string
		pubOpen bool
	)

	onMain(func() {
		current = s.Results.Current()

		// The newest warning: nothing replaced it with another one.
		for _, m := range s.LastMessages() {
			if m.Level == app.StatusWarning {
				status = m.Text
			}
		}
		if pub, ok := s.Explorer.Model.Find("bigquery-public-data", "", ""); ok {
			pubOpen = s.Explorer.Outline.IsExpanded(pub)
		}
	})

	rep.check("restore-safe-no-results", current == nil, "results reopened: %v", current != nil)
	rep.check("restore-safe-no-expansion", !pubOpen, "explorer expanded: %v", pubOpen)
	rep.check("restore-safe-notice", strings.Contains(status, "did not finish starting"), "newest status bar warning %q", status)
	rep.check("restore-safe-text", strings.Contains(s.Workspace.Tab().SQL, lateEditMarker), "query text restored: %v",
		strings.Contains(s.Workspace.Tab().SQL, lateEditMarker))
}
