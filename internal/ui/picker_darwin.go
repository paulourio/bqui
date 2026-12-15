//go:build darwin

package ui

import (
	"cmp"
	"context"
	"math"
	"reflect"
	"slices"
	"strconv"
	"sync"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/search"
)

type pickerWindow struct {
	s                                  *Shell
	window, field, regex, action, note objc.ID
	modes                              *appkit.Segmented
	scopeButtons                       [len(pickerScopes)]objc.ID
	sourceChecks                       map[picker.Source]objc.ID
	table                              *appkit.Table
	preview                            *appkit.TextView
	navigateOff                        func()
	session                            *picker.Session
	releaseStore                       func() // the session's catalog store handle
	request                            picker.Request
	generation, selection              uint64
	rows                               []picker.Hit
	index                              int
	selected                           picker.Hit
	// sql colors the SQL body of a preview; dark selects the kind pill
	// palette; shown is the preview's text, kept so a restyle can color
	// it again.
	sql                  map[app.SQLKind]objc.ID
	themeColors          []objc.ID
	dark                 bool
	shownHead, shownBody string
	shownSQL             bool
	opening              bool
	ctx                  context.Context
	cancel, stopPreview  context.CancelFunc
	previewQueue         chan pickerPreview
	mu                   sync.Mutex
	queued               bool
	latest               picker.Update
	// help is the field's "?" button; hl bolds what the shown results'
	// search matched (picker.Highlighter).
	help *searchHelp
	hl   picker.Highlighter
}
type pickerPreview struct {
	ctx                   context.Context
	hit                   picker.Hit
	generation, selection uint64
	open                  bool
}

type pickerScope struct {
	title            string
	mode             picker.Mode
	sources          picker.Source
	useSavedSources  bool
	tableObjectsOnly bool
}

var pickerScopes = [...]pickerScope{
	{"All", picker.All, 0, true, false},
	{"Tables, datasets, models", picker.Names, picker.Catalog, false, true},
	{"Queries", picker.Names, picker.Queries, false, false},
	{"Jobs", picker.Names, picker.Jobs, false, false},
}

const (
	pickerPanelWidthRatio  = 0.84
	pickerPanelHeightRatio = 0.80
	pickerPanelMinWidth    = 960.0
	pickerPanelMinHeight   = 580.0
	pickerPanelMaxWidth    = 1560.0
	pickerPanelMaxHeight   = 960.0
	pickerPanelScreenPad   = 40.0
	pickerPanelContentMinW = 630.0
	pickerPanelContentMinH = 340.0
	// stackDistributionFill is NSStackViewDistributionFill; the search
	// field hugs less than its "?" button, so the field stretches.
	stackDistributionFill = int64(0)
	pickerFieldHugging    = float32(100)
)

// pickerPanelRect sizes the Telescope panel proportionally to its parent
// window, clamped to comfortable bounds and kept within screen (when non-empty).
func pickerPanelRect(parent, screen appkit.Rect) appkit.Rect {
	w := min(pickerPanelMaxWidth, max(pickerPanelMinWidth, math.Round(parent.Size.Width*pickerPanelWidthRatio)))
	h := min(pickerPanelMaxHeight, max(pickerPanelMinHeight, math.Round(parent.Size.Height*pickerPanelHeightRatio)))
	if screen.Size.Width > 0 && screen.Size.Height > 0 {
		if maxW := screen.Size.Width - pickerPanelScreenPad; maxW > 0 {
			w = min(w, max(pickerPanelContentMinW, maxW))
		}
		if maxH := screen.Size.Height - pickerPanelScreenPad; maxH > 0 {
			h = min(h, max(pickerPanelContentMinH, maxH))
		}
	}
	x := math.Round(parent.Origin.X + (parent.Size.Width-w)/2)
	y := math.Round(parent.Origin.Y + (parent.Size.Height-h)/2)
	if screen.Size.Width > 0 && screen.Size.Height > 0 {
		x = max(screen.Origin.X, min(x, screen.Origin.X+screen.Size.Width-w))
		y = max(screen.Origin.Y, min(y, screen.Origin.Y+screen.Size.Height-h))
	}
	return appkit.MakeRect(x, y, w, h)
}

