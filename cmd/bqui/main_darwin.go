//go:build darwin

// Command bqui is a native macOS BigQuery client written in pure Go.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"sync"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	"google.golang.org/api/option"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/fakeacp"
	"github.com/paulourio/bqui/internal/logs"
	"github.com/paulourio/bqui/internal/netbound"
	"github.com/paulourio/bqui/internal/netlog"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/smoke"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

var version = "dev"

const (
	fakeLatency = 150 * time.Millisecond
	// defaultGOGC tunes Go's heap growth target for a desktop GUI process with
	// a large steady-state WASM/LSP live set: cuts footprint 11-20% across
	// typical, adversarial, and multi-window workloads with no latency regression.
	defaultGOGC = 50
)

func configureGC() {
	if _, set := os.LookupEnv("GOGC"); !set {
		debug.SetGCPercent(defaultGOGC)
	}
}

func init() {
	// AppKit must run on the process main thread.
	runtime.LockOSThread()
}

// fakeACPFlag runs the binary as the scripted ACP agent of the Compose
// smoke checks (internal/fakeacp), so the VM needs no agent CLI.
const fakeACPFlag = "--fake-acp"

// smokeComposeDir keeps a smoke run's agent folders with its artifacts.
func smokeComposeDir(smokeDir string) string {
	if smokeDir == "" {
		return ""
	}

	return filepath.Join(smokeDir, "compose")
}

// smokeExcelDir keeps a smoke run's Open in Excel workbooks with its
// other files ("" outside smoke runs: the default folder).
func smokeExcelDir(smokeDir string) string {
	if smokeDir == "" {
		return ""
	}

	return filepath.Join(smokeDir, "excel")
}

