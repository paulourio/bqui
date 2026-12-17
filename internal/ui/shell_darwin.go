//go:build darwin

// Package ui builds bqui's AppKit interface on top of internal/appkit and the
// UI-agnostic models in internal/app.
package ui

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	"github.com/paulourio/bqlang/formatter"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/vimnav"
)

// AppName is the user-visible application name.
const AppName = "bqui"

const (
	defaultWidth    = 1280
	defaultHeight   = 800
	windowMinWidth  = 900
	windowMinHeight = 520
	sidebarMin      = 172
	contentMin      = 420
	// inspectorMin leaves the panes' minimums about 10 pt under
	// windowMinWidth: the sidebar's minimum follows its switch, 177 pt on
	// macOS 26, and at 300 the minimums held a 900 pt window at 905.
	inspectorMin   = 290
	inspectorWidth = 440
	// The sidebar and the inspector have no maximum width: dragged past
	// contentMin, the editor and results collapse and the inspector takes
	// the window's width. inspectorHolding lets the inspector, not the
	// sidebar, follow a window resize while they are collapsed.
	inspectorHolding = 255
	editorMin        = 120
	resultsMin       = 120
	// editorResultsHolding is the editor's and the results pane's holding
	// priority. Equal, so a window resize keeps their ratio: a smaller
	// window leaves the results room to show a chart or rows.
	editorResultsHolding           = 250
	windowAutosaveID               = "BQUIMainWindow"
	editorShare                    = 0.55
	projectsTimeout                = 30 * time.Second
	bottomTabFontSize              = 11.0
	bottomTabPadding               = 16.0
	bottomTabMinWidth              = 36.0
	bottomTabCompactPad            = 12.0
	bottomTabCompactMinW           = 32.0
	bottomTabMoreGap               = 4.0  // between the tabs and the More Tabs button
	bottomTabTrailing              = 10.0 // the tabs' (or More button's) inset from the pane's edge
	controlSizeSmall        uint64 = 1
	lineBreakTruncatingTail uint64 = 4
)

// sidebarWidth is a new layout's sidebar width at the default interface
// size: room for a dated workbook name or a long dataset name at depth 2
// (about 150 pt of text from x≈60), the scroller and the inset.
const sidebarWidth = 240

// Options configures the shell.
type Options struct {
	// Deterministic disables frame/split autosave so screenshots are stable.
	Deterministic bool
	// Stops is the stop tracker every runner of the app shares (nil:
	// app.ProcessStops); tests give each app its own.
	Stops *app.StopTracker
	// Inspectable enables the Safari Web Inspector for the editor.
	Inspectable bool
	// Backend serves BigQuery metadata (real client or fixtures).
	Backend app.Backend
	// Live is true when Backend talks to BigQuery (enables bqls API access).
	Live bool
	// ProjectRetry bounds the project list's retries; zero is
	// app.ProjectListRetry (tests pass short ones).
	ProjectRetry app.RetryPolicy
	// Settings and SettingsPath persist pinned projects and the billing project.
	Settings     *store.Settings
	SettingsPath string
	// Queries runs queries; Storage (optional) streams large results and
	// previews through the Storage Read API.
	Queries app.QueryBackend
	Storage app.StorageOpener
	// PreviewStorage (optional) opens table previews' read sessions.
	PreviewStorage app.StorageOpener
	// Partitions finds views' most recent partitions (nil: through the
	// editor's catalog store, shared with completion).
	Partitions app.PartitionFinder
	// Jobs lists and inspects job history.
	Jobs app.JobsBackend
	// SpillDir holds result spill files ("" = OS temp dir).
	SpillDir string
	// Workspace persists the editor text, saved queries and run history
	// (nil: an in-memory workspace).
	Workspace *app.Workspace
	// ThemesDir holds user themes (TOML).
	ThemesDir string
	// State keeps the layout and editor view states across launches (nil:
	// an in-memory state).
	State *app.State
	// AutosaveSuffix is appended to the AppKit autosave names (window
	// frame, split views), so tests keep their own.
	AutosaveSuffix string
	// Config resolves .bqlang/config.toml configuration for runs and for the
	// editor's bqpls, from one shared cache (nil: default locations).
	Config *bqconfig.Loader
	// ComposeDir is the folder for Compose's agent CLIs ("" for
	// os.UserCacheDir()/bqui/compose).
	ComposeDir string
	// ExcelDir is the folder of Open in Excel workbooks ("" for
	// os.UserCacheDir()/bqui/excel); it keeps the newest app.ExcelKeep.
	ExcelDir string
	// ColumnStyles keeps the result column styles across runs and
	// launches (nil: in memory only).
	ColumnStyles *app.ColumnStyles
	// Usage tracks per-day and session slot-time totals (nil: in memory only).
	Usage *app.UsageTracker
	// ChildPath returns the resolved login PATH for child subprocesses (gcloud,
	// ACP CLIs) without mutating process-wide C environ after startup.
	ChildPath func() string
	// TokenProvider, when set, supplies OAuth2 tokens for embedded bqls and
	// shared catalog stores (inheriting ChildPath for gcloud subprocesses).
	TokenProvider catalog.TokenProvider
	// RestoreWindows reopens additional windows saved in State.LaunchWindows().
	RestoreWindows bool
	// DefaultLibrary opens the default library for a restored window saved
	// on it, or on a folder that is gone (nil, or nil returned: unavailable).
	// The App owns and closes what it returns.
	DefaultLibrary func() *store.Library
	// MissingLibrary is the folder the first window was saved with but that
	// could not be opened at launch ("": none).
	MissingLibrary string
	// LaunchWarning is shown in the first window's status line: why the
	// library the launch named was not opened ("": none).
	LaunchWarning string
}