func (s *Shell) pickerSources() picker.Source {
	if st := s.savedState(); st != nil {
		return picker.SourcesFromOverrides(st.PickerSources())
	}
	return picker.DefaultSources
}

func (s *Shell) savePickerSources(sources picker.Source) {
	if st := s.savedState(); st != nil {
		st.SetPickerSources(picker.SourceOverrides(sources))
	}
}

func (s *Shell) openPicker() {
	s.vim.cancelHintsIfActive()

	if w := s.searchWin; w != nil {
		w.focus()
		w.selectScope(0)
		return
	}
	s.openPickerWith(picker.Request{Mode: picker.All, Sources: s.pickerSources()})
}

func (s *Shell) openPickerWith(req picker.Request) {
	s.vim.cancelHintsIfActive()
	if s.vim != nil && s.vim.whichKey != nil {
		s.vim.whichKey.hide()
	}

	if req.Sources == 0 {
		req.Sources = s.pickerSources()
	}

	if w := s.searchWin; w != nil {
		w.request = req
		appkit.SetString(w.field, req.Prompt)
		appkit.SetChecked(w.regex, req.Regex)
		w.applyFilter(req.Mode, req.Sources, req.TableObjectsOnly)
		w.focus()
		return
	}
	w := &pickerWindow{s: s, index: -1, dark: s.Dark(), request: req, previewQueue: make(chan pickerPreview, 1)}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	s.searchWin = w
	parent := objc.Send[appkit.Rect](s.Window, "frame")
	var screen appkit.Rect
	if sc := objc.Msg(s.Window, "screen"); sc != objc.Nil {
		screen = objc.Send[appkit.Rect](sc, "visibleFrame")
	}
	rect := pickerPanelRect(parent, screen)
	w.window = appkit.NewSearchPanel("Telescope", appkit.MakeRect(0, 0, rect.Size.Width, rect.Size.Height))
	appkit.SetContentMinSize(w.window, pickerPanelContentMinW, pickerPanelContentMinH)
	w.field = appkit.NewSearchField("Search", func(text string) {
		if w.request.Prompt != text {
			w.request.Prompt = text
			w.search()
		}
	})
	appkit.SetIdentifier(w.field, "picker-prompt")
	w.help = newSearchHelp(picker.Help(), s.opts.Deterministic)
	appkit.SetIdentifier(w.help.Button, "picker-help")
	w.navigateOff = appkit.SearchNavigation(w.field, w.navigate)
	for i, scope := range pickerScopes {
		key := strconv.Itoa(i + 1)
		button := appkit.Radio(scope.title+" ⌘"+key, w.matchesScope(scope), func() { w.selectScope(i) })
		objc.Msg(button, "setKeyEquivalent:", objc.String(key))
		objc.Msg(button, "setKeyEquivalentModifierMask:", appkit.ModCommand)
		appkit.SetIdentifier(button, "picker-scope-"+key)
		w.scopeButtons[i] = button
	}
	w.modes = appkit.NewSegmented([]string{"All", "Find by Name", "Grep SQL", "Grep Metadata"}, func(i int) {
		w.request.Mode = picker.Mode(i)
		w.customFilters()
	})
	w.modes.Select(int(req.Mode))
	w.regex = appkit.Checkbox("Regex", req.Regex, func(on bool) { w.request.Regex = on; w.search() })
	w.showRegex()
	if req.Prompt != "" {
		appkit.SetString(w.field, req.Prompt)
	}
	w.sourceChecks = make(map[picker.Source]objc.ID, len(picker.SourceList))
	sources := make([]objc.ID, 0, len(picker.SourceList))
	for _, item := range picker.SourceList {
		check := appkit.Checkbox(item.Label, w.request.Sources&item.Bit != 0, func(on bool) {
			if on {
				w.request.Sources |= item.Bit
			} else {
				w.request.Sources &^= item.Bit
			}
			w.s.savePickerSources(w.request.Sources)
			w.customFilters()
		})
		appkit.SetIdentifier(check, "picker-source-"+item.ID)
		w.sourceChecks[item.Bit] = check
		sources = append(sources, check)
	}
	w.table = appkit.NewTable(w, appkit.TableOptions{OnSelect: func(rows []int) {
		if len(rows) > 0 {
			w.selectRow(rows[0])
		}
	}, OnDoubleClick: func(i int) { w.selectRow(i); w.activate() }})
	w.table.SetColumns(pickerColumns(w.table))
	if s.Theme != nil {
		w.sql = sqlColors(s.Theme.Palette(s.Dark()), w.color)
	}
	appkit.SetIdentifier(w.table.View, "picker-results")
	w.preview = appkit.NewTextView()
	appkit.SetIdentifier(w.preview.View, "picker-preview")
	w.action = appkit.Button("Open", w.activate)
	w.note = appkit.SecondaryLabel("")
	appkit.SetIdentifier(w.note, "picker-status")
	w.layout(sources)
	objc.Msg(w.window, "setInitialFirstResponder:", w.field)
	appkit.SetWindowCloseHandlers(w.window, appkit.WindowCloseHandlers{WillClose: w.closed})
	objc.Msg(w.window, "setFrame:display:", rect, false)
	w.focus()
	// The session reads the catalog store until its workers exit; the
	// handle keeps the store open that long (closed releases it).
	cs, release := s.stores.AcquireCurrent()
	w.releaseStore = release
	jobProject := cmp.Or(s.BillingProject(), s.History.Model.Project())
	var loadedJobs []app.JobRow
	if s.History.Model.Project() == jobProject {
		loadedJobs = s.History.Model.Rows()
	}
	opts := picker.Options{
		Workspace: s.workspace(),
		Catalog:   cs,
		Explorer:  s.Explorer.Model.SearchSnapshot(),
		Jobs:      s.opts.Jobs,
		Filter:    bq.JobFilter{Project: jobProject, AllUsers: s.History.Model.AllUsers()},
		Loaded:    loadedJobs,
		// An open reads newer catalog times; a re-focus (above) does not.
		RefreshTimes: s.telescopeTimesRefresh(w, cs),
	}
	w.session = picker.New(opts, w.post)
	go w.previewLoop(w.session)
	w.search()
}