// init turns the process into the fake ACP agent or the Compose stdio MCP
// helper before anything else runs.
func init() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case fakeACPFlag:
			os.Exit(fakeacp.Run(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
		case compose.MCPFlag:
			os.Exit(compose.RunMCP(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
		}
	}
}

func main() {
	configureGC()

	smokeDir := flag.String("smoke-test", "", "run the UI smoke test, write PNGs, ax.json and report.json here, then exit (implies -fake)")
	inspect := flag.Bool("inspect", version == "dev", "enable the Safari Web Inspector for the editor")
	fake := flag.Bool("fake", os.Getenv("BQUI_FAKE") == "1", "serve recorded fixture metadata instead of BigQuery")
	hold := flag.Duration("smoke-hold", 0, "keep the window open this long after a passing smoke test (for screen captures)")
	library := flag.String("library", store.DefaultLibrary, "folder path or named library to open (default ~/Documents/bqui/libraries/default)")
	resetState := flag.Bool("reset-state", false, "start with the default layout, forgetting the saved one (queries and settings are kept)")
	smokeRestore := flag.String("smoke-restore", "", "with --smoke-test: run a restore test phase ('save', then 'check' or 'safe' on the state it left)")
	profile := flag.Bool("profile", false, "with --smoke-test: run the profiling workload instead of the smoke checks")
	verbose := flag.Bool("verbose", os.Getenv("BQUI_LOG") == "debug",
		"log launch steps, network connections, token timings and native samples of main-thread stalls (also BQUI_LOG=debug)")
	installApp := flag.Bool("install-app", false, "install or update ~/Applications/bqui.app from this binary and exit")
	installAppDir := flag.String("install-app-dir", "", "target .app bundle path for --install-app (default ~/Applications/bqui.app)")
	newInstance := flag.Bool("new-instance", false, "start a separate bqui process instead of opening a new window in a running instance")
	flag.Parse()

	explicitLib, cliOpenTarget, initialFiles := resolveCLITargets(library)

	maybeInstallApp(*installApp, *installAppDir)
	syncInstalledBundle(*smokeDir)

	instHost := mustStartSingleInstanceHost(*smokeDir, *fake, *newInstance, cliOpenTarget, initialFiles)
	defer instHost.Close()

	launched := time.Now()

	startBootProfile(*profile, *smokeDir)

	if *smokeDir != "" {
		*fake = true
	}

	var guiPath guiPathStore
	if !*fake {
		initGUIPath(&guiPath)
	}

	if err := objc.Load(); err != nil {
		fatal(err)
	}

	// AppKit's terminate calls exit(): deferred calls never run, so the
	// terminate hook closes the logs.
	closeLogs := startLogging(*smokeDir != "", *verbose, *fake)

	step := func(name string) {
		slog.Default().Debug("launch", "step", name, "t", time.Since(launched).Round(time.Millisecond))
	}

	var pathGate pathRefreshGate

	if !*fake {
		startLoginShellPath(&guiPath, pathGate.onPathUpdated)
	}

	settings, settingsPath := loadSettings(*fake, *smokeDir != "")

	keepState := *smokeRestore == smoke.RestoreCheck || *smokeRestore == smoke.RestoreSafe
	db, queriesDir, librariesDir, closeDB := openLocalDB(*fake, *smokeDir, keepState)
	defer closeDB()

	state := openLaunchState(db, *smokeDir != "", *smokeRestore, *resetState)
	defer state.Close()

	// The loader comes first: the launch library lists the user file's
	// query extensions from its first read.
	config := configLoader(*smokeDir)
	workspace, missingLib, launchWarning := openPrimaryWorkspace(db, queriesDir, librariesDir, *library, explicitLib, !*fake && *smokeDir == "", state, userQueryExts(config))
	step("local state open")

	// Result column styles: queries' in their sidecars, previews' in the
	// database, whose records unused for months go in the background.
	columnStyles := app.NewColumnStyles(db, workspace.Sidecars(), slog.Default())
	columnStyles.CleanUnused()

	usage := app.NewUsageTracker(db, slog.Default())

	var bqui *ui.App

	backends, err := newBackends(*fake, *verbose, func() string { return bqui.BillingProject() }, guiPath.Get)
	if err != nil {
		fatal(err)
	}

	if *smokeDir != "" {
		smoke.Fake, _ = backends.queries.(*app.FakeBackend)
	}

	if *profile && *smokeDir != "" && *smokeRestore == "" {
		profileStorage(&backends, *smokeDir)
	}

	objc.WithPool(func() {
		var err error

		migratePreferences(settings, settingsPath, config.UserConfigPath())

		var childPath func() string
		if !*fake {
			childPath = guiPath.Get
		}

		bqui, err = ui.NewApp(ui.Options{
			// The restore test keeps the frame and splits on (it checks them).
			Deterministic:  *smokeDir != "" && *smokeRestore == "",
			Inspectable:    *inspect,
			Backend:        backends.metadata,
			Queries:        backends.queries,
			Storage:        backends.storage,
			PreviewStorage: backends.preview,
			Jobs:           backends.jobs,
			Live:           !*fake,
			Settings:       settings,
			SettingsPath:   settingsPath,
			SpillDir:       spillDir(*smokeDir),
			Workspace:      workspace,
			State:          state,
			ThemesDir:      themesDir(*smokeDir),
			// The restore smoke test migrates from AppKit autosave keys
			// under names of its own.
			AutosaveSuffix: smokeAutosaveSuffix(*smokeRestore),
			Config:         config,
			ComposeDir:     smokeComposeDir(*smokeDir),
			ExcelDir:       smokeExcelDir(*smokeDir),
			ColumnStyles:   columnStyles,
			Usage:          usage,
			ChildPath:      childPath,
			TokenProvider:  backends.tokens,
			RestoreWindows: *smokeDir == "" || keepState,
			DefaultLibrary: func() *store.Library {
				return openLibrary(librariesDir, store.DefaultLibrary, queriesDir, false)
			},
			MissingLibrary: missingLib,
			LaunchWarning:  launchWarning,
		})
		if err != nil {
			fatal(err)
		}

		step("window built")

		shell := bqui.Main()

		appkit.SetDelegate(bqui.NSApp, &appkit.AppDelegate{
			// Quitting waits (briefly) for the editor's last keystrokes and
			// view state, which the page sends debounced.
			ShouldTerminate: bqui.PrepareQuit,
			// Unsaved Settings TOML edits ask first; Cancel keeps the app.
			CanTerminate: bqui.CanTerminate,
			WillTerminate: func() {
				instHost.Close()
				pathGate.markTerminating()
				bqui.StopCompose()
				bqui.StopProjectList()
				bqui.StopUserUsage()
				if err := bqui.Flush(); err != nil {
					slog.Default().Warn("final workspace flush failed", "err", err)
				}
				bqui.StopWorkspaces()
				workspace.Stop()
				finishStops(time.Second)
				workspace.FinishSnapshots(time.Second)
				workspace.FinishRuns(time.Second)
				workspace.ChartPicks().Wait(time.Second)
				columnStyles.Wait(time.Second)
				usage.Wait(time.Second)
				state.Started() // a quick quit is not a failed launch
				state.Close()
				// A catalog store whose last window just closed may still
				// be closing; let it flush before the process ends.
				bqui.WaitCatalogStores(2 * time.Second)
				closeDB()
				closeLogs()
			},
			DidBecomeActive: bqui.DidBecomeActive,
			OpenURLs:        bqui.OpenExternalPaths,
			DockMenu: func() []appkit.MenuItem {
				return dockMenuItems(bqui)
			},
			DidFinishLaunching: func() {
				step("finished launching")
				instHost.Serve(bqui)
				pathGate.markLaunched(objc.Main, bqui.RefreshChildPath)
				onFinishedLaunching(bqui, shell, state, initialFiles, *smokeDir, *smokeRestore, *profile, *hold)
			},
		})
	})

	// Launch autoreleases drained above; keep a clean outer pool around Run.
	objc.WithPool(func() {
		appkit.Run(bqui.NSApp)
	})
}

func onFinishedLaunching(
	bqui *ui.App,
	shell *ui.Shell,
	state *app.State,
	initialFiles []string,
	smokeDir, smokeRestore string,
	profile bool,
	hold time.Duration,
) {
	shell.ResolveBillingProject()
	bqui.ApplyUserSettings()
	if len(initialFiles) > 0 {
		bqui.OpenExternalPaths(initialFiles)
	}

	if smokeDir != "" {
		// Smoke runs keep stall reports for the checks themselves, not for
		// building the window.
		ui.WatchStalls(slog.Default(), nil)
	}

	// A launch that gets this far without crashing or hanging restores
	// everything next time.
	time.AfterFunc(launchGrace, state.Started)

	if smokeDir != "" {
		startSmoke(shell, smokeDir, smokeRestore, profile, hold)
	}
}

// startLogging opens the log file and starts the stall watchdog, at
// once, so a launch that freezes while building the window is caught
// too; verbose mode adds its network log and stall samples. Smoke runs
// log nothing here (they start the watchdog once launched). It returns
// the func that closes the log.
func startLogging(smokeRun, verbose, fake bool) func() {
	if smokeRun {
		logBridgeMode(slog.Default())

		return func() {}
	}

	closeLogs := func() {}

	build := logs.Build(version)

	dir, err := logs.DefaultDir()
	if err == nil {
		closeLogs, err = logs.Setup(dir, logs.Options{Verbose: verbose, Build: build})
	}

	if err != nil {
		slog.Default().Warn("no log file", "err", err)
		slog.Default().LogAttrs(context.Background(), slog.LevelInfo, "bqui started", build...)
	} else {
		logFile = true
	}

	slog.Default().Info("bqui", "fake", fake)
	logBridgeMode(slog.Default())
	ui.WatchStalls(slog.Default(), startVerbose(verbose, dir))

	return closeLogs
}

// logBridgeMode logs once at launch when the objc bridge's safety valve is
// on, or when BQUI_OBJC_SAFE holds a value the valve ignores, so a report
// of a hang at launch shows which paths ran.
func logBridgeMode(log *slog.Logger) {
	if w := objc.SafeModeWarning(); w != "" {
		log.Warn(w)
	}

	if objc.SafeMode() {
		log.Info("objc safety valve on (BQUI_OBJC_SAFE=1): the bridge's fast paths are off")
	}
}

// logFile is set once the log file is open: fatal errors go there too.
var logFile bool

// startVerbose turns on verbose mode's network log (before any client
// exists) and returns the watchdog's stall hook, which samples the
// process into logDir. Without verbose it installs nothing and returns
// nil.
func startVerbose(verbose bool, logDir string) func() {
	if !verbose {
		return nil
	}

	log := slog.Default()
	if err := netlog.Enable(log); err != nil {
		log.Warn("verbose: no network log", "err", err)
	}

	if logDir == "" {
		return nil
	}

	sampler := logs.NewSampler(logDir, log)

	return func() {
		if path := sampler.Sample(); path != "" {
			log.Info("sampling the stalled main thread", "file", path)
		}
	}
}

// startSmoke runs the smoke test, a restore test phase, or the profiling
// workload, then quits.
func startSmoke(shell *ui.Shell, dir, restorePhase string, profile bool, hold time.Duration) {
	stopWatchdog := smoke.StartWatchdog(smoke.WatchdogConfig{
		ReportPath: smoke.ReportPath(dir, restorePhase),
		Version:    version,
		OSVersion:  appkit.OSVersion(),
	})

	if restorePhase != "" {
		go smoke.StartRestore(shell, dir, restorePhase, func(err error) {
			stopWatchdog()

			if err != nil {
				fatal(err)
			}

			appkit.Terminate(shell.NSApp)
		})

		return
	}

	run := smoke.Start
	if profile {
		run = func(s *ui.Shell, dir, _ string, done func(error)) { smoke.Profile(s, dir, done) }
	}

	go run(shell, dir, version, func(err error) {
		stopWatchdog()

		if err != nil {
			fatal(err)
		}

		time.AfterFunc(hold, func() { objc.Main(func() { appkit.Terminate(shell.NSApp) }) })
	})
}

// startBootProfile starts the CPU profile that covers launch; the first
// profiled phase stops it.
func startBootProfile(profile bool, dir string) {
	if !profile || dir == "" {
		return
	}

	_ = os.MkdirAll(dir, 0o700)

	if f, err := os.Create(filepath.Join(dir, "cpu-boot.pprof")); err == nil {
		_ = pprof.StartCPUProfile(f)
		smoke.BootProfile = f
	}
}

// installNetBounds bounds the proxy CONNECTs and dials of
// http.DefaultTransport, which the BigQuery and OAuth clients clone or
// use. It runs after netlog.Enable (verbose mode), so its guard wraps the
// traced connection: when the guard closes a stuck CONNECT, the network
// log records it as closed without a reply.
func installNetBounds() {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		slog.Default().Warn("network bounds not installed: http.DefaultTransport is not an *http.Transport")

		return
	}

	if err := netbound.Install(t, netbound.DefaultLimits); err != nil {
		slog.Default().Warn("network bounds not installed", "err", err)
	}
}

