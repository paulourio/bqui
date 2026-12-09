//go:build darwin

package smoke

import "github.com/paulourio/bqui/internal/ui"

// step is one flow of the smoke run: it drives the UI and returns the
// checks of what it saw, run later on the main thread.
type step struct {
	name  string   // as BQUI_SMOKE names it
	slow  bool     // left out of a quick run (make vm-smoke-quick)
	needs []string // earlier flows whose state this one starts from
	run   func(s *ui.Shell, dir string) func(*Report)
}

func flowStep[R any](name string, slow bool, flow func(*ui.Shell, string) R, checks func(*Report, R)) step {
	return step{name: name, slow: slow, run: func(s *ui.Shell, dir string) func(*Report) {
		r := flow(s, dir)

		return func(rep *Report) { checks(rep, r) }
	}}
}

// after records the earlier flows st starts from: a run that names st
// (make vm-smoke-only, or FLOWS on a quick run) runs them too. Each flow
// must pass alone with its needs, and the list must stay minimal.
func (st step) after(flows ...string) step {
	st.needs = flows

	return st
}

// shellOnly adapts a flow that does not write files.
func shellOnly[R any](flow func(*ui.Shell) R) func(*ui.Shell, string) R {
	return func(s *ui.Shell, _ string) R { return flow(s) }
}

// Slow and quick flows, for flowStep.
const (
	slow  = true
	quick = false
)