// Shell is one bqui window and its panes. It embeds the App its windows
// share.
type Shell struct {
	// ghostShown is the status line naming the AI suggestion the editor
	// shows (ghostHint), "" when none.
	ghostShown string
	// composeDocs are the queries this window's Compose boxes opened on,
	// for status bar messages; composeBar is its status bar segment. The
	// agents run in App.compose.
	composeDocs []composeDoc
	composeIdx  *composeDocIndex
	composeBar  *composeSegment
	usageBar    *usageSegment
	healthBar   *healthSegment
	// composeWin is the Compose window, while an agent asks (nil
	// otherwise).
	composeWin    *composeWindow
	searchWin     *pickerWindow
	keymapsWin    *keymapsWindow
	lastPickerReq *picker.Request
	// searchHelps are the window's "?" buttons beside search fields
	// (History, sidebar); their popovers go with the window.
	searchHelps []*searchHelp

	*App

	costWatch       app.CostWatcher
	lastCostDisplay app.CostDisplay
	// configErr is the bqlang config error the window last showed ("":
	// none), so coming to the front does not show it again.
	configErr string

	// layoutCache holds the format options alignment while typing uses
	// for the open query (layoutOptions).
	layoutCache layoutOptionsCache

	// id names the window in the saved layout; layout is its part of it.
	id     string
	layout app.Window
	splits store.Splits // divider positions last recorded
	// closing is set once a close is decided (shouldClose); closed once
	// Close released the window.
	closing, closed bool
	layoutRestored  bool   // set once restoreLayout loads saved expansion and table folds
	workbooksStale  bool   // a Workbooks rebuild is queued (rebuildWorkbooksSoon)
	trashInspecting bool   // a folder Move to Trash scan is running (TrashWorkbook)
	slotErr         string // the Open Query listing error last shown ("" after a good read)

	// closePending is set while shouldClose waits for the editor and the
	// save, so a second close does not skip them.
	closePending bool
	// fileAsked is set once the last window's close asked about a file
	// that only Save writes, for the second performClose: it sends.
	fileAsked bool
	// leaveSeq numbers leaveFile's waits, so only the newest goes on;
	// leaving is set while one runs its switch.
	leaveSeq int
	leaving  bool
	// declined are the open document's edits the user chose Don't Save
	// for (confirmFileChanges); showDocument and any other text forget them.
	declined declinedEdits
	// confirm, when set, answers the questions ask shows (tests).
	confirm func(message, info string, buttons ...string) int
	// savePanel, when set, answers SaveQueryAs's save panel (tests):
	// the path chosen, false for Cancel. nil: appkit.SaveFileIn.
	savePanel func(title, dir, name string) (string, bool)

	Window    objc.ID
	Split     objc.ID // outer NSSplitViewController (sidebar | content | inspector)
	Explorer  *ExplorerPane
	Inspector *InspectorPane
	Editor    *EditorPane
	Cost      objc.ID // cost estimate label in the status bar
	Bar       *StatusBar
	// SQLErrors explains bqls' SQL errors under the editor (hidden when
	// there are none).
	SQLErrors *appkit.Banner
	// LockNote says above the editor that the open file is read-only and
	// offers Save As… (hidden otherwise); lockBar holds it with its margin.
	LockNote *appkit.Banner
	lockBar  objc.ID
	// lockShown is the access the editor, LockNote and the commands show
	// (applyLock); accessBusy is set while a re-check runs, accessAgain
	// when another was asked for meanwhile (recheckAccess).
	lockShown               app.Access
	accessBusy, accessAgain bool
	// runPanes are the bottom tabs that show the current run (Results …
	// Job info).
	runPanes
	History      *HistoryPane
	Workbooks    *WorkbooksPane
	Runs         *RunsPane
	Diags        *DiagnosticsPane
	Runner       *app.Runner
	wsMu         sync.RWMutex
	Workspace    *app.Workspace
	contentSplit objc.ID // inner NSSplitViewController (editor | results)
	tabs         *appkit.Segmented
	tabScroll    objc.ID
	tabHeight    objc.ID  // the bottom tabs' height constraint
	tabMore      objc.ID  // More Tabs: every tab in a menu, shown when they do not fit
	tabMoreW     objc.ID  // its width, 0 while hidden
	tabMoreGap   objc.ID  // from the tabs' end to it, 0 while hidden
	tabMoreWant  bool     // whether it should show (showTabMore)
	tabMoreSoon  bool     // set while showTabMore waits for the next turn
	tabDeck      *tabDeck // the bottom tabs' views, by tab ID, one shown
	tabOrder     []int    // tab IDs in segment order (bottomTabOrder)
	lineage      *lineageCtl
	sqlErrorBar  objc.ID // holds SQLErrors with its margin
	tabsCompact  bool
	fittingTabs  bool
	unified      *UnifiedSidebar
	recorded     map[int]bool         // run IDs already recorded
	runFiles     map[int]string       // file ID a run started from, by run ID
	resultsFile  shownFile            // file ID of the run the results show
	sortEdits    sortEdits            // sorts writing their order into the query (sortedit_darwin.go)
	lastRuns     map[string]store.Run // query path → latest run (tooltips)

	themeColors []objc.ID
	commands    map[string]appkit.MenuItem // by command ID, bound to this window
	revealGen   int

	exportCancel func()
	exportSeq    uint64
	lastExport   app.ExportProgress
	// openedJob is Open Job's job until its results run's GetJob reaches
	// the inspector (one RPC for both).
	openedJob *bq.JobRef

	controls       app.Controls // what syncControls last derived
	controlsSynced bool
	syntaxError    bool // the editor reports a syntax error
	blockedRuns    int  // run requests ignored during a run
	runAgain       runAgainState

	docPath           string   // the path the editor's model is named after
	hadDocPath        bool     // true once a file-backed document was shown
	docDiagURIs       []string // recent file:// URIs seen from bqpls or the page (<= maxDiagRememberedURIs)
	lastScratchURI    string
	hasTestDiags      bool
	testDiags         editor.DiagnosticList
	snippets          snippetLoads
	refresh           refreshState
	refreshInfoSchema func(context.Context, []string) (catalog.InfoSchemaRefresh, error)

	// prompt asks for one line of text (appkit.Prompt; smoke checks
	// answer it with SetPrompt).
	prompt func(message, info, value string) (string, bool)

	// lastCost is bqpls' last estimate and local errors; editorRun is the
	// run the editor asked for (runerrors_darwin.go).
	lastCost  app.DocCost
	editorRun *editorRun

	// pick is the job tree at the bottom pane's leading edge and the job
	// the panes show (jobpick_darwin.go); scripts lists script statements
	// and keeps finished child jobs for it and the runner.
	pick    *jobPick
	scripts *app.ScriptStore
	// focusChild is a statement's run whose grid takes the focus once it
	// shows (View Results; nil: none).
	focusChild *app.Run
	// heldFocus is the Results or JSON grid that a run gave the focus while
	// the grid was hidden, and heldFocusRun that run (see focusAfterRun).
	heldFocus    objc.ID
	heldFocusRun *app.Run
	// tintGen drops a statement tint whose lookup a newer pick overtook;
	// lineageGen and stmtRevealGen likewise for the lineage's selection and
	// the editor's statement scroll.
	tintGen, lineageGen, stmtRevealGen int
	// statusRuns is the QueryStatus token of each editor run of a
	// library query still going, by run ID (querystatus_darwin.go).
	statusRuns map[int]int

	// panes keeps each query's run and bottom tab while another query is
	// open; panesDoc is the document the panes show (querypanes_darwin.go).
	// pastRunGen drops a stale last-run lookup; autoPast is the past run
	// the open query loaded by itself, until it ends; pastListGen drops a
	// stale read of its past runs for the job tree (loadPastRuns);
	// pastBound is the run a past pick bound the editor run to (0: none).
	panes         app.QueryPanes[*parked]
	panesDoc      string
	panesFollowed bool
	pastRunGen    int
	autoPast      *autoPast
	pastListGen   int
	pastBound     int

	// zoom is each pane's font zoom level; zoomWheels accumulate their
	// ⌘-scrolls (zoom_darwin.go).
	zoom       app.Zoom
	zoomWheels [app.ZoomPreview + 1]app.ZoomWheel

	vim              *vimController
	editorVimMode    string
	editorVimPending string
	// trimTrailing mirrors [ui.editor] trim_trailing_whitespace (default true).
	trimTrailing bool
}