// telescopeTimesRefresh is the catalog times refresh Telescope window w
// runs once as it opens, on catalog store cs (held by w's session): nil in
// demo mode or without a store. Its outcome goes to the status bar, and
// when it read anything while w is still open with a window in its
// prompt, w searches again so the new times show.
func (s *Shell) telescopeTimesRefresh(w *pickerWindow, cs *catalog.Store) func(context.Context) {
	var st app.TimesRefresher
	if s.timesStore != nil {
		st = s.timesStore
	} else if cs != nil {
		st = cs
	}

	if !s.opts.Live || st == nil || s.objectTimes == nil {
		return nil
	}

	return s.objectTimes.Telescope(st, s.timesInput(), func(rep catalog.ObjectTimesRefresh, err error) {
		s.main(func() {
			if m := app.TimesDoneText(rep, err); m.Text != "" {
				s.post(m)
			}

			if app.TimesQueried(rep) && s.searchWin == w &&
				!search.Parse(w.request.Prompt, picker.Grammar).Window().IsZero() {
				w.search()
			}
		})
	})
}

// timesInput is what the refresh reads from the settings: the PARTITIONS
// copy, the billing project and the preview's byte limit. A configuration
// that does not load sends no copy; the window reports that error.
func (s *Shell) timesInput() app.TimesInput {
	in := app.TimesInput{CopyID: s.partitionSnapshot().ID, Billing: s.BillingProject()}
	if req, err := s.previewRequest(""); err == nil {
		in.MaxBytesBilled = req.MaxBytesBilled
	} else {
		in.CopyID = ""
	}

	return in
}

