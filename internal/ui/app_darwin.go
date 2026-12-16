//go:build darwin

package ui

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/complete"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/theme"
)

// App is what every bqui window shares: the options, the settings, the
// themes and keymap, the project list, the saved state, the Settings
// window and the main menu. Each window is a Shell, which embeds its App,
// so a window reads the shared state as its own fields; the methods that
// change it live here and update every window.
type App struct {
	// NSApp is the shared NSApplication.
	NSApp objc.ID
	// State keeps the layout and editor view states across launches.
	State *app.State
	// Themes lists the available themes; Theme is the one applied.
	Themes []*theme.Theme
	Theme  *theme.Theme

	opts     Options
	settings *store.Settings
	stores   *editor.SharedStores // the default catalog store of every window's bqls
	// catalogIndex is what applyCatalogIndex last gave stores.
	catalogIndex catalogIndexState
	compose      *compose.Service // the Compose agents every window's boxes share
	themeErrs    []error
	prefs        *prefsWindow
	help         *helpWindow        // the Help window, while open
	healthError  *healthErrorWindow // a service's whole error, while open
	keys         keyState
	// lineageOn is [ui.lineage] enabled: the Lineage tab exists.
	lineageOn bool
	// vimCfg mirrors [ui.vim] across windows.
	vimCfg app.VimConfig
	// lineageDir is the lineage direction every window uses, once a
	// window restored or chose one (lineageDirSet).
	lineageDir    dag.Dir
	lineageDirSet bool
	// lineageNames is the table name detail, likewise (lineageNamesSet).
	lineageNames    lineageview.Names
	lineageNamesSet bool
	warned          map[string]bool        // configuration warnings already logged
	fonts           appFonts               // the user file's font families, resolved
	appliedIcon     appicon.Variant        // Dock icon last applied at runtime ("" before any override)
	billing         atomic.Pointer[string] // readable from any goroutine
	quitStops       quitStops              // a quit that stops running work
	quitVeto        func() bool            // tests: CanTerminate vetoes the quit
	all             []string               // the user's projects (picker)

	columnStyles *app.ColumnStyles // every window's saved result column styles
	usage        *app.UsageTracker // local bqui daily & session slot-time usage across windows
	userUsage    *app.UserUsage    // all-my-jobs BigQuery usage synced per billing project
	usageScope   app.UsageScope    // active usage view (UsageScopeAll default, or UsageScopeBqui)
	queryStatus  *app.QueryStatus  // each library query's run status (Workbooks icons)
	numberLocale numfmt.Locale     // the Mac's number locale, for column formats
	dateStyle    datefmt.Style     // the Mac's medium date style (Mac Style)
	timeZone     *time.Location    // the Mac's time zone (Time Zone › Local)
	// columnFormatter writes formatted cells: the region and time zone
	// above and the [ui.usage] currency symbol.
	columnFormatter colstyle.Formatter

	projects    projectLoader // the project list's load (projectload_darwin.go)
	bqHealthErr error
	kiroState   string
	kiroDetail  string
	kiroProbing bool
	ghost       ghostSession

	windows []*Shell
	// libraries ref-counts open *store.Library roots across windows so shared
	// folders share one Library and release their AnchorStore on last close.
	libraries map[string]*openLibrary
	// queryExts is [ui.folders] extensions, given to each library on open
	// (applyFolderExtensions).
	queryExts []string
	// results are the open results windows (at most MaxResultsWindows).
	results []*ResultsWindow
	// inspectors are the open inspector windows (at most MaxInspectorWindows).
	inspectors []*InspectorWindow
	// last is the window that was main most recently, so commands still
	// reach a window while none is main (the app is inactive, or a
	// window is being built). menuShell is the window the main menu's
	// items are bound to: whenever it differs from Main, the menu is
	// rebuilt, so it never stays bound to a closed window.
	last      *Shell
	menuShell *Shell

	// objectTimes resolves the PARTITIONS copy for Telescope's open-time
	// refresh of catalog times and keeps bqui's own copy problem.
	objectTimes *app.ObjectTimes
	// catalogPending is set while a catalog status update waits for the
	// main thread (notifyCatalogStatus).
	catalogPending atomic.Bool
	// timesLine is the catalog times progress line posted last, and
	// copyErrSeen the copy failure last warned about.
	timesLine   string
	copyErrSeen time.Time
	// indexStatus replaces the store's index status and timesStore the
	// store Telescope's refresh asks, in darwin tests only (nil: the real
	// ones).
	indexStatus func() catalog.CatalogIndexStatus
	timesStore  app.TimesRefresher
}