// newWindow builds a window, its toolbar and panes, showing ws (nil: an
// in-memory workspace), and makes it the window commands act on.
func (a *App) newWindow(ws *app.Workspace, id string) (*Shell, error) {
	opts := a.opts
	s := &Shell{App: a, Workspace: ws, prompt: appkit.Prompt, trimTrailing: true}
	s.Bar = newStatusBar(s.onProjectPicked, s.main) // before anything posts a message
	s.Cost = s.Bar.CostView()

	if s.Workspace == nil {
		w, err := app.OpenWorkspace(app.WorkspaceOptions{InitialSQL: SampleSQL})
		if err != nil {
			return nil, err
		}

		s.Workspace = w
	}

	s.id = id
	s.layout = a.State.Window(s.id)
	s.recordLibrary()

	ed, err := NewEditorPane(EditorOptions{
		LSP:           s.lspOptions(),
		Config:        opts.Config,
		TokenProvider: opts.TokenProvider,
		Inspectable:   opts.Inspectable,
		Post:          s.main,
		Stores:        a.stores,
		OnRun:         s.onRun,
		OnCost:        s.onCost,
		OnChange:      s.onEdited,
		OnView:        s.onView,
		ObjectAt:      s.objectAt,
		LayoutOptions: s.layoutOptions,
		OnOpenObject: func(ref string) {
			s.RevealObject(ref)
		},
		OnRefreshInformationSchema: s.RefreshInformationSchema,
		OnSyntax:                   s.onSyntax,
		OnDiagnostics:              s.onDiagnostics,
		OnMarkers:                  func(uri string) { s.noteDiagnosticURI(uri); s.refreshDiagnostics() },
		OnPartitionFilter:          s.onPartitionFilter,
		OnState:                    func(editor.ServerState, string) { s.refreshAllHealth() },
		OnGhost:                    s.onGhost,
		OnComposeOpen:              s.onComposeOpen,
		OnComposeStatus:            s.onComposeStatus,
		OnComposeModel:             s.onComposeModel,
		OnComposeWindow:            s.onComposeWindow,
		OnLockedEdit:               s.onLockedEdit,
		OnNote:                     s.status,
		OnVimMode:                  s.onVimMode,
		OnVimNav:                   s.onVimNav,
		OnVimSave:                  func() { s.RunCommand("bqui.save") },
		OnConsole: func(level, msg string) {
			if level == "error" || level == "warn" {
				fmt.Fprintf(os.Stderr, "bqui editor [%s] %s\n", level, msg)
			}
		},
	})
	if err != nil {
		return nil, err
	}

	s.Editor = ed
	if a.vimCfg.Editor || a.vimCfg.Navigation {
		s.Editor.SetOptions(map[string]any{"bquiVim": a.vimCfg})
	}
	a.windows = append(a.windows, s)
	a.last = s
	s.RebuildMenus()
	s.newCompose(opts.Config)
	s.newUsageSegment()
	s.newHealthSegment()
	s.Editor.opts.OnRunMarkCleared = s.onRunMarkCleared // before the page loads
	s.Editor.opts.OnRunMarkPlaced = s.onRunMarkPlaced
	appkit.SetIdentifier(s.Editor.Web.View, "editor")

	s.Inspector = newInspectorPane(s, opts.Backend)
	s.Inspector.jobs = opts.Jobs
	s.Inspector.SetPricing(a.usage.Pricing())
	s.Explorer = newExplorerPane(s, opts.Backend)

	s.runPanes = newRunPanes(runPanesOptions{
		Post: s.main, Notify: s.notify, NotifyError: s.notifyError, Fail: s.fail, Rows: s.Inspector, Jobs: opts.Jobs, OnStage: s.ShowStageStep, Statement: s.layout,
		Listing: &listingHost{
			pick:        func(i int) { s.pick.pickListed(i) },
			viewResults: s.viewStatementResults,
			menu:        func(i int) []appkit.MenuItem { return s.pick.listedMenu(i) },
			goTo:        func(st app.Statement) { s.pick.goToListed(st) },
		},
		Chart: chartHost{
			post: s.main, app: s.App, picks: s.Workspace.ChartPicks(),
			open:   func() (string, string) { return s.Workspace.FileID(), s.Workspace.Tab().File },
			source: s.chartSource, notify: s.notify, notifyError: s.notifyError,
		},
	})
	s.Graph.onCall = s.Inspector.markCall
	s.Results.SetPricing(a.usage.Pricing())

	// The status bar says what Results and JSON say about the shown run.
	toJSON := s.Results.onStatus
	s.Results.onStatus = func(text string, st app.RunState) {
		toJSON(text, st)
		s.Bar.SetRun(text, st)
	}
	s.Bar.RunClicked = s.showResultsTab
	s.Job.SetPricing(a.usage.Pricing())
	s.Results.Explain = s.explainRun
	s.Results.Inspect = func(f []results.Field, row []any, i int64, path string) { s.Inspector.ShowRow(f, row, i, path) }
	s.Results.ExportMenu = s.resultsExportMenu
	s.Results.OpenInExcel = s.OpenInExcel
	s.Results.ExportAs = s.exportAs
	s.Results.Server = resultsSorter{s} // reads s.Runner, set below
	s.Results.Deriver = resultsSorter{s}
	s.Results.noPopoverAnim = opts.Deterministic
	s.Results.OnSortEdit = s.editQueryForSort
	s.Results.OnDeriveEdit = s.editQueryForExtend
	s.Results.OnDerivePromote = s.promoteDerivedRun
	s.Results.OnInferOrderBy = s.inferOrderByForResults
	s.Results.OnDeriveState = s.syncControls
	s.Results.OpenWindow = func() { s.OpenResultsWindow(TabResults) }
	s.JSON.OpenWindow = func() { s.OpenResultsWindow(TabJSON) }
	s.Results.OnServerOrder = s.cancelSortEdit
	s.Results.PreviewObject = s.Preview
	s.Results.ShowInExplorer = s.showInExplorer
	s.Results.LoadRows = s.loadCreatedRows
	s.Job.shell, s.Job.src.shell = s, s
	s.wireColumnStyles()
	s.History = newHistoryPane(s, opts.Jobs)
	s.Runs = s.History.Runs
	s.History.SetPricing(a.usage.Pricing())
	s.Diags = newDiagnosticsPane(s)
	s.wireZoom()

	partitions := opts.Partitions
	if partitions == nil {
		partitions = app.CatalogPartitions(s.catalogStore)
	}

	jobs := app.NewJobCache(app.MaxCachedJobs, app.MaxJobCacheBytes)
	s.scripts = app.NewScriptStore(opts.Jobs, jobs)

	s.Runner = app.NewRunner(app.RunnerOptions{
		Backend:    opts.Queries,
		Metadata:   opts.Backend,
		Partitions: partitions,
		Jobs:       opts.Jobs,
		JobCache:   jobs,
		Storage:    opts.Storage,
		// Previews read one window: a single stream (nil: Storage).
		PreviewStorage: opts.PreviewStorage,
		Post:           s.main,
		OnUpdate:       s.onRunUpdate,
		OnLateJob:      s.onLateJob,
		SpillDir:       opts.SpillDir,
		Stops:          opts.Stops,
	})
	s.Runner.SetPreviewBase(func(bq.TableRef) (bq.QueryRequest, error) { return s.previewRequest("") })

	s.lineage = newLineageCtl(s) // before the bottom pane and the tables loader's first fetch

	content := appkit.SplitViewController(false, "", []appkit.SplitItem{
		{Controller: appkit.ViewController(s.editorArea()), MinThickness: editorMin, HoldingWeight: editorResultsHolding},
		{Controller: appkit.ViewController(s.bottomPane()), MinThickness: resultsMin, HoldingWeight: editorResultsHolding},
	})

	s.contentSplit = content
	s.Split = appkit.SplitViewController(true, "", []appkit.SplitItem{
		{Kind: appkit.SplitSidebar, Controller: appkit.ViewController(s.sidebar()), MinThickness: sidebarMin, MaxThickness: appkit.NoMaxThickness},
		{Kind: appkit.SplitContent, Controller: content, MinThickness: contentMin, DragCollapse: true},
		{Kind: appkit.SplitInspector, Controller: appkit.ViewController(s.Inspector.View), MinThickness: inspectorMin, MaxThickness: appkit.NoMaxThickness, HoldingWeight: inspectorHolding},
	})
	s.fitSidebarMin()

	s.Window = appkit.NewWindow(AppName, appkit.MakeRect(0, 0, defaultWidth, defaultHeight))
	s.vim = newVimController(s.Window, shellVimHost{s})
	s.Editor.onResponderChange = func() { s.vim.onResponderChanged() }
	s.vim.setLeader(a.vimCfg.Leader)
	s.vim.setEnabled(a.vimCfg.Navigation, a.vimCfg.HintChars)
	s.Editor.WatchFocus(s.Window)
	// An autosave (on the timer goroutine) clears the edited dot.
	s.Workspace.SetOnWrite(func() { s.main(s.showTitle) })
	appkit.SetKeyEquivalentHandler(s.Window, s.handleKey)
	appkit.SetWindowCloseHandlers(s.Window, appkit.WindowCloseHandlers{ShouldClose: s.shouldClose, WillClose: s.willClose})
	objc.Msg(s.Window, "setContentViewController:", s.windowRoot(s.Split))
	objc.Msg(s.Window, "setContentSize:", appkit.Size{Width: defaultWidth, Height: defaultHeight})
	appkit.SetContentMinSize(s.Window, windowMinWidth, windowMinHeight)
	objc.Msg(s.Window, "center")
	appkit.SetToolbar(s.Window, "BQUIMainToolbar", s.toolbarItems())
	s.restoreWorkspace()
	s.Runs.Reload()
	if a.Theme == nil {
		a.ApplyTheme(a.settings.Theme) // the first window: apply the saved theme
	} else {
		s.applyTheme(a.Theme)
	}

	s.RebuildMenus() // theme check marks

	// The saved frame and divider positions, or the defaults on first
	// launch; then keep recording them.
	if !s.restoreFrames() {
		s.applyDefaultSplits()
	}

	s.restoreLayout()
	s.syncDocTablesVisible()
	s.watchFrames()
	s.watchKey()
	s.watchContent()

	s.Explorer.Model.SetProjects(s.settings.PinnedProjects)
	s.Explorer.Model.SetStarred(s.settings.Starred)

	if s.settings.StarredOnly {
		s.Explorer.SetStarredOnly(true)
	}
	if len(a.windows) == 1 {
		a.LoadProjects()
	} else {
		s.rebuildBillingMenu()
	}

	s.syncControls()
	objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	s.Editor.AllowFocus()
	objc.Msg(s.Window, "makeFirstResponder:", s.Editor.Web.View)

	return s, nil
}

// billingChanged updates the window for a new billing project: the
// explorer when it was pinned, bqls, the picker and the job list.
func (s *Shell) billingChanged(pinned bool) {
	if pinned {
		s.showPinned()
	}

	s.Editor.ConfigureLSP(s.lspOptions())
	s.refreshTables() // queued behind didChangeConfiguration
	s.rebuildBillingMenu()

	if s.History != nil {
		s.History.BillingChanged()
	}
}

// showPinned shows the pinned projects in the explorer.
func (s *Shell) showPinned() {
	s.Explorer.Model.SetProjects(s.settings.PinnedProjects)
	s.Explorer.Model.SetStarred(s.settings.Starred)

	if s.settings.StarredOnly {
		s.Explorer.SetStarredOnly(true)
	}
}

// ProjectChoices are the billing projects offered: listed projects plus
// pinned ones the user chose, never the public datasets project.
func (s *Shell) ProjectChoices() []string {
	out := slices.Clone(s.all)

	for _, p := range s.settings.PinnedProjects {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}

	out = slices.DeleteFunc(out, func(p string) bool { return p == store.DefaultPinned })
	slices.Sort(out)

	return out
}

// rebuildBillingMenu lists the user's projects in the status bar's
// billing pull-down.
func (s *Shell) rebuildBillingMenu() {
	s.Bar.SetBillingMenu(app.ProjectMenu(s.projectMenuInput()))
}

