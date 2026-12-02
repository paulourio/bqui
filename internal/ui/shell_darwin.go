//go:build darwin

// Package ui builds bqui's AppKit interface on top of internal/appkit and the
// UI-agnostic models in internal/app.
package ui

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// AppName is the user-visible application name.
const AppName = "bqui"

const (
	defaultWidth    = 1280
	defaultHeight   = 800
	windowMinWidth  = 900
	windowMinHeight = 520
	sidebarMin      = 172
	sidebarMax      = 480
	contentMin      = 420
	inspectorMin    = 300
	inspectorMax    = 720
	inspectorWidth  = 440
	editorMin       = 120
	resultsMin      = 120
	// editorResultsHolding is the editor's and the results pane's holding
	// priority. Equal, so a window resize keeps their ratio: a smaller
	// window leaves the results room to show a chart or rows.
	editorResultsHolding           = 250
	windowAutosaveID               = "BQUIMainWindow"
	editorShare                    = 0.55
	projectsTimeout                = 30 * time.Second
	bottomTabFontSize              = 11.0
	bottomTabPadding               = 12.0
	bottomTabMinWidth              = 36.0
	bottomTabCompactPad            = 18.0
	bottomTabCompactMinW           = 32.0
	controlSizeSmall        uint64 = 1
	lineBreakTruncatingTail uint64 = 4
)

// Options configures the shell.
type Options struct {
	// Deterministic disables frame/split autosave so screenshots are stable.
	Deterministic bool
	// Inspectable enables the Safari Web Inspector for the editor.
	Inspectable bool
	// Backend serves BigQuery metadata (real client or fixtures).
	Backend app.Backend
	// Live is true when Backend talks to BigQuery (enables bqls API access).
	Live bool
	// Settings and SettingsPath persist pinned projects and the billing project.
	Settings     *store.Settings
	SettingsPath string
	// Queries runs queries; Storage (optional) streams large results and
	// previews through the Storage Read API.
	Queries app.QueryBackend
	Storage app.StorageOpener
	// PreviewStorage (optional) opens table previews' read sessions.
	PreviewStorage app.StorageOpener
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
}

// Shell is one bqui window and its panes. It embeds the App its windows
// share.
type Shell struct {
	// composeDocs are the queries this window's Compose boxes opened on,
	// for status bar messages; composeBar is its status bar segment. The
	// agents run in App.compose.
	composeDocs []composeDoc
	composeBar  *composeSegment
	usageBar    *usageSegment
	healthBar   *healthSegment

	*App

	costWatch       app.CostWatcher
	lastCostDisplay app.CostDisplay

	// id names the window in the saved layout; layout is its part of it.
	id     string
	layout app.Window
	splits store.Splits // divider positions last recorded
	// closing is set once a close is decided (shouldClose); closed once
	// Close released the window.
	closing, closed bool
	workbooksStale  bool // a Workbooks rebuild is queued (rebuildWorkbooksSoon)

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
	// runPanes are the bottom tabs that show the current run (Results …
	// Job info).
	runPanes
	History      *HistoryPane
	Workbooks    *WorkbooksPane
	Runs         *RunsPane
	Runner       *app.Runner
	Workspace    *app.Workspace
	contentSplit objc.ID // inner NSSplitViewController (editor | results)
	tabs         *appkit.Segmented
	tabScroll    objc.ID
	tabHeight    objc.ID // the bottom tabs' height constraint
	tabViews     []objc.ID
	sqlErrorBar  objc.ID // holds SQLErrors with its margin
	tabsCompact  bool
	fittingTabs  bool
	sideTabs     *appkit.Segmented
	sideViews    []objc.ID
	recorded     map[int]bool         // run IDs already recorded
	runFiles     map[int]string       // file ID a run started from, by run ID
	resultsFile  shownFile            // file ID of the run the results show
	sortEdits    sortEdits            // sorts writing their order into the query (sortedit_darwin.go)
	lastRuns     map[string]store.Run // query path → latest run (tooltips)

	themeColors []objc.ID
	readOnly    bool // editor read-only (job document)
	revealGen   int

	exportCancel func()
	lastExport   app.ExportProgress

	controls       app.Controls // what syncControls last derived
	controlsSynced bool
	syntaxError    bool // the editor reports a syntax error
	blockedRuns    int  // run requests ignored during a run
	runAgain       runAgainState

	docPath  string // the path the editor's model is named after
	snippets snippetLoads
	refresh  refreshState
	projects objc.ID // sidebar project picker (NSPopUpButton)

	// prompt asks for one line of text (appkit.Prompt; smoke checks
	// answer it with SetPrompt).
	prompt func(message, info, value string) (string, bool)

	// lastCost is bqpls' last estimate and local errors; editorRun is the
	// run the editor asked for (runerrors_darwin.go).
	lastCost  app.DocCost
	editorRun *editorRun

	// panes keeps each query's run and bottom tab while another query is
	// open; panesDoc is the document the panes show (querypanes_darwin.go).
	// pastRunGen drops a stale last-run lookup.
	panes         app.QueryPanes[*parked]
	panesDoc      string
	panesFollowed bool
	pastRunGen    int

	// zoom is each pane's font zoom level; zoomWheels accumulate their
	// ⌘-scrolls (zoom_darwin.go).
	zoom       app.Zoom
	zoomWheels [app.ZoomPreview + 1]app.ZoomWheel
}

