//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/search"
	"github.com/paulourio/bqui/internal/sidebar"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/vimnav"
)

// sectionPrefix starts the key of each section header ("section:queries").
const sectionPrefix = "section:"

// UnifiedSidebar shows the saved queries and the BigQuery catalog in one
// outline. sidebar.Build decides the rows for the filter and sidebar.Outline
// their shape; this type only maps them to outline items and back to the
// Queries and Explorer actions.
type UnifiedSidebar struct {
	View    objc.ID
	Outline *appkit.Outline
	Filter  objc.ID // the filter field
	star    objc.ID // starred-only toggle
	help    *searchHelp
	// note is the line under the filter naming what the sidebar ignores;
	// noteGap and filterGap hang the outline from it or from the filter.
	note               objc.ID
	noteGap, filterGap objc.ID
	// text is the filter as typed.
	text string
	// queryLabels are the saved queries' header labels for l:, read off
	// the main thread for the library scan labelsRead (0: none yet);
	// labelsCut records that the read stopped at its byte budget.
	queryLabels  map[string]map[string]string
	labelsRead   int
	labelsLoad   int
	labelsCut    bool
	labelsCancel func()

	s     *Shell
	query search.Query // the parsed filter, resolved once; empty shows everything
	// builtAt is the instant the last rebuild resolved windows at (tests).
	builtAt time.Time
	// ids maps a row key to its outline item, assigned once so expansion
	// and selection survive a filter change.
	ids  map[string]uint64
	next uint64
	// nodes and roots describe the rows shown now.
	nodes map[uint64]sidebarNode
	roots []uint64
	// section is the section ShowSection last opened.
	section int
	// open holds the containers the user expanded outside a filter; a
	// filter opens what it needs without changing this.
	open map[uint64]bool
	// rebuilding is set while show reloads and expands the outline, whose
	// notifications are not the user's. quiet is set until the selection
	// show restores has been delivered, which is not a click either.
	rebuilding, quiet bool
	// pending is set while a coalesced refresh waits for the next turn of the
	// main loop.
	pending bool
	// openPath is the open query (or draft) selectOpen last saw.
	openPath string
	unbind   func()
}

// sidebarNode is one row shown in the outline.
type sidebarNode struct {
	key    string
	title  string
	detail string
	kind   app.ItemKind
	header bool
	kids   []uint64
}