// onProjectPicked acts on the item chosen in the status bar's billing
// pull-down.
func (s *Shell) onProjectPicked(popup objc.ID) {
	item := objc.Msg(popup, "selectedItem")
	tag := objc.Send[int64](item, "tag")
	title := objc.GoString(objc.Msg(item, "title"))

	switch app.ProjectPick(tag) {
	case app.PickProject:
		s.PickBillingProject(title)
	case app.PickEnterID:
		if id, ok := appkit.Prompt("Billing Project", "Enter the ID of a project you can run BigQuery jobs in (for example my-project-123).", s.settings.BillingProject); ok {
			if id = strings.TrimSpace(id); id != "" {
				s.PickBillingProject(id)
			}
		}
	case app.PickRefresh:
		s.LoadProjects()
	case app.PickNone:
	}
}

func (s *Shell) menus() []appkit.Menu {
	cmd, shift, opt := appkit.ModCommand, appkit.ModShift, appkit.ModOption

	return []appkit.Menu{
		{Role: appkit.MenuApp, Title: AppName, Items: []appkit.MenuItem{
			{Title: "About " + AppName, Symbol: "info.circle", Action: "orderFrontStandardAboutPanel:"},
			{},
			{Title: "Settings…", Symbol: "gearshape", ID: "bqui.settings", Run: s.ShowPreferences},
			{Title: "Open bqlang Settings File", Symbol: "doc.badge.gearshape", ID: "bqui.openUserConfig", Run: s.OpenUserConfig},
			{Title: "Open Keyboard Shortcuts File", Symbol: "keyboard", ID: "bqui.openKeybindings", Run: s.OpenKeybindings},
			{},
			{Title: resetInterfaceTitle, Symbol: "arrow.counterclockwise", ID: "bqui.resetLayout", Run: s.ConfirmResetLayout},
			{},
			{Title: "Hide " + AppName, Symbol: "eye.slash", Action: "hide:", Key: "h"},
			{Title: "Hide Others", Symbol: "eye.slash.circle", Action: "hideOtherApplications:", Key: "h", Mods: cmd | opt},
			{Title: "Show All", Symbol: "eye", Action: "unhideAllApplications:"},
			{},
			{Title: "Quit " + AppName, Symbol: "power", Action: "terminate:", Key: "q"},
		}},
		{Title: "File", Items: []appkit.MenuItem{
			{Title: "New Window", Symbol: "macwindow.badge.plus", ID: "bqui.newWindow", Run: func() { s.NewWindow() }},
			{Title: "New Query", Symbol: "square.and.pencil", ID: "bqui.newQuery", Run: s.NewQuery},
			{Title: "New Folder…", Symbol: "folder.badge.plus", ID: "bqui.newWorkbook", Run: func() { s.PromptNewFolder("") }},
			{},
			{Title: "Open…", Symbol: "doc.text", ID: "bqui.open", Run: s.ChooseQuery},
			{Title: "Open Folder…", Symbol: "folder", ID: "bqui.openFolder", Run: s.ChooseFolder},
			s.openRecentFolderMenu(),
			{},
			{Title: "Save", Symbol: "square.and.arrow.down", ID: "bqui.save", Run: s.SaveNow},
			{Title: "Save As…", Symbol: "square.and.arrow.down.on.square", ID: "bqui.saveAs", Run: s.SaveAsNow},
			{},
			{Title: "Close Window", Symbol: "xmark.square", Action: "performClose:", Key: "w"},
		}},
		{Title: "Edit", Items: []appkit.MenuItem{
			{Title: "Undo", Symbol: "arrow.uturn.backward", Run: func() { s.editCommand("undo") }, Key: "z", WorksWhenModal: true},
			{Title: "Redo", Symbol: "arrow.uturn.forward", Run: func() { s.editCommand("redo") }, Key: "z", Mods: cmd | shift, WorksWhenModal: true},
			{},
			{Title: "Cut", Symbol: "scissors", Action: "cut:", Key: "x"},
			{Title: "Copy", Symbol: "doc.on.doc", Action: "copy:", Key: "c"},
			{Title: "Paste", Symbol: "doc.on.clipboard", Action: "paste:", Key: "v"},
			{Title: "Select All", Symbol: "selection.pin.in.out", Action: "selectAll:", Key: "a"},
			{},
			{Title: "Insert Reference", Symbol: "text.insert", Mirror: true, ID: "bqui.insertReference", Run: s.InsertReference, Enabled: s.insertEnabled},
			{Title: "Copy SQL Reference", Symbol: "chevron.left.forwardslash.chevron.right", ID: "bqui.copyReference", Run: s.CopyReference, Enabled: s.copyEnabled},
			{},
			// Monaco handles these keys itself; the menu items cover mouse use.
			// They act on the SQL editor only, so they are off while another
			// pane has focus (⌘F in Results must not search a hidden editor).
			{Title: "Find…", Symbol: "magnifyingglass", Key: "f", Run: func() { s.Editor.Action("actions.find") }, Enabled: s.EditorFocused},
			{Title: "Find and Replace…", Symbol: "text.magnifyingglass", Key: "f", Mods: cmd | opt, Run: func() { s.Editor.Action("editor.action.startFindReplaceAction") }, Enabled: s.EditorFocused},
			{Title: "Find Next", Symbol: "chevron.down", Key: "g", Run: func() { s.Editor.Action("editor.action.nextMatchFindAction") }, Enabled: s.EditorFocused},
			{Title: "Find Previous", Symbol: "chevron.up", Key: "g", Mods: cmd | shift, Run: func() { s.Editor.Action("editor.action.previousMatchFindAction") }, Enabled: s.EditorFocused},
			{},
			{Title: "Command Palette…", Symbol: "command", Key: "p", Mods: cmd | shift, Run: func() { s.Editor.Action("editor.action.quickCommand") }, Enabled: s.EditorFocused},
		}},
		s.viewMenu(),
		{Title: "Query", Items: []appkit.MenuItem{
			{Title: "Run", Symbol: "play.fill", ID: "bqui.run", Run: func() { s.Editor.RequestRun(false) }, Enabled: s.runEnabled},
			{Title: "Run Statement at Cursor", Symbol: "text.line.first.and.arrowtriangle.forward", ID: "bqui.runStatement", Run: func() { s.Editor.RequestRun(true) }, Enabled: s.runEnabled},
			{Title: "Stop", Symbol: "stop.fill", ID: "bqui.stop", Run: s.Stop, Enabled: s.stopEnabled},
			{},
			s.openQuerySubmenu(),
			{},
			{Title: "Compose…", Symbol: "sparkles", ID: "bqui.compose", Run: s.Compose, Enabled: s.composeHereEnabled},
			s.composeAgentMenu(),
			s.ghostMenu(),
			{},
			{Title: "Format", Symbol: "text.alignleft", ID: "bqui.format", Run: func() { s.Editor.Format() }, Enabled: s.formatEnabled},
			{Title: "Fix All Lint Problems", Symbol: "wand.and.stars", ID: "bqui.fixAll", Run: func() { s.Editor.FixAll() }, Enabled: s.fixAllEnabled},
			// The action works at the cursor, so only while the editor has focus.
			{Title: "Go to Definition", Symbol: "arrow.right.circle", ID: "bqui.goToDefinition", Run: func() { s.Editor.GoToDefinition() }, Enabled: s.EditorFocused},
			{Title: "Show Hover", Symbol: "info.circle", ID: "bqui.showHover", Run: func() { s.Editor.ShowHover() }, Enabled: s.EditorFocused},
			{},
			{Title: "BigQuery Session Mode", Symbol: "link", ID: "bqui.toggleSession", Run: s.ToggleSessionMode, Checked: s.sessionOn},
			{Title: "End Session", Symbol: "xmark.circle", ID: "bqui.endSession", Run: s.EndSession, Enabled: s.sessionOn},
			{},
			s.resultsExportMenu(),
		}},
		{Role: appkit.MenuWindows, Title: "Window", Items: []appkit.MenuItem{
			{Title: "Minimize", Symbol: "minus.square", Action: "performMiniaturize:", Key: "m"},
			{Title: "Zoom", Symbol: "plus.square", Action: "performZoom:"},
			{},
			{Title: "Bring All to Front", Symbol: "square.stack.3d.up", Action: "arrangeInFront:"},
		}},
		s.helpMenu(),
	}
}

func (s *Shell) toolbarItems() []*appkit.ToolbarItem {
	return []*appkit.ToolbarItem{
		{Kind: appkit.ToolbarToggleSidebar},
		{Kind: appkit.ToolbarSidebarSeparator},
		{Kind: appkit.ToolbarFlexibleSpace},
		{ID: "run", Kind: appkit.ToolbarButton, Label: "Run", Symbol: "play.fill", ToolTip: s.shortcutTip("Run", "bqui.run"), VisibilityPriority: appkit.ToolbarVisibilityHigh, Run: func() { s.Editor.RequestRun(false) }, Enabled: s.runEnabled},
		{ID: "stop", Kind: appkit.ToolbarButton, Label: "Stop", Symbol: "stop.fill", ToolTip: s.shortcutTip("Stop", "bqui.stop"), VisibilityPriority: appkit.ToolbarVisibilityHigh, Run: s.Stop, Enabled: s.stopEnabled},
		{ID: "format", Kind: appkit.ToolbarButton, Label: "Format", Symbol: "text.alignleft", ToolTip: s.shortcutTip("Format SQL", "bqui.format"), VisibilityPriority: appkit.ToolbarVisibilityHigh, Run: func() { s.Editor.Format() }, Enabled: s.formatEnabled},
		{Kind: appkit.ToolbarInspectorSeparator},
		{Kind: appkit.ToolbarToggleInspector},
	}
}

