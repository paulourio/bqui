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
	"sync/atomic"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/theme"
)

// AppName is the user-visible application name.
const AppName = "bqui"

const (
	defaultWidth                   = 1280
	defaultHeight                  = 800
	windowMinWidth                 = 900
	windowMinHeight                = 520
	sidebarMin                     = 172
	sidebarMax                     = 480
	contentMin                     = 420
	inspectorMin                   = 300
	inspectorMax                   = 720
	inspectorWidth                 = 440
	editorMin                      = 120
	resultsMin                     = 120
	resultsHolding                 = 240 // results pane gives space before the editor
	editorHolding                  = 260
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
}

// Shell is the main window and its panes.
type Shell struct {
	// compose runs the Compose agents (compose_darwin.go); composeDocs are
	// the queries its boxes opened on, for status bar messages.
	compose     *compose.Service
	composeDocs []composeDoc
	composeBar  *composeSegment

	App       objc.ID
	Window    objc.ID
	Split     objc.ID // outer NSSplitViewController (sidebar | content | inspector)
	Explorer  *ExplorerPane
	Inspector *InspectorPane
	Editor    *EditorPane
	Cost      objc.ID // cost estimate label in the status bar
	Bar       *StatusBar
	// SQLErrors explains bqls' SQL errors under the editor (hidden when
	// there are none).
	SQLErrors    *appkit.Banner
	Results      *ResultsPane
	JSON         *JSONPane
	Plan         *PlanPane
	Graph        *GraphPane
	Job          *JobPane
	History      *HistoryPane
	Workbooks    *WorkbooksPane
	Runs         *RunsPane
	Runner       *app.Runner
	Workspace    *app.Workspace
	State        *app.State
	contentSplit objc.ID // inner NSSplitViewController (editor | results)
	tabs         *appkit.Segmented
	tabScroll    objc.ID
	tabResizeObs objc.ID
	tabViews     []objc.ID
	sqlErrorBar  objc.ID // holds SQLErrors with its margin
	tabsCompact  bool
	fittingTabs  bool
	sideTabs     *appkit.Segmented
	sideViews    []objc.ID
	recorded     map[int]bool         // run IDs already recorded
	runFiles     map[int]string       // file ID a run started from, by run ID
	lastRuns     map[string]store.Run // query path → latest run (tooltips)

	Themes      []*theme.Theme
	Theme       *theme.Theme
	themeErrs   []error
	themeColors []objc.ID
	prefs       *prefsWindow
	readOnly    bool // editor read-only (job document)
	keys        keyState
	revealGen   int

	exportCancel func()
	lastExport   app.ExportProgress

	controls       app.Controls // what syncControls last derived
	controlsSynced bool
	syntaxError    bool // the editor reports a syntax error
	blockedRuns    int  // run requests ignored during a run
	runAgain       runAgainState

	opts     Options
	settings *store.Settings
	warned   map[string]bool // configuration warnings already logged
	docPath  string          // the path the editor's model is named after
	snippets snippetLoads
	refresh  refreshState
	billing  atomic.Pointer[string] // readable from any goroutine
	projects objc.ID                // sidebar project picker (NSPopUpButton)
	all      []string

	projectsLoading bool
	projectsErr     error

	// prompt asks for one line of text (appkit.Prompt; smoke checks
	// answer it with SetPrompt).
	prompt func(message, info, value string) (string, bool)

	// lastCost is bqpls' last estimate and local errors; editorRun is the
	// run the editor asked for (runerrors_darwin.go).
	lastCost  app.DocCost
	editorRun *editorRun

	// zoom is each pane's font zoom level; zoomWheels accumulate their
	// ⌘-scrolls (zoom_darwin.go).
	zoom       app.Zoom
	zoomWheels [app.ZoomPreview + 1]app.ZoomWheel
}