func newUnifiedSidebar(s *Shell) *UnifiedSidebar {
	u := &UnifiedSidebar{
		s: s, ids: map[string]uint64{}, nodes: map[uint64]sidebarNode{}, open: map[uint64]bool{},
	}

	// The three sections start open; folding one lasts for the session.
	for _, name := range []string{"queries", "current", "explorer"} {
		u.open[u.idOf(sectionPrefix+name)] = true
	}

	u.Outline = appkit.NewOutline(unifiedSource{u}, appkit.OutlineOptions{
		OnSelect:            u.onSelect,
		OnExpand:            u.onExpand,
		OnCollapse:          u.onCollapse,
		OnDoubleClick:       u.onDoubleClick,
		OnReclick:           u.onReclick,
		OnBlur:              func() { u.selectOpen() },
		PersistentSelection: true,
		SourceList:          true,
		Menu:                u.menu,
		OnKey:               u.onKey,
		Copy:                u.copyText,
		DragText:            u.copyText,
		DragItem:            u.canDragItem,
		SpringLoad:          u.canSpringLoad,
		ValidateDrop:        u.validateDrop,
		AcceptDrop:          u.acceptDrop,
		OnCommandClick:      u.commandClick,
	})

	u.Filter = appkit.NewSearchField("Search", u.SetFilter)
	u.unbind = appkit.SearchNavigation(u.Filter, u.onSearchKey)

	star := objc.NewTarget(func(objc.ID) { u.toggleStar() })
	u.star = objc.Msg(objc.Cls("NSButton"), "buttonWithImage:target:action:",
		appkit.SymbolImage("star", "Starred only"), star, objc.Sel(objc.ActionSelector))
	objc.Own(u.star, star)
	objc.Msg(u.star, "setBordered:", false)
	objc.Msg(u.star, "setToolTip:", objc.String("Show only starred datasets"))
	u.showStar(u.s.Explorer.Model.StarredOnly())
	u.help = newSearchHelp(sidebar.Help(), u.s.opts.Deterministic)
	u.s.searchHelps = append(u.s.searchHelps, u.help)

	u.note = appkit.SecondaryLabel("")
	appkit.SetIdentifier(u.note, "sidebar-search-note")
	// The note truncates rather than widen the sidebar (SidebarFit).
	appkit.SetCompressionResistance(u.note, appkit.OrientHorizontal, 1)
	appkit.SetHidden(u.note, true)

	u.View = appkit.NewView()
	appkit.UseAutoLayout(u.note)
	objc.Msg(u.View, "addSubview:", u.note)
	appkit.UseAutoLayout(u.Filter)
	appkit.UseAutoLayout(u.star)
	appkit.UseAutoLayout(u.Outline.Scroll)
	objc.Msg(u.View, "addSubview:", u.Filter)
	objc.Msg(u.View, "addSubview:", u.help.Button)
	objc.Msg(u.View, "addSubview:", u.star)
	objc.Msg(u.View, "addSubview:", u.Outline.Scroll)

	safeTop := objc.Msg(objc.Msg(u.View, "safeAreaLayoutGuide"), "topAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(u.Filter, "topAnchor"), safeTop, sidebarInset),
		appkit.Equal(appkit.Anchor(u.Filter, "leadingAnchor"), appkit.Anchor(u.View, "leadingAnchor"), sidebarInset),
		appkit.Equal(appkit.Anchor(u.star, "trailingAnchor"), appkit.Anchor(u.View, "trailingAnchor"), -sidebarInset),
		appkit.Equal(appkit.Anchor(u.star, "centerYAnchor"), appkit.Anchor(u.Filter, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(u.help.Button, "centerYAnchor"), appkit.Anchor(u.Filter, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(u.help.Button, "trailingAnchor"), appkit.Anchor(u.star, "leadingAnchor"), -sidebarInset/2),
		appkit.Equal(appkit.Anchor(u.Filter, "trailingAnchor"), appkit.Anchor(u.help.Button, "leadingAnchor"), -sidebarInset/2),
		appkit.Equal(appkit.Anchor(u.note, "topAnchor"), appkit.Anchor(u.Filter, "bottomAnchor"), sidebarInset/2),
		appkit.Equal(appkit.Anchor(u.note, "leadingAnchor"), appkit.Anchor(u.View, "leadingAnchor"), sidebarInset),
		appkit.LessOrEqual(appkit.Anchor(u.note, "trailingAnchor"), appkit.Anchor(u.View, "trailingAnchor"), -sidebarInset),
		appkit.Equal(appkit.Anchor(u.Outline.Scroll, "leadingAnchor"), appkit.Anchor(u.View, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(u.Outline.Scroll, "trailingAnchor"), appkit.Anchor(u.View, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(u.Outline.Scroll, "bottomAnchor"), appkit.Anchor(u.View, "bottomAnchor"), 0),
	)

	// Owned by the view: setNote toggles them, and an inactive constraint
	// has no other owner. They go with the view.
	u.filterGap = objc.Own(u.View, objc.Retain(appkit.Equal(appkit.Anchor(u.Outline.Scroll, "topAnchor"), appkit.Anchor(u.Filter, "bottomAnchor"), sidebarInset/2)))
	u.noteGap = objc.Own(u.View, objc.Retain(appkit.Equal(appkit.Anchor(u.Outline.Scroll, "topAnchor"), appkit.Anchor(u.note, "bottomAnchor"), sidebarInset/2)))
	appkit.Activate(u.filterGap)

	return u
}

// setNote shows text under the filter, or hides the line when it is "".
func (u *UnifiedSidebar) setNote(text string) {
	appkit.SetString(u.note, text)
	appkit.SetToolTip(u.note, text)
	appkit.SetHidden(u.note, text == "")
	on, off := u.noteGap, u.filterGap
	if text == "" {
		on, off = off, on
	}

	objc.Msg(off, "setActive:", false)
	objc.Msg(on, "setActive:", true)
}

// SearchNote returns the note under the filter and whether it shows.
func (u *UnifiedSidebar) SearchNote() (text string, shown bool) {
	return appkit.StringValue(u.note), !objc.Send[bool](u.note, "isHidden")
}

// noteText is the filter's note: what the sidebar ignores, and that some
// saved queries' labels were not read.
func (u *UnifiedSidebar) noteText() string {
	note := sidebar.Note(u.text)
	if u.labelsCut && u.wantsLabels() {
		cut := "some saved queries' labels were not read"
		if note == "" {
			return strings.ToUpper(cut[:1]) + cut[1:]
		}

		note += " · " + cut
	}

	return note
}

// wantsLabels reports whether the filter matches labels.
func (u *UnifiedSidebar) wantsLabels() bool {
	for _, t := range u.query.Terms() {
		if t.Field == "l" {
			return true
		}
	}

	return false
}

// loadQueryLabels reads the saved queries' header labels off the main thread
// when the filter matches labels and the library scan shown has none yet,
// then shows the rows again.
func (u *UnifiedSidebar) loadQueryLabels() {
	w := u.s.Workbooks
	if w == nil || !u.wantsLabels() || u.labelsRead == w.libraryReads || u.labelsLoad == w.libraryReads {
		return
	}

	if u.labelsCancel != nil {
		u.labelsCancel()
	}

	gen, tree := w.libraryReads, w.tree
	ctx, cancel := context.WithCancel(context.Background())
	u.labelsLoad, u.labelsCancel = gen, cancel

	go func() {
		labels, cut := app.QueryLabels(ctx, tree)
		if ctx.Err() != nil {
			return
		}

		u.s.main(func() {
			if u.labelsLoad != gen {
				return
			}

			u.queryLabels, u.labelsRead, u.labelsCut, u.labelsCancel = labels, gen, cut, nil
			u.setNote(u.noteText())
			u.show()
		})
	}()
}

// QueryLabelsRead reports whether the saved queries' labels shown match the
// library scan shown (tests).
func (u *UnifiedSidebar) QueryLabelsRead() bool {
	return u.s.Workbooks != nil && u.labelsRead == u.s.Workbooks.libraryReads
}

// Close removes the filter field's key handling. The view is left alone.
func (u *UnifiedSidebar) Close() {
	if u.unbind != nil {
		u.unbind()
	}

	if u.labelsCancel != nil {
		u.labelsCancel()
	}
}

// Refresh rebuilds the rows from the Queries tree and the explorer's tree.
// The owner calls it when either changes.
func (u *UnifiedSidebar) Refresh() { u.show() }

// SetFilter shows the rows text matches under the search grammar. An empty
// text shows the tree as it was before filtering.
func (u *UnifiedSidebar) SetFilter(text string) {
	u.text = text
	u.query = sidebar.Parse(text, time.Now())
	u.setNote(u.noteText())
	// The Explorer's own filter drives catalog search, so it sees the same
	// text. The sidebar then resolves the windows at the Explorer's
	// instant, so the tree, the sidebar and the catalog hits test one
	// window until the filter changes.
	if u.s.Explorer != nil {
		u.s.Explorer.SetFilter(text)
		u.query = u.query.At(u.s.Explorer.Model.FilterAt())
	}
	u.show()
}

// ShowSection opens section i (SidebarExplorer or SidebarWorkbooks), so its
// rows are shown under the sidebar's tree.
func (u *UnifiedSidebar) ShowSection(i int) {
	key := sectionPrefix + "explorer"
	if i == SidebarWorkbooks {
		key = sectionPrefix + "queries"
	}

	u.section = i
	u.open[u.idOf(key)] = true
	u.show()
}

// SidebarSection is the section the sidebar last showed, SidebarExplorer or
// SidebarWorkbooks (smoke checks).
func (s *Shell) SidebarSection() int { return s.unified.section }

// SidebarHead is the filter field that heads the unified sidebar (smoke checks).
func (s *Shell) SidebarHead() objc.ID { return s.unified.Filter }

// refreshUnified rebuilds the unified sidebar after either tree changed. It is
// a no-op before the sidebar exists.
func (s *Shell) refreshUnified() {
	u := s.unified
	if u == nil || u.pending {
		return
	}

	// A catalog load or search changes the explorer in bursts; one rebuild per
	// turn of the main loop serves all of them.
	u.pending = true
	s.main(func() {
		u.pending = false
		u.Refresh()
	})
}

// onSearchKey clears the filter on Escape.
func (u *UnifiedSidebar) onSearchKey(cmd string) bool {
	if cmd != "close" || u.query.Empty() {
		return false
	}

	objc.Msg(u.Filter, "setStringValue:", objc.String(""))
	u.SetFilter("")

	return true
}

func (u *UnifiedSidebar) filtering() bool { return !u.query.Empty() }

// sections is the sidebar's tree: the saved queries, then the catalog.
func (u *UnifiedSidebar) sections() []sidebar.Item[app.ItemKind] {
	var queries, current, explorer []sidebar.Item[app.ItemKind]

	if u.s.Workbooks != nil {
		var labels func(string) map[string]string
		if u.labelsRead == u.s.Workbooks.libraryReads {
			labels = func(path string) map[string]string { return u.queryLabels[path] }
		}

		queries = app.QueryItems(u.s.Workbooks.tree, labels)
		if d, ok := u.s.Workspace.Draft(); ok {
			queries = app.WithDraft(queries, d.Workbook, d.Name, d.Path)
		}

		current = app.CurrentQueryItems(u.s.Workbooks.tables.groups)
	}

	if u.s.Explorer != nil {
		// The model's Children hide what starred-only hides.
		m := u.s.Explorer.Model
		explorer = app.ExplorerItems(m.Tree(), m.Children, m.Info, app.RootID)
	}

	return []sidebar.Item[app.ItemKind]{
		{Key: sectionPrefix + "queries", Title: "Folders", Unmatched: true, Children: queries},
		{Key: sectionPrefix + "current", Title: "Current Query", Unmatched: true, Children: current},
		{Key: sectionPrefix + "explorer", Title: "Explorer", Unmatched: true, Children: explorer},
	}
}

// show rebuilds the rows through the filter, reloads the outline and
// restores its expansion and selection.
func (u *UnifiedSidebar) show() {
	u.pending = false
	u.loadQueryLabels()
	// Windows resolve when the filter was set (SetFilter), not at each
	// rebuild; builtAt records the instant this build used.
	q := u.query
	u.builtAt = q.Instant()
	rows := sidebar.Build(u.sections(), q)
	roots, kids := sidebar.Outline(rows)

	ids := make([]uint64, len(rows))
	for i, r := range rows {
		ids[i] = u.idOf(r.Key)
	}

	nodes := make(map[uint64]sidebarNode, len(rows))
	for i, r := range rows {
		if open, ok := u.tableOpen(r.Key); ok {
			u.open[ids[i]] = open
		}

		if rel, ok := strings.CutPrefix(r.Key, "dir:"); ok {
			u.open[ids[i]] = r.Kind.Query == app.QueryDraftFolder || slices.Contains(u.s.Workbooks.expanded, rel)
		}

		nodes[ids[i]] = sidebarNode{
			key: r.Key, title: r.Title, detail: r.Detail, kind: r.Kind,
			header: strings.HasPrefix(r.Key, sectionPrefix),
			kids:   pick(ids, kids[i]),
		}
	}

	u.nodes, u.roots = nodes, pick(ids, roots)

	if len(u.ids) > 2*len(rows)+sidebarIDSlack {
		u.pruneIDs(rows)
	}

	selected := u.Outline.Selected()
	clip := objc.Msg(u.Outline.Scroll, "contentView")
	view := objc.Send[appkit.Rect](clip, "bounds")

	u.quiet, u.rebuilding = true, true
	u.Outline.Reload(0)

	// Rows come parent first, so each container opens before its children.
	for i := range rows {
		if len(kids[i]) > 0 && (u.filtering() || u.open[ids[i]]) {
			u.Outline.Expand(ids[i], false)
		}
	}

	if _, ok := nodes[selected]; ok {
		u.Outline.Select(selected)
	}

	u.rebuilding = false

	// A rebuild (a load, an edit report) keeps where the user scrolled; only
	// a switch to another open query scrolls to its row.
	if !u.selectOpen() {
		objc.Msg(clip, "scrollToPoint:", objc.Send[appkit.Rect](clip, "constrainBoundsRect:", view).Origin)
		objc.Msg(u.Outline.Scroll, "reflectScrolledClipView:", clip)
	}

	u.s.main(func() { u.quiet = false })
}

// idOf returns the outline item of a row key, assigning one the first time.
// Item 0 is the invisible root, so the first item is 1.
func (u *UnifiedSidebar) idOf(key string) uint64 {
	if id, ok := u.ids[key]; ok {
		return id
	}

	u.next++
	u.ids[key] = u.next

	return u.next
}

// pick maps row indices to their outline items.
func pick(ids []uint64, idx []int) []uint64 {
	out := make([]uint64, len(idx))
	for j, i := range idx {
		out[j] = ids[i]
	}

	return out
}

// onExpand records the user's expansion and loads an explorer container the
// way the Explorer pane does: deferred, since loading reloads the outline.
func (u *UnifiedSidebar) onExpand(id uint64) {
	if u.rebuilding {
		return
	}

	n := u.nodes[id]
	if !u.filtering() {
		u.open[id] = true
	}
	u.recordRow(id, true)

	if n.header {
		u.s.syncDocTablesVisible()
	}

	if node, ok := explorerNode(n); ok {
		u.s.main(func() { u.s.Explorer.Model.Expand(node) })
	}

	// Unfolding a folder shows the open query again: select it, as the
	// Queries pane did.
	if n.header && n.key == sectionPrefix+"queries" && u.s.Workbooks != nil && !u.s.Workbooks.read {
		u.s.main(u.s.Workbooks.Reload)
	} else if n.kind.Source == app.SourceQueries {
		u.s.main(func() { u.selectOpen() })
	}
}

func (u *UnifiedSidebar) onCollapse(id uint64) {
	if u.rebuilding || u.filtering() {
		return
	}

	delete(u.open, id)
	u.recordRow(id, false)

	if u.nodes[id].header {
		u.s.syncDocTablesVisible()
	}
}

// recordRow saves a row the user opened or folded in the pane that owns it. A
// filter's expansion is not saved.
func (u *UnifiedSidebar) recordRow(id uint64, open bool) {
	if u.filtering() {
		return
	}

	n := u.nodes[id]
	if node, ok := explorerNode(n); ok {
		u.s.Explorer.recordExpansion(node, open)
	}

	if wid, ok := u.queriesID(n); ok {
		u.s.Workbooks.setExpanded(wid, open)
	}

	if tid, ok := u.tableID(n); ok {
		u.s.Workbooks.setTableFolded(tid, !open)
	}
}

// noteOpen opens an explorer node that its listing restored as expanded.
func (u *UnifiedSidebar) noteOpen(node uint64) {
	u.open[u.idOf("node:"+strconv.FormatUint(node, 10))] = true
}

// collapseExplorer folds the explorer rows, as the Explorer's Collapse All does.
func (u *UnifiedSidebar) collapseExplorer() {
	u.s.Explorer.CollapseAll()

	for key, id := range u.ids {
		if strings.HasPrefix(key, "node:") {
			delete(u.open, id)
		}
	}

	u.show()
}

// onSelect opens a saved query, or shows an explorer object as the Explorer
// pane does. Clicking a project or dataset also expands it here.
func (u *UnifiedSidebar) onSelect(id uint64) {
	n, ok := u.nodes[id]
	if !ok || n.header || u.quiet {
		return
	}

	if node, ok := explorerNode(n); ok {
		u.s.Explorer.onSelect(node)

		if expandsInPlace(n) && !u.Outline.IsExpanded(id) {
			u.Outline.Expand(id, false)
		}

		return
	}

	if tid, ok := u.tableID(n); ok {
		u.s.Workbooks.tableSelect(tid)

		if expandsInPlace(n) && !u.Outline.IsExpanded(id) {
			u.Outline.Expand(id, false)
		}

		return
	}

	if path, ok := savedQueryPath(n); ok && path != u.s.Workspace.Tab().File {
		u.s.OpenLibraryQuery(path)
	}
}

// onDoubleClick hands an explorer row to the Explorer pane and toggles a
// folder or container here.
func (u *UnifiedSidebar) onDoubleClick(id uint64) {
	n, ok := u.nodes[id]
	if !ok || n.header {
		return
	}

	if node, ok := explorerNode(n); ok {
		u.s.Explorer.onDoubleClick(node)
	}

	if !expandsInPlace(n) {
		return
	}

	if u.Outline.IsExpanded(id) {
		u.Outline.Collapse(id, false)
	} else {
		u.Outline.Expand(id, false)
	}
}

// openVimRow activates a row from Vim navigation: saved queries open in the
// editor and focus it; catalog leaf objects open and focus the Inspector;
// containers toggle expansion.
func (u *UnifiedSidebar) openVimRow(id uint64) {
	n, ok := u.nodes[id]
	if !ok || n.header {
		return
	}

	if path, ok := savedQueryPath(n); ok {
		if path != u.s.Workspace.Tab().File {
			u.s.OpenLibraryQuery(path)
		}

		u.s.Editor.Focus()

		return
	}

	if !expandsInPlace(n) {
		if info, ok := u.objectInfo(n); ok && app.CanOpenInspectorWindow(info, false) {
			u.s.Inspect(info)
			if ip, ok := inspectorVimPane(u.s.Window, u.s.Inspector); ok && ip.focus != nil {
				ip.focus()
			}

			return
		}
	}

	u.onDoubleClick(id)
}

func (u *UnifiedSidebar) activePaneContext() vimnav.PaneContext {
	if u == nil {
		return vimnav.CtxSidebarQueries
	}

	sel := u.Outline.Selected()
	if n, ok := u.nodes[sel]; ok {
		if n.header {
			if n.key == sectionPrefix+"queries" {
				return vimnav.CtxSidebarQueries
			}

			return vimnav.CtxSidebarExplorer
		}

		if n.kind.Source == app.SourceQueries {
			return vimnav.CtxSidebarQueries
		}

		return vimnav.CtxSidebarExplorer
	}

	return vimnav.CtxSidebarQueries
}

func (u *UnifiedSidebar) objectInfo(n sidebarNode) (app.ObjectInfo, bool) {
	if node, ok := explorerNode(n); ok {
		return u.s.Explorer.Model.Info(node)
	}

	if tid, ok := u.tableID(n); ok {
		if tn, ok := u.s.Workbooks.tables.byID[tid]; ok && tn.Temp == nil {
			return tn.Object, tn.Object.Name != ""
		}
	}

	return app.ObjectInfo{}, false
}

func (u *UnifiedSidebar) vimCopy(id uint64, kind vimnav.CopyKind) bool {
	n, ok := u.nodes[id]
	if !ok || n.header {
		return false
	}

	if n.kind.Source == app.SourceQueries {
		lib := u.s.Workspace.Library()
		if lib == nil {
			return false
		}

		if path, ok := savedQueryPath(n); ok {
			appkit.CopyToPasteboard(filepath.Join(lib.Root, path))

			return true
		}

		if n.kind.Query == app.QueryFolder {
			if rel, ok := strings.CutPrefix(n.key, "dir:"); ok && rel != "" {
				appkit.CopyToPasteboard(filepath.Join(lib.Root, rel))

				return true
			}
		}

		return false
	}

	if kind == vimnav.CopySecondary {
		if info, ok := u.objectInfo(n); ok && info.FullID() != "" {
			appkit.CopyToPasteboard(info.FullID())

			return true
		}
	}

	if txt := u.copyText(id); txt != "" {
		appkit.CopyToPasteboard(txt)

		return true
	}

	return false
}

func (u *UnifiedSidebar) vimQuery(id uint64, newQuery bool) bool {
	n, ok := u.nodes[id]
	if !ok || n.header {
		return false
	}

	info, ok := u.objectInfo(n)
	if !ok || !info.HasTableSchema() {
		return false
	}

	if newQuery {
		u.s.QueryInNewQuery(info)
	} else {
		u.s.Editor.AppendText(selectStar(info))
		u.s.Editor.Focus()
	}

	return true
}

func (u *UnifiedSidebar) vimPreview(id uint64) bool {
	n, ok := u.nodes[id]
	if !ok || n.header {
		return false
	}

	info, ok := u.objectInfo(n)
	if !ok || !info.HasTableSchema() {
		return false
	}

	u.s.Preview(info)

	return true
}

func (u *UnifiedSidebar) vimRefresh(id uint64) bool {
	n, ok := u.nodes[id]
	if !ok {
		return false
	}

	if n.header && n.key == sectionPrefix+"queries" || n.kind.Source == app.SourceQueries {
		u.s.Workbooks.Reload()

		return true
	}

	if node, ok := explorerNode(n); ok {
		u.s.Explorer.Refresh(node)

		return true
	}

	if info, ok := u.objectInfo(n); ok && app.CanOpenInspectorWindow(info, false) {
		u.s.forgetMetadata(info.FullID())
		u.s.Inspect(info)

		return true
	}

	return false
}

func (u *UnifiedSidebar) vimOpenWindow(id uint64) bool {
	n, ok := u.nodes[id]
	if !ok || n.header {
		return false
	}

	info, ok := u.objectInfo(n)
	if !ok || !app.CanOpenInspectorWindow(info, false) {
		return false
	}

	return u.s.OpenObjectInspectorWindow(info) != nil
}

// vimTreeAction runs file-tree Vim commands (%, A, r, dd) on the Queries
// section of the sidebar, dispatching modal prompts after the key event.
func (u *UnifiedSidebar) vimTreeAction(id uint64, kind vimnav.ActionKind) bool {
	if u == nil || u.s == nil || u.s.Workspace.Library() == nil {
		return false
	}

	if id == 0 {
		return u.vimCreateIn("", kind)
	}

	n, ok := u.nodes[id]
	if !ok {
		return false
	}

	if n.header {
		return n.key == sectionPrefix+"queries" && u.vimCreateIn("", kind)
	}

	if n.kind.Source != app.SourceQueries {
		return false
	}

	switch n.kind.Query {
	case app.QueryDraft:
		return u.vimDraftAction(n, kind)
	case app.QueryDraftFolder:
		return u.vimCreateIn("", kind)
	case app.QueryNote:
		return false
	case app.QueryFolder, app.QuerySaved:
	}

	wid, ok := u.queriesID(n)
	if !ok {
		return false
	}

	wn, ok := u.s.Workbooks.nodes[wid]
	if !ok {
		return false
	}

	switch kind {
	case vimnav.ActionNewQuery, vimnav.ActionNewFolder:
		wb, ok := workbookOfNode(wn)
		if !ok {
			return false
		}

		return u.vimCreateIn(wb, kind)
	case vimnav.ActionRename:
		return u.vimRenameNode(wn)
	case vimnav.ActionDelete:
		return u.vimDeleteNode(wn)
	default:
		return false
	}
}

func (u *UnifiedSidebar) vimCreateIn(wb string, kind vimnav.ActionKind) bool {
	switch kind {
	case vimnav.ActionNewQuery:
		u.s.main(func() { u.s.PromptNewQueryIn(wb) })
	case vimnav.ActionNewFolder:
		u.s.main(func() { u.s.PromptNewFolder(wb) })
	default:
		return false
	}

	return true
}

func (u *UnifiedSidebar) vimDraftAction(n sidebarNode, kind vimnav.ActionKind) bool {
	d, ok := u.s.Workspace.Draft()
	wb := ""
	title := n.title
	if ok {
		wb = d.Workbook
		if d.Name != "" {
			title = d.Name
		}
	}

	switch kind {
	case vimnav.ActionNewQuery, vimnav.ActionNewFolder:
		return u.vimCreateIn(wb, kind)
	case vimnav.ActionRename:
		u.s.main(u.s.renameDraft)
	case vimnav.ActionDelete:
		u.s.main(func() { u.s.ConfirmDiscardDraft(title) })
	default:
		return false
	}

	return true
}

func (u *UnifiedSidebar) vimRenameNode(wn wbNode) bool {
	switch {
	case wn.workbook != nil:
		w := *wn.workbook
		u.s.main(func() { u.s.RenameWorkbook(w) })
	case wn.query != nil:
		q := *wn.query
		u.s.main(func() { u.s.RenameQuery(q) })
	default:
		return false
	}

	return true
}

func (u *UnifiedSidebar) vimDeleteNode(wn wbNode) bool {
	switch {
	case wn.workbook != nil:
		top := wn.topWorkbook
		if top.Path == "" {
			top = *wn.workbook
		}

		u.s.main(func() { u.s.TrashWorkbook(top) })
	case wn.query != nil:
		q := *wn.query
		u.s.main(func() { u.s.ConfirmTrashQuery(q) })
	default:
		return false
	}

	return true
}

func (u *UnifiedSidebar) addVimTargets(c *targetCollector, viewport bool) {
	if u == nil {
		return
	}

	if viewport {
		c.addOutlineTargets(u.Outline)

		return
	}

	c.addResponder(u.Filter)
	c.addButton(u.star)
}

// explorerNode is the explorer handle behind an explorer row.
func explorerNode(n sidebarNode) (uint64, bool) {
	if n.header || n.kind.Source != app.SourceExplorer {
		return 0, false
	}

	id, err := strconv.ParseUint(strings.TrimPrefix(n.key, "node:"), 10, 64)

	return id, err == nil
}

// savedQueryPath is the file of a saved-query row.
func savedQueryPath(n sidebarNode) (string, bool) {
	if n.header || n.kind.Source != app.SourceQueries || n.kind.Query != app.QuerySaved {
		return "", false
	}

	return strings.TrimPrefix(n.key, "query:"), true
}

// expandsInPlace reports a row a double-click or click opens: a query folder
// or an explorer project, dataset or shard group.
func expandsInPlace(n sidebarNode) bool {
	if n.kind.Source == app.SourceQueries {
		return n.kind.Query == app.QueryFolder || n.kind.Query == app.QueryDraftFolder
	}

	switch n.kind.Node {
	case app.KindProject, app.KindDataset, app.KindShardGroup:
		return true
	case app.KindSection:
		return n.kind.Source == app.SourceCurrentQuery
	default:
		return false
	}
}

// unifiedSource feeds the outline from the rows show built.
type unifiedSource struct{ u *UnifiedSidebar }

func (s unifiedSource) Children(parent uint64) []uint64 {
	if parent == 0 {
		return s.u.roots
	}

	return s.u.nodes[parent].kids
}

func (s unifiedSource) Expandable(id uint64) bool {
	n, ok := s.u.nodes[id]
	if !ok {
		return false
	}

	if len(n.kids) > 0 {
		return true
	}

	if n.header && n.key == sectionPrefix+"queries" && s.u.s.Workbooks != nil && !s.u.s.Workbooks.read && s.u.s.Workspace.Library() != nil {
		return true
	}

	node, ok := explorerNode(n)

	return ok && s.u.s.Explorer.Model.Expandable(node)
}

func (s unifiedSource) Cell(id uint64) appkit.OutlineCell {
	n, ok := s.u.nodes[id]

	switch {
	case !ok:
		return appkit.OutlineCell{}
	case n.header:
		return appkit.OutlineCell{Title: n.title, Group: true}
	case n.kind.Source == app.SourceQueries && n.kind.Query == app.QueryFolder:
		return appkit.OutlineCell{Title: n.title, Symbol: "folder", ToolTip: n.detail}
	case n.kind.Source == app.SourceQueries && n.kind.Query == app.QueryDraftFolder:
		return appkit.OutlineCell{Title: n.title, Symbol: "folder", ToolTip: n.detail, Italic: true}
	case n.kind.Source == app.SourceQueries && n.kind.Query == app.QueryDraft:
		return appkit.OutlineCell{Title: n.title, Symbol: "doc.text", ToolTip: n.detail, Italic: true}
	case n.kind.Source == app.SourceQueries && n.kind.Query == app.QueryNote:
		return appkit.OutlineCell{Title: n.title, ToolTip: n.detail, Secondary: true}
	case n.kind.Source == app.SourceQueries:
		return s.u.queryCell(n)
	case n.kind.Source == app.SourceCurrentQuery && n.kind.Node == app.KindSection:
		return appkit.OutlineCell{Title: n.title, ToolTip: n.detail}
	}

	symbol := kindSymbol(n.kind.Node)
	if node, ok := explorerNode(n); ok && s.u.s.Explorer.Model.IsStarred(node) {
		symbol = "star.fill"
	} else if n.kind.Source == app.SourceCurrentQuery && n.kind.Node == app.KindDataset {
		if tid, ok := s.u.tableID(n); ok {
			if tn, ok := s.u.s.Workbooks.tables.byID[tid]; ok && s.u.s.isStarred(tn.Object) {
				symbol = "star.fill"
			}
		}
	}

	return appkit.OutlineCell{
		Title:     n.title,
		Symbol:    symbol,
		ToolTip:   n.detail,
		Secondary: n.kind.Node == app.KindPlaceholder,
	}
}

// queriesID is the Queries pane's outline item of a folder or saved-query row.
func (u *UnifiedSidebar) queriesID(n sidebarNode) (uint64, bool) {
	if n.header || n.kind.Source != app.SourceQueries || n.kind.Query == app.QueryNote {
		return 0, false
	}

	var path string
	switch {
	case strings.HasPrefix(n.key, "query:"):
		path = strings.TrimPrefix(n.key, "query:")
	case strings.HasPrefix(n.key, "dir:"):
		path = filepath.Join(u.s.Workbooks.tree.Root, strings.TrimPrefix(n.key, "dir:"))
	default:
		return 0, false
	}

	return u.s.Workbooks.ID(path)
}

// menu is the context menu of a row, the menu of the pane that owns it.
func (u *UnifiedSidebar) menu(id uint64) []appkit.MenuItem {
	n, ok := u.nodes[id]
	if !ok || n.header {
		return nil
	}

	if node, ok := explorerNode(n); ok {
		items := u.s.Explorer.menu(node)
		for i := range items {
			if items[i].Title == "Collapse All" {
				items[i].Run = u.collapseExplorer
			}
		}

		return items
	}

	if wid, ok := u.queriesID(n); ok {
		return u.s.Workbooks.menu(wid)
	}

	if tid, ok := u.tableID(n); ok {
		items, _ := u.s.Workbooks.tableMenu(tid)

		return items
	}

	return nil
}

// onKey hands a key press on a Queries row to the Queries pane, which renames,
// trashes and discards there.
func (u *UnifiedSidebar) onKey(id uint64, key appkit.Key) bool {
	n, ok := u.nodes[id]
	if !ok {
		return false
	}

	wid, ok := u.queriesID(n)
	if !ok {
		return false
	}

	return u.s.Workbooks.onKey(wid, key)
}

// copyText is the text a row copies or drags: an explorer object's reference.
func (u *UnifiedSidebar) copyText(id uint64) string {
	n, ok := u.nodes[id]
	if !ok {
		return ""
	}

	if node, ok := explorerNode(n); ok {
		return u.s.Explorer.copyText(node)
	}

	if tid, ok := u.tableID(n); ok {
		return u.s.Workbooks.copyText(tid)
	}

	return ""
}

// commandClick queries an explorer object in a new query, as the Explorer does.
func (u *UnifiedSidebar) commandClick(id uint64) bool {
	n, ok := u.nodes[id]
	if !ok {
		return false
	}

	if tid, isTable := u.tableID(n); isTable {
		return u.s.Workbooks.tableCommandClick(tid)
	}

	node, ok := explorerNode(n)
	if !ok {
		return false
	}

	info, ok := u.s.Explorer.Model.Info(node)

	return ok && u.s.commandClickQuery(info)
}

// unifiedOpen opens an explorer node in the unified sidebar; a no-op before the
// sidebar exists.
func (s *Shell) unifiedOpen(node uint64) {
	if s.unified != nil {
		s.unified.noteOpen(node)
	}
}

// toggleStar turns starred-only on or off in the explorer and opens the starred
// projects in the sidebar, as the Explorer's own button does.
func (u *UnifiedSidebar) toggleStar() {
	on := !u.s.Explorer.Model.StarredOnly()
	u.s.Explorer.SetStarredOnly(on)
	u.showStar(on)

	if on {
		for _, id := range u.s.Explorer.Model.StarredProjects() {
			u.noteOpen(id)
		}
	}

	u.show()
}

// showStar draws the starred-only button in its on or off state.
func (u *UnifiedSidebar) showStar(on bool) {
	symbol, tint := "star", objc.Nil
	if on {
		symbol, tint = "star.fill", appkit.SystemColor("systemYellowColor")
	}

	objc.Msg(u.star, "setContentTintColor:", tint)
	objc.Msg(u.star, "setImage:", appkit.SymbolImage(symbol, "Starred only"))
}

// queriesItem is the Queries pane's item for a unified row. The Queries section
// header is the Queries root (0); the Explorer's rows have none.
func (u *UnifiedSidebar) queriesItem(id uint64) (uint64, bool) {
	n, ok := u.nodes[id]
	if !ok {
		return 0, false
	}

	if n.header {
		return 0, n.key == sectionPrefix+"queries"
	}

	return u.queriesID(n)
}

// rowOfQueries is the unified row for a Queries item, the inverse of queriesItem.
func (u *UnifiedSidebar) rowOfQueries(wid uint64) (uint64, bool) {
	if wid == 0 {
		return u.idOf(sectionPrefix + "queries"), true
	}

	for id := range u.nodes {
		if w, ok := u.queriesItem(id); ok && w == wid {
			return id, true
		}
	}

	return 0, false
}

// canDragItem lets a Queries row be dragged. Drops need the Queries tree's own
// child order, so nothing moves while a filter shows a part of it.
func (u *UnifiedSidebar) canDragItem(id uint64) bool {
	wid, ok := u.queriesItem(id)
	if !ok || wid == 0 || u.filtering() {
		return false
	}

	return u.s.Workbooks.canDragItem(wid)
}

func (u *UnifiedSidebar) canSpringLoad(dragged, target uint64) bool {
	wd, ok1 := u.queriesItem(dragged)
	wt, ok2 := u.queriesItem(target)

	return ok1 && ok2 && !u.filtering() && u.s.Workbooks.canSpringLoad(wd, wt)
}

func (u *UnifiedSidebar) validateDrop(dragged, target uint64, index int) (ok bool, parent uint64, childIndex int) {
	wd, ok1 := u.queriesItem(dragged)
	wt, ok2 := u.queriesItem(target)
	if !ok1 || !ok2 || u.filtering() {
		return false, 0, 0
	}

	valid, wparent, child := u.s.Workbooks.validateDrop(wd, wt, index)
	if !valid {
		return false, 0, 0
	}

	row, found := u.rowOfQueries(wparent)

	return found, row, child
}

func (u *UnifiedSidebar) acceptDrop(dragged, target uint64, index int) bool {
	wd, ok1 := u.queriesItem(dragged)
	wt, ok2 := u.queriesItem(target)
	if !ok1 || !ok2 || u.filtering() {
		return false
	}

	return u.s.Workbooks.acceptDrop(wd, wt, index)
}

// tableID is the Queries pane's item for a Current Query row: a group's fixed
// item, or the item of a project, dataset or table under it.
func (u *UnifiedSidebar) tableID(n sidebarNode) (uint64, bool) {
	if n.header || n.kind.Source != app.SourceCurrentQuery {
		return 0, false
	}

	if rest, ok := strings.CutPrefix(n.key, "tablegroup:"); ok {
		role, err := strconv.Atoi(rest)
		if err != nil || role < 0 || role >= len(tableGroupIDs) {
			return 0, false
		}

		return tableGroupIDs[role], true
	}

	id, ok := u.s.Workbooks.tables.keyIDs[strings.TrimPrefix(n.key, "table:")]

	return id, ok
}

// tableOpen reports whether a Current Query row is open, from the folds the
// Queries pane saves; ok is false for rows of other sections.
func (u *UnifiedSidebar) tableOpen(key string) (open, ok bool) {
	t := &u.s.Workbooks.tables

	if rest, found := strings.CutPrefix(key, "tablegroup:"); found {
		role, err := strconv.Atoi(rest)
		if err != nil || role < 0 || role >= len(t.groupsFolded) {
			return false, false
		}

		return !t.groupsFolded[role], true
	}

	if rest, found := strings.CutPrefix(key, "table:"); found {
		return !slices.Contains(t.folded, rest), true
	}

	return false, false
}

// sidebarIDSlack is how far the ID map may outgrow the rows shown before
// pruneIDs rebuilds it.
const sidebarIDSlack = 4096

// pruneIDs keeps the IDs of the rows shown and of open containers, so the map
// stays bounded by the tree, not by every row a session ever showed.
func (u *UnifiedSidebar) pruneIDs(rows []sidebar.Row[app.ItemKind]) {
	keep := make(map[string]uint64, len(rows))
	for _, r := range rows {
		keep[r.Key] = u.ids[r.Key]
	}

	kept := make(map[uint64]bool, len(keep))
	for key, id := range u.ids {
		if u.open[id] {
			keep[key] = id
		}
	}

	for _, id := range keep {
		kept[id] = true
	}

	for id := range u.open {
		if !kept[id] {
			delete(u.open, id)
		}
	}

	u.ids = keep
}

// sectionOpen reports whether section name ("queries", "current" or
// "explorer") is unfolded.
func (u *UnifiedSidebar) sectionOpen(name string) bool {
	return u.open[u.idOf(sectionPrefix+name)]
}

// SidebarStar is the starred-only button beside the Search field (smoke checks).
func (s *Shell) SidebarStar() objc.ID { return s.unified.star }

// SidebarHelp is the "?" button between the Search field and the star, and
// the help it shows (smoke checks).
func (s *Shell) SidebarHelp() (objc.ID, string) { return s.unified.help.Button, s.unified.help.Text() }

// keyContext is the "when" context of the selected row, named after the pane
// its rows came from: an Explorer row is explorerFocus, a Folders or Current
// Query row workbooksFocus. A section header has none.
func (u *UnifiedSidebar) keyContext() app.Context {
	n, ok := u.nodes[u.Outline.Selected()]
	if !ok || n.header {
		return 0
	}

	if n.kind.Source == app.SourceExplorer {
		return app.CtxExplorer
	}

	return app.CtxWorkbooks
}

// onReclick re-inspects an explorer row clicked while already selected, as the
// Explorer does.
func (u *UnifiedSidebar) onReclick(id uint64) {
	if node, ok := explorerNode(u.nodes[id]); ok {
		u.s.Explorer.onReclick(node)
	}
}

// reveal unfolds the containers above row id so the outline shows it, and
// reports whether the row exists.
func (u *UnifiedSidebar) reveal(id uint64) bool {
	if _, ok := u.nodes[id]; !ok {
		return false
	}

	parent := make(map[uint64]uint64, len(u.nodes))
	for pid, n := range u.nodes {
		for _, k := range n.kids {
			parent[k] = pid
		}
	}

	var chain []uint64
	for p, ok := parent[id]; ok; p, ok = parent[p] {
		chain = append(chain, p)
	}

	for _, p := range slices.Backward(chain) {
		u.Outline.Expand(p, false)
	}

	return true
}

// shownRow returns the row of the first key the sidebar shows, revealed. A
// pending refresh runs first so new queries and loads are there.
func (u *UnifiedSidebar) shownRow(keys ...string) (uint64, bool) {
	if u.pending {
		u.pending = false
		u.show()
	}

	for _, key := range keys {
		if id, ok := u.ids[key]; ok && u.reveal(id) {
			return id, true
		}
	}

	return 0, false
}

// SidebarOutline is the unified sidebar's outline (smoke checks).
func (s *Shell) SidebarOutline() *appkit.Outline { return s.unified.Outline }

// SidebarRowForPath is the revealed sidebar row of the saved query or folder
// at path (smoke checks).
func (s *Shell) SidebarRowForPath(path string) (uint64, bool) {
	keys := []string{"query:" + path, "query:" + store.CanonicalPath(path)}

	for _, root := range []string{s.Workbooks.tree.Root, store.CanonicalPath(s.Workbooks.tree.Root)} {
		for _, p := range []string{path, store.CanonicalPath(path)} {
			if rel, err := filepath.Rel(root, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				keys = append(keys, "dir:"+filepath.ToSlash(rel))
			}
		}
	}

	return s.unified.shownRow(keys...)
}

// SidebarRowForNode is the revealed sidebar row of explorer node (smoke
// checks).
func (s *Shell) SidebarRowForNode(node uint64) (uint64, bool) {
	return s.unified.shownRow("node:" + strconv.FormatUint(node, 10))
}

// selectOpen keeps the open query's row selected, as the Queries pane did.
// After the open query changes it selects the new row, unfolding its folders,
// unless the user is working in the sidebar (it has focus and a selection). A
// rebuild reselects it only over an empty or Folders selection, so an Explorer
// or Current Query row the user picked stays selected.
//
// Other panes call it from work deferred to a later turn of the main loop
// (the Queries pane's blur), which their own outline guards, not this one: the
// window that closed meanwhile may have freed this outline already.
func (u *UnifiedSidebar) selectOpen() bool {
	if !u.Outline.Alive() {
		return false
	}

	path := u.s.Workspace.Tab().File
	if d, ok := u.s.Workspace.Draft(); ok {
		path = d.Path
	}

	switched := path != u.openPath
	u.openPath = path

	sel := u.Outline.Selected()
	if sel != 0 && u.Outline.Focused() {
		return false
	}

	if !switched && sel != 0 && u.nodes[sel].kind.Source != app.SourceQueries {
		return false
	}

	id, ok := u.ids["query:"+path]
	if ok {
		_, ok = u.nodes[id]
	}

	if ok && sel == id {
		return false
	}

	revealed := ok && switched
	if revealed {
		u.reveal(id)
	}

	u.quiet = true
	if !ok || !u.Outline.Select(id) {
		u.Outline.Deselect()
	}

	u.s.main(func() { u.quiet = false })

	return revealed
}

// unifiedSelectOpen reselects the open query in the unified sidebar; a no-op
// before the sidebar exists.
func (s *Shell) unifiedSelectOpen() {
	if s.unified != nil {
		_ = s.unified.selectOpen()
	}
}

// SidebarSelectedPath is the file of the saved query or draft selected in the
// sidebar, "" for any other row (smoke checks).
func (s *Shell) SidebarSelectedPath() string {
	n, ok := s.unified.nodes[s.unified.Outline.Selected()]
	if !ok || n.kind.Source != app.SourceQueries {
		return ""
	}

	path, _ := strings.CutPrefix(n.key, "query:")
	if path == n.key {
		return ""
	}

	return path
}

// unifiedReveal selects explorer node in the unified sidebar, its parents
// unfolded, without running onSelect: the inspector already shows it. It is
// a no-op before the sidebar exists or when the row is not loaded yet.
func (s *Shell) unifiedReveal(node uint64) {
	u := s.unified
	if u == nil || node == 0 {
		return
	}

	id, ok := u.shownRow("node:" + strconv.FormatUint(node, 10))
	if !ok {
		return
	}

	u.quiet = true
	u.Outline.Select(id)
	s.main(func() { u.quiet = false })
}

// SidebarFonts returns the point size of the first section head's title
// and of the first other row's text, as the sidebar draws them (0 for
// one it does not show), for tests and smoke checks.
func (s *Shell) SidebarFonts() (head, row float64) {
	ov := s.unified.Outline.View

	for r := range objc.Send[int64](ov, "numberOfRows") {
		node, ok := s.unified.nodes[objc.Uint64(objc.Msg(ov, "itemAtRow:", r))]
		if !ok || (node.header && head > 0) || (!node.header && row > 0) {
			continue
		}

		cell := objc.Msg(ov, "viewAtColumn:row:makeIfNecessary:", int64(0), r, true)
		if node.header {
			head = objc.Send[float64](appkit.GroupHeadFont(cell), "pointSize")
		} else {
			row = objc.Send[float64](objc.Msg(objc.Msg(cell, "textField"), "font"), "pointSize")
		}

		if head > 0 && row > 0 {
			break
		}
	}

	return head, row
}

// SidebarRowHeight is the height of the sidebar's first row that is not a
// section header (smoke checks).
func (s *Shell) SidebarRowHeight() float64 {
	ov := s.unified.Outline.View
	n := objc.Send[int64](ov, "numberOfRows")

	for row := range n {
		item := objc.Msg(ov, "itemAtRow:", row)
		if node, ok := s.unified.nodes[objc.Uint64(item)]; ok && !node.header {
			return objc.Send[appkit.Rect](ov, "rectOfRow:", row).Size.Height
		}
	}

	return 0
}