// onRun receives the SQL the editor resolved (selection, statement at the
// cursor, or whole script) and runs it in the billing project. While a query
// runs it is ignored, like the disabled Run command: the editor's own ⌘↩
// binding reaches here without menu validation.
func (s *Shell) onRun(req RunRequest) {
	if req.Doc != "" && req.Doc != s.Workspace.DocKey() {
		return
	}

	if s.runBlocked() {
		return
	}

	s.runFromEditor(req)
}

// ShowHistory shows the History tab in its current scope, refreshed.
func (s *Shell) ShowHistory() {
	first := !s.History.shown

	s.SelectTab(TabHistory) // loads on the first visit

	if !first {
		s.History.Reload()
	}
}

// firstPageRows is how many rows the first jobs.query page returns inline;
// larger results stream through the Storage Read API.
const firstPageRows = 5000

// RunSQL runs a query under the open query's configuration and workbook
// label, and shows its results.
func (s *Shell) RunSQL(sql string) {
	s.startRun(sql, nil, s.Workspace.DocPath())
}

// RunFileSQL runs sql, the text of the query file at path, under that
// file's configuration and workbook label (the Workbooks tree's Run,
// which may run a query that is not open).
func (s *Shell) RunFileSQL(sql, path string) {
	s.startRunFor(sql, nil, path, path != "" && path == s.Workspace.Tab().File)
}

// JobsBackend is the backend that lists and inspects jobs (smoke checks).
func (s *Shell) JobsBackend() app.JobsBackend { return s.opts.Jobs }

// Config is the shared configuration loader (smoke checks).
func (s *Shell) Config() *bqconfig.Loader { return s.opts.Config }

// lspNeedsConfigure reports whether bqls needs the options again when the
// user file is read: the login shell resolved another gcloud, or the copy
// of INFORMATION_SCHEMA.COLUMNS ([ui.catalog]) changed.
func lspNeedsConfigure(sent bqconfig.LSPOptions, now *bqconfig.LSPOptions) bool {
	return sent.GcloudPath != now.GcloudPath ||
		sent.ExternalInfoSchemaColumnsID != now.ExternalInfoSchemaColumnsID ||
		sent.ExternalInfoSchemaColumnsPartition != now.ExternalInfoSchemaColumnsPartition
}

// applyUserSettings applies the [ui] table of the user file to the editor and
// has bqpls re-read the open query's configuration. It runs at launch and
// whenever the app comes to the front, so edits made in another editor take
// effect without a restart.
func (s *Shell) applyUserSettings() {
	s.Editor.ReloadConfig()
	s.layoutCache.clear()
	s.reloadSnippets(true)
	s.reloadKeybindings()

	path := s.Workspace.DocPath()

	cfg, err := s.opts.Config.ConfigFor(path, path == "")
	if err != nil {
		// As a run shows it, once per error: this runs every time the app
		// comes to the front, and the banner may have been dismissed.
		if err.Error() != s.configErr {
			s.configErr = err.Error()
			s.problem(configProblem(err))
		}

		return
	}

	s.configErr = ""

	opts, warnings := app.EditorOptions(cfg.UI)
	_, appearanceWarnings := app.ReadAppearance(cfg.UI) // App applies these across windows
	warnings = append(warnings, appearanceWarnings...)
	s.trimTrailing = app.TrimTrailingWhitespace(cfg.UI)
	s.Workspace.SetTrimTrailingWhitespace(s.trimTrailing)
	s.syncEditorVimOff(opts)
	s.applyGhostOptions(opts)
	s.Editor.SetOptions(opts)
	s.refreshTables() // the open query's configuration may set other defaults

	spill, _, warning := app.SpillLimit(cfg.UI) // 0 when unset: the default
	s.Runner.SetMaxSpillBytes(spill)

	jsonCols := app.JSONWidth(cfg.UI) // [ui.results] warnings come with SpillLimit's
	s.sortEdits.mode = app.SortEditsQuery(cfg.UI)
	s.Results.SetJSONColumns(jsonCols)
	s.Inspector.SetJSONColumns(jsonCols)

	previewRows, previewWarnings := app.PreviewRows(cfg.UI)
	s.Runner.SetPreviewRows(previewRows)
	warnings = append(warnings, previewWarnings...)

	_, labelWarnings := app.AutoLabels(cfg.UI) // runs read it from the file (applyConfig)
	warnings = append(warnings, labelWarnings...)

	_, lineageWarnings := app.LineageEnabled(cfg.UI)
	warnings = append(warnings, lineageWarnings...)

	_, folderWarnings := app.FolderExtensions(cfg.UI) // App applies them to every library
	warnings = append(warnings, folderWarnings...)

	keep, keepWarnings := app.SnapshotKeep(cfg.UI)
	s.Workspace.SetSnapshotKeep(keep)
	warnings = append(warnings, keepWarnings...)

	symbol, symbolWarnings := app.ReadUserCurrencySymbol(s.opts.Config.UserConfigPath())
	pricing, usageWarnings := app.ReadPricing(cfg.UI, symbol)
	usageWarnings = append(symbolWarnings, usageWarnings...)
	if s.usage != nil {
		s.usage.SetPricing(pricing)
	}

	if s.userUsage != nil {
		s.userUsage.SetPricing(pricing)
	}

	if s.usage != nil || s.userUsage != nil {
		s.refreshAllUsage()
	}

	warnings = append(warnings, usageWarnings...)
	warnings = append(warnings, s.applyComposeSettings(cfg.UI)...)
	if lspo := s.lspOptions(); s.Editor != nil && lspNeedsConfigure(s.Editor.Configured(), lspo) {
		s.Editor.ConfigureLSP(lspo)
	}
	warnings = append(warnings, s.fonts.warnings...)
	s.probeAutocomplete()

	if warning != "" {
		warnings = append(warnings, warning)
	}

	for _, w := range append(cfg.Warnings, warnings...) {
		if !s.warned[w] {
			if s.warned == nil {
				s.warned = map[string]bool{}
			}

			s.warned[w] = true
			slog.Default().Warn("configuration", "warning", w)
		}
	}

	if len(warnings) > 0 {
		s.warn(cfg.UserConfigPath + ": " + warnings[0])
	}

	if s.prefs != nil {
		s.prefs.refreshFromDisk()
	}
}

// applyConfig adds the labels and byte limit of the open document's
// .bqlang/config.toml configuration to a run, and bqui's automatic labels.
func (s *Shell) applyConfig(req *bq.QueryRequest) error {
	return s.applyConfigOf(req, s.Workspace.DocPath(), app.ConfigScope{Doc: s.Workspace.Tab().SQL})
}

// applyConfigOf is applyConfig for the query file at path, which need not
// be open, with req.SQL taken from scope (its Doc and Origin). The file's
// workbook labels the job when path is a library query.
func (s *Shell) applyConfigOf(req *bq.QueryRequest, path string, scope app.ConfigScope) error {
	cfg, err := s.opts.Config.ConfigFor(path, path == "")
	if err != nil {
		return err
	}

	if lib := s.Workspace.Library(); lib != nil && path != "" {
		if q, ok := lib.Find(path); ok {
			scope.Workbook = q.Workbook
		}
	}

	return app.ApplyConfig(cfg, req, scope)
}

func (s *Shell) showRun(r *app.Run) { s.showRunFrom(r, s.chartSource(r)) }

// loadCreatedRows shows, instead of r, a run that reads the rows of the
// table r's CTAS created (Load Rows). A script statement's run stays the
// job tree's pick; another run keeps the editor's marks and query file.
func (s *Shell) loadCreatedRows(r *app.Run) {
	if r == nil || r != s.Results.Current() || !app.CanLoadRows(r.Snapshot()) {
		return
	}

	next := s.Runner.LoadCreatedRows(r)

	if s.pick.child == r {
		s.pick.child = next
		s.showChild(next, next.Release)

		return
	}

	id, nextID := r.Snapshot().ID, next.Snapshot().ID
	if m := s.editorRun; m != nil && m.id == id {
		m.id = nextID
	}

	file := s.resultsFileOf(id)
	src := s.chartSource(next)
	if file != "" {
		srcPath := s.Workspace.Sidecars().PathOf(file)
		if srcPath == "" {
			srcPath = s.Workspace.Tab().File
		}

		src = chartSource{FileID: file, Path: srcPath, Query: true}
	}

	s.showRunFrom(next, src)

	if file != "" {
		s.noteResultsFile(next, file)
	}
}