type backends struct {
	metadata app.Backend
	queries  app.QueryBackend
	storage  app.StorageOpener
	preview  app.StorageOpener // table previews: one stream
	jobs     app.JobsBackend
	tokens   catalog.TokenProvider
}

// newBackends wires BigQuery (REST + Storage Read API) or the fixture fake.
// billing is read when a Storage Read session opens (any goroutine).
// verbose logs token timings.
func newBackends(fake, verbose bool, billing, getPath func() string) (backends, error) {
	if fake {
		f := &app.FakeBackend{Latency: fakeLatency}

		return backends{metadata: f, queries: f, jobs: f}, nil
	}

	installNetBounds() // before bq.New clones http.DefaultTransport

	ctx := context.Background()

	tp := tokenProviderWithPath(catalog.NewDefaultTokenProvider(bq.ScopeCloudPlatform), getPath)
	if verbose {
		tp = bq.LogTokens(tp, slog.Default())
	}

	client, err := bq.New(ctx, bq.Options{TokenProvider: tp})
	if err != nil {
		return backends{}, err
	}

	sc, err := bqstorage.New(ctx, option.WithTokenSource(client.Tokens()))
	if err != nil {
		return backends{}, err
	}

	return backends{
		metadata: client, queries: client, jobs: client, storage: app.NewStorageOpener(sc, billing),
		preview: app.NewStorageOpenerStreams(sc, billing, 1), tokens: tp,
	}, nil
}