func (w *pickerWindow) layout(sources []objc.ID) {
	content := objc.Msg(w.window, "contentView")
	panes := appkit.HStack(8, w.table.Scroll, w.preview.Scroll)
	a := appkit.Anchor
	// The results take more width than the preview: their columns need it.
	appkit.Activate(appkit.Equal(a(w.table.Scroll, "heightAnchor"), a(panes, "heightAnchor"), 0), appkit.Equal(a(w.preview.Scroll, "heightAnchor"), a(panes, "heightAnchor"), 0), appkit.EqualRatio(a(w.table.Scroll, "widthAnchor"), a(w.preview.Scroll, "widthAnchor"), 1.4))
	keys := "↑ ↓  Move    "
	if sc, ok := w.s.keys.keymap.MenuShortcut("bqui.insertReference"); ok {
		keys += sc.Symbols() + "  Insert    "
	}
	foot := appkit.HStack(10, w.note, appkit.SecondaryLabel(keys+"Esc  Close"), w.action)
	// The field takes the row's width beside its "?" button.
	fieldRow := appkit.HStack(6, w.field, w.help.Button)
	objc.Msg(fieldRow, "setDistribution:", stackDistributionFill)
	appkit.SetHuggingPriority(w.field, appkit.OrientHorizontal, pickerFieldHugging)
	stack := appkit.VStack(8, 0, appkit.HStack(12, w.scopeButtons[:]...), fieldRow, appkit.HStack(10, w.modes.View, w.regex), appkit.HStack(14, sources...), panes, foot)
	objc.Msg(content, "addSubview:", stack)
	for _, edge := range []string{"leadingAnchor", "topAnchor", "trailingAnchor", "bottomAnchor"} {
		pad := 12.0
		if edge == "trailingAnchor" || edge == "bottomAnchor" {
			pad = -12
		}
		appkit.Activate(appkit.Equal(a(stack, edge), a(content, edge), pad))
	}
}

func (w *pickerWindow) focus() {
	objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)
	objc.Msg(w.window, "makeFirstResponder:", w.field)
}

func (w *pickerWindow) scopeSources(scope pickerScope) picker.Source {
	if scope.useSavedSources {
		return w.s.pickerSources()
	}
	return scope.sources
}

func (w *pickerWindow) matchesScope(scope pickerScope) bool {
	return w.request.Mode == scope.mode &&
		w.request.Sources == w.scopeSources(scope) &&
		w.request.TableObjectsOnly == scope.tableObjectsOnly
}

func (w *pickerWindow) applyFilter(mode picker.Mode, sources picker.Source, tableObjectsOnly bool) {
	w.request.Mode = mode
	w.request.Sources = sources
	w.request.TableObjectsOnly = tableObjectsOnly
	w.modes.Select(int(mode))
	for source, check := range w.sourceChecks {
		appkit.SetChecked(check, sources&source != 0)
	}
	w.updateFilters()
	if objc.Msg(w.field, "currentEditor") == objc.Nil {
		objc.Msg(w.window, "makeFirstResponder:", w.field)
	}
}

func (w *pickerWindow) selectScope(i int) {
	scope := pickerScopes[i]
	w.applyFilter(scope.mode, w.scopeSources(scope), scope.tableObjectsOnly)
}

func (w *pickerWindow) customFilters() {
	w.request.TableObjectsOnly = false
	w.updateFilters()
}

func (w *pickerWindow) updateFilters() {
	for i, scope := range pickerScopes {
		appkit.SetChecked(w.scopeButtons[i], w.matchesScope(scope))
	}
	w.showRegex()
	w.search()
}

func (w *pickerWindow) showRegex() {
	objc.Msg(w.regex, "setHidden:", w.request.Mode != picker.SQL && w.request.Mode != picker.Metadata)
}

func (w *pickerWindow) search() {
	if w.session != nil {
		w.generation = w.session.Search(w.request)
		w.hl = picker.NewHighlighter(w.request)
		appkit.SetString(w.note, "Searching…")
		w.rows = nil
		w.index = -1
		w.table.Reload()
		w.clearPreview()
	}
}

func (w *pickerWindow) clearPreview() {
	if w.stopPreview != nil {
		w.stopPreview()
	}
	w.selection++
	w.selected = picker.Hit{}
	w.opening = false
	w.blankPreview()
	objc.Msg(w.action, "setEnabled:", false)
}

func (w *pickerWindow) post(update picker.Update) {
	w.mu.Lock()
	w.latest = update
	if w.queued {
		w.mu.Unlock()
		return
	}
	w.queued = true
	w.mu.Unlock()
	w.s.main(func() {
		w.mu.Lock()
		u := w.latest
		w.latest = picker.Update{}
		w.queued = false
		w.mu.Unlock()
		if w.ctx.Err() == nil && u.Generation == w.generation {
			w.display(u)
		}
	})
}