// showRunFrom shows r, whose chart uses src's picks, with a new job tree.
func (s *Shell) showRunFrom(r *app.Run, src chartSource) {
	s.pick.drop(r)
	s.dropOtherRun(r)
	s.showRunCore(r, src)
	s.pick.follow(r)
}

// showRunCore shows r in Results, JSON and Chart. The editor run, its
// marks and the job tree stay: a script's statement shows this way.
func (s *Shell) showRunCore(r *app.Run, src chartSource) {
	s.resultsFile = shownFile{}
	s.Results.Show(r)
	s.Results.SetStyleKey("") // noteResultsFile names the query file, when there is one
	s.JSON.Update(r.Snapshot())
	s.Chart.Show(r, src)
	s.syncControls()
}

// ShowRun displays r in both the Results and JSON panes (smoke checks).
func (s *Shell) ShowRun(r *app.Run) { s.showRun(r) }

// Tabs returns the bottom tab segmented control (smoke checks).
func (s *Shell) Tabs() *appkit.Segmented { return s.tabs }

// bottomPane stacks the bottom tabs' panes under a segmented switcher.
func (s *Shell) bottomPane() objc.ID {
	s.tabOrder = bottomTabOrder(s.lineageOn)
	s.tabs = appkit.NewSegmented(s.bottomLabels(), func(seg int) { s.SelectTab(tabAt(s.tabOrder, seg)) })
	objc.Msg(s.tabs.View, "setControlSize:", controlSizeSmall)
	s.tabs.SetFont(bottomTabFontSize)
	s.tabs.FitWidths(bottomTabPadding, bottomTabMinWidth)
	objc.Msg(s.tabs.View, "setAutoresizingMask:", uint64(0))
	// By ID, not segment.
	tabs := s.Script.Tabs() // Results … Graph, each with the statement listing
	tabViews := []objc.ID{tabs[spResults], tabs[spJSON], tabs[spChart], tabs[spPlan], tabs[spGraph], s.Job.View, s.History.View, s.lineage.host, s.Diags.View}

	if s.lineageOn {
		s.lineage.buildTab()
	}

	tabScroll := objc.Msg(objc.New("NSScrollView"), "autorelease") // see appkit.NewView
	objc.Msg(tabScroll, "setBorderType:", uint64(0))
	objc.Msg(tabScroll, "setDrawsBackground:", false)
	objc.Msg(tabScroll, "setHasVerticalScroller:", false)
	objc.Msg(tabScroll, "setHasHorizontalScroller:", false)
	objc.Msg(tabScroll, "setDocumentView:", s.tabs.View)
	s.tabScroll = tabScroll

	objc.Msg(tabScroll, "setPostsFrameChangedNotifications:", true)
	resized := objc.TargetFor(tabScroll, func(objc.ID) { s.fitBottomTabs(false) })
	objc.Msg(objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter"),
		"addObserver:selector:name:object:",
		resized, objc.Sel(objc.ActionSelector), objc.String("NSViewFrameDidChangeNotification"), tabScroll)

	tabHeight := appkit.ViewBounds(s.tabs.View).Size.Height
	if tabHeight <= 0 {
		tabHeight = objc.Send[appkit.Size](s.tabs.View, "fittingSize").Height
	}

	v := appkit.NewView()
	// The job tree's views are autoreleased: made here, where they join
	// the view tree at once, so no autorelease pool drains them first.
	s.pick = newJobPick(s, s.scripts)
	s.pick.formatter = s.Job.fmt
	jobs := s.pick.list.View
	objc.Msg(v, "addSubview:", jobs)
	appkit.UseAutoLayout(tabScroll)
	objc.Msg(v, "addSubview:", tabScroll)

	s.tabMore = appkit.IconButton(appkit.Icon{Symbol: "chevron.right.2"}, "More Tabs", s.showTabMenu)
	appkit.UseAutoLayout(s.tabMore)
	appkit.SetHidden(s.tabMore, true)
	objc.Msg(v, "addSubview:", s.tabMore)

	content := appkit.NewView()
	appkit.UseAutoLayout(content)
	objc.Msg(v, "addSubview:", content)

	s.tabDeck = newTabDeck(content, tabViews, TabResults)

	s.tabHeight = appkit.EqualConst(appkit.Anchor(tabScroll, "heightAnchor"), tabHeight)
	s.tabMoreW = appkit.EqualConst(appkit.Anchor(s.tabMore, "widthAnchor"), 0)
	s.tabMoreGap = appkit.Equal(appkit.Anchor(tabScroll, "trailingAnchor"), appkit.Anchor(s.tabMore, "leadingAnchor"), 0)
	appkit.Activate(
		s.tabHeight, s.tabMoreW, s.tabMoreGap,
		appkit.Equal(appkit.Anchor(tabScroll, "topAnchor"), appkit.Anchor(v, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(s.tabMore, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), -bottomTabTrailing),
		appkit.Equal(appkit.Anchor(s.tabMore, "centerYAnchor"), appkit.Anchor(tabScroll, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "topAnchor"), appkit.Anchor(tabScroll, "bottomAnchor"), 2),
		appkit.Equal(appkit.Anchor(content, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "bottomAnchor"), appkit.Anchor(v, "bottomAnchor"), 0),
	)
	// The tree beside the tabs: unfolded from the pane's top, folded beside
	// the tab content only (the tab bar keeps the full width).
	appkit.Activate(s.pick.list.placeBeside(appkit.Anchor(v, "topAnchor"), appkit.Anchor(v, "bottomAnchor"),
		appkit.Anchor(v, "leadingAnchor"), tabScroll, content, 10)...)

	s.SelectTab(TabResults)

	return v
}

func (s *Shell) fitBottomTabs(force bool) {
	if s.tabs == nil || s.tabs.View == objc.Nil || s.fittingTabs {
		return
	}

	s.fittingTabs = true
	defer func() { s.fittingTabs = false }()

	labels := s.bottomLabels()

	// The control's border and dividers count too: without them a row
	// that misses by a few points is taken as fitting, and scrolls.
	fullSum := s.tabs.ChromeWidth()
	for _, w := range s.tabs.MeasureWidths(labels, bottomTabPadding, bottomTabMinWidth) {
		fullSum += w
	}

	// The width the tabs have without the More button: from the strip's
	// start to the pane's trailing inset. Neither moves when the button
	// shows, so showing it cannot change the answer (the strip's own
	// width does, and a notification read before layout caught up once
	// toggled the button on every pass).
	clipW := 0.0
	if pane := objc.Msg(s.tabScroll, "superview"); pane != objc.Nil {
		clipW = appkit.ViewBounds(pane).Size.Width - appkit.ViewFrameIn(s.tabScroll, pane).Origin.X - bottomTabTrailing
	}

	compact := clipW > 0 && fullSum > clipW+0.5

	compactSum := s.tabs.ChromeWidth()
	for _, w := range s.tabs.MeasureWidths(labels, bottomTabCompactPad, bottomTabCompactMinW) {
		compactSum += w
	}

	s.showTabMore(clipW > 0 && compactSum > clipW+0.5)

	if !force && compact == s.tabsCompact {
		return
	}

	s.tabsCompact = compact
	pad, minW := bottomTabPadding, bottomTabMinWidth
	if compact {
		pad, minW = bottomTabCompactPad, bottomTabCompactMinW
	}

	for i, lbl := range labels {
		s.tabs.SetSegmentLabel(i, lbl)
	}

	s.tabs.FitWidths(pad, minW)
}

// showTabMore shows the More Tabs button, when even the compact tabs do
// not fit, or folds it away, on the next turn of the main loop. It is
// called from the strip's frame-change notification, inside a layout
// pass that has already placed the strip: a constraint changed there
// moved the button but not the strip, which ran on under it until some
// later change.
func (s *Shell) showTabMore(show bool) {
	s.tabMoreWant = show

	if s.tabMoreSoon || objc.Send[bool](s.tabMore, "isHidden") != show {
		return
	}

	s.tabMoreSoon = true

	s.main(func() {
		s.tabMoreSoon = false
		show := s.tabMoreWant

		if objc.Send[bool](s.tabMore, "isHidden") != show {
			return
		}

		width, gap := 0.0, 0.0
		if show {
			// Its own size: fittingSize would read the folded width.
			width, gap = math.Ceil(objc.Send[appkit.Size](s.tabMore, "intrinsicContentSize").Width), -bottomTabMoreGap
		}

		objc.Msg(s.tabMoreW, "setConstant:", width)
		objc.Msg(s.tabMoreGap, "setConstant:", gap)
		appkit.SetHidden(s.tabMore, !show)
	})
}

// showTabMenu opens the More Tabs menu under its button.
func (s *Shell) showTabMenu() { appkit.PopUpMenu(s.tabMore, s.tabMenuItems()) }

// tabMenuItems lists every bottom tab for the More Tabs menu, the one
// shown checked and those without a job disabled.
func (s *Shell) tabMenuItems() []appkit.MenuItem {
	labels := s.bottomLabels()
	items := make([]appkit.MenuItem, len(s.tabOrder))

	for seg, id := range s.tabOrder {
		items[seg] = appkit.MenuItem{
			Title:   labels[seg],
			Run:     func() { s.SelectTab(id) },
			Checked: func() bool { return s.SelectedTab() == id },
			Enabled: func() bool { return s.tabEnabled(id) },
		}
	}

	return items
}

// tabsOverflow reports whether the More Tabs button shows.
func (s *Shell) tabsOverflow() bool {
	return s.tabMore != objc.Nil && !objc.Send[bool](s.tabMore, "isHidden")
}

// SelectTab switches the bottom pane to tab i, an ID (TabResults…).
// Without a job to show, the job tabs are disabled and Results is shown
// instead, as it is for a tab that has no segment.
func (s *Shell) SelectTab(i int) {
	if s.syncControls(); !s.tabEnabled(i) || segOf(s.tabOrder, i) < 0 {
		i = TabResults
	}

	seg := segOf(s.tabOrder, i)
	s.tabs.Select(seg)
	s.scrollTabToVisible(seg)

	s.tabDeck.show(i)
	// The tab shown sets the tree's bound: the tree gives way to a tab
	// that needs more room, here, before layout would take it from the
	// window's sidebar or inspector, and takes back a dragged width when
	// the room returns.
	s.pick.list.fitSuperview()

	s.Chart.SetVisible(i == TabChart)

	if i == TabGraph && s.Statement != nil {
		objc.Msg(s.tabDeck.views[i], "layoutSubtreeIfNeeded")
		s.Statement.Revealed()
	}

	// A row shown from one view is shown the way the other view does.
	if i == TabResults || i == TabJSON {
		s.Inspector.SyncRowForm(i == TabJSON)
	}

	s.recordBottomTab(i)

	if i == TabHistory {
		s.History.Shown()
	}

	if s.lineage != nil {
		s.lineage.sync()
	}
}

// SelectedTab is the selected bottom tab's ID.
func (s *Shell) SelectedTab() int {
	if s.tabs == nil {
		return TabResults
	}

	return tabAt(s.tabOrder, s.tabs.Selected())
}

// TabSegmentEnabled reports whether tab id's segment is enabled; false
// when it has none (smoke checks).
func (s *Shell) TabSegmentEnabled(id int) bool {
	seg := segOf(s.tabOrder, id)

	return seg >= 0 && s.tabs.Enabled(seg)
}

// scrollTabToVisible scrolls segment i of the tab bar into view.
func (s *Shell) scrollTabToVisible(i int) {
	if s.tabs == nil || s.tabs.View == objc.Nil {
		return
	}

	n := s.tabs.SegmentCount()
	if i < 0 || i >= n {
		return
	}

	b := appkit.ViewBounds(s.tabs.View)
	if b.Size.Width <= 0 || b.Size.Height <= 0 {
		return
	}

	var x float64
	for j := range i {
		x += s.tabs.SegmentWidth(j)
	}

	w := s.tabs.SegmentWidth(i)
	if w <= 0 {
		return
	}

	if i == n-1 && b.Size.Width-x > w {
		w = b.Size.Width - x
	}

	objc.Send[bool](s.tabs.View, "scrollRectToVisible:", appkit.MakeRect(b.Origin.X+x, b.Origin.Y, w, b.Size.Height))
}

// onRunUpdate routes runner updates to the panes.
func (s *Shell) onRunUpdate(r *app.Run) {
	shown, _ := s.follow(r)
	s.restoreHeldFocus(r)
	s.Inspector.PreviewPane().Update(r)
	s.Inspector.PartitionsPane().Update(r)
	s.pick.update(r, shown)
	s.followHeld(r)

	if shown && r == s.focusChild {
		s.focusChildResults()
	}

	snap := r.Snapshot()

	if snap.State == app.RunDone || snap.State == app.RunFailed || snap.State == app.RunCancelled {
		s.recordFinished(snap)
	}

	s.finishEditorRun(snap)
	s.tryBindRestoredRun(snap)

	if s.pastRunEnded(r, snap, shown) || !shown {
		return
	}

	s.syncControls()

	switch snap.State {
	case app.RunDone, app.RunFailed, app.RunCancelled:
		s.recordResults(snap)
		s.feedOpenedJob(snap)

		switch {
		case snap.Job == nil:
			s.Job.Clear(jobPaneNoJob)
		case snap.Kind == app.RunKindJob && snap.JobDetails != nil:
			// A reopened job had finished: the GetJob that loaded it is
			// final, so it is not asked for again.
			s.Job.ShowJobDetails(snap.JobDetails)
		default:
			s.Job.ShowJob(*snap.Job)
		}

		s.History.RefreshIfShown()
	case app.RunRunning, app.RunFetching:
	}
}

// followHeld follows a script's run held while one of its statements
// shows: Run and Stop follow it, and when it ends its results are
// recorded, so a relaunch shows the script.
func (s *Shell) followHeld(r *app.Run) {
	if s.pick.held == nil || s.pick.held.run != r {
		return
	}

	s.syncControls()

	switch snap := r.Snapshot(); snap.State {
	case app.RunDone, app.RunFailed, app.RunCancelled:
		s.recordResults(snap)
	case app.RunRunning, app.RunFetching:
	}
}

// ShowStage shows a plan stage in the inspector, revealing a collapsed
// inspector (stagepanel_darwin.go).
func (s *Shell) ShowStage(pl *plan.Plan, id int64) {
	s.ShowStageStep(pl, id, -1)
}

// ShowStageStep shows a plan stage in the inspector, revealing a collapsed
// inspector and focusing step (step < 0 shows the stage from the top).
func (s *Shell) ShowStageStep(pl *plan.Plan, id int64, step int) {
	if _, ok := pl.Stage(id); ok {
		s.setPaneCollapsed(inspectorItem, false)
		s.Inspector.showStageStep(pl, id, step, s.main)
	}
}

// CancelJob asks BigQuery to cancel a job from the history.
func (s *Shell) CancelJob(ref bq.JobRef) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectsTimeout)
		defer cancel()

		err := s.opts.Jobs.CancelJob(ctx, ref)

		s.main(func() {
			if err != nil {
				s.fail("Cancel failed", err)
			}

			s.History.Reload()
		})
	}()
}