// Profile runs read 500,000 fake orders through the Storage Read path.
const (
	profileStorageRows  = 500_000
	profileStorageBatch = 10_000
)

// profileMetadata hides tableLister (ListRowsRaw) from FakeBackend so
// table previews in --profile mode route through FakeStorage instead of
// FakeBackend's CTAS-only tabledata.list stub.
type profileMetadata struct{ app.Backend }

// profileStorage serves fake "orders_storage" queries through an
// in-process Storage Read server, for the profile's -storage phases.
//
// With an opener set, table previews, job reopening and table exports
// also take the Storage Read path; the fake serves _storage.orders_<n>
// and analytics.users (for select-scroll's previewTable), while other
// tables fail with NotFound instead of the fake backend's LIMIT-query
// fallback. That is harmless today because it is set only for
// --profile with --smoke-test (no restore phase), which runs nothing
// but smoke.Profile, and no profile phase previews, reopens or exports
// another table. A phase that does must serve its tables here first.
func profileStorage(b *backends, smokeDir string) {
	f, ok := b.queries.(*app.FakeBackend)
	if !ok {
		return
	}

	fs, err := app.NewFakeStorage(spillDir(smokeDir), profileStorageRows, profileStorageBatch)
	if err != nil {
		slog.Default().Warn("profile: no fake storage", "error", err)

		return
	}

	f.StorageResults = true
	b.metadata = profileMetadata{b.metadata}
	b.storage = fs.Opener()
	smoke.FakeStorage = fs
}