// newWindow builds a window, its toolbar and panes, showing ws (nil: an
// in-memory workspace), and makes it the window commands act on.
func (a *App) newWindow(ws *app.Workspace, id string) (*Shell, error) {
	opts := a.opts
	s := &Shell{App: a, Workspace: ws, prompt: appkit.Prompt}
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
	a.windows = append(a.windows, s)
	a.last = s

	s.RebuildMenus()

	ed, err := NewEditorPane(EditorOptions{
		LSP:         s.lspOptions(),
		Config:      opts.Config,
		Inspectable: opts.Inspectable,
		Post:        s.main,
		Stores:      a.stores,
		OnRun:       s.onRun,
		OnCost:      s.onCost,
		OnChange:    s.onEdited,
		OnView:      s.onView,
		ObjectAt:    s.objectAt,
		OnOpenObject: func(ref string) {
			s.RevealObject(ref)
		},
		OnSyntax:          s.onSyntax,
		OnDiagnostics:     s.onDiagnostics,
		OnPartitionFilter: s.onPartitionFilter,
		OnState:           func(editor.ServerState, string) { s.refreshAllHealth() },
		OnComposeOpen:     s.onComposeOpen,
		OnComposeStatus:   s.onComposeStatus,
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
	s.newCompose(opts.Config)
	s.newUsageSegment()
	s.newHealthSegment()
	s.Editor.opts.OnRunMarkCleared = s.onRunMarkCleared // before the page loads
	s.Editor.opts.OnRunMarkPlaced = s.onRunMarkPlaced
	appkit.SetIdentifier(s.Editor.Web.View, "editor")

	s.Inspector = newInspectorPane(s, opts.Backend)
	s.Inspector.jobs = opts.Jobs
	s.Inspector.SetSlotHourUSD(a.usage.PricePerSlotHour())
	s.Explorer = newExplorerPane(s, opts.Backend)

	s.runPanes = newRunPanes(runPanesOptions{
		Post: s.main, Notify: s.notify, Rows: s.Inspector, Jobs: opts.Jobs, OnStage: s.ShowStage,
		Chart: chartHost{
			post: s.main, app: s.App, picks: s.Workspace.ChartPicks(),
			open:   func() (string, string) { return s.Workspace.FileID(), s.Workspace.Tab().File },
			source: s.chartSource, notify: s.notify,
		},
	})
	s.Results.SetSlotHourUSD(a.usage.PricePerSlotHour())
	s.Job.SetSlotHourUSD(a.usage.PricePerSlotHour())
	s.Results.Explain = s.explainRun
	s.Results.Inspect = func(f []results.Field, row []any, i int64, path string) { s.Inspector.ShowRow(f, row, i, path) }
	s.Results.ExportMenu = s.resultsExportMenu
	s.Results.OpenInExcel = s.OpenInExcel
	s.Results.ExportAs = s.exportAs
	s.Results.Server = resultsSorter{s} // reads s.Runner, set below
	s.Results.OnSortEdit = s.editQueryForSort
	s.Results.OpenWindow = func() { s.OpenResultsWindow(TabResults) }
	s.JSON.OpenWindow = func() { s.OpenResultsWindow(TabJSON) }
	s.Results.OnServerOrder = s.cancelSortEdit
	s.Job.shell = s
	s.wireColumnStyles()
	s.History = newHistoryPane(s, opts.Jobs)
	s.Runs = s.History.Runs
	s.wireZoom()
	s.Runner = app.NewRunner(app.RunnerOptions{
		Backend:  opts.Queries,
		Metadata: opts.Backend,
		Jobs:     opts.Jobs,
		Storage:  opts.Storage,
		// Previews read one window: a single stream (nil: Storage).
		PreviewStorage: opts.PreviewStorage,
		Post:           s.main,
		OnUpdate:       s.onRunUpdate,
		SpillDir:       opts.SpillDir,
	})
	s.Runner.SetMaxSpillBytes(s.settings.Prefs.MaxSpillBytes)
	s.Runner.SetPreviewBase(func(bq.TableRef) (bq.QueryRequest, error) { return s.previewRequest("") })

	content := appkit.SplitViewController(false, "", []appkit.SplitItem{
		{Controller: appkit.ViewController(s.editorArea()), MinThickness: editorMin, HoldingWeight: editorResultsHolding},
		{Controller: appkit.ViewController(s.bottomPane()), MinThickness: resultsMin, HoldingWeight: editorResultsHolding},
	})

	s.contentSplit = content
	s.Split = appkit.SplitViewController(true, "", []appkit.SplitItem{
		{Kind: appkit.SplitSidebar, Controller: appkit.ViewController(s.sidebar()), MinThickness: sidebarMin, MaxThickness: sidebarMax},
		{Kind: appkit.SplitContent, Controller: content, MinThickness: contentMin},
		{Kind: appkit.SplitInspector, Controller: appkit.ViewController(s.Inspector.View), MinThickness: inspectorMin, MaxThickness: inspectorMax},
	})
	s.fitSidebarMin()

	s.Window = appkit.NewWindow(AppName, appkit.MakeRect(0, 0, defaultWidth, defaultHeight))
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
	s.watchFrames()

	s.Explorer.Model.SetProjects(s.settings.PinnedProjects)
	s.Explorer.Model.SetStarred(s.settings.Starred)

	if s.settings.StarredOnly {
		s.Explorer.SetStarredOnly(true)
	}
	if len(a.windows) == 1 {
		a.LoadProjects()
	} else {
		s.rebuildProjectPicker()
	}

	s.syncControls()
	objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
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
	s.rebuildProjectPicker()
}

// showPinned shows the pinned projects in the explorer.
func (s *Shell) showPinned() {
	s.Explorer.Model.SetProjects(s.settings.PinnedProjects)
	s.Explorer.Model.SetStarred(s.settings.Starred)

	if s.settings.StarredOnly {
		s.Explorer.SetStarredOnly(true)
	}
}

// LoadProjects lists the user's projects in the background for the picker.
// Failures are explained in the results pane and offered for retry; a
// project ID can always be typed in.
func (a *App) LoadProjects() {
	a.projectsLoading, a.projectsErr = true, nil

	for _, s := range a.windows {
		s.rebuildProjectPicker()
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectsTimeout)
		defer cancel()

		ps, err := a.opts.Backend.ListProjects(ctx)

		ids := make([]string, 0, len(ps))
		for _, p := range ps {
			ids = append(ids, p.ID)
		}

		slices.Sort(ids)

		objc.Main(func() { // app-wide
			a.projectsLoading = false

			if err != nil {
				fmt.Fprintln(os.Stderr, "bqui: list projects:", err)
				a.projectsErr = err

				if s := a.Main(); s != nil {
					s.Results.ShowProblem(app.Explain(err))
				}
			} else {
				a.all = ids
			}

			for _, s := range a.windows {
				s.rebuildProjectPicker()
			}

			a.refreshAllHealth()
		})
	}()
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

// rebuildProjectPicker lists the user's projects in the sidebar picker,
// whose selection is the billing project, and in the status bar.
func (s *Shell) rebuildProjectPicker() {
	in := s.projectMenuInput()
	s.Bar.SetBillingMenu(app.ProjectMenu(in, true))

	if s.projects == objc.Nil {
		return
	}

	fillProjectMenu(s.projects, app.ProjectMenu(in, false))

	if s.settings.BillingProject != "" {
		objc.Msg(s.projects, "selectItemWithTitle:", objc.String(s.settings.BillingProject))
	} else {
		objc.Msg(s.projects, "selectItemAtIndex:", int64(0))
	}
}

// onProjectPicked acts on the item chosen in popup (the sidebar picker or
// the status bar's pull-down).
func (s *Shell) onProjectPicked(popup objc.ID) {
	item := objc.Msg(popup, "selectedItem")
	tag := objc.Send[int64](item, "tag")
	title := objc.GoString(objc.Msg(item, "title"))

	switch app.ProjectPick(tag) {
	case app.PickProject:
		s.SetBillingProject(title)
	case app.PickEnterID:
		s.rebuildProjectPicker() // restore the selection while the prompt is up

		if id, ok := appkit.Prompt("Billing Project", "Enter the ID of a project you can run BigQuery jobs in (for example my-project-123).", s.settings.BillingProject); ok {
			if id = strings.TrimSpace(id); id != "" {
				s.SetBillingProject(id)
			}
		}
	case app.PickRefresh:
		s.LoadProjects()
	default: // app.PickNone
		s.rebuildProjectPicker()
	}
}

func (s *Shell) menus() []appkit.Menu {
	cmd, shift, ctrl, opt := appkit.ModCommand, appkit.ModShift, appkit.ModControl, appkit.ModOption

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
			{Title: "Open…", Symbol: "folder", ID: "bqui.open", Run: s.ChooseQuery},
			{},
			{Title: "Save", Symbol: "square.and.arrow.down", ID: "bqui.save", Run: s.SaveNow},
			{Title: "Save As…", Symbol: "square.and.arrow.down.on.square", ID: "bqui.saveAs", Run: func() { s.SaveQueryAs() }},
			{Title: "Save Job SQL to Workbook", Symbol: "tray.and.arrow.down", ID: "bqui.saveJobToWorkbook", Run: func() { s.SaveJobDocToWorkbook() }},
			{Title: "New Workbook", Symbol: "folder.badge.plus", ID: "bqui.newWorkbook", Run: func() { s.NewWorkbook() }},
			{Title: "Show Workbooks", Symbol: "books.vertical", ID: "bqui.showWorkbooks", Run: func() { s.SelectSidebar(SidebarWorkbooks) }},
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
		{Title: "View", Items: []appkit.MenuItem{
			{Title: "Toggle Sidebar", Symbol: "sidebar.left", Action: "toggleSidebar:", Key: "s", Mods: cmd | ctrl},
			{Title: "Toggle Inspector", Symbol: "sidebar.right", Action: "toggleInspector:", Key: "i", Mods: cmd | ctrl},
			{},
			{Title: "Zoom In", Symbol: "plus.magnifyingglass", ID: "bqui.zoomIn", Run: s.ZoomIn, Enabled: func() bool { return s.zoomEnabled(1) }},
			{Title: "Zoom Out", Symbol: "minus.magnifyingglass", ID: "bqui.zoomOut", Run: s.ZoomOut, Enabled: func() bool { return s.zoomEnabled(-1) }},
			{Title: "Actual Size", Symbol: "1.magnifyingglass", ID: "bqui.actualSize", Run: s.ActualSize, Enabled: func() bool { return s.zoomEnabled(0) }},
			{},
			{Title: "History", Symbol: "clock.arrow.circlepath", ID: "bqui.showHistory", Run: s.ShowHistory},
			{Title: "Refresh All Table Metadata", Symbol: "arrow.clockwise", ID: "bqui.refreshAllMetadata", Run: s.RefreshAllMetadata},
			{},
			s.themeMenu(),
			{},
			{Title: "Enter Full Screen", Symbol: "arrow.up.left.and.arrow.down.right", Action: "toggleFullScreen:", Key: "f", Mods: cmd | ctrl},
		}},
		{Title: "Query", Items: []appkit.MenuItem{
			{Title: "Run", Symbol: "play.fill", ID: "bqui.run", Run: func() { s.Editor.RequestRun(false) }, Enabled: s.runEnabled},
			{Title: "Run Statement at Cursor", Symbol: "text.line.first.and.arrowtriangle.forward", ID: "bqui.runStatement", Run: func() { s.Editor.RequestRun(true) }, Enabled: s.runEnabled},
			{Title: "Stop", Symbol: "stop.fill", ID: "bqui.stop", Run: s.Stop, Enabled: s.stopEnabled},
			{},
			s.openQuerySubmenu(),
			{},
			{Title: "Compose…", Symbol: "sparkles", ID: "bqui.compose", Run: s.Compose, Enabled: s.composeEnabled},
			s.composeAgentMenu(),
			{},
			{Title: "Format", Symbol: "text.alignleft", ID: "bqui.format", Run: func() { s.Editor.Format() }, Enabled: s.formatEnabled},
			{Title: "Fix All Lint Problems", Symbol: "wand.and.stars", ID: "bqui.fixAll", Run: func() { s.Editor.FixAll() }},
			{Title: "Go to Definition", Symbol: "arrow.right.circle", ID: "bqui.goToDefinition", Run: func() { s.Editor.GoToDefinition() }},
			{},
			{Title: "BigQuery Session Mode", Symbol: "link", ID: "bqui.toggleSession", Run: s.ToggleSessionMode, Checked: s.sessionOn},
			{Title: "End Session", Symbol: "xmark.circle", ID: "bqui.endSession", Run: s.EndSession},
			{},
			s.resultsExportMenu(),
		}},
		{Role: appkit.MenuWindows, Title: "Window", Items: []appkit.MenuItem{
			{Title: "Minimize", Symbol: "minus.square", Action: "performMiniaturize:", Key: "m"},
			{Title: "Zoom", Symbol: "plus.square", Action: "performZoom:"},
			{},
			{Title: "Bring All to Front", Symbol: "square.stack.3d.up", Action: "arrangeInFront:"},
		}},
		{Role: appkit.MenuHelp, Title: "Help", Items: []appkit.MenuItem{
			{Title: AppName + " Help", Symbol: "questionmark.circle", Run: func() { s.status("Help is not written yet.") }},
		}},
	}
}

// newProjectPicker builds the billing project picker shown atop the
// sidebar; it stretches to the sidebar width and truncates long IDs.
func (s *Shell) newProjectPicker() objc.ID {
	s.projects = objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSPopUpButton"), "alloc"),
		"initWithFrame:pullsDown:", appkit.MakeRect(0, 0, 0, 0), false), "autorelease") // see appkit.NewView
	appkit.UseAutoLayout(s.projects)
	appkit.FitUIFont(s.projects)
	appkit.SetCompressionResistance(s.projects, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	appkit.SetHuggingPriority(s.projects, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	if cell := objc.Msg(s.projects, "cell"); cell != objc.Nil {
		objc.Msg(cell, "setLineBreakMode:", lineBreakTruncatingTail)
	}

	objc.Msg(s.projects, "setToolTip:", objc.String("Billing project for queries (also bqls' default project)"))
	objc.Msg(s.projects, "setAutoenablesItems:", false)
	objc.Msg(s.projects, "setTarget:", objc.TargetFor(s.projects, func(objc.ID) { s.onProjectPicked(s.projects) }))
	objc.Msg(s.projects, "setAction:", objc.Sel(objc.ActionSelector))

	return s.projects
}

// ProjectPicker returns the billing project picker (smoke checks).
func (s *Shell) ProjectPicker() objc.ID { return s.projects }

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
	s.startRun(sql, nil, path)
}