// promoteDerivedRun adopts a newly promoted derived-column run into the Shell's
// secondary panes without resetting column styles.
func (s *Shell) promoteDerivedRun(prevID int, r *app.Run) {
	if s.editorRun != nil && s.editorRun.ownsRun(prevID) {
		s.editorRun.shownID = r.Snapshot().ID
	}

	s.rebindResultsRun(prevID, r)
	s.JSON.Update(r.Snapshot())
	s.Chart.Show(r, s.chartSource(r))
	s.showRunDetails(r.Snapshot())
	s.syncControls()
}

// Stop cancels a running export or derived-column job, else the current run:
// a script whose statement shows is stopped too.
func (s *Shell) Stop() {
	if s.exportCancel != nil {
		s.exportCancel()

		return
	}

	if s.Results != nil && s.Results.DerivePending() {
		s.Results.CancelDerive()

		return
	}

	if s.pick.heldGoing() {
		s.pick.held.run.Cancel()
	}

	if r := s.Results.Current(); r != nil {
		r.Cancel()
	}
}

// viewStatementResults is a statement's View Results: it picks the
// statement, selects Results and puts the focus in its grid (or on its
// statement summary) once the statement's run shows them.
func (s *Shell) viewStatementResults(stmt int) {
	s.pick.pickListed(stmt)
	s.SelectTab(TabResults)
	s.focusChild = s.pick.child
	s.focusChildResults()
}

// focusChildResults puts the focus in the picked statement's grid or
// summary once its run shows one (View Results).
func (s *Shell) focusChildResults() {
	if s.focusChild == nil || s.focusChild != s.Results.Current() {
		return
	}

	if s.Results.FocusGrid(s.Window) {
		s.focusChild = nil
	}
}

// Listing is the statement listing shown while a script is picked
// (smoke checks).
func (s *Shell) Listing() *ScriptPanes { return s.Script }

// JobList is the job tree beside the bottom tabs (smoke checks).
func (s *Shell) JobList() *JobList { return s.pick.list }

// StatementJob is the job ID the listing gives statement i of the tree's
// script ("" none; smoke checks).
func (s *Shell) StatementJob(i int) string {
	if i < 0 || i >= len(s.pick.script.Statements) {
		return ""
	}

	return s.pick.script.Statements[i].Ref.JobID
}

// HeldRun is the script run held while one of its statements shows
// (smoke checks; nil: none).
func (s *Shell) HeldRun() *app.Run {
	if s.pick.held == nil {
		return nil
	}

	return s.pick.held.run
}

// Status returns the results pane's run status. Main thread only.
func (s *Shell) Status() string { return s.Results.StatusText() }

