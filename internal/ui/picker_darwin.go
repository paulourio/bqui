//go:build darwin

package ui

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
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
	request                            picker.Request
	generation, selection              uint64
	rows                               []picker.Hit
	index                              int
	selected                           picker.Hit
	opening                            bool
	ctx                                context.Context
	cancel, stopPreview                context.CancelFunc
	previewQueue                       chan pickerPreview
	mu                                 sync.Mutex
	queued                             bool
	latest                             picker.Update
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
	tableObjectsOnly bool
}

var pickerScopes = [...]pickerScope{
	{"All", picker.All, picker.AllSources, false},
	{"Tables, datasets, models", picker.Names, picker.Catalog, true},
	{"Queries", picker.Names, picker.Queries, false},
	{"Jobs", picker.Names, picker.Jobs, false},
}

func (s *Shell) openPicker() {
	if w := s.searchWin; w != nil {
		w.focus()
		w.selectScope(0)
		return
	}
	w := &pickerWindow{s: s, index: -1, request: picker.Request{Mode: picker.All, Sources: picker.AllSources}, previewQueue: make(chan pickerPreview, 1)}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	s.searchWin = w
	w.window = appkit.NewSearchPanel("Search Everywhere", appkit.MakeRect(0, 0, 860, 490))
	appkit.SetContentMinSize(w.window, 630, 340)
	w.field = appkit.NewSearchField("Search everywhere", func(text string) {
		if w.request.Prompt != text {
			w.request.Prompt = text
			w.search()
		}
	})
	appkit.SetIdentifier(w.field, "picker-prompt")
	w.navigateOff = appkit.SearchNavigation(w.field, w.navigate)
	for i, scope := range pickerScopes {
		key := strconv.Itoa(i + 1)
		button := appkit.Radio(scope.title+" ⌘"+key, i == 0, func() { w.selectScope(i) })
		objc.Msg(button, "setKeyEquivalent:", objc.String(key))
		objc.Msg(button, "setKeyEquivalentModifierMask:", appkit.ModCommand)
		appkit.SetIdentifier(button, "picker-scope-"+key)
		w.scopeButtons[i] = button
	}
	w.modes = appkit.NewSegmented([]string{"All", "Find by Name", "Grep SQL", "Grep Metadata"}, func(i int) {
		w.request.Mode = picker.Mode(i)
		w.customFilters()
	})
	w.modes.Select(int(picker.All))
	w.regex = appkit.Checkbox("Regex", false, func(on bool) { w.request.Regex = on; w.search() })
	w.showRegex()
	w.sourceChecks = make(map[picker.Source]objc.ID)
	var sources []objc.ID
	for _, item := range []struct {
		name  string
		value picker.Source
	}{{"Catalog", picker.Catalog}, {"Queries", picker.Queries}, {"Jobs", picker.Jobs}, {"Snapshots", picker.Snapshots}} {
		check := appkit.Checkbox(item.name, true, func(on bool) {
			if on {
				w.request.Sources |= item.value
			} else {
				w.request.Sources &^= item.value
			}
			w.customFilters()
		})
		w.sourceChecks[item.value] = check
		sources = append(sources, check)
	}
	w.table = appkit.NewTable(w, appkit.TableOptions{OnSelect: func(rows []int) {
		if len(rows) > 0 {
			w.selectRow(rows[0])
		}
	}, OnDoubleClick: func(i int) { w.selectRow(i); w.activate() }})
	w.table.SetColumns([]appkit.TableColumn{{ID: "match", Title: "Matches", Width: 330}})
	appkit.SetIdentifier(w.table.View, "picker-results")
	w.preview = appkit.NewTextView()
	appkit.SetIdentifier(w.preview.View, "picker-preview")
	w.action = appkit.Button("Open", w.activate)
	w.note = appkit.SecondaryLabel("")
	appkit.SetIdentifier(w.note, "picker-status")
	w.layout(sources)
	objc.Msg(w.window, "setInitialFirstResponder:", w.field)
	appkit.SetWindowCloseHandlers(w.window, appkit.WindowCloseHandlers{WillClose: w.closed})
	frame := objc.Send[appkit.Rect](s.Window, "frame")
	objc.Msg(w.window, "setFrameTopLeftPoint:", objc.Point{X: frame.Origin.X + (frame.Size.Width-860)/2, Y: frame.Origin.Y + (frame.Size.Height+490)/2})
	w.focus()
	opts := picker.Options{Workspace: s.Workspace, Catalog: s.stores.Current(), Jobs: s.opts.Jobs, Filter: bq.JobFilter{Project: cmp.Or(s.History.Model.Project(), s.BillingProject()), AllUsers: s.History.Model.AllUsers()}, Loaded: s.History.Model.Rows()}
	w.session = picker.New(opts, w.post)
	go w.previewLoop(w.session)
	w.search()
}