// JobsBackend is the backend that lists and inspects jobs (smoke checks).
func (s *Shell) JobsBackend() app.JobsBackend { return s.opts.Jobs }

// Config is the shared configuration loader (smoke checks).
func (s *Shell) Config() *bqconfig.Loader { return s.opts.Config }

// applyUserSettings applies the [ui] table of the user file to the editor and
// has bqpls re-read the open query's configuration. It runs at launch and
// whenever the app comes to the front, so edits made in another editor take
// effect without a restart.
func (s *Shell) applyUserSettings() {
	s.Editor.ReloadConfig()
	s.reloadSnippets(true)
	s.reloadKeybindings()

	path := s.Workspace.DocPath()

	cfg, err := s.opts.Config.ConfigFor(path, path == "")
	if err != nil {
		s.warn("bqlang config: " + err.Error())

		return
	}

	opts, warnings := app.EditorOptions(cfg.UI)
	_, sizeWarnings := app.UIFontSize(cfg.UI) // App applies the size
	warnings = append(warnings, sizeWarnings...)
	s.Editor.SetOptions(opts)
	s.refreshTables() // the open query's configuration may set other defaults

	spill, ok, warning := app.SpillLimit(cfg.UI)
	if !ok {
		spill = s.settings.Prefs.MaxSpillBytes // not migrated, or 0: the default
	}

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

	keep, keepWarnings := app.SnapshotKeep(cfg.UI)
	s.Workspace.SetSnapshotKeep(keep)
	warnings = append(warnings, keepWarnings...)

	slotPrice, usageWarnings := app.SlotHourPrice(cfg.UI)
	if s.usage != nil {
		s.usage.SetPricePerSlotHour(slotPrice)
		s.refreshAllUsage()
	}

	warnings = append(warnings, usageWarnings...)
	warnings = append(warnings, s.applyComposeSettings(cfg.UI)...)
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
	return s.applyConfigOf(req, s.Workspace.DocPath())
}