// loadSettings reads the user's settings. Fake and smoke runs use an
// in-memory copy so they never touch real preferences.
func loadSettings(fake, smoke bool) (*store.Settings, string) {
	if fake || smoke {
		return &store.Settings{PinnedProjects: []string{app.FakeProject, store.DefaultPinned}, BillingProject: app.FakeProject}, ""
	}

	path, err := store.DefaultPath()
	if err != nil {
		slog.Default().Warn("settings path unavailable", "err", err)

		return &store.Settings{PinnedProjects: []string{store.DefaultPinned}}, ""
	}

	s, err := store.LoadSettings(path)
	if err != nil {
		slog.Default().Warn("settings unreadable, using defaults", "path", path, "err", err)

		return &store.Settings{PinnedProjects: []string{store.DefaultPinned}}, ""
	}

	return s, path
}

// fatal reports err and exits. Without a log file (smoke and profile
// runs, whose harness greps for it) it prints "bqui: <err>" on stderr.
func fatal(err error) {
	if logFile {
		slog.Default().Error("fatal", "err", err)
	} else {
		fmt.Fprintln(os.Stderr, "bqui:", err)
	}

	os.Exit(1)
}

// launchGrace is how long a launch must survive before it counts as
// started (see app.RestoreSafe).
const launchGrace = 10 * time.Second

// openLaunchState opens the saved layout. Shift held at launch skips it,
// like other Mac apps; reset (--reset-state) forgets it, and the window
// frame and split sizes too.
func openLaunchState(db *store.DB, smokeRun bool, restorePhase string, reset bool) *app.State {
	if reset {
		ui.ResetSavedFrames(smokeAutosaveSuffix(restorePhase))
	}

	if restorePhase == smoke.RestoreSafe && db != nil {
		// Simulate a launch that crashed before it finished starting.
		_, _ = db.MarkLaunch(context.Background(), store.LaunchStarting)
	}

	if restorePhase == smoke.RestoreMigrate && db != nil {
		// Start from what bqui saved before layout version 2.
		if err := smoke.SeedVersion1Layout(db, smokeAutosaveSuffix(restorePhase)); err != nil {
			slog.Default().Warn("seeding the version 1 layout", "err", err)
		}
	}

	skip := reset || !smokeRun && appkit.ShiftHeld()

	st, err := app.OpenState(app.StateOptions{DB: db, Skip: skip})
	if err != nil {
		slog.Default().Warn("saved layout unavailable", "err", err)

		st, _ = app.OpenState(app.StateOptions{Skip: skip})
	}

	if reset {
		if err := st.Reset(); err != nil {
			slog.Default().Warn("resetting the layout", "err", err)
		}
	}

	return st
}

// configLoader resolves .bqlang/config.toml for runs and the editor. Smoke runs use
// a user file of their own, so they never read the machine's.
func configLoader(smokeDir string) *bqconfig.Loader {
	var opts []bqconfig.LoaderOption
	if smokeDir != "" {
		opts = append(opts, bqconfig.WithUserConfig(filepath.Join(smokeDir, "state", bqconfig.FileName)))
	}

	l, err := bqconfig.NewLoader("", opts...)
	if err != nil {
		fatal(err)
	}

	return l
}

// migratePreferences moves the byte limit, cost warning and spill limit
// from settings.json into the user's config.toml, once. Settings that are not
// persisted (fake and smoke runs) are never migrated.
func migratePreferences(settings *store.Settings, settingsPath, userFile string) {
	if settingsPath == "" {
		return
	}

	p, ok, err := app.MigratePreferences(settings.Prefs, userFile)
	if err != nil {
		slog.Default().Warn("preferences not moved to the bqlang user file", "err", err)

		return
	}

	if !ok {
		return
	}

	settings.Prefs = p
	if err := settings.Save(settingsPath); err != nil {
		slog.Default().Warn("saving settings after the move to the bqlang user file", "err", err)
	}

	slog.Default().Info("moved preferences to the bqlang user file", "path", userFile)
}