// smokeSteps are the flows in the order they run. Later flows may rely on
// the state earlier ones leave (autofit runs while Results shows the
// paged grid; doc tables after zoom, both ending with Reset Layout), so
// a quick run keeps the order and leaves out only flows marked slow.
// Slow means several seconds in the VM (smoke phase timestamps,
// 2026-11-30: windows 52 s, keys user 21 s, compose 15 s, undo 14 s,
// settings 10 s, run errors 9 s, keys 7 s, run again 6 s; chart 15 s
// in the charts branch's last run).
func smokeSteps(ctl *controlsResult) []step {
	return []step{
		flowStep("explorer", quick, exploreFlow, explorerChecks),
		flowStep("picker", quick, pickerFlow, pickerChecks),
		flowStep("table-completion", quick, shellOnly(tableCompletionFlow), tableCompletionChecks).after("explorer"),
		flowStep("catalog-search", quick, catalogSearchFlow, catalogSearchChecks),
		flowStep("results", quick, resultsFlow, resultsChecks),
		flowStep("jobs", quick, shellOnly(jobsFlow), jobsChecks),
		flowStep("job-reclick", quick, shellOnly(jobReclickFlow), jobReclickChecks),
		flowStep("value", quick, shellOnly(valueFlow), valueChecks),
		flowStep("json-row", quick, shellOnly(jsonRowFlow), jsonRowChecks),
		flowStep("plan", quick, shellOnly(planFlow), planChecks),
		flowStep("export", quick, exportFlow, exportChecks),
		flowStep("json-copy", quick, shellOnly(jsonCopyFlow), jsonCopyChecks).after("export"), // on the 5,000-row result export leaves
		flowStep("sample-note", slow, shellOnly(sampleFlow), sampleChecks),                    // loads 200,000 rows; ends on the 5,000-row result again
		flowStep("workspace", quick, shellOnly(workspaceFlow), workspaceChecks),
		flowStep("theme", quick, themeFlow, themeChecks),
		flowStep("prefs", quick, prefsFlow, prefsChecks),
		flowStep("inspect", quick, inspectFlow, inspectChecks),
		flowStep("toolbar-toggles", quick, toolbarTogglesFlow, toolbarTogglesChecks).after("inspect"),              // after a table shows in the inspector
		flowStep("view-commands", quick, shellOnly(viewCommandsFlow), viewCommandsChecks).after("toolbar-toggles"), // after toolbar-toggles: a table in the inspector
		flowStep("diags", quick, diagsFlow, diagsChecks),
		flowStep("definition", quick, shellOnly(definitionFlow), definitionChecks),
		flowStep("job-copy", quick, jobCopyFlow, jobCopyChecks),
		flowStep("sql-details", quick, shellOnly(sqlDetailsFlow), sqlDetailsChecks),
		flowStep("preview-rows", quick, previewRowsFlow, previewRowsChecks), // before json-lines, which replaces its results grid run
		flowStep("json-lines", quick, jsonLinesFlow, jsonLinesChecks),       // before layout: it restores the orders run
		flowStep("layout", quick, layoutFlow, layoutChecks),
		flowStep("menu", quick, menuFlow, menuChecks),
		flowStep("paging", quick, shellOnly(pagingFlow), pagingChecks),
		flowStep("autofit", quick, shellOnly(autofitFlow), autofitChecks).after("paging"), // while Results shows the paged grid
		flowStep("attr", quick, attrFlow, attrChecks),
		flowStep("no-schema", quick, noSchemaFlow, noSchemaChecks),
		flowStep("copy", quick, shellOnly(copyFlow), copyChecks),
		flowStep("schema-json", quick, shellOnly(schemaJSONFlow), schemaJSONChecks),
		flowStep("column-styles", quick, colStylesFlow, colStylesChecks),
		flowStep("results-image", quick, resultsImageFlow, resultsImageChecks),
		flowStep("background", quick, shellOnly(backgroundFlow), backgroundChecks),
		flowStep("results-sort", quick, shellOnly(sortFlow), sortChecks),
		flowStep("results-sort-edit", slow, shellOnly(sortEditFlow), sortEditChecks),
		flowStep("derive", slow, shellOnly(deriveFlow), deriveChecks),
		flowStep("sql-errors", slow, sqlErrorsFlow, sqlErrorsChecks),
		flowStep("status-bar", quick, shellOnly(statusBarFlow), statusBarChecks),
		flowStep("run-errors", slow, shellOnly(runErrorsFlow), runErrorsChecks),
		flowStep("undo", slow, shellOnly(undoFlow), undoChecks),
		flowStep("active-query", quick, activeFlow, activeChecks),
		flowStep("copy-contents", quick, shellOnly(copyContentsFlow), copyContentsChecks),
		flowStep("snapshots", quick, shellOnly(snapshotsFlow), snapshotsChecks),
		flowStep("rename", quick, shellOnly(renameFlow), renameChecks),
		flowStep("config", quick, configFlow, configChecks),
		flowStep("settings", slow, settingsFlow, settingsChecks),
		flowStep("refresh", quick, shellOnly(refreshFlow), refreshChecks),
		flowStep("info-schema-refresh", quick, shellOnly(infoSchemaRefreshFlow), infoSchemaRefreshChecks),
		flowStep("snippets", quick, shellOnly(snippetsFlow), snippetsChecks),
		flowStep("run-again", slow, shellOnly(runAgainFlow), runAgainChecks),
		flowStep("keys", slow, shellOnly(keysFlow), keysChecks),
		flowStep("keys-user", slow, shellOnly(keysUserFlow), keysUserChecks),
		flowStep("query-slots", slow, shellOnly(querySlotsFlow), querySlotsChecks),
		flowStep("editor-sync", slow, shellOnly(editorSyncFlow), editorSyncChecks),
		// After editor-sync: its typed words before editor-sync's typing in
		// a 100 KB text reach a Monaco suggest bug (ROADMAP Known issues).
		flowStep("align", quick, shellOnly(alignFlow), alignChecks),
		flowStep("query-panes", quick, shellOnly(queryPanesFlow), queryPanesChecks),
		flowStep("zoom", quick, shellOnly(zoomFlow), zoomChecks),
		flowStep("doc-tables", quick, docTablesFlow, docTablesChecks), // after zoom: both end with Reset Layout
		flowStep("temp-tables", quick, tempTablesFlow, tempTablesChecks),
		flowStep("script-jobs", slow, shellOnly(scriptJobsFlow), scriptJobsChecks),
		flowStep("script-groups", slow, scriptGroupsFlow, scriptGroupsChecks),
		flowStep("script-sort", slow, shellOnly(scriptSortFlow), scriptSortChecks),
		flowStep("script-live", slow, shellOnly(scriptLiveFlow), scriptLiveChecks),
		flowStep("lineage", slow, lineageFlow, lineageChecks),
		flowStep("lineage-window", slow, lineageWindowFlow, lineageWindowChecks),
		flowStep("ui-font-size", quick, uiFontFlow, uiFontChecks),
		flowStep("fonts", quick, fontsFlow, fontsChecks),
		flowStep("compose", slow, composeFlow, composeChecks),
		flowStep("graph-minimap", quick, minimapFlow, minimapChecks),
		flowStep("stage-vars", quick, stageVarsFlow, stageVarsChecks),
		flowStep("graph-view", quick, graphViewFlow, graphViewChecks),
		flowStep("graph-sql", quick, graphSQLFlow, graphSQLChecks),
		flowStep("chart", slow, chartFlow, chartChecks),
		flowStep("chart-more", slow, chartMoreFlow, chartMoreChecks).after("chart"), // depends on chart state; also multi-step chart rendering
		flowStep("statement-summary", slow, statementFlow, statementChecks),         // ~8 s: eleven fake runs
		flowStep("ctas-rows", slow, shellOnly(ctasRowsFlow), ctasRowsChecks),
		flowStep("results-window", slow, resultsWindowFlow, resultsWindowChecks),
		flowStep("results-window-sort", slow, shellOnly(resultsWindowSortFlow), resultsWindowSortChecks),
		flowStep("results-window-cycles", slow, shellOnly(resultsWindowCyclesFlow), resultsWindowCyclesChecks),
		flowStep("release", quick, shellOnly(releaseFlow), releaseChecks),
		flowStep("windows", slow, shellOnly(windowsFlow), windowsChecks),
		{name: "controls", run: func(s *ui.Shell, _ string) func(*Report) {
			controlsFlow(s, ctl)

			return func(rep *Report) { controlsChecks(rep, *ctl) }
		}},
	}
}

// flowInfos lists what the selection reads of steps, in run order.
func flowInfos(steps []step) []flowInfo {
	out := make([]flowInfo, len(steps))
	for i, st := range steps {
		out[i] = flowInfo{name: st.name, slow: st.slow, needs: st.needs}
	}

	return out
}