// applyConfigOf is applyConfig for the query file at path, which need not
// be open. Its workbook labels the job when path is a library query.
func (s *Shell) applyConfigOf(req *bq.QueryRequest, path string) error {
	cfg, err := s.opts.Config.ConfigFor(path, path == "")
	if err != nil {
		return err
	}

	var workbook string

	if lib := s.Workspace.Library(); lib != nil && path != "" {
		if q, ok := lib.Find(path); ok {
			workbook = q.Workbook
		}
	}

	return app.ApplyConfig(cfg, req, workbook)
}

// Preview shows the first rows of a table (Storage Read API, no query cost).
func (s *Shell) Preview(info app.ObjectInfo) {
	s.showRun(s.Runner.Preview(info.ObjectRef()))
	s.Results.SetStyleKey(previewStyleKey(info.ObjectRef()))
}

func (s *Shell) showRun(r *app.Run) { s.showRunFrom(r, s.chartSource(r)) }

// showRunFrom shows r, whose chart uses src's picks.
func (s *Shell) showRunFrom(r *app.Run, src chartSource) {
	s.dropOtherRun(r)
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

// SideTabs returns the sidebar segmented control (smoke checks).
func (s *Shell) SideTabs() *appkit.Segmented { return s.sideTabs }

// Bottom-pane tabs.
const (
	TabResults = iota
	TabJSON
	TabChart
	TabPlan
	TabGraph
	TabJob
	TabHistory
)

// bottomTabLabels names the bottom tabs, in TabResults..TabHistory order.
// A narrow pane switches to the compact labels in fitBottomTabs.
var bottomTabLabels = []string{"Results", "JSON", "Chart", "Execution details", "Execution graph", "Job info", "History"}

// bottomPane stacks the bottom tabs' panes under a segmented switcher.
func (s *Shell) bottomPane() objc.ID {
	s.tabs = appkit.NewSegmented(bottomTabLabels, s.SelectTab)
	objc.Msg(s.tabs.View, "setControlSize:", controlSizeSmall)
	s.tabs.SetFont(bottomTabFontSize)
	s.tabs.FitWidths(bottomTabPadding, bottomTabMinWidth)
	objc.Msg(s.tabs.View, "setAutoresizingMask:", uint64(0))
	s.tabViews = []objc.ID{s.Results.View, s.JSON.View, s.Chart.View, s.Plan.View, s.Graph.View, s.Job.View, s.History.View}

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
	appkit.UseAutoLayout(tabScroll)
	objc.Msg(v, "addSubview:", tabScroll)

	content := appkit.NewView()
	appkit.UseAutoLayout(content)
	objc.Msg(v, "addSubview:", content)

	for _, tv := range s.tabViews {
		appkit.AddFilling(content, tv, 0)
	}

	s.tabHeight = appkit.EqualConst(appkit.Anchor(tabScroll, "heightAnchor"), tabHeight)
	appkit.Activate(
		s.tabHeight,
		appkit.Equal(appkit.Anchor(tabScroll, "topAnchor"), appkit.Anchor(v, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(tabScroll, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), 10),
		appkit.Equal(appkit.Anchor(tabScroll, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), -10),
		appkit.Equal(appkit.Anchor(content, "topAnchor"), appkit.Anchor(tabScroll, "bottomAnchor"), 2),
		appkit.Equal(appkit.Anchor(content, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "bottomAnchor"), appkit.Anchor(v, "bottomAnchor"), 0),
	)

	s.SelectTab(TabResults)

	return v
}

func (s *Shell) fitBottomTabs(force bool) {
	if s.tabs == nil || s.tabs.View == objc.Nil || s.fittingTabs {
		return
	}

	s.fittingTabs = true
	defer func() { s.fittingTabs = false }()

	full := bottomTabLabels
	compactLabels := []string{"Results", "JSON", "Chart", "Plan", "Graph", "Job", "History"}

	// The control's border and dividers count too: without them a row
	// that misses by a few points is taken as fitting, and scrolls.
	fullSum := s.tabs.ChromeWidth()
	for _, w := range s.tabs.MeasureWidths(full, bottomTabPadding, bottomTabMinWidth) {
		fullSum += w
	}

	clipW := appkit.ViewBounds(objc.Msg(s.tabs.View, "superview")).Size.Width
	compact := clipW > 0 && fullSum > clipW+0.5

	if !force && compact == s.tabsCompact {
		return
	}

	s.tabsCompact = compact
	labels, pad, minW := full, bottomTabPadding, bottomTabMinWidth
	if compact {
		labels, pad, minW = compactLabels, bottomTabCompactPad, bottomTabCompactMinW
	}

	for i, lbl := range labels {
		s.tabs.SetSegmentLabel(i, lbl)
	}

	s.tabs.FitWidths(pad, minW)
}

// SelectTab switches the bottom pane. Without a job to show, the job tabs
// are disabled and Results is shown instead.
func (s *Shell) SelectTab(i int) {
	if s.syncControls(); !s.tabEnabled(i) {
		i = TabResults
	}

	s.tabs.Select(i)
	s.scrollTabToVisible(i)

	for j, tv := range s.tabViews {
		appkit.SetHidden(tv, j != i)
	}

	s.Chart.SetVisible(i == TabChart)

	// A row shown from one view is shown the way the other view does.
	if i == TabResults || i == TabJSON {
		s.Inspector.SyncRowForm(i == TabJSON)
	}

	s.recordBottomTab(i)

	if i == TabHistory {
		s.History.Shown()
	}
}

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
	s.Inspector.PreviewPane().Update(r)

	snap := r.Snapshot()

	if snap.State == app.RunDone || snap.State == app.RunFailed || snap.State == app.RunCancelled {
		s.recordFinished(snap)
	}

	s.finishEditorRun(snap)

	if !shown {
		return
	}

	s.syncControls()

	switch snap.State {
	case app.RunDone, app.RunFailed, app.RunCancelled:
		s.recordResults(snap)

		if snap.Job != nil {
			s.Job.ShowJob(*snap.Job)
		} else {
			s.Job.Clear(jobPaneNoJob)
		}

		s.History.RefreshIfShown()
	case app.RunRunning, app.RunFetching:
	}
}

// ShowStage shows a plan stage in the inspector.
func (s *Shell) ShowStage(pl *plan.Plan, id int64) {
	st, ok := pl.Stage(id)
	if !ok {
		return
	}

	s.Inspector.ShowSections(st.Name, "plan stage · "+strings.ToLower(st.Status), app.StageSections(pl, st))
}

// CancelJob asks BigQuery to cancel a job from the history.
func (s *Shell) CancelJob(ref bq.JobRef) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectsTimeout)
		defer cancel()

		err := s.opts.Jobs.CancelJob(ctx, ref)

		s.main(func() {
			if err != nil {
				s.status("Cancel failed: " + err.Error())
			}

			s.History.Reload()
		})
	}()
}