// appOpened, when set, is told of each App that NewApp opens: the tests
// close, after each test, the windows of every App it opened. Main
// thread; nil in the app.
var appOpened func(*App)

// NewApp sets up the shared state and opens the first window.
func NewApp(opts Options) (*App, error) {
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

	var storeOpts []catalog.StoreOption
	if opts.TokenProvider != nil {
		storeOpts = append(storeOpts, catalog.WithRestOptions(catalog.WithTokenProvider(opts.TokenProvider)))
	}

	a := &App{
		NSApp: appkit.SharedApplication(), opts: opts, settings: opts.Settings, State: opts.State,
		// The catalog stores log to bqui.log: index failures and skipped
		// scopes are the only record of what the Catalog health row sums up.
		stores: editor.NewSharedStores(slog.Default().With("component", "catalog"), storeOpts...),
		usage:  opts.Usage, queryStatus: app.NewQueryStatus(),
		libraries: map[string]*openLibrary{},
	}
	if a.usage == nil {
		a.usage = app.NewUsageTracker(nil, slog.Default())
	}

	a.initUserUsage(opts.Usage != nil)

	a.billing.Store(&opts.Settings.BillingProject)

	if a.State == nil {
		st, err := app.OpenState(app.StateOptions{})
		if err != nil {
			return nil, err
		}

		a.State = st
	}

	a.setUpColumnStyles()
	a.applyAppearance()   // before the first window builds its views
	a.applyFontFamilies() // and its results take the family
	a.loadThemes()
	a.lineageOn = a.readLineageOn()
	a.vimCfg = a.readVimConfig()
	a.keys.keymap = app.DefaultKeymap(app.Tabs{Lineage: a.lineageOn, VimNav: a.vimCfg.Navigation})
	a.gateMenuItems()
	a.ghost.mode, a.ghost.source = compose.GhostOnRequest, ghostSourceAgent
	a.newAppCompose()
	if opts.Live {
		a.ghost.complete = complete.New().Complete
		a.ghost.agent = compose.NewGhost(a.compose).Complete
	} else {
		a.ghost.unavailable = "AI completion is offline in demo mode"
		a.ghost.agentUnavailable = a.ghost.unavailable
	}
	a.objectTimes = &app.ObjectTimes{Tables: opts.Backend, OnChange: a.notifyCatalogStatus}
	a.applyCatalogIndex() // before the first window: its editor shares the coordinator
	a.watchCatalogIndex()

	a.applyFolderExtensions() // before the first window reads its folder

	firstID := a.primaryLaunchWindowID(opts.Workspace)
	if opts.Workspace != nil && opts.Workspace.Library() != nil {
		a.retainLibrary(opts.Workspace.Library())
	}

	first, err := a.newWindow(opts.Workspace, firstID)
	if err != nil {
		return nil, err
	}

	if opts.MissingLibrary != "" {
		first.keepMissingLibrary(opts.MissingLibrary, os.ErrNotExist)
	}

	if opts.LaunchWarning != "" {
		first.warn(opts.LaunchWarning)
	}

	if opts.RestoreWindows {
		a.restoreAdditionalWindows(firstID)
	}

	a.setUpFontLists() // after the first window: the scan runs while it shows

	a.watchAppearance()
	a.watchMainWindow()
	a.probeAutocomplete()

	if appOpened != nil {
		appOpened(a)
	}

	return a, nil
}

// NewShell opens bqui's window: an App and its first window.
func NewShell(opts Options) (*Shell, error) {
	a, err := NewApp(opts)
	if err != nil {
		return nil, err
	}

	return a.Main(), nil
}

// Main is the window commands act on: the main window, the editor window
// whose lineage window is main, or the window that was main last.
func (a *App) Main() *Shell {
	if s := a.shellOf(a.frontWindow("mainWindow")); s != nil {
		return s
	}

	return a.last
}

// shellOf is the editor window that win is or whose lineage window win
// is, nil for any other window.
func (a *App) shellOf(win objc.ID) *Shell {
	if win == objc.Nil {
		return nil
	}

	for _, s := range a.windows {
		if s.Window == win || s.ownsLineageWindow(win) {
			return s
		}
	}

	return nil
}