// editorArea stacks the read-only note, the editor and the SQL error bar.
func (s *Shell) editorArea() objc.ID {
	s.LockNote = appkit.NewBanner()
	s.LockNote.Hide()

	lockBar := appkit.NewView()
	appkit.AddFilling(lockBar, s.LockNote.View, sqlErrorInset)
	appkit.SetHidden(lockBar, true)
	s.lockBar = lockBar

	s.SQLErrors = appkit.NewBanner()
	s.SQLErrors.Hide()

	bar := appkit.NewView()
	appkit.AddFilling(bar, s.SQLErrors.View, sqlErrorInset)
	appkit.SetHidden(bar, true)
	s.sqlErrorBar = bar

	// The editor stretches; the bar takes its natural height.
	appkit.SetHuggingPriority(s.Editor.Web.View, appkit.OrientVertical, appkit.PriorityDefaultLow)
	appkit.SetCompressionResistance(s.Editor.Web.View, appkit.OrientVertical, appkit.PriorityDefaultLow)

	stack := appkit.VStack(0, 0, lockBar, s.Editor.Web.View, bar)
	objc.Msg(stack, "setDistribution:", int64(0)) // NSStackViewDistributionFill

	area := appkit.NewView()
	appkit.AddFilling(area, stack, 0)

	return area
}

const sqlErrorInset = 8.0

// onCost shows bqls' estimate in the status bar (turning into a warning on a
// >10× scan jump or missing required partition filter) and its SQL errors in
// the error bar. The estimate matches the editor's code lenses even when some
// statement has an error.
func (s *Shell) onCost(c app.DocCost) {
	if c.URI != "" && !s.uriMatchesOpenDoc(c.URI) {
		return
	}

	s.lastCost = c
	s.applyCostDisplay(s.costWatch.OnCost(c))
	s.renderEditorNote()
}

// onPartitionFilter updates the status bar cost warning when bqpls reports or
// clears BQP001 (missing required partition filter) diagnostics.
func (s *Shell) onPartitionFilter(uri string, messages []string) {
	if uri != "" && !s.uriMatchesOpenDoc(uri) {
		return
	}

	if d, ok := s.costWatch.OnPartitionFilter(uri, messages); ok {
		s.applyCostDisplay(d)
	}
}

func (s *Shell) resetCostWatch() {
	s.lastCost = app.DocCost{}
	s.costWatch.Reset()
	s.applyCostDisplay(s.costWatch.Display())
}

func (s *Shell) acknowledgeCostRun() {
	s.applyCostDisplay(s.costWatch.AcknowledgeRun())
}

func (s *Shell) applyCostDisplay(d app.CostDisplay) {
	s.lastCostDisplay = d
	if s.Bar != nil {
		s.Bar.SetCost(d)
	}
}

// ApplyCost feeds a DocCost through the window's cost watcher (tests/smoke).
func (s *Shell) ApplyCost(c app.DocCost) { s.onCost(c) }

// LastCost is the last cost report the window took, with its SQL errors
// (smoke checks).
func (s *Shell) LastCost() app.DocCost { return s.lastCost }

// ApplyPartitionFilter feeds BQP001 diagnostics through the cost watcher (tests/smoke).
func (s *Shell) ApplyPartitionFilter(uri string, messages []string) {
	s.onPartitionFilter(uri, messages)
}

// CostDisplay returns the status bar's current cost display state (tests/smoke).
func (s *Shell) CostDisplay() app.CostDisplay { return s.lastCostDisplay }

// SetPrompt replaces the text prompt for rename dialogs (smoke checks; nil
// restores the modal dialog).
func (s *Shell) SetPrompt(fn func(message, info, value string) (string, bool)) {
	if fn == nil {
		fn = appkit.Prompt
	}

	s.prompt = fn
}

// CostText returns the estimate shown in the status bar (smoke checks).
func (s *Shell) CostText() string { return appkit.StringValue(s.Cost) }

func (s *Shell) syncEditorVimOff(opts map[string]any) {
	if vc, ok := opts["bquiVim"].(app.VimConfig); ok && !vc.Editor {
		s.editorVimMode, s.editorVimPending = "", ""
		if s.vim != nil && s.vim.whichKey != nil {
			s.vim.whichKey.hide()
		}
		if !s.vimCfg.Navigation && s.Bar != nil {
			s.Bar.SetVimStatus("", "")
		}
	}
}

// ShowVimHints opens or toggles Hint Mode on the window when [ui.vim] navigation is enabled.
func (s *Shell) ShowVimHints() {
	if s != nil && !s.closed && s.vim != nil && s.vimCfg.Navigation && windowCanShowHints(s.Window) {
		s.vim.showHints()
	}
}

func (s *Shell) onVimMode(mode, pending string) {
	s.editorVimMode, s.editorVimPending = mode, pending
	if s.vim != nil {
		s.vim.syncEditorPending(mode, pending, s.vimCfg.Editor)
	}
	if s.Bar == nil {
		return
	}

	if s.vim != nil && s.vim.state.Mode() == vimnav.ModeHints {
		return
	}

	if !s.vimCfg.Navigation {
		s.Bar.SetVimStatus(mode, pending)

		return
	}

	if s.vim != nil {
		kind := s.vim.currentFocusKind()
		if kind == vimnav.FocusVimEditor || (kind == vimnav.FocusEditor && s.vim.state.Pending() == "") {
			s.Bar.SetVimStatus(mode, pending)
		}
	}
}

func (s *Shell) onVimNav(ev VimNavEvent) {
	if s == nil || s.closed || (!s.vimCfg.Editor && !s.vimCfg.Navigation) {
		return
	}

	switch ev.Action {
	case "hints":
		if s.vimCfg.Navigation {
			s.ShowVimHints()
		}
	case "pane":
		if s.vimCfg.Navigation && s.vim != nil {
			if d, ok := vimnav.ParsePaneDir(ev.Dir); ok {
				s.vim.focusPane(d, 1)
			}
		}
	case "tab":
		if s.vimCfg.Navigation && s.vim != nil {
			dir := 1
			if ev.Dir == "prev" {
				dir = -1
			}
			s.vim.cycleTab(dir, ev.Count)
		}
	case "whichkey":
		s.showLocalWhichKey()
	case "leader":
		s.runVimLeader(vimnav.LeaderCmd(ev.Leader), ev.Word)
	}
}

// ResolveBillingProject fills in the billing project from gcloud/env when
// none is saved yet (runs gcloud off the main thread).
func (s *Shell) ResolveBillingProject() {
	if s.settings.BillingProject != "" || !s.opts.Live {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectsTimeout)
		defer cancel()

		var p string
		if s.opts.ChildPath != nil {
			p = defaultProjectWithPath(ctx, s.opts.ChildPath)
		} else {
			p = bq.DefaultProject(ctx)
		}

		if p != "" {
			objc.Main(func() { // app-wide
				if s.settings.BillingProject == "" {
					s.SetBillingProject(p)
				}
			})
		}
	}()
}

// SampleSQL fills a brand-new workspace.
const SampleSQL = `-- Top words in Shakespeare's works
SELECT
  word,
  SUM(word_count) AS total
FROM ` + "`bigquery-public-data.samples.shakespeare`" + `
GROUP BY word
ORDER BY total DESC
LIMIT 100;
`

// layoutOptionsCache keeps the open query's resolved configuration:
// resolving walks the folder chain, too slow for every key typed. It is
// keyed by the query's path and cleared when the configuration files are
// read again (applyUserSettings). Safe for concurrent use.
type layoutOptionsCache struct {
	mu   sync.Mutex
	set  bool
	path string
	opts *formatter.PrintOptions
}

func (c *layoutOptionsCache) clear() {
	c.mu.Lock()
	c.set = false
	c.opts = nil
	c.mu.Unlock()
}

func (s *Shell) workspace() *app.Workspace {
	s.wsMu.RLock()
	ws := s.Workspace
	s.wsMu.RUnlock()

	return ws
}

// layoutOptions returns the open query's format options for alignment
// while typing; nil (bqfmt's defaults) when its configuration has an
// error. In-file "-- bqlang: format.*" directives are overlaid in
// editor.Layout from the LayoutWindow source. Any goroutine.
func (s *Shell) layoutOptions() *formatter.PrintOptions {
	path := s.workspace().DocPath()

	c := &s.layoutCache
	c.mu.Lock()
	if c.set && c.path == path {
		opts := c.opts
		c.mu.Unlock()

		return opts
	}
	c.mu.Unlock()

	var resolved *formatter.PrintOptions
	if s.opts.Config != nil {
		if cfg, err := s.opts.Config.ConfigFor(path, path == ""); err == nil && cfg != nil {
			resolved = cfg.PrintOptions
		}
	}

	c.mu.Lock()
	c.set, c.path, c.opts = true, path, resolved
	c.mu.Unlock()

	return resolved
}