func smokeAutosaveSuffix(phase string) string {
	if phase == "" {
		return ""
	}

	return "Smoke"
}

// openLocalDB opens the local database and resolves the saved-queries and
// managed-libraries directories. Smoke runs use a fresh folder under smokeDir
// (keep reuses the last one); fake runs keep no database.
func openLocalDB(fake bool, smokeDir string, keep bool) (*store.DB, string, string, func()) {
	var dbPath, queries, libraries string

	switch {
	case smokeDir != "":
		state := filepath.Join(smokeDir, "state")
		if !keep {
			_ = os.RemoveAll(state)
		}
		dbPath, queries, libraries = filepath.Join(state, "bqui.db"), filepath.Join(state, "queries"), filepath.Join(state, "libraries")
	case !fake:
		var err error
		if dbPath, err = store.DefaultDBPath(); err != nil {
			slog.Default().Warn("database path unavailable", "err", err)
		}

		if queries, err = store.DefaultQueriesDir(); err != nil {
			slog.Default().Warn("queries folder unavailable", "err", err)
		}

		if libraries, err = store.DefaultLibrariesDir(); err != nil {
			slog.Default().Warn("libraries folder unavailable", "err", err)
		}
	default:
		// Fake runs keep their own library, away from real queries.
		if cache, err := os.UserCacheDir(); err == nil {
			libraries = filepath.Join(cache, "bqui", "fake-libraries")
		}
	}

	var db *store.DB

	if dbPath != "" {
		var err error
		if db, err = store.Open(dbPath); err != nil {
			slog.Default().Warn("local database unavailable, nothing will be restored", "err", err)
		}
	}

	var once sync.Once

	return db, queries, libraries, func() {
		once.Do(func() {
			if db != nil {
				_ = db.Close()
			}
		})
	}
}

func resolveCLITargets(library *string) (explicitLib bool, cliOpenTarget string, initialFiles []string) {
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "library" {
			explicitLib = true
		}
	})

	if flag.NArg() == 0 {
		if explicitLib {
			cliOpenTarget = *library
		}

		return explicitLib, cliOpenTarget, nil
	}

	arg0 := flag.Arg(0)
	cliOpenTarget = arg0
	if !explicitLib && dirExists(arg0) {
		*library = arg0
		explicitLib = true

		return explicitLib, cliOpenTarget, flag.Args()[1:]
	}

	return explicitLib, cliOpenTarget, flag.Args()
}

// userQueryExts is [ui.folders] extensions of the user file; nil when the
// file does not load, which keeps the store's defaults (the window reports
// the problem).
func userQueryExts(config *bqconfig.Loader) []string {
	cfg, err := config.ConfigFor("", true)
	if err != nil {
		return nil
	}

	exts, _ := app.FolderExtensions(cfg.UI)

	return exts
}

func openPrimaryWorkspace(
	db *store.DB, queries, libraries, librarySpec string, explicitLib, importOld bool, state *app.State, exts []string,
) (w *app.Workspace, missing, warning string) {
	tabID, targetSpec := store.FirstWindow, librarySpec
	if !explicitLib {
		tabID, targetSpec, missing = savedPrimaryLaunch(state, librarySpec)
	}

	// A spec no folder can have is refused where the user sees it: the
	// window's status line, over the default library.
	if _, err := launchLibrarySpec(targetSpec); err != nil {
		warning = fmt.Sprintf("Could not open %q (%v); this window shows the default library.", targetSpec, err)
		targetSpec = store.DefaultLibrary
	}

	lib := openLibrary(libraries, targetSpec, queries, importOld && targetSpec == store.DefaultLibrary)
	if lib != nil && exts != nil {
		_, _ = lib.SetQueryExts(exts) // checked by FolderExtensions already
	}

	opts := app.WorkspaceOptions{
		DB: db, QueriesDir: queries, InitialSQL: ui.SampleSQL, Library: lib, TabID: tabID,
		SkipOutsideFile: state != nil && state.Mode() == app.RestoreSafe,
		ForgetSession:   !state.RestoresSession(),
	}
	if lib != nil {
		opts.QueriesDir = lib.Root
	}

	w, err := app.OpenWorkspace(opts)
	if err != nil {
		slog.Default().Warn("restoring the workspace failed", "err", err)

		opts.DB = nil
		w, _ = app.OpenWorkspace(opts)
	}

	return w, missing, warning
}