// frontOverride, Nil outside tests, stands in for both the key and the
// main window in frontWindow: a test binary's app is not active, so AppKit
// makes none of its windows key or main.
var frontOverride objc.ID

// frontWindow is NSApp's window for which ("keyWindow" or "mainWindow"),
// the one command routing follows.
func (a *App) frontWindow(which string) objc.ID {
	if frontOverride != objc.Nil {
		return frontOverride
	}

	return objc.Msg(a.NSApp, which)
}

// CatalogStores reports how many shared catalog stores are open (smoke
// checks).
func (a *App) CatalogStores() int { return a.stores.Len() }

// Windows lists the open windows in the order they opened.
func (a *App) Windows() []*Shell { return slices.Clone(a.windows) }

// RebuildMenus reinstalls the main menu for the main window (theme list,
// checks or keymap changed, or another window became main).
func (a *App) RebuildMenus() {
	if s := a.Main(); s != nil {
		a.menuShell = s
		appkit.SetMainMenu(a.NSApp, s.boundMenus())
	}
}

// followMainWindow rebuilds the main menu when it is bound to another
// window than Main (a window became main, or the bound one closed).
func (a *App) followMainWindow() {
	s := a.Main()
	if s == nil {
		return
	}

	a.last = s

	if s != a.menuShell {
		a.RebuildMenus()
	}
}

// watchMainWindow rebuilds the main menu when another window becomes
// main, so its items run and validate against that window.
func (a *App) watchMainWindow() {
	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	target := objc.TargetFor(a.NSApp, func(objc.ID) { a.followMainWindow() })

	objc.Msg(center, "addObserver:selector:name:object:", target, objc.Sel(objc.ActionSelector),
		objc.String("NSWindowDidBecomeMainNotification"), objc.Nil)
}

func (a *App) loadThemes() {
	var errs []error

	a.Themes, errs = theme.List(a.opts.ThemesDir)
	a.themeErrs = errs

	for _, err := range errs {
		fmt.Fprintln(os.Stderr, "bqui:", err)
	}
}

// lspOptions configures the embedded bqls. Live BigQuery metadata and dry
// runs use bqlang's ADC/gcloud credentials; with the fake backend bqls stays
// offline.
func (a *App) lspOptions() *bqconfig.LSPOptions {
	o := bqconfig.DefaultLSPOptions()
	o.DefaultProject = a.settings.BillingProject
	o.BigQueryAPIEnabled = a.opts.Live && o.DefaultProject != ""
	o.DefaultDataset = a.settings.Prefs.DefaultDataset

	// The copy of INFORMATION_SCHEMA.COLUMNS ([ui.catalog]) is part of
	// bqls' store key, so the coordinator and every editor share it.
	a.catalogIndexInput().Settings.ApplyLSP(o)

	// A fake session keeps its own catalog cache, so its listings never reach
	// the real index and a demo never reads real tables from it.
	if !a.opts.Live {
		if dir, err := os.UserCacheDir(); err == nil {
			o.CacheDir = filepath.Join(dir, "bqui", "fake-bqlang")
		}
	}

	if o.GcloudPath == "" && a.opts.ChildPath != nil {
		if p, ok := lookPathIn(a.opts.ChildPath(), "gcloud"); ok {
			o.GcloudPath = p
		}
	}

	return o
}

// BillingProject returns the project jobs run in. Safe from any goroutine.
func (a *App) BillingProject() string { return *a.billing.Load() }

// SetBillingProject switches the billing project, pins it, retargets every
// window's bqls and persists the choice.
func (a *App) SetBillingProject(project string) {
	if project == "" {
		return
	}

	a.settings.BillingProject = project
	a.billing.Store(&project)
	pinned := a.settings.Pin(project)

	for _, s := range a.windows {
		s.billingChanged(pinned)
	}

	if a.userUsage != nil {
		a.userUsage.SetProject(project)
	}

	a.refreshUsageBars()
	a.refreshAllHealth()
	a.saveSettings()
}

// UnpinProject removes a project from every window's explorer.
func (a *App) UnpinProject(project string) {
	if !a.settings.Unpin(project) {
		return
	}

	for _, s := range a.windows {
		s.showPinned()
		s.rebuildBillingMenu()
	}

	a.saveSettings()
}