func (w *pickerWindow) display(u picker.Update) {
	var key picker.Key
	if w.index >= 0 && w.index < len(w.rows) {
		key = w.rows[w.index].Key
	}
	w.rows = u.Hits
	w.table.Reload()
	text := "Searching…"
	if u.Done {
		switch len(w.rows) {
		case 0:
			text = "No matches"
		case 1:
			text = "1 match"
		default:
			text = strconv.Itoa(len(w.rows)) + " matches"
		}
	}
	if u.Note != "" {
		text += " · " + u.Note
	}
	appkit.SetString(w.note, text)
	if len(w.rows) == 0 {
		w.index = -1
		w.clearPreview()
		return
	}
	i := 0
	for j := range w.rows {
		if w.rows[j].Key == key {
			i = j
			break
		}
	}
	refreshJob := u.Done && !w.opening && w.rows[i].Key.Source == picker.Jobs && reflect.DeepEqual(w.selected, w.rows[i])
	w.table.SelectRows(i, i)
	w.selectRow(i)
	if refreshJob {
		w.load(false)
	}
}
func (w *pickerWindow) NumberOfRows() int     { return len(w.rows) }
func (w *pickerWindow) RowSeparator(int) bool { return false }
func (w *pickerWindow) selectRow(i int) {
	if i < 0 || i >= len(w.rows) {
		return
	}
	w.index = i
	h := w.rows[i]
	if reflect.DeepEqual(w.selected, h) || (w.opening && w.selected.Key == h.Key) {
		return
	}
	w.selected = h
	w.blankPreview()
	w.opening = false
	action := "Open query"
	switch h.Key.Source {
	default:
	case picker.Catalog:
		action = "Inspect " + string(h.Key.Kind)
	case picker.Jobs:
		action = "Open job"
	case picker.Snapshots:
		action = "Open as copy"
	}
	objc.Msg(w.action, "setTitle:", objc.String(action))
	objc.Msg(w.action, "setEnabled:", true)
	w.load(false)
}

func (w *pickerWindow) navigate(command string) bool {
	switch command {
	case "up", "down":
		if len(w.rows) > 0 {
			i := w.index - 1
			if command == "down" {
				i = w.index + 1
			}
			i = min(len(w.rows)-1, max(0, i))
			w.table.SelectRows(i, i)
			w.selectRow(i)
			objc.Msg(w.table.View, "scrollRowToVisible:", int64(i))
		}
	case "open":
		w.activate()
	case "close":
		objc.Msg(w.window, "close")
	default:
		return false
	}
	return true
}

func (w *pickerWindow) load(open bool) {
	if w.stopPreview != nil {
		w.stopPreview()
	}
	ctx, cancel := context.WithCancel(w.ctx)
	w.stopPreview = cancel
	w.selection++
	select {
	case <-w.previewQueue:
	default:
	}
	w.previewQueue <- pickerPreview{ctx, w.rows[w.index], w.generation, w.selection, open}
}

func (w *pickerWindow) previewLoop(session *picker.Session) {
	for {
		select {
		case <-w.ctx.Done():
			return
		case req := <-w.previewQueue:
			w.readPreview(session, req)
		}
	}
}

func (w *pickerWindow) readPreview(session *picker.Session, req pickerPreview) {
	var text string
	var action picker.OpenAction
	var err error
	if req.open {
		action, err = session.ResolveOpen(req.ctx, req.hit)
	} else {
		text, err = session.Preview(req.ctx, req.hit)
	}
	if req.ctx.Err() != nil {
		return
	}
	w.s.main(func() {
		if req.ctx.Err() != nil || req.generation != w.generation || req.selection != w.selection {
			return
		}
		if err != nil {
			w.opening = false
			w.blankPreview()
			w.preview.SetSpans([]appkit.Span{{Text: err.Error()}})
			return
		}
		if req.open {
			w.open(action)
			return
		}
		w.setPreview(req.hit.Title+"\n"+req.hit.Detail+"\n\n", text, req.hit.SQLBody())
	})
}

func (w *pickerWindow) activate() {
	if w.index < 0 || w.index >= len(w.rows) {
		return
	}
	h := w.rows[w.index]
	if h.Key.Source == picker.Catalog {
		w.open(picker.OpenAction{Kind: picker.OpenInspectCatalog, Object: h.Object})
		return
	}
	w.opening = true
	w.load(true)
}

