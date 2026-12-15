//go:build darwin

package ui

import (
	"fmt"
	"slices"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// MaxInspectorWindows is how many separate inspector windows bqui keeps
// open at once, apart from editor and results windows.
const MaxInspectorWindows = 8

var atMaxInspectorWindows = fmt.Sprintf("bqui keeps at most %d inspector windows open. Close one to open another.", MaxInspectorWindows)

const (
	inspectorWindowWidth  = 560
	inspectorWindowHeight = 640
	inspectorWindowMinW   = 360
	inspectorWindowMinH   = 360
	inspectorContentMin   = 300
	inspectorNoticeFor    = 8 * time.Second
)

// InspectorWindow shows one BigQuery catalog object or job in a window of
// its own: its own Schema, Details and Preview tabs, a header Copy button
// and three-dots actions menu, and a collapsible row drawer for Preview
// rows. Opening the same object or job again opens another copy window,
// up to MaxInspectorWindows. It is independent of the editor window that
// opened it and is never restored at launch.
type InspectorWindow struct {
	app    *App
	Window objc.ID
	split  objc.ID // inspector pane | row drawer (SplitInspector item)
	pane   *InspectorPane
	drawer *rowDrawer
	runner *app.Runner

	info   app.ObjectInfo
	jobRef *bq.JobRef // non-nil when pinned to a job

	closed      bool
	zoom        int // ZoomPreview level, this window only
	wheel       app.ZoomWheel
	themeColors []objc.ID
	jsonColors  map[results.JSONKind]objc.ID
	noticeGen   int
	vim         *vimController
}

// InspectorWindows lists the open inspector windows (smoke checks).
func (a *App) InspectorWindows() []*InspectorWindow { return slices.Clone(a.inspectors) }

// keyInspectorWindow is the inspector window that is the key window, if any.
func (a *App) keyInspectorWindow() *InspectorWindow {
	key := a.frontWindow("keyWindow")
	if key == objc.Nil {
		return nil
	}

	for _, w := range a.inspectors {
		if w.Window == key {
			return w
		}
	}

	return nil
}

// OpenInspectorWindow opens a separate inspector window for whatever the
// docked inspector currently shows (catalog object or job), on the same
// tab and reusing already-loaded metadata. At MaxInspectorWindows or when
// the docked inspector shows nothing eligible, it returns nil.
func (s *Shell) OpenInspectorWindow() *InspectorWindow {
	if s.Inspector == nil || !s.Inspector.CanOpenWindow() {
		return nil
	}

	if s.Inspector.job != nil {
		return s.openJobInspectorWindow(s.Inspector.job.ref, s.Inspector.loadedJob())
	}

	return s.openObjectInspectorWindow(s.Inspector.current, s.Inspector.Segment(), s.Inspector.cachedLoaded())
}

// OpenObjectInspectorWindow opens a new inspector window for catalog
// object info, reusing cached metadata from the docked inspector when
// available.
func (s *Shell) OpenObjectInspectorWindow(info app.ObjectInfo) *InspectorWindow {
	if !app.CanOpenInspectorWindow(info, false) {
		return nil
	}

	var cached any
	if s.Inspector != nil {
		if v, ok := s.Inspector.cached(info.FullID()); ok {
			cached = v
		} else if s.Inspector.current.FullID() == info.FullID() && s.Inspector.table != nil {
			cached = s.Inspector.table
		}
	}

	return s.openObjectInspectorWindow(info, segSchema, cached)
}

// OpenJobInspectorWindow opens a new inspector window for job ref, reusing
// the already-fetched job when the docked inspector currently shows it.
func (s *Shell) OpenJobInspectorWindow(ref bq.JobRef) *InspectorWindow {
	var loaded *bigquery.Job
	if s.Inspector != nil && s.Inspector.ShowsJob(ref) {
		loaded = s.Inspector.loadedJob()
	}

	return s.openJobInspectorWindow(ref, loaded)
}

func (s *Shell) openObjectInspectorWindow(info app.ObjectInfo, seg int, cached any) *InspectorWindow {
	s.recordDatasetUse(info)

	return s.openInspectorWindow(inspectorOpenSpec{
		info:       info,
		seg:        seg,
		cached:     cached,
		fromWindow: s.Window,
		zoom:       s.zoom.Level(app.ZoomPreview),
		jsonCols:   s.Inspector.JSONColumns(),
		onCap:      func() { s.status(atMaxInspectorWindows) },
	})
}

func (s *Shell) openJobInspectorWindow(ref bq.JobRef, loaded *bigquery.Job) *InspectorWindow {
	return s.openInspectorWindow(inspectorOpenSpec{
		jobRef:     &ref,
		loadedJob:  loaded,
		fromWindow: s.Window,
		zoom:       s.zoom.Level(app.ZoomPreview),
		jsonCols:   s.Inspector.JSONColumns(),
		onCap:      func() { s.status(atMaxInspectorWindows) },
	})
}

// OpenCopy opens another inspector window showing the same object or job
// as w, on the same tab and reusing loaded metadata.
func (w *InspectorWindow) OpenCopy() *InspectorWindow {
	if w.closed {
		return nil
	}

	spec := inspectorOpenSpec{
		info:       w.info,
		seg:        w.pane.Segment(),
		cached:     w.pane.cachedLoaded(),
		fromWindow: w.Window,
		zoom:       w.zoom,
		jsonCols:   w.pane.JSONColumns(),
		onCap:      func() { w.notify(atMaxInspectorWindows) },
	}

	if w.jobRef != nil {
		ref := *w.jobRef
		spec.jobRef = &ref
		spec.loadedJob = w.pane.loadedJob()
	}

	return w.app.openInspectorWindow(spec)
}

type inspectorOpenSpec struct {
	info       app.ObjectInfo
	seg        int
	cached     any
	jobRef     *bq.JobRef
	loadedJob  *bigquery.Job
	fromWindow objc.ID
	zoom       int
	jsonCols   int
	onCap      func()
}

func (a *App) openInspectorWindow(spec inspectorOpenSpec) *InspectorWindow {
	if !app.CanOpenInspectorWindow(spec.info, spec.jobRef != nil) {
		return nil
	}

	if len(a.inspectors) >= MaxInspectorWindows {
		if spec.onCap != nil {
			spec.onCap()
		}

		return nil
	}

	w := &InspectorWindow{
		app:    a,
		info:   spec.info,
		jobRef: spec.jobRef,
		zoom:   spec.zoom,
	}

	partitions := a.opts.Partitions
	if partitions == nil {
		partitions = app.CatalogPartitions(func() *catalog.Store {
			if sh := a.Main(); sh != nil {
				return sh.catalogStore()
			}

			return nil
		})
	}

	w.runner = app.NewRunner(app.RunnerOptions{
		Backend:        a.opts.Queries,
		Metadata:       a.opts.Backend,
		Partitions:     partitions,
		Jobs:           a.opts.Jobs,
		Storage:        a.opts.Storage,
		PreviewStorage: a.opts.PreviewStorage,
		Post:           w.main,
		OnUpdate: func(r *app.Run) {
			w.pane.PreviewPane().Update(r)
			w.pane.PartitionsPane().Update(r)
		},
		SpillDir: a.opts.SpillDir,
		Stops:    a.opts.Stops,
	})
	w.runner.SetMaxSpillBytes(a.userSpillLimit())
	w.runner.SetPreviewBase(func(bq.TableRef) (bq.QueryRequest, error) { return a.previewRequest("") })

	title := app.InspectorWindowTitle(spec.info, spec.jobRef)
	w.build(title, spec.jsonCols)
	w.applyTheme()

	if spec.jobRef != nil {
		if spec.loadedJob != nil {
			w.pane.ShowJobDetails(*spec.jobRef, spec.loadedJob, nil)
		} else {
			w.pane.ShowJob(*spec.jobRef)
		}
	} else {
		w.pane.wantSeg = spec.seg
		if spec.cached != nil {
			w.pane.store(spec.info.FullID(), spec.cached)
		}

		w.pane.Show(spec.info)
	}

	if spec.fromWindow != objc.Nil {
		next := objc.Send[appkit.Point](spec.fromWindow, "cascadeTopLeftFromPoint:", appkit.Point{})
		objc.Send[appkit.Point](w.Window, "cascadeTopLeftFromPoint:", next)
	} else {
		objc.Msg(w.Window, "center")
	}

	a.inspectors = append(a.inspectors, w)
	objc.Msg(w.Window, "makeKeyAndOrderFront:", objc.Nil)

	return w
}

func (w *InspectorWindow) build(title string, jsonCols int) {
	w.drawer = newRowDrawer(rowInspectorOptions{
		Post:        w.main,
		Notify:      w.notify,
		NotifyError: w.notifyError,
		InsertPath: func(path string) {
			if sh := w.app.Main(); sh != nil {
				sh.Editor.InsertText(path)
			}
		},
		Colors: func() map[results.JSONKind]objc.ID { return w.jsonColors },
	})

	w.pane = newInspectorPaneWithHost(inspectorHost{
		app:         w.app,
		detached:    true,
		post:        w.main,
		notify:      w.notify,
		notifyError: w.notifyError,
		fail:        w.fail,
		runner:      func() *app.Runner { return w.runner },
		jsonColors:  func() map[results.JSONKind]objc.ID { return w.jsonColors },
		onPreviewInspect: func(f []results.Field, row []any, i int64, path string) {
			w.drawer.ShowRow(f, row, i, path)
		},
		onMoreMenu: w.actionMenu,
	}, w.app.opts.Backend)
	w.pane.jobs = w.app.opts.Jobs
	w.pane.SetPricing(w.app.usage.Pricing())

	for _, grid := range w.pane.dataPanes() {
		grid.style.keeper = w.app.columnStyles
		grid.SetFormatting(w.app.columnFormatter)
		grid.SetPricing(w.app.usage.Pricing())
		grid.OnZoomScroll = w.zoomScroll
	}

	if jsonCols > 0 {
		w.pane.SetJSONColumns(jsonCols)
		w.drawer.rows.SetJSONColumns(jsonCols)
	}

	w.split = appkit.SplitViewController(true, "", []appkit.SplitItem{
		{Kind: appkit.SplitContent, Controller: appkit.ViewController(w.pane.View), MinThickness: inspectorContentMin},
		{
			Kind: appkit.SplitInspector, Controller: appkit.ViewController(w.drawer.view),
			MinThickness: drawerMin, MaxThickness: drawerMax, Collapsed: true,
		},
	})
	w.drawer.split = w.split

	w.Window = appkit.NewPlainWindow(title, appkit.MakeRect(0, 0, inspectorWindowWidth, inspectorWindowHeight))
	objc.Msg(w.Window, "setRestorable:", false)
	appkit.SetKeyEquivalentHandler(w.Window, w.handleKey)
	appkit.SetWindowCloseHandlers(w.Window, appkit.WindowCloseHandlers{WillClose: w.Close})
	w.vim = newStandaloneVimController(w.Window, inspectorVimHost{w})
	w.vim.setLeader(w.app.vimCfg.Leader)
	w.vim.setEnabled(w.app.vimCfg.Navigation, w.app.vimCfg.HintChars)
	objc.Msg(objc.Msg(w.split, "view"), "setFrame:", appkit.MakeRect(0, 0, inspectorWindowWidth, inspectorWindowHeight))
	objc.Msg(w.Window, "setContentViewController:", w.split)
	objc.Msg(w.Window, "setContentSize:", appkit.Size{Width: inspectorWindowWidth, Height: inspectorWindowHeight})
	appkit.SetContentMinSize(w.Window, inspectorWindowMinW, inspectorWindowMinH)
	appkit.SetIdentifier(objc.Msg(w.Window, "contentView"), "inspector-window")
}

// main runs fn on the main thread unless the window has closed by then.
func (w *InspectorWindow) main(fn func()) {
	objc.Main(func() { // the guard
		if !w.closed {
			fn()
		}
	})
}

func (w *InspectorWindow) fail(what string, err error) {
	w.notify("✕ " + app.ExplainFailure(what, err).Summary())
}

func (w *InspectorWindow) notifyError(msg string) {
	w.notify("✕ " + msg)
}

func (w *InspectorWindow) notify(msg string) {
	if w.closed || w.pane == nil || w.pane.notice == objc.Nil {
		return
	}

	w.noticeGen++
	gen := w.noticeGen
	appkit.SetString(w.pane.notice, msg)

	time.AfterFunc(inspectorNoticeFor, func() {
		w.main(func() {
			if gen == w.noticeGen {
				appkit.SetString(w.pane.notice, "")
			}
		})
	})
}

// actionMenu builds the three-dots dropdown menu for this inspector window.
func (w *InspectorWindow) actionMenu() []appkit.MenuItem {
	items := []appkit.MenuItem{
		{Title: openWindowTitle, Symbol: "macwindow.badge.plus", Run: func() { w.OpenCopy() }},
	}

	sh := w.app.Main()

	if w.jobRef != nil {
		runOK, runTip, openOK, openTip := w.pane.jobActionStatus(sh)
		items = append(items, appkit.MenuItem{},
			appkit.MenuItem{
				Title:    runAgainTitle,
				Symbol:   "play",
				ToolTip:  runTip,
				Disabled: !runOK,
				Run:      w.pane.RunAgain,
			},
			appkit.MenuItem{
				Title:    openJobTitle,
				Symbol:   openJobSymbol,
				ToolTip:  openTip,
				Disabled: !openOK,
				Run:      w.pane.OpenJob,
			},
		)
	} else {
		q, ins := queryable(w.info), w.info.CanInsert()
		if q || ins {
			items = append(items, appkit.MenuItem{})

			if q {
				items = append(items,
					appkit.MenuItem{
						Title:    "Add to Query",
						Symbol:   "magnifyingglass",
						Disabled: sh == nil,
						Run:      w.addToQuery,
					},
					appkit.MenuItem{
						Title:    "Query in New Query",
						Symbol:   "square.and.pencil",
						Disabled: sh == nil,
						Run:      w.queryInNewQuery,
					},
				)
			}

			if ins {
				items = append(items, appkit.MenuItem{
					Title:    "Insert Reference",
					Symbol:   "text.insert",
					Mirror:   true,
					Disabled: sh == nil,
					Run:      w.pane.InsertCurrent,
				})
			}
		}
	}

	return append(items, appkit.MenuItem{},
		appkit.MenuItem{Title: refreshTitle, Symbol: "arrow.clockwise", Run: w.Refresh},
	)
}

func (w *InspectorWindow) addToQuery() {
	if sh := w.app.Main(); sh != nil {
		sh.Editor.AppendText(selectStar(w.info))
		sh.Editor.Focus()
	}
}

func (w *InspectorWindow) queryInNewQuery() {
	if sh := w.app.Main(); sh != nil {
		sh.QueryInNewQuery(w.info)
	}
}

// Refresh clears cached metadata for this window's object and reloads it
// (or refetches the job).
func (w *InspectorWindow) Refresh() {
	if w.closed {
		return
	}

	w.pane.Refresh()
}

// Close releases the window's preview run, in-flight fetches, drawer and
// views. From windowWillClose:.
func (w *InspectorWindow) Close() {
	if w.closed {
		return
	}

	w.closed = true
	w.vim.close()
	w.drawer.rows.Close()
	w.pane.PreviewPane().Reset()
	w.pane.Close()

	for _, c := range w.themeColors {
		objc.Release(c)
	}

	w.themeColors = nil
	w.jsonColors = nil

	a := w.app
	if i := slices.Index(a.inspectors, w); i >= 0 {
		a.inspectors = slices.Delete(a.inspectors, i, i+1)
	}

	win := w.Window
	objc.Main(func() { // app-wide: after the window
		appkit.DetachContent(win)
		objc.Release(win)
	})
}

// closeInspectorWindows closes every inspector window (the last editor
// window is closing: the app quits once no window is left).
func (a *App) closeInspectorWindows() {
	for _, w := range slices.Clone(a.inspectors) {
		objc.Msg(w.Window, "performClose:", objc.Nil)
	}
}

// Theme and zoom.

func (w *InspectorWindow) color(hex string) objc.ID {
	id := colorOf(hex)
	if id != objc.Nil {
		w.themeColors = append(w.themeColors, id)
	}

	return id
}

func (w *InspectorWindow) restyle() {
	a := w.app
	if a.Theme == nil || w.closed {
		return
	}

	for _, c := range w.themeColors {
		objc.Release(c)
	}

	w.themeColors = w.themeColors[:0]

	p := a.Theme.Palette(a.Dark())
	sql := sqlColors(p, w.color)

	w.jsonColors = map[results.JSONKind]objc.ID{
		results.JSONKey:     w.color(p.JSON.Key),
		results.JSONString:  w.color(p.JSON.String),
		results.JSONNumber:  w.color(p.JSON.Number),
		results.JSONLiteral: w.color(p.JSON.Literal),
	}

	for _, grid := range w.pane.dataPanes() {
		grid.NullColor, grid.NumberColor = w.color(p.Grid.Null), w.color(p.Grid.Number)
		grid.SetScaleStops(scaleStops(p.Scale))
		grid.Table.Reload()
	}

	w.pane.detailsSrc.sqlColors = sql
	w.pane.details.Reload(0)
	w.drawer.rows.Recolor()
}

func (w *InspectorWindow) applyTheme() {
	w.applyZoom()
	w.drawer.rows.setFontFamily(w.app.fonts.results)
	w.restyle()
}

func (w *InspectorWindow) zoomBase() float64 {
	if w.app.Theme == nil {
		return 0
	}

	return w.app.Theme.Fonts.Grid(appkit.UIFontSize())
}

func (w *InspectorWindow) applyZoom() {
	if size := app.ZoomedSize(w.zoomBase(), w.zoom); size > 0 {
		for _, grid := range w.pane.dataPanes() {
			grid.SetFontFamily(w.app.fonts.results)
			grid.SetFontSize(size)
		}
	}
}

func (w *InspectorWindow) setZoom(level int) {
	if level != w.zoom {
		w.zoom = level
		w.applyZoom()
	}
}

func (w *InspectorWindow) stepZoom(dir int) {
	if base := w.zoomBase(); base > 0 {
		w.setZoom(app.StepZoom(base, w.zoom, dir))
	}
}

func (w *InspectorWindow) zoomScroll(dy float64) {
	steps := w.wheel.Scroll(dy)

	for ; steps > 0; steps-- {
		w.stepZoom(1)
	}

	for ; steps < 0; steps++ {
		w.stepZoom(-1)
	}
}

func (w *InspectorWindow) zoomEnabled(dir int) bool {
	if dir == 0 {
		return w.zoom != 0
	}

	base := w.zoomBase()

	return app.ZoomedSize(base, app.StepZoom(base, w.zoom, dir)) != app.ZoomedSize(base, w.zoom)
}

// Commands.

func (w *InspectorWindow) runCommand(id string) {
	switch id {
	case "bqui.zoomIn":
		w.stepZoom(1)
	case "bqui.zoomOut":
		w.stepZoom(-1)
	case "bqui.actualSize":
		w.setZoom(0)
	case "bqui.inspectorSchema":
		w.pane.SelectSegment(segSchema)
	case "bqui.inspectorDetails":
		w.pane.SelectSegment(segDetails)
	case "bqui.inspectorPreview":
		w.pane.SelectSegment(segPreview)
	case "bqui.inspectorPartitions":
		w.pane.SelectSegment(segPartitions)
	case "bqui.inspectorOpenWindow":
		w.OpenCopy()
	case "bqui.vimHints":
		w.ShowVimHints()
	}
}

// ShowVimHints opens or toggles Hint Mode in this inspector window.
func (w *InspectorWindow) ShowVimHints() {
	if w != nil && !w.closed && w.vim != nil && w.app.vimCfg.Navigation && windowCanShowHints(w.Window) {
		w.vim.showHints()
	}
}

func (w *InspectorWindow) commandEnabled(id string) bool {
	switch id {
	case "bqui.zoomIn":
		return w.zoomEnabled(1)
	case "bqui.zoomOut":
		return w.zoomEnabled(-1)
	case "bqui.actualSize":
		return w.zoomEnabled(0)
	case "bqui.inspectorSchema":
		return w.pane.TabEnabled(segSchema)
	case "bqui.inspectorDetails":
		return w.pane.TabEnabled(segDetails)
	case "bqui.inspectorPreview":
		return w.pane.TabEnabled(segPreview)
	case "bqui.inspectorPartitions":
		return w.pane.TabEnabled(segPartitions)
	case "bqui.inspectorOpenWindow":
		return w.pane.CanOpenWindow()
	case "bqui.vimHints":
		return w.app.vimCfg.Navigation && windowCanShowHints(w.Window)
	}

	return false
}

// handleKey runs the window's own commands (zoom, inspector tabs, copy
// window). App commands pass through to the menus; editor-window commands
// are consumed with a beep so they never reach a background editor.
func (w *InspectorWindow) handleKey(ev appkit.KeyEvent) bool {
	cands := app.KeyCandidates(ev.Chars, ev.Unshifted, app.ModsFromFlags(ev.Flags))
	if len(cands) == 0 || !cands[0].Dispatchable() {
		return false
	}

	_, ctx := focusContext(w.Window)
	fr := objc.Msg(w.Window, "firstResponder")
	for _, grid := range w.pane.dataPanes() {
		if fr == grid.Table.View {
			ctx |= app.CtxResults
		}
	}

	cmd, editor, ok := w.app.keys.keymap.Lookup(cands, ctx)
	if !ok || editor {
		return false
	}

	switch app.InspectorWindowRole(cmd) {
	case app.RoleApp:
		return false
	case app.RoleInspector:
		if !ev.Repeat {
			if w.commandEnabled(cmd) {
				w.runCommand(cmd)
			} else {
				appkit.Beep()
			}
		}
	case app.RoleNone, app.RoleResults:
		if !ev.Repeat {
			appkit.Beep()
		}
	}

	return true
}

// --- Accessors for tests and smoke checks -----------------------------------

// Inspector is the window's inspector pane (smoke checks).
func (w *InspectorWindow) Inspector() *InspectorPane { return w.pane }

// Title is the window title (smoke checks).
func (w *InspectorWindow) Title() string { return objc.GoString(objc.Msg(w.Window, "title")) }

// ActionMenu returns the three-dots menu's items (tests and smoke checks).
func (w *InspectorWindow) ActionMenu() []appkit.MenuItem { return w.actionMenu() }

// DrawerOpen reports whether the Preview row drawer is open (smoke checks).
func (w *InspectorWindow) DrawerOpen() bool { return w.drawer.open() }

// DrawerTitle is the row drawer's title (smoke checks).
func (w *InspectorWindow) DrawerTitle() string { return appkit.StringValue(w.drawer.title) }

// ZoomLevel is the window's Preview grid zoom level (smoke checks).
func (w *InspectorWindow) ZoomLevel() int { return w.zoom }

// Notice is the header's transient message (smoke checks).
func (w *InspectorWindow) Notice() string { return appkit.StringValue(w.pane.notice) }

// Closed reports whether the window was closed (smoke checks).
func (w *InspectorWindow) Closed() bool { return w.closed }

// HandleKey offers a key to the window as its key handler (smoke checks).
func (w *InspectorWindow) HandleKey(ev appkit.KeyEvent) bool { return w.handleKey(ev) }