// savedPrimaryLaunch returns the first saved window's tab and library spec;
// missing is its saved folder when that folder is gone (it then opens
// fallbackSpec).
func savedPrimaryLaunch(state *app.State, fallbackSpec string) (tabID, targetSpec, missing string) {
	tabID, targetSpec = store.FirstWindow, fallbackSpec
	if state == nil {
		return tabID, targetSpec, ""
	}

	wins := state.LaunchWindows()
	if len(wins) == 0 {
		return tabID, targetSpec, ""
	}

	if wins[0].ID != "" {
		tabID = wins[0].ID
	}
	if wins[0].Tab != "" {
		tabID = wins[0].Tab
	}
	if lib := wins[0].Library; lib != "" {
		if dirExists(lib) {
			targetSpec = lib
		} else {
			missing = lib
		}
	}

	return tabID, targetSpec, missing
}

// themesDir is the user themes folder (a fresh one for smoke runs, which
// openWorkspace has already cleared).
func themesDir(smokeDir string) string {
	if smokeDir != "" {
		return filepath.Join(smokeDir, "state", "themes")
	}

	dir, err := store.DefaultThemesDir()
	if err != nil {
		return ""
	}

	return dir
}

func dirExists(d string) bool {
	info, err := os.Stat(d)

	return err == nil && info.IsDir()
}

// initGUIPath populates store (and sets PATH once before objc.Load spawns any
// AppKit/WebKit/CFNetwork threads) with standard Homebrew/Cloud SDK locations.
func initGUIPath(store *guiPathStore) {
	home, _ := os.UserHomeDir()
	initial := app.GUIPath(os.Getenv("PATH"), "", home, dirExists)
	store.Set(initial)
	_ = os.Setenv("PATH", initial)
}

// startLoginShellPath resolves the user's login shell PATH off the main thread
// and stores it atomically in store without mutating C environ via os.Setenv.
// When onUpdated is non-nil, it is invoked after store.Set completes.
func startLoginShellPath(store *guiPathStore, onUpdated func()) {
	if os.Getenv("SHELL") == "" {
		return
	}

	home, _ := os.UserHomeDir()
	inherited := store.Get()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), shellPathTimeout)
		defer cancel()

		out, err := currentLoginShellPath(ctx)
		if err != nil || out == "" {
			return
		}

		store.Set(app.GUIPath(inherited, out, home, dirExists))
		if onUpdated != nil {
			onUpdated()
		}
	}()
}

// openLibrary opens either an explicit folder path (via store.OpenFolder) or a
// named managed library under librariesDir; the default library adopts the old
// saved-queries folder (M10) once, as the "imported" folder.
func openLibrary(librariesDir, spec, oldQueries string, importOld bool) *store.Library {
	spec, specErr := launchLibrarySpec(spec)
	if specErr != nil {
		slog.Default().Warn("library unavailable", "err", specErr)

		return nil
	}

	if isLibraryPathSpec(spec) {
		lib, err := store.OpenFolder(spec)
		if err != nil {
			slog.Default().Warn("folder unavailable", "path", spec, "err", err)

			return nil
		}

		return lib
	}

	if librariesDir == "" {
		return nil
	}

	lib, err := store.OpenLibrary(librariesDir, spec)
	if err != nil {
		slog.Default().Warn("library unavailable", "name", spec, "err", err)

		return nil
	}

	if importOld && spec == store.DefaultLibrary && oldQueries != "" {
		if moved, err := lib.ImportQueries(oldQueries); err != nil {
			slog.Default().Warn("importing saved queries", "from", oldQueries, "err", err)
		} else if moved {
			slog.Default().Info("imported saved queries", "from", oldQueries, "to", lib.Root)
		}
	}

	return lib
}

// finishStops waits up to d for BigQuery to have the cancels of stopped
// runs (app.StopTracker). PrepareQuit already waited for them, so this
// is a backstop for a quit that came another way; jobs still stopping
// are logged.
func finishStops(d time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()

	// A run that slipped past PrepareQuit's stop is stopped here too, and
	// no new one starts.
	stops := app.ProcessStops()
	stops.BeginQuit()

	if err := stops.Wait(ctx); err != nil {
		slog.Warn("quit before BigQuery had every cancel; these jobs may still run",
			"jobs", stops.Jobs(), "pending", stops.Pending())
	}
}