// NewShell builds the application menu, main window, toolbar and panes.
func NewShell(opts Options) (*Shell, error) {
	if opts.Settings == nil {
		opts.Settings = &store.Settings{PinnedProjects: []string{store.DefaultPinned}}
	}

	// The public datasets project is browsable but cannot bill jobs.
	if opts.Settings.BillingProject == store.DefaultPinned {
		opts.Settings.BillingProject = ""
	}

	if opts.Config == nil {
		loader, err := bqconfig.NewLoader("")
		if err != nil {
			return nil, err
		}

		opts.Config = loader
	}

	s := &Shell{App: appkit.SharedApplication(), opts: opts, settings: opts.Settings, Workspace: opts.Workspace, State: opts.State, prompt: appkit.Prompt}
	s.billing.Store(&opts.Settings.BillingProject)
	s.Bar = newStatusBar(s.onProjectPicked) // before anything posts a message
	s.Cost = s.Bar.CostView()

	if s.State == nil {
		st, err := app.OpenState(app.StateOptions{})
		if err != nil {
			return nil, err
		}

		s.State = st
	}

	if s.Workspace == nil {
		w, err := app.OpenWorkspace(app.WorkspaceOptions{InitialSQL: SampleSQL})
		if err != nil {
			return nil, err
		}

		s.Workspace = w
	}

	s.loadThemes()
	s.keys.keymap = app.DefaultKeymap()
	s.rebuildMenus()

	ed, err := NewEditorPane(EditorOptions{
		LSP:         s.lspOptions(),
		Config:      opts.Config,
		Inspectable: opts.Inspectable,
		OnRun:       s.onRun,
		OnCost:      s.onCost,
		OnChange:    s.onEdited,
		OnView:      s.onView,
		ObjectAt:    s.objectAt,
		OnOpenObject: func(ref string) {
			s.RevealObject(ref)
		},
		OnSyntax:        s.onSyntax,
		OnDiagnostics:   s.onDiagnostics,
		OnComposeOpen:   s.onComposeOpen,
		OnComposeStatus: s.onComposeStatus,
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
	s.newCompose(opts.ComposeDir, opts.Config)
	s.Editor.opts.OnRunMarkCleared = s.onRunMarkCleared // before the page loads
	s.Editor.opts.OnRunMarkPlaced = s.onRunMarkPlaced
	appkit.SetIdentifier(s.Editor.Web.View, "editor")

	s.Inspector = newInspectorPane(s, opts.Backend)
	s.Inspector.jobs = opts.Jobs
	s.Explorer = newExplorerPane(s, opts.Backend)

	s.Results = newResultsPane()
	s.Results.Explain = s.explainRun
	s.Results.Inspect = func(f []results.Field, row []any, i int64, path string) { s.Inspector.ShowRow(f, row, i, path) }
	s.Results.ExportMenu = func() appkit.MenuItem { return s.exportMenu("Export Results", s.resultsExportSource) }
	s.JSON = newJSONPane(s)
	s.Plan = newPlanPane(s)
	s.Graph = newGraphPane(s)
	s.Job = newJobPane(opts.Jobs)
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
		Post:           objc.Main,
		OnUpdate:       s.onRunUpdate,
		SpillDir:       opts.SpillDir,
	})
	s.Runner.SetMaxSpillBytes(s.settings.Prefs.MaxSpillBytes)

	autosave := func(name string) string {
		if opts.Deterministic {
			return ""
		}

		return name + opts.AutosaveSuffix
	}

	content := appkit.SplitViewController(false, autosave(editorSplitAutosave), []appkit.SplitItem{
		{Controller: appkit.ViewController(s.editorArea()), MinThickness: editorMin, HoldingWeight: editorHolding},
		{Controller: appkit.ViewController(s.bottomPane()), MinThickness: resultsMin, HoldingWeight: resultsHolding},
	})

	s.contentSplit = content
	s.Split = appkit.SplitViewController(true, autosave(mainSplitAutosave), []appkit.SplitItem{
		{Kind: appkit.SplitSidebar, Controller: appkit.ViewController(s.sidebar()), MinThickness: sidebarMin, MaxThickness: sidebarMax},
		{Kind: appkit.SplitContent, Controller: content, MinThickness: contentMin},
		{Kind: appkit.SplitInspector, Controller: appkit.ViewController(s.Inspector.View), MinThickness: inspectorMin, MaxThickness: inspectorMax},
	})

	s.Window = appkit.NewWindow(AppName, appkit.MakeRect(0, 0, defaultWidth, defaultHeight))
	appkit.SetKeyEquivalentHandler(s.Window, s.handleKey)
	objc.Msg(s.Window, "setContentViewController:", s.windowRoot(s.Split))
	objc.Msg(s.Window, "setContentSize:", appkit.Size{Width: defaultWidth, Height: defaultHeight})
	appkit.SetContentMinSize(s.Window, windowMinWidth, windowMinHeight)
	objc.Msg(s.Window, "center")
	appkit.SetToolbar(s.Window, "BQUIMainToolbar", s.toolbarItems())
	s.restoreWorkspace()
	s.Runs.Reload()
	s.ApplyTheme(s.settings.Theme)
	s.rebuildMenus() // theme check marks
	s.watchAppearance()

	if !opts.Deterministic {
		objc.Send[bool](s.Window, "setFrameAutosaveName:", objc.String(windowAutosaveID+opts.AutosaveSuffix))
	}

	// The saved divider positions, or the defaults on first launch.
	if !s.restoreSplits() {
		s.applyDefaultSplits()
	}

	s.restoreLayout()

	s.Explorer.Model.SetProjects(s.settings.PinnedProjects)
	s.Explorer.Model.SetStarred(s.settings.Starred)

	if s.settings.StarredOnly {
		s.Explorer.SetStarredOnly(true)
	}
	s.LoadProjects()

	s.syncControls()
	objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	objc.Msg(s.Window, "makeFirstResponder:", s.Editor.Web.View)

	return s, nil
}