func (a *App) saveSettings() {
	a.applyCatalogIndex() // billing project, location, pins and stars steer the index

	if a.opts.SettingsPath == "" {
		return
	}

	if err := a.settings.Save(a.opts.SettingsPath); err != nil {
		fmt.Fprintln(os.Stderr, "bqui:", err)
	}
}

// ApplyTheme switches the theme by name (unknown names use Default) and
// restyles every window live.
func (a *App) ApplyTheme(name string) {
	t := a.themeFor(name)
	a.Theme = t

	var appearance objc.ID

	switch t.Appearance {
	case theme.Light:
		appearance = objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(appearanceAqua))
	case theme.Dark:
		appearance = objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(appearanceDarkAqua))
	case theme.System, "":
	}

	objc.Msg(a.NSApp, "setAppearance:", appearance)
	appkit.SetGridFontSize(t.Fonts.Grid(appkit.UIFontSize()))

	if a.prefs != nil {
		a.prefs.setTheme(themePayload(t)) // the Settings window's TOML page
	}

	for _, s := range a.windows {
		s.applyTheme(t)
	}

	for _, w := range a.results {
		w.applyTheme()
	}

	for _, w := range a.inspectors {
		w.applyTheme()
	}

	if a.settings.Theme != t.Name {
		a.settings.Theme = t.Name
		a.saveSettings()
	}
}

// Dark reports whether the app currently renders dark.
func (a *App) Dark() bool {
	names := objc.Array(objc.String(appearanceAqua), objc.String(appearanceDarkAqua))
	best := objc.Msg(objc.Msg(a.NSApp, "effectiveAppearance"), "bestMatchFromAppearancesWithNames:", names)

	return objc.GoString(best) == appearanceDarkAqua
}

// watchAppearance restyles every window when the system switches light
// and dark. The observer lives as long as the app.
func (a *App) watchAppearance() {
	center := objc.Msg(objc.Cls("NSDistributedNotificationCenter"), "defaultCenter")
	target := objc.TargetFor(a.NSApp, func(objc.ID) {
		// The app's effective appearance updates after the notification.
		objc.Main(func() { // app-wide
			for _, s := range a.windows {
				s.restyle()
			}

			for _, w := range a.results {
				w.restyle()
			}

			for _, w := range a.inspectors {
				w.restyle()
			}
		})
	})

	objc.Msg(center, "addObserver:selector:name:object:", target, objc.Sel(objc.ActionSelector), objc.String(interfaceThemeChanged), objc.Nil)
}

// PrepareQuit collects every window's last editor reports (each window
// waits at most quitFlushTimeout, all at once), asks whether to stop
// running queries and exports (confirmStopQuit), asks about unsaved files
// that only Save writes (confirmUnsavedFiles), then stops every run and
// waits, off the main thread and bounded, until BigQuery has their
// cancels (finishStopsThen). It calls reply once: true quits, false
// cancels the quit. A quit request while that wait goes on quits at once.
func (a *App) PrepareQuit(reply func(quit bool)) {
	if !a.quitStops.enter(reply) {
		// A quit is already under way: during its questions this request
		// gets the same answer; during the wait for the cancels it quits.
		if a.quitStops.waiting {
			stops := a.stops()
			slog.Default().Warn("quitting again before BigQuery had every cancel; these jobs may still run",
				"jobs", stops.Jobs(), "pending", stops.Pending())
			a.quitNow()
		}

		return
	}

	wins := a.Windows()
	left := len(wins)

	if left == 0 {
		a.finishStopsThen()

		return
	}

	for _, s := range wins {
		s.afterEditorReports(func() {
			if left--; left == 0 {
				// The alerts are modal: show them on a later main-loop
				// turn, not inside WebKit's message callback.
				objc.Main(func() { // app-wide: every window
					if !a.confirmStopQuit() || !a.confirmQuit() {
						a.quitStops.answer(false)

						return
					}

					a.finishStopsThen()
				})
			}
		})
	}
}

// confirmQuit is confirmUnsavedFiles for a quit: when the quit goes on,
// each window's declined edits go, so the tab rows the quit stores keep
// the files' text.
func (a *App) confirmQuit() bool {
	if !a.confirmUnsavedFiles() {
		return false
	}

	for _, s := range a.Windows() {
		if !s.closed {
			s.revertDeclined()
		}
	}

	return true
}

