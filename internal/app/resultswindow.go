package app

import (
	"strings"
	"time"
)

// ResultsHeader is what a results window's header shows and its Copy
// button copies.
type ResultsHeader struct {
	Label, Value string
	CanCopy      bool
}

// CanOpenResultsWindow reports whether run s may open in a results window
// (user decision 2026-12-01): only a run that finished successfully, the
// job done and its first window of rows in. Rows past it still load on
// demand in the copy, and a later load-more failure (FetchErr) does not
// undo it. Finished previews and reopened past jobs qualify too (both
// confirmed by the user). A finished statement without rows (its
// summary) and a finished script (its statement listing) open too (user
// decision 2026-12-06). This is the one place that decides it: the
// Results and JSON menus and the open path all ask it.
func CanOpenResultsWindow(s RunSnapshot) bool {
	return s.State == RunDone && (s.Grid != nil || s.Summary != nil || IsScriptJob(s.JobDetails))
}

// ResultsHeaderOf heads a results window showing s: a preview gives the
// table; a query its job ID, or its query ID when BigQuery ran it without
// a job. A query without either shows "none" with nothing to copy.
func ResultsHeaderOf(s RunSnapshot) ResultsHeader {
	switch {
	case s.Kind == RunKindPreview:
		if s.ResultTable != nil {
			return ResultsHeader{Label: "Table", Value: s.ResultTable.String(), CanCopy: true}
		}

		if name, ok := strings.CutPrefix(s.Title, "Preview of "); ok && name != "" {
			return ResultsHeader{Label: "Table", Value: name, CanCopy: true}
		}

		return ResultsHeader{Label: "Table", Value: "—"}
	case s.Job != nil && s.Job.JobID != "":
		return ResultsHeader{Label: "Job ID", Value: s.Job.JobID, CanCopy: true}
	case s.Result != nil && s.Result.QueryID != "":
		return ResultsHeader{Label: "Query ID", Value: s.Result.QueryID, CanCopy: true}
	}

	return ResultsHeader{Label: "Job ID", Value: "none"}
}

// ResultsWindowTitle is a results window's title, "Results — <name> ·
// 15:04:05", with the date ("2006-01-02 15:04:05") when the run started
// on another day than now, so copies of two runs are told apart.
func ResultsWindowTitle(name string, started, now time.Time) string {
	if name = strings.TrimSpace(name); name == "" {
		name = "Untitled"
	}

	layout := "15:04:05"

	sy, sm, sd := started.Date()
	if ny, nm, nd := now.In(started.Location()).Date(); sy != ny || sm != nm || sd != nd {
		layout = "2006-01-02 15:04:05"
	}

	return "Results — " + name + " · " + started.Format(layout)
}

// CommandRole is what a bqui command does while a results window is the
// key window.
type CommandRole int

// Command roles.
const (
	RoleNone      CommandRole = iota // disabled: it acts on an editor window
	RoleApp                          // acts on the app: runs as usual
	RoleResults                      // acts on the key results window
	RoleInspector                    // acts on the key inspector window
)

// resultsWindowRoles classifies every command in Commands (a test fails
// on one left out).
var resultsWindowRoles = map[string]CommandRole{
	"bqui.settings":              RoleApp,
	"bqui.openUserConfig":        RoleApp,
	"bqui.openKeybindings":       RoleApp,
	"bqui.newWindow":             RoleApp,
	"bqui.openFolder":            RoleApp,
	"bqui.refreshAllMetadata":    RoleApp,
	"bqui.reindexCatalog":        RoleApp,
	"bqui.help":                  RoleApp,
	"bqui.helpKeyboardShortcuts": RoleApp,
	"bqui.helpSettings":          RoleApp,
	"bqui.zoomIn":                RoleResults,
	"bqui.zoomOut":               RoleResults,
	"bqui.actualSize":            RoleResults,
	"bqui.resetLayout":           RoleNone,
	"bqui.newQuery":              RoleNone,
	"bqui.open":                  RoleNone,
	"bqui.save":                  RoleNone,
	"bqui.saveAs":                RoleNone,
	"bqui.newWorkbook":           RoleNone,
	"bqui.showWorkbooks":         RoleNone,
	"bqui.openQuery1":            RoleNone,
	"bqui.openQuery2":            RoleNone,
	"bqui.openQuery3":            RoleNone,
	"bqui.openQuery4":            RoleNone,
	"bqui.openQuery5":            RoleNone,
	"bqui.openQuery6":            RoleNone,
	"bqui.openQuery7":            RoleNone,
	"bqui.openQuery8":            RoleNone,
	"bqui.openQuery9":            RoleNone,
	"bqui.insertReference":       RoleNone,
	"bqui.copyReference":         RoleNone,
	"bqui.searchEverywhere":      RoleNone,
	"bqui.showHistory":           RoleNone,
	"bqui.toggleContent":         RoleNone,
	"bqui.showExplorer":          RoleNone,
	"bqui.showResults":           RoleNone,
	"bqui.showJSON":              RoleNone,
	"bqui.showChart":             RoleNone,
	"bqui.showLineage":           RoleNone,
	"bqui.showDiagnostics":       RoleNone,
	"bqui.showExecutionDetails":  RoleNone,
	"bqui.showExecutionGraph":    RoleNone,
	"bqui.showJobInfo":           RoleNone,
	"bqui.inspectorSchema":       RoleNone,
	"bqui.inspectorDetails":      RoleNone,
	"bqui.inspectorPreview":      RoleNone,
	"bqui.inspectorPartitions":   RoleNone,
	"bqui.inspectorOpenWindow":   RoleNone,
	"bqui.run":                   RoleNone,
	"bqui.runStatement":          RoleNone,
	"bqui.stop":                  RoleNone,
	"bqui.compose":               RoleNone,
	"bqui.askGhostText":          RoleNone,
	"bqui.format":                RoleNone,
	"bqui.fixAll":                RoleNone,
	"bqui.goToDefinition":        RoleNone,
	"bqui.showHover":             RoleNone,
	"bqui.toggleSession":         RoleNone,
	"bqui.endSession":            RoleNone,
	MenuExportResults:            RoleNone,
}

// MenuExportResults identifies the Query ▸ Export Results submenu, which
// is not a command (no shortcut) but acts on the editor window's results:
// its items are refused with it while a results window is key.
const MenuExportResults = "bqui.menu.exportResults"

// GatedMenuID reports whether id names a menu item that follows
// ResultsWindowRole: a command, or a submenu such as MenuExportResults.
func GatedMenuID(id string) bool { return IsCommand(id) || id == MenuExportResults }

// ResultsWindowRole is what command id does while a results window is
// the key window; unknown IDs are RoleNone.
func ResultsWindowRole(id string) CommandRole { return resultsWindowRoles[id] }