// Stop cancels a running export, else the current run.
func (s *Shell) Stop() {
	if s.exportCancel != nil {
		s.exportCancel()

		return
	}

	if r := s.Results.Current(); r != nil {
		r.Cancel()
	}
}

// Status returns the results pane's run status. Main thread only.
func (s *Shell) Status() string { return s.Results.StatusText() }

// editorArea stacks the editor over the SQL error bar.
func (s *Shell) editorArea() objc.ID {
	s.SQLErrors = appkit.NewBanner()
	s.SQLErrors.Hide()

	bar := appkit.NewView()
	appkit.AddFilling(bar, s.SQLErrors.View, sqlErrorInset)
	appkit.SetHidden(bar, true)
	s.sqlErrorBar = bar

	// The editor stretches; the bar takes its natural height.
	appkit.SetHuggingPriority(s.Editor.Web.View, appkit.OrientVertical, appkit.PriorityDefaultLow)
	appkit.SetCompressionResistance(s.Editor.Web.View, appkit.OrientVertical, appkit.PriorityDefaultLow)

	stack := appkit.VStack(0, 0, s.Editor.Web.View, bar)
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
	s.lastCost = c
	s.applyCostDisplay(s.costWatch.OnCost(c))
	s.renderEditorNote()
}

// onPartitionFilter updates the status bar cost warning when bqpls reports or
// clears BQP001 (missing required partition filter) diagnostics.
func (s *Shell) onPartitionFilter(uri string, messages []string) {
	if d, ok := s.costWatch.OnPartitionFilter(uri, messages); ok {
		s.applyCostDisplay(d)
	}
}

func (s *Shell) resetCostWatch() {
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

// ResolveBillingProject fills in the billing project from gcloud/env when
// none is saved yet (runs gcloud off the main thread).
func (s *Shell) ResolveBillingProject() {
	if s.settings.BillingProject != "" || !s.opts.Live {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectsTimeout)
		defer cancel()

		if p := bq.DefaultProject(ctx); p != "" {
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