// confirmUnsavedFiles asks, window by window, about unsaved edits in a
// file that only Save writes, bringing that window to the front first.
// It reports false at the first Cancel or failed save.
func (a *App) confirmUnsavedFiles() bool {
	for _, s := range a.Windows() {
		if !s.closed && !s.confirmUnsavedForQuit() {
			return false
		}
	}

	return true
}

func (s *Shell) confirmUnsavedForQuit() bool {
	// Refuse termination while a library write can still lose edits.
	if s.Workspace.Autosaves() {
		if err := s.Workspace.Flush(); err != nil {
			objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
			if !s.Workspace.Autosaves() {
				s.updateTitle()

				return s.confirmLeave()
			}

			s.fail("Could not save before quitting", err)

			return false
		}

		return true
	}

	if !s.Workspace.Dirty() {
		return true
	}

	objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)

	return s.confirmLeave()
}

// Flush saves every window's query text and tab now (quit).
func (a *App) Flush() error {
	var first error

	for _, s := range a.windows {
		if err := s.Workspace.Flush(); err != nil && first == nil {
			first = err
		}
	}

	return first
}

// StopWorkspaces cancels every open window's background autosave timer after
// the final Flush so database shutdown cannot race a late timer tick.
func (a *App) StopWorkspaces() {
	for _, s := range a.windows {
		s.Workspace.Stop()
	}
}

// ApplyUserSettings rereads the user's configuration files into every
// window (the app became active, or Settings saved).
func (a *App) ApplyUserSettings() {
	a.applyAppearance()
	a.applyFontFamilies()
	a.applyFolderExtensions()
	a.applyVimSettings()

	for _, s := range a.windows {
		s.applyUserSettings()
	}

	a.applyLineage()
	a.applyResultsSettings()
	a.applyCatalogIndex()
}

func (a *App) readVimConfig() app.VimConfig {
	if a.opts.Config == nil {
		return app.VimConfig{HintChars: app.DefaultHintChars}
	}

	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return app.VimConfig{HintChars: app.DefaultHintChars}
	}

	vc, _ := app.VimSettings(cfg.UI)

	return vc
}

func (a *App) applyVimSettings() {
	vc := a.readVimConfig()
	a.setVimNav(vc)
}

func (a *App) setVimNav(vc app.VimConfig) {
	if vc.HintChars == "" {
		vc.HintChars = app.DefaultHintChars
	}

	navChanged := vc.Navigation != a.vimCfg.Navigation
	a.vimCfg = vc

	for _, s := range a.windows {
		if s.vim != nil {
			s.vim.setLeader(vc.Leader)
			s.vim.setEnabled(vc.Navigation, vc.HintChars)
			if vc.Navigation {
				s.vim.syncStatus()
			}
		}

		if s.lineage != nil && s.lineage.win != nil && s.lineage.win.vim != nil {
			s.lineage.win.vim.setLeader(vc.Leader)
			s.lineage.win.vim.setEnabled(vc.Navigation, vc.HintChars)
		}
	}

	for _, w := range a.results {
		if w.vim != nil {
			w.vim.setLeader(vc.Leader)
			w.vim.setEnabled(vc.Navigation, vc.HintChars)
		}
	}

	for _, w := range a.inspectors {
		if w.vim != nil {
			w.vim.setLeader(vc.Leader)
			w.vim.setEnabled(vc.Navigation, vc.HintChars)
		}
	}

	if navChanged {
		a.RebuildMenus()

		if len(a.windows) > 0 {
			a.windows[0].reloadKeybindings()
		}
	}
}

// userSpillLimit is [ui.results] spill_limit of the user file, for a run
// that no query's configuration governs; 0 is the default.
func (a *App) userSpillLimit() int64 {
	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return 0 // each editor window reports it
	}

	limit, _, _ := app.SpillLimit(cfg.UI)

	return limit
}

// applyResultsSettings gives results and inspector windows the user file's
// JSON width (they show no query, so no workbook or library file applies).
func (a *App) applyResultsSettings() {
	if len(a.results) == 0 && len(a.inspectors) == 0 {
		return
	}

	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return // each editor window reports it
	}

	cols := app.JSONWidth(cfg.UI)

	for _, w := range a.results {
		w.panes.Results.SetJSONColumns(cols)
		w.drawer.rows.SetJSONColumns(cols)
	}

	for _, w := range a.inspectors {
		w.pane.SetJSONColumns(cols)
		w.drawer.rows.SetJSONColumns(cols)
	}
}