// lspOptions configures the embedded bqls. Live BigQuery metadata and dry
// runs use bqlang's ADC/gcloud credentials; with the fake backend bqls stays
// offline.
func (s *Shell) lspOptions() *bqconfig.LSPOptions {
	o := bqconfig.DefaultLSPOptions()
	o.DefaultProject = s.settings.BillingProject
	o.BigQueryAPIEnabled = s.opts.Live && o.DefaultProject != ""
	o.DefaultDataset = s.settings.Prefs.DefaultDataset

	if s.settings.Prefs.CostWarningUSD > 0 {
		o.CostWarningThresholdUSD = s.settings.Prefs.CostWarningUSD
	}

	return o
}

// BillingProject returns the project jobs run in. Safe from any goroutine.
func (s *Shell) BillingProject() string { return *s.billing.Load() }

// SetBillingProject switches the billing project, pins it, retargets bqls
// and persists the choice.
func (s *Shell) SetBillingProject(project string) {
	if project == "" {
		return
	}

	s.settings.BillingProject = project
	s.billing.Store(&project)

	if s.settings.Pin(project) {
		s.Explorer.Model.SetProjects(s.settings.PinnedProjects)
		s.Explorer.Model.SetStarred(s.settings.Starred)

		if s.settings.StarredOnly {
			s.Explorer.SetStarredOnly(true)
		}
	}

	s.Editor.ConfigureLSP(s.lspOptions())
	s.refreshTables() // queued behind didChangeConfiguration
	s.rebuildProjectPicker()
	s.saveSettings()
}

// UnpinProject removes a project from the explorer.
func (s *Shell) UnpinProject(project string) {
	if s.settings.Unpin(project) {
		s.Explorer.Model.SetProjects(s.settings.PinnedProjects)
		s.Explorer.Model.SetStarred(s.settings.Starred)

		if s.settings.StarredOnly {
			s.Explorer.SetStarredOnly(true)
		}
		s.rebuildProjectPicker()
		s.saveSettings()
	}
}

func (s *Shell) saveSettings() {
	if s.opts.SettingsPath == "" {
		return
	}

	if err := s.settings.Save(s.opts.SettingsPath); err != nil {
		fmt.Fprintln(os.Stderr, "bqui:", err)
	}
}