// isKey reports whether Telescope's panel is the key window, so Edit ▸
// Insert Reference (⌘I) acts on its selection.
func (w *pickerWindow) isKey() bool { return objc.Send[bool](w.window, "isKeyWindow") }

// reference is the catalog object Insert Reference puts in the editor for
// the selected row (picker.Hit.Reference).
func (w *pickerWindow) reference() (app.ObjectInfo, bool) {
	if w.index < 0 || w.index >= len(w.rows) {
		return app.ObjectInfo{}, false
	}
	return w.rows[w.index].Reference()
}

// insertReference closes Telescope and inserts the selected catalog object
// at the editor's cursor, in the form the text there asks for
// (EditorPane.InsertReference). A row that names no insertable object
// beeps and leaves Telescope open; so does a locked file, and the status
// bar says why.
func (w *pickerWindow) insertReference() {
	s := w.s
	if s.lockShown.Locked {
		appkit.Beep()
		s.warn(s.lockedNote())
		return
	}
	info, ok := w.reference()
	if !ok {
		appkit.Beep()
		return
	}
	objc.Msg(w.window, "close")
	s.Editor.InsertReference(info.SQLPath(), info.HasTableSchema())
	s.Editor.Focus()
}

func (w *pickerWindow) open(action picker.OpenAction) {
	s := w.s
	objc.Msg(w.window, "close")
	switch action.Kind {
	case picker.OpenQuery:
		s.OpenLibraryQuery(action.Path)
		if action.Line > 0 && s.isOpenQuery(action.Path) {
			s.Editor.GoTo(action.Line, action.Column)
		}
	case picker.OpenInspectCatalog:
		s.SelectSidebar(SidebarExplorer)
		if s.Explorer.filter {
			appkit.SetString(s.Explorer.search, "")
			s.Explorer.SetFilter("")
		}
		if s.Explorer.Model.StarredOnly() && !slices.Contains(s.settings.Starred, action.Object.Project+"."+action.Object.Dataset) {
			s.Explorer.SetStarredOnly(false)
		}
		if info, ok := s.Explorer.Model.RevealCatalogHit(action.Object); ok {
			if info.ID != 0 {
				s.revealGen++
				s.Explorer.revealQuiet(info.ID)
				s.unifiedReveal(info.ID)
			} else {
				s.revealQualified(info)
			}
			s.Inspect(info)
			if s.Inspector.TabEnabled(0) {
				s.ShowInspectorTab(0)
			}
		}
	case picker.OpenJobSQL, picker.OpenSnapshot:
		s.OpenSQLInNewQuery(action.Title, action.Text)
	case picker.OpenInspectJob:
		s.Inspector.ShowJob(action.Job)
		s.setPaneCollapsed(inspectorItem, false)
	case picker.OpenJob:
		s.OpenJob(action.Job, action.Text)
	}
}

func (w *pickerWindow) color(hex string) objc.ID {
	id := colorOf(hex)
	if id != objc.Nil {
		w.themeColors = append(w.themeColors, id)
	}

	return id
}

func (w *pickerWindow) releaseThemeColors() {
	for _, c := range w.themeColors {
		if c != objc.Nil {
			objc.Release(c)
		}
	}

	w.themeColors = nil
}

func (w *pickerWindow) closed() {
	lastReq := w.request
	w.s.lastPickerReq = &lastReq
	w.cancel()
	w.help.release()
	w.session.Close()
	if release := w.releaseStore; release != nil {
		done := w.session.Done()
		go func() { <-done; release() }() // once the session's workers exit
	}
	w.session, w.releaseStore = nil, nil
	w.rows = nil
	w.selected = picker.Hit{}
	w.navigateOff()
	w.releaseThemeColors()
	w.sql = nil
	// Finish the panel's field-editor session before its owner takes focus.
	objc.Msg(w.window, "endEditingFor:", w.field)
	w.s.searchWin = nil
	win := w.window
	if !w.s.closing && !w.s.closed {
		objc.Msg(w.s.Window, "makeKeyAndOrderFront:", objc.Nil)
	}
	objc.Main(func() { // app-wide: release the closed panel even after its owner closes
		appkit.DetachContent(win)
		objc.Release(win)
	})
}

func (s *Shell) closePicker() {
	if s.searchWin != nil {
		objc.Msg(s.searchWin.window, "close")
	}
	s.closeKeymapsPicker()
}