func (w *pickerWindow) layout(sources []objc.ID) {
	content := objc.Msg(w.window, "contentView")
	panes := appkit.HStack(8, w.table.Scroll, w.preview.Scroll)
	a := appkit.Anchor
	appkit.Activate(appkit.Equal(a(w.table.Scroll, "heightAnchor"), a(panes, "heightAnchor"), 0), appkit.Equal(a(w.preview.Scroll, "heightAnchor"), a(panes, "heightAnchor"), 0), appkit.Equal(a(w.table.Scroll, "widthAnchor"), a(w.preview.Scroll, "widthAnchor"), -32))
	foot := appkit.HStack(10, w.note, appkit.SecondaryLabel("↑ ↓  Move    Esc  Close"), w.action)
	stack := appkit.VStack(8, 0, appkit.HStack(12, w.scopeButtons[:]...), w.field, appkit.HStack(10, w.modes.View, w.regex), appkit.HStack(14, sources...), panes, foot)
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

func (w *pickerWindow) selectScope(i int) {
	scope := pickerScopes[i]
	w.request.Mode = scope.mode
	w.request.Sources = scope.sources
	w.request.TableObjectsOnly = scope.tableObjectsOnly
	w.modes.Select(int(scope.mode))
	for source, check := range w.sourceChecks {
		appkit.SetChecked(check, scope.sources&source != 0)
	}
	w.updateFilters()
	if objc.Msg(w.field, "currentEditor") == objc.Nil {
		objc.Msg(w.window, "makeFirstResponder:", w.field)
	}
}

func (w *pickerWindow) customFilters() {
	w.request.TableObjectsOnly = false
	w.updateFilters()
}

func (w *pickerWindow) updateFilters() {
	for i, scope := range pickerScopes {
		appkit.SetChecked(w.scopeButtons[i], w.request.Mode == scope.mode &&
			w.request.Sources == scope.sources && w.request.TableObjectsOnly == scope.tableObjectsOnly)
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
	w.preview.SetSpans(nil)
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
	refreshJob := u.Done && !w.opening && w.rows[i].Key.Source == picker.Jobs && w.selected == w.rows[i]
	w.table.SelectRows(i, i)
	w.selectRow(i)
	if refreshJob {
		w.load(false)
	}
}
func (w *pickerWindow) NumberOfRows() int     { return len(w.rows) }
func (w *pickerWindow) RowSeparator(int) bool { return false }
func (w *pickerWindow) CellText(row int, _ string) appkit.CellText {
	if row < 0 || row >= len(w.rows) {
		return appkit.CellText{}
	}
	h := w.rows[row]
	detail := h.Detail
	if h.Field == picker.SQLField {
		detail += " · L" + strconv.Itoa(h.Line) + "  " + strings.TrimSpace(h.Excerpt)
	}
	if h.Field == picker.MetadataField {
		detail += " · " + strings.TrimSpace(h.Excerpt)
	}
	return appkit.CellText{Text: h.Title + "    " + detail, ToolTip: h.Title + "\n" + detail}
}

func (w *pickerWindow) selectRow(i int) {
	if i < 0 || i >= len(w.rows) {
		return
	}
	w.index = i
	h := w.rows[i]
	if w.selected == h || (w.opening && w.selected.Key == h.Key) {
		return
	}
	w.selected = h
	w.preview.SetSpans(nil)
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
			w.preview.SetSpans([]appkit.Span{{Text: err.Error()}})
			return
		}
		if req.open {
			w.open(action)
			return
		}
		w.preview.SetSpans([]appkit.Span{{Text: req.hit.Title + "\n" + req.hit.Detail + "\n\n" + text}})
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

func (w *pickerWindow) closed() {
	w.cancel()
	w.session.Close()
	w.session = nil
	w.rows = nil
	w.selected = picker.Hit{}
	w.navigateOff()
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
}