// LoadProjects lists the user's projects in the background for the picker.
// Failures are explained in the results pane and offered for retry; a
// project ID can always be typed in.
func (s *Shell) LoadProjects() {
	s.projectsLoading, s.projectsErr = true, nil
	s.rebuildProjectPicker()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectsTimeout)
		defer cancel()

		ps, err := s.opts.Backend.ListProjects(ctx)

		ids := make([]string, 0, len(ps))
		for _, p := range ps {
			ids = append(ids, p.ID)
		}

		slices.Sort(ids)

		objc.Main(func() {
			s.projectsLoading = false

			if err != nil {
				fmt.Fprintln(os.Stderr, "bqui: list projects:", err)
				s.projectsErr = err
				s.Results.ShowProblem(app.Explain(err))
			} else {
				s.all = ids
			}

			s.rebuildProjectPicker()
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
			{Title: "Find…", Symbol: "magnifyingglass", Key: "f", Run: func() { s.Editor.Action("actions.find") }},
			{Title: "Find and Replace…", Symbol: "text.magnifyingglass", Key: "f", Mods: cmd | opt, Run: func() { s.Editor.Action("editor.action.startFindReplaceAction") }},
			{Title: "Find Next", Symbol: "chevron.down", Key: "g", Run: func() { s.Editor.Action("editor.action.nextMatchFindAction") }},
			{Title: "Find Previous", Symbol: "chevron.up", Key: "g", Mods: cmd | shift, Run: func() { s.Editor.Action("editor.action.previousMatchFindAction") }},
			{},
			{Title: "Command Palette…", Symbol: "command", Key: "p", Mods: cmd | shift, Run: func() { s.Editor.Action("editor.action.quickCommand") }},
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
			s.exportMenu("Export Results", s.resultsExportSource),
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
	s.projects = objc.Msg(objc.Msg(objc.Cls("NSPopUpButton"), "alloc"), "initWithFrame:pullsDown:", appkit.MakeRect(0, 0, 0, 0), false)
	appkit.UseAutoLayout(s.projects)
	appkit.SetCompressionResistance(s.projects, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	appkit.SetHuggingPriority(s.projects, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	if cell := objc.Msg(s.projects, "cell"); cell != objc.Nil {
		objc.Msg(cell, "setLineBreakMode:", lineBreakTruncatingTail)
	}

	objc.Msg(s.projects, "setToolTip:", objc.String("Billing project for queries (also bqls' default project)"))
	objc.Msg(s.projects, "setAutoenablesItems:", false)
	objc.Msg(s.projects, "setTarget:", objc.NewTarget(func(objc.ID) { s.onProjectPicked(s.projects) }))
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

// RunSQL runs a query and shows its results.
func (s *Shell) RunSQL(sql string) {
	s.startRun(sql, nil)
}

// Config is the shared configuration loader (smoke checks).
func (s *Shell) Config() *bqconfig.Loader { return s.opts.Config }

// ApplyUserSettings applies the [ui] table of the user file to the editor and
// has bqpls re-read the open query's configuration. It runs at launch and
// whenever the app comes to the front, so edits made in another editor take
// effect without a restart.
func (s *Shell) ApplyUserSettings() {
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
	s.Editor.SetOptions(opts)
	s.refreshTables() // the open query's configuration may set other defaults

	spill, ok, warning := app.SpillLimit(cfg.UI)
	if !ok {
		spill = s.settings.Prefs.MaxSpillBytes // not migrated, or 0: the default
	}

	s.Runner.SetMaxSpillBytes(spill)

	keep, keepWarnings := app.SnapshotKeep(cfg.UI)
	s.Workspace.SetSnapshotKeep(keep)
	warnings = append(warnings, keepWarnings...)
	warnings = append(warnings, s.applyComposeSettings(cfg.UI)...)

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
}

// applyConfig adds the labels and byte limit of the open document's
// .bqlang/config.toml configuration to a run.
func (s *Shell) applyConfig(req *bq.QueryRequest) error {
	path := s.Workspace.DocPath()

	cfg, err := s.opts.Config.ConfigFor(path, path == "")
	if err != nil {
		return err
	}

	return app.ApplyConfig(cfg, req)
}

// Preview shows the first rows of a table (Storage Read API, no query cost).
func (s *Shell) Preview(info app.ObjectInfo) {
	s.showRun(s.Runner.Preview(info.ObjectRef()))
}

func (s *Shell) showRun(r *app.Run) {
	s.dropOtherRun(r)
	s.Results.Show(r)
	s.JSON.Update(r.Snapshot())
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
	TabPlan
	TabGraph
	TabJob
	TabHistory
)

// bottomTabLabels names the bottom tabs, in TabResults..TabHistory order.
// A narrow pane switches to the compact labels in fitBottomTabs.
var bottomTabLabels = []string{"Results", "JSON", "Execution details", "Execution graph", "Job info", "History"}

// bottomPane stacks the Results, Job info and History tabs under a
// segmented switcher.
func (s *Shell) bottomPane() objc.ID {
	s.tabs = appkit.NewSegmented(bottomTabLabels, s.SelectTab)
	objc.Msg(s.tabs.View, "setControlSize:", controlSizeSmall)
	s.tabs.SetFont(bottomTabFontSize)
	s.tabs.FitWidths(bottomTabPadding, bottomTabMinWidth)
	objc.Msg(s.tabs.View, "setAutoresizingMask:", uint64(0))
	s.tabViews = []objc.ID{s.Results.View, s.JSON.View, s.Plan.View, s.Graph.View, s.Job.View, s.History.View}

	tabScroll := objc.New("NSScrollView")
	objc.Msg(tabScroll, "setBorderType:", uint64(0))
	objc.Msg(tabScroll, "setDrawsBackground:", false)
	objc.Msg(tabScroll, "setHasVerticalScroller:", false)
	objc.Msg(tabScroll, "setHasHorizontalScroller:", false)
	objc.Msg(tabScroll, "setDocumentView:", s.tabs.View)
	s.tabScroll = tabScroll

	objc.Msg(tabScroll, "setPostsFrameChangedNotifications:", true)
	s.tabResizeObs = objc.NewTarget(func(objc.ID) { s.fitBottomTabs(false) })
	objc.Msg(objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter"),
		"addObserver:selector:name:object:",
		s.tabResizeObs, objc.Sel(objc.ActionSelector), objc.String("NSViewFrameDidChangeNotification"), tabScroll)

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

	appkit.Activate(
		appkit.Equal(appkit.Anchor(tabScroll, "topAnchor"), appkit.Anchor(v, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(tabScroll, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), 10),
		appkit.Equal(appkit.Anchor(tabScroll, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), -10),
		appkit.EqualConst(appkit.Anchor(tabScroll, "heightAnchor"), tabHeight),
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
	compactLabels := []string{"Results", "JSON", "Plan", "Graph", "Job", "History"}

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
	s.Results.Update(r)
	s.Inspector.PreviewPane().Update(r)

	snap := r.Snapshot()

	if snap.State == app.RunDone || snap.State == app.RunFailed || snap.State == app.RunCancelled {
		s.recordFinished(snap)
	}

	s.finishEditorRun(snap)

	if r != s.Results.Current() {
		return
	}

	s.syncControls()
	s.JSON.Update(snap)

	pl := plan.FromJob(snap.JobDetails)
	s.Plan.SetPlan(pl)
	s.Graph.SetPlan(pl)

	switch snap.State {
	case app.RunDone, app.RunFailed, app.RunCancelled:
		s.recordResults(snap)

		if snap.Job != nil {
			s.Job.ShowJob(*snap.Job)
		} else {
			s.Job.Clear("This run has no BigQuery job (previews read tables directly).")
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

		objc.Main(func() {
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

// onCost shows bqls' estimate in the status bar and its SQL errors in the
// error bar. The estimate matches the editor's code lenses even when some
// statement has an error.
func (s *Shell) onCost(c app.DocCost) {
	est := c.Estimate()
	if est == "" {
		est = "—"
	}

	appkit.SetString(s.Cost, est)

	s.lastCost = c
	s.renderEditorNote()
}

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
			objc.Main(func() {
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
