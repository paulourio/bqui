//go:build darwin

package ui

import (
	"slices"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// Names of panes and tabs in the saved layout (stable across releases,
// unlike the tab indexes).
var (
	sidebarNames      = []string{SidebarExplorer: "explorer", SidebarWorkbooks: "workbooks"}
	inspectorTabNames = []string{segSchema: "schema", segDetails: "details", segPreview: "preview", segPartitions: "partitions"}
	// schemaColumnIDs is the schema's default column order.
	schemaColumnIDs = []string{"name", "type", "attr", "description"}
)

// legacyRunsTab is the saved name of the former Runs tab, now History's
// Runs scope.
const legacyRunsTab = "runs"

// bottomTabFor maps a saved bottom tab name to a tab, and reports whether
// History opens in its Runs scope (the former Runs tab). Unknown names
// give Results.
func bottomTabFor(name string) (tab int, runsScope bool) {
	if name == legacyRunsTab {
		return TabHistory, true
	}

	if name == "diagnostics" {
		return TabDiags, false
	}

	return nameIndex(bottomTabNames, name, TabResults), false
}

func sidebarIndex(name string) int {
	if name == "queries" {
		return SidebarWorkbooks
	}

	return nameIndex(sidebarNames, name, SidebarExplorer)
}

func nameIndex(names []string, name string, fallback int) int {
	if i := slices.Index(names, name); i >= 0 {
		return i
	}

	return fallback
}

func nameAt(names []string, i int) string {
	if i >= 0 && i < len(names) {
		return names[i]
	}

	return ""
}

// restoreLayout applies the saved layout at launch: panes, tabs, tree
// expansion, the inspected object and the last results. The editor text
// and view state are restored by restoreWorkspace, the window frame and
// split sizes by restoreFrames.
func (s *Shell) restoreLayout() {
	l := s.layout.Launch()

	// Expansion first: showing the Queries section builds its tree.
	s.Explorer.Model.RestoreExpanded(l.Expanded)
	s.Workbooks.expanded = slices.Clone(l.ExpandedFolders)
	s.Workbooks.lastExpandedDoc = ""
	s.Workbooks.restoreTableGroups(l.CollapsedTableGroups)
	s.layoutRestored = true
	s.SelectSidebar(sidebarIndex(l.Sidebar))
	s.Inspector.wantSeg = nameIndex(inspectorTabNames, l.InspectorTab, segSchema)
	s.Inspector.schema.SetColumnOrder(l.SchemaColumns)
	s.zoom = app.ZoomOf(l)
	s.applyZoom()

	if l.Inspected != nil {
		if info, ok := app.ObjectFromKey(*l.Inspected); ok {
			s.Inspector.Show(info)
		}
	}

	if l.Results != nil {
		ref := *l.Results
		run := s.Runner.Reopen(ref)
		s.showRun(run)

		if ref.JobID == "" { // a previewed table: its own styles
			s.Results.SetStyleKey(store.ColumnStylesTableKey(ref.Project, ref.Dataset, ref.Table))
		} else {
			s.noteResultsFile(run, ref.FileID)
			if ref.FileID != "" && ref.FileID == s.Workspace.FileID() {
				s.bindRestoredRun(run)
			}
		}
	}

	s.lineage.dir = s.lineageDirFor(l.LineageLayout)
	s.lineage.names = s.lineageNamesFor(l.LineageNames)
	s.Inspector.setStepNames(l.PlanSteps != "vars")
	s.Plan.SetStepNames(l.PlanSteps != "vars")

	tab, runsScope := bottomTabFor(l.BottomTab)
	if l.BottomTab == "" {
		tab = s.defaultTab()
	}

	if runsScope {
		s.History.SetScope(HistoryScopeRuns)
	}

	s.SelectTab(tab)

	switch s.State.Mode() {
	case app.RestoreSafe:
		s.warn("bqui did not finish starting last time, so the last results, explorer tree and editor scroll " +
			"were not restored. If problems continue, use bqui ▸ Reset Interface to Defaults.")
	case app.RestoreNone:
		s.status("Started with the default layout. Your queries are unchanged.")
	case app.RestoreAll:
	}
}

// updateUI changes the saved layout. Panes built without a shell (unit
// tests) record nothing.
func (s *Shell) updateUI(fn func(*store.UIState)) {
	if s != nil && s.App != nil && s.State != nil {
		s.layout.UpdateUI(fn)
	}
}

func (s *Shell) recordSidebar(i int) {
	s.updateUI(func(u *store.UIState) { u.Sidebar = nameAt(sidebarNames, i) })
}

func (s *Shell) recordBottomTab(i int) {
	s.updateUI(func(u *store.UIState) { u.BottomTab = nameAt(bottomTabNames, i) })
}

// recordStepNames saves how plan steps show (Names or $n).
func (s *Shell) recordStepNames(names bool) {
	s.updateUI(func(u *store.UIState) { u.PlanSteps = stepNamesValue(names) })
}

func (s *Shell) recordInspectorTab(i int) {
	s.updateUI(func(u *store.UIState) { u.InspectorTab = nameAt(inspectorTabNames, i) })
}

// recordSchemaColumns saves the schema's column order after the user
// moved a column (the default order saves as none).
func (s *Shell) recordSchemaColumns(ids []string) {
	if slices.Equal(ids, schemaColumnIDs) {
		ids = nil
	}

	s.updateUI(func(u *store.UIState) { u.SchemaColumns = ids })
}

// recordInspected saves the object in the inspector (nil: something that
// is not restored, like a job or a result row).
func (s *Shell) recordInspected(info *app.ObjectInfo) {
	var key *store.ObjectKey

	if info != nil {
		if k, ok := app.ObjectKeyOf(*info); ok {
			key = &k
		}
	}

	s.updateUI(func(u *store.UIState) { u.Inspected = key })
}

func (s *Shell) recordExplorerExpansion() {
	if s == nil {
		return
	}

	keys := s.Explorer.Model.ExpandedKeys()
	s.updateUI(func(u *store.UIState) { u.Expanded = keys })
}

func (s *Shell) recordWorkbooksExpansion() {
	if s == nil || !s.layoutRestored {
		return
	}

	expanded := slices.Clone(s.Workbooks.expanded)
	s.updateUI(func(u *store.UIState) {
		u.ExpandedFolders, u.CollapsedWorkbooks = expanded, nil
	})
}

func (s *Shell) recordTableGroupsExpansion() {
	if s == nil || !s.layoutRestored {
		return
	}

	groups := s.Workbooks.collapsedTableGroups()
	s.updateUI(func(u *store.UIState) {
		u.CollapsedTableGroups = groups
	})
}

// recordResults saves the results shown when a run finishes; nothing
// while a script's statement shows, so a relaunch shows the script.
func (s *Shell) recordResults(snap app.RunSnapshot) {
	if s.pick != nil && s.pick.child != nil && s.pick.child.Snapshot().ID == snap.ID {
		return
	}

	if ref, ok := app.ResultsRefOf(snap, s.resultsFileOf(snap.ID)); ok {
		s.updateUI(func(u *store.UIState) { u.Results = &ref })
	}
}

// shownFile is the query file of the run the results pane shows.
type shownFile struct {
	run  int
	file string
}

// noteResultsFile records the query file of run r, which the results
// pane shows: an editor run's file, or a restored run's saved one. The
// results show the column styles saved for that file.
func (s *Shell) noteResultsFile(r *app.Run, fileID string) {
	s.resultsFile = shownFile{run: r.Snapshot().ID, file: fileID}
	s.Results.SetStyleKey(fileID)
}

// rebindResultsRun updates the shown run ID for the current results file
// without resetting or reloading column styles (used when a derived job is promoted).
func (s *Shell) rebindResultsRun(prevID int, r *app.Run) {
	if r == nil || prevID == 0 || s.resultsFile.run != prevID {
		return
	}

	s.resultsFile.run = r.Snapshot().ID
}

// resultsFileOf is the query file of run id when the results pane shows
// it, "" otherwise (a preview, a History job, Run Again).
func (s *Shell) resultsFileOf(id int) string {
	if s.resultsFile.run != id {
		return ""
	}

	return s.resultsFile.file
}
