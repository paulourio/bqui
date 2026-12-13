//go:build darwin

package ui

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

const sidebarInset = 8.0

// ExplorerPane is the sidebar: a filter field over the lazy dataset tree.
type ExplorerPane struct {
	Model   *app.Explorer
	Outline *appkit.Outline
	View    objc.ID

	s      *Shell
	filter bool
	search objc.ID
	star   objc.ID // starred-only toggle button

	// searchText is the catalog search line this pane last posted, to
	// take back when the search ends.
	searchText string

	// restoring is set while restoreExpansion folds and reopens the tree,
	// whose expand and collapse events are not the user's.
	restoring bool
	// opened holds the containers expandLoaded opened to show filter
	// matches (at most the loaded containers), to fold again when the
	// filter clears.
	opened map[uint64]bool
	// preFilterSel is the selection when the filter came on, kept for a
	// clear that finds nothing selected.
	preFilterSel uint64
	// quiet is set from a restore until the selection callbacks it queued
	// have run: they report the restore's reselection, not a click.
	quiet bool

	// LastReload / MaxReload measure main-thread time spent reloading the
	// outline after a load (smoke checks keep this bounded).
	LastReload time.Duration
	MaxReload  time.Duration
}

func newExplorerPane(s *Shell, be app.Backend) *ExplorerPane {
	p := &ExplorerPane{s: s}
	p.Model = app.NewExplorer(be, p.s.main, p.changed)
	// Listings seed the catalog index bqls completes from. A fake session's
	// bqls has its own cache (App.lspOptions), so its listings stay there.
	p.Model.SetCatalogSeed(s.stores)

	// Catalog search stays live-only: a demo's explorer filter shows its
	// listings alone.
	if s.opts.Live {
		p.UseCatalogSearch(s.stores)
	}

	p.Outline = appkit.NewOutline(explorerSource{p}, appkit.OutlineOptions{
		OnSelect:            p.onSelect,
		OnReclick:           p.onReclick,
		PersistentSelection: true,
		// Expanding reloads the outline; never do that inside its own
		// delegate callback (AppKit warns about reentrancy), so defer it.
		OnExpand: func(id uint64) {
			p.recordExpansion(id, true)
			p.s.main(func() { p.Model.Expand(id) })
		},
		OnCollapse:    func(id uint64) { p.recordExpansion(id, false) },
		OnDoubleClick: p.onDoubleClick,
		Menu:          p.menu,
		Copy:          p.copyText,
		// A row drags what it copies: its SQL reference.
		DragText: p.copyText,
		OnCommandClick: func(id uint64) bool {
			info, ok := p.Model.Info(id)

			return ok && p.s.commandClickQuery(info)
		},
	})

	search := appkit.NewSearchField("Filter", p.SetFilter)
	p.search = search

	star := objc.NewTarget(func(objc.ID) { p.SetStarredOnly(!p.Model.StarredOnly()) })
	p.star = objc.Msg(objc.Cls("NSButton"), "buttonWithImage:target:action:",
		appkit.SymbolImage("star", "Starred only"), star, objc.Sel(objc.ActionSelector))
	objc.Own(p.star, star)
	objc.Msg(p.star, "setBordered:", false)
	objc.Msg(p.star, "setToolTip:", objc.String("Show only starred datasets"))

	p.View = appkit.NewView()
	appkit.UseAutoLayout(search)
	appkit.UseAutoLayout(p.star)
	appkit.UseAutoLayout(p.Outline.Scroll)
	objc.Msg(p.View, "addSubview:", search)
	objc.Msg(p.View, "addSubview:", p.star)
	objc.Msg(p.View, "addSubview:", p.Outline.Scroll)

	safeTop := objc.Msg(objc.Msg(p.View, "safeAreaLayoutGuide"), "topAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(search, "topAnchor"), safeTop, sidebarInset),
		appkit.Equal(appkit.Anchor(search, "leadingAnchor"), appkit.Anchor(p.View, "leadingAnchor"), sidebarInset),
		appkit.Equal(appkit.Anchor(p.star, "trailingAnchor"), appkit.Anchor(p.View, "trailingAnchor"), -sidebarInset),
		appkit.Equal(appkit.Anchor(p.star, "centerYAnchor"), appkit.Anchor(search, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(search, "trailingAnchor"), appkit.Anchor(p.star, "leadingAnchor"), -sidebarInset/2),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "topAnchor"), appkit.Anchor(search, "bottomAnchor"), sidebarInset/2),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "leadingAnchor"), appkit.Anchor(p.View, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "trailingAnchor"), appkit.Anchor(p.View, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	return p
}

// recordExpansion saves the tree's expansion. Expansion done to show
// filter matches, or to restore the tree after one, is not the user's and
// is not saved.
func (p *ExplorerPane) recordExpansion(id uint64, open bool) {
	if p.filter || p.restoring {
		return
	}

	p.Model.SetExpanded(id, open)
	p.s.recordExplorerExpansion()
}

// HeaderViews returns the filter field and starred-only button (smoke checks).
func (p *ExplorerPane) HeaderViews() (search, star objc.ID) { return p.search, p.star }

// ToggleStar stars or unstars a dataset and saves the choice.
func (p *ExplorerPane) ToggleStar(info app.ObjectInfo) {
	p.s.settings.ToggleStar(info.Project, info.Dataset)
	p.s.saveSettings()

	if p.s.App != nil {
		for _, w := range p.s.windows {
			if !w.closed {
				w.Explorer.Model.SetStarred(w.settings.Starred)
				if w.unified != nil {
					w.unified.Refresh()
				}
			}
		}

		return
	}

	p.Model.SetStarred(p.s.settings.Starred)
}

// SetStarredOnly shows only starred datasets (saved across launches) and
// loads the projects that hold them. Turning it off shows the tree as it
// was, as clearing a filter does.
func (p *ExplorerPane) SetStarredOnly(on bool) {
	was, sel := p.Model.StarredOnly(), p.Outline.Selected()
	p.s.settings.StarredOnly = on
	p.s.saveSettings()
	p.Model.SetStarredOnly(on)

	if was && !on && !p.filter {
		p.restoreExpansion(sel)
	}

	symbol := "star"
	if on {
		symbol = "star.fill"
		objc.Msg(p.star, "setContentTintColor:", appkit.SystemColor("systemYellowColor"))

		for _, id := range p.Model.StarredProjects() {
			p.Model.Expand(id)
			p.Outline.Expand(id, false)
		}
	} else {
		objc.Msg(p.star, "setContentTintColor:", objc.Nil)
	}

	objc.Msg(p.star, "setImage:", appkit.SymbolImage(symbol, "Starred only"))
}

// SetFilter filters the tree (the search field calls this as the user
// types). Clearing it shows the tree as it was before filtering.
func (p *ExplorerPane) SetFilter(q string) {
	was, sel := p.filter, p.Outline.Selected()
	p.filter = strings.TrimSpace(q) != "" // what the model filters by

	if !was && p.filter {
		p.preFilterSel = sel
	}

	p.Model.SetFilter(q)

	if was && !p.filter {
		p.restoreExpansion(cmp.Or(sel, p.preFilterSel))
		p.preFilterSel = 0
	}
}

// restoreExpansion folds what a filter opened and reopens what the user
// had open before it, as Finder and Xcode do: the outline forgets the
// expansion of rows a filter removed. Containers the filter neither
// opened nor hid keep their state. The selection sel (0 for none) stays
// selected and in view, its parents opened.
func (p *ExplorerPane) restoreExpansion(sel uint64) {
	p.restoring = true
	defer func() { p.restoring = false }()

	p.quiet = true

	for _, id := range p.deepestFirst(p.opened) {
		p.Outline.Collapse(id, false)
	}

	clear(p.opened)
	p.Outline.ExpandAll(p.Model.ReopenExpanded())
	p.reveal(sel)

	// Selection callbacks are deferred, first in first out on the main
	// queue: however many the reload, the folds and the reselection
	// queued, they all run before this clears the flag.
	p.s.main(func() { p.quiet = false })
}

// revealQuiet opens sel's parents and selects sel without firing onSelect.
func (p *ExplorerPane) revealQuiet(sel uint64) {
	p.quiet = true
	p.reveal(sel)
	p.s.main(func() { p.quiet = false })
}

// reveal opens sel's parents, then selects sel and scrolls to it without
// running onSelect again: the inspector already shows it, and onSelect
// would expand a project or dataset as if clicked.
func (p *ExplorerPane) reveal(sel uint64) {
	if sel == 0 {
		return
	}

	var parents []uint64

	for n, ok := p.Model.Tree().Node(sel); ok && n.Parent != app.RootID; n, ok = p.Model.Tree().Node(n.Parent) {
		parents = append(parents, n.Parent)
	}

	slices.Reverse(parents)
	p.Outline.ExpandAll(parents)
	p.Outline.Select(sel)
}

// deepestFirst returns ids ordered children before parents, so each one
// folds while it is still visible.
func (p *ExplorerPane) deepestFirst(ids map[uint64]bool) []uint64 {
	depth := make(map[uint64]int, len(ids))
	out := make([]uint64, 0, len(ids))

	for id := range ids {
		d := 0
		for n, ok := p.Model.Tree().Node(id); ok && n.ID != app.RootID; n, ok = p.Model.Tree().Node(n.Parent) {
			d++
		}

		depth[id] = d
		out = append(out, id)
	}

	slices.SortFunc(out, func(a, b uint64) int { return cmp.Or(cmp.Compare(depth[b], depth[a]), cmp.Compare(a, b)) })

	return out
}

// changed runs on the main thread after the model changed under id.
func (p *ExplorerPane) changed(id uint64) {
	start := time.Now()

	p.Outline.Reload(id)

	if p.filter {
		p.expandLoaded(app.RootID)
	}

	// Restored expansion: expand what was open once its parent loaded.
	for _, k := range p.Model.PendingExpansions(id) {
		p.Model.Expand(k)
		p.Outline.Expand(k, false)
		p.s.unifiedOpen(k)
	}

	p.s.refreshUnified()

	p.LastReload = time.Since(start)
	p.MaxReload = max(p.MaxReload, p.LastReload)
}

// expandLoaded expands every already-loaded container so filter matches are
// visible, without triggering new loads.
func (p *ExplorerPane) expandLoaded(id uint64) {
	for _, k := range p.Model.Children(id) {
		if p.Model.Loaded(k) {
			if !p.Outline.IsExpanded(k) {
				if p.opened == nil {
					p.opened = map[uint64]bool{}
				}

				p.opened[k] = true
			}

			p.Outline.Expand(k, false)
			p.expandLoaded(k)
		}
	}
}

func (p *ExplorerPane) onSelect(id uint64) {
	if id == 0 || p.quiet {
		return
	}

	info, ok := p.Model.Info(id)
	if !ok {
		return
	}

	p.s.Inspect(info)
	p.Model.NoteSelected(id) // a catalog search result: the index lists its container soon

	// Clicking a project or dataset name expands it (not only the arrow).
	// Selection callbacks are already deferred, so expanding is safe here.
	if (info.Kind == app.KindProject || info.Kind == app.KindDataset || info.Kind == app.KindShardGroup) && !p.Outline.IsExpanded(id) {
		p.Model.Expand(id)
		p.Outline.Expand(id, false)
	}
}

func (p *ExplorerPane) onReclick(id uint64) {
	if id == 0 || p.quiet {
		return
	}

	info, ok := p.Model.Info(id)
	if !ok {
		return
	}

	p.s.Inspect(info)
	p.Model.NoteSelected(id)
}

func (p *ExplorerPane) onDoubleClick(id uint64) {
	info, ok := p.Model.Info(id)
	if !ok {
		return
	}

	switch info.Kind {
	case app.KindProject, app.KindDataset:
		if p.Outline.IsExpanded(id) {
			p.Outline.Collapse(id, false)
		} else {
			p.Outline.Expand(id, false)
		}
	case app.KindTable, app.KindView, app.KindMaterializedView, app.KindExternalTable,
		app.KindSnapshot, app.KindShardGroup, app.KindRoutine, app.KindModel,
		app.KindRoot, app.KindSection, app.KindPlaceholder:
		// Selecting an object already shows it in the inspector, whose
		// Query and Insert Reference actions edit the buffer; a click
		// never does.
	}
}

// menu is the context menu of item id (0: empty space), which always ends
// with Collapse All.
func (p *ExplorerPane) menu(id uint64) []appkit.MenuItem {
	items := p.itemMenu(id)
	if len(items) > 0 {
		items = append(items, appkit.MenuItem{})
	}

	return append(items, appkit.MenuItem{Title: "Collapse All", Symbol: "arrow.down.right.and.arrow.up.left", Run: p.CollapseAll})
}

// CollapseAll folds every project and dataset back to the top level and
// forgets their expansion, so the saved layout holds the folded tree.
func (p *ExplorerPane) CollapseAll() {
	p.Outline.Collapse(0, true)
	p.Model.ResetExpansion()
	p.s.recordExplorerExpansion()
}

// Refresh reloads a project's or dataset's listing and keeps it expanded.
func (p *ExplorerPane) Refresh(id uint64) {
	p.Model.Refresh(id)
	p.Outline.Expand(id, false)
}

func (p *ExplorerPane) itemMenu(id uint64) []appkit.MenuItem {
	info, ok := p.Model.Info(id)
	if !ok {
		// Empty space: add a project.
		return []appkit.MenuItem{p.s.addProjectMenu()}
	}

	refresh := appkit.MenuItem{Title: "Refresh", Symbol: "arrow.clockwise", Run: func() { p.Refresh(id) }}

	return p.s.objectMenu(info, objectMenuOptions{Refresh: &refresh, Starred: p.Model.IsStarred(id), Pinned: true})
}

// objectMenuOptions adapts the object menu to the tree showing it.
type objectMenuOptions struct {
	// Refresh reloads the object's listing (nil: the tree lists none).
	Refresh *appkit.MenuItem
	// Starred reports a starred dataset.
	Starred bool
	// Pinned adds the explorer's pinned-project items.
	Pinned bool
	// Reveal adds Show in Explorer to tables (trees other than the
	// explorer).
	Reveal bool
}

// objectMenu is the context menu of a BigQuery object: the explorer's, and
// the Workbooks table groups' with their options.
func (s *Shell) objectMenu(info app.ObjectInfo, o objectMenuOptions) []appkit.MenuItem {
	copyID := appkit.MenuItem{Title: "Copy ID", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(info.FullID()) }}
	copySQL := appkit.MenuItem{Title: "Copy SQL Reference", Symbol: "chevron.left.forwardslash.chevron.right", Run: func() { appkit.CopyToPasteboard(info.SQLName()) }}
	console := appkit.MenuItem{Title: "Open in BigQuery Console", Symbol: "arrow.up.right.square", Run: func() { appkit.OpenURL(consoleURL(info)) }}

	// refresh is the listing's Refresh and its separator, if any.
	var refresh []appkit.MenuItem
	if o.Refresh != nil {
		refresh = []appkit.MenuItem{*o.Refresh, {}}
	}

	openWin := appkit.MenuItem{Title: openWindowTitle, Symbol: "macwindow.badge.plus", Run: func() { s.OpenObjectInspectorWindow(info) }}

	switch info.Kind {
	case app.KindProject:
		items := slices.Concat(refresh, []appkit.MenuItem{{Title: "Use as Billing Project", Symbol: "creditcard", Run: func() { s.PickBillingProject(info.Project) }}})
		if o.Pinned {
			items = append(items,
				appkit.MenuItem{Title: "Unpin Project", Symbol: "pin.slash", Run: func() { s.UnpinProject(info.Project) }},
				s.addProjectMenu())
		}

		return append(items, appkit.MenuItem{}, copyID, console)
	case app.KindDataset:
		star, starSymbol := "Add to Starred", "star"
		if o.Starred {
			star, starSymbol = "Remove from Starred", "star.slash"
		}

		items := []appkit.MenuItem{{Title: star, Symbol: starSymbol, Run: func() { s.Explorer.ToggleStar(info) }}, openWin, {}}

		return append(append(items, refresh...), copyID, copySQL, console)
	case app.KindTable, app.KindView, app.KindMaterializedView, app.KindExternalTable,
		app.KindSnapshot, app.KindShardGroup:
		items := []appkit.MenuItem{
			{Title: "Query in Current Query", Symbol: "magnifyingglass", Run: func() { s.Editor.AppendText(selectStar(info)) }, Enabled: s.editEnabled},
			{Title: "Query in New Query", Symbol: "square.and.pencil", Run: func() { s.QueryInNewQuery(info) }},
			{Title: "Insert Reference", Symbol: "text.insert", Mirror: true, Run: func() { s.Editor.InsertText(info.SQLName()) }, Enabled: s.editEnabled},
			{Title: "Show Schema", Symbol: "list.bullet.rectangle", Run: func() { s.ShowSchema(info) }},
		}

		// Storage Read API previews cover native tables, snapshots and shards.
		if info.Kind == app.KindTable || info.Kind == app.KindSnapshot || info.Kind == app.KindShardGroup {
			items = append(items, appkit.MenuItem{Title: "Preview", Symbol: "eye", Run: func() { s.Preview(info) }})

			if s.opts.Storage != nil {
				items = append(items, s.exportMenu("Export Table", tableExportSource(info), nil))
			}
		}

		items = append(items, openWin)

		items = append(items, appkit.MenuItem{},
			appkit.MenuItem{Title: "Compose in Current Query…", Symbol: "sparkles", Run: func() { s.ComposeWithTable(info, false) }, Enabled: s.composeHereEnabled},
			appkit.MenuItem{Title: "Compose in New Query…", Symbol: "sparkles", Run: func() { s.ComposeWithTable(info, true) }, Enabled: s.composeEnabled})

		items = append(items, appkit.MenuItem{}, appkit.MenuItem{Title: "Refresh Metadata", Symbol: "arrow.clockwise", Run: func() { s.RefreshMetadata(info) }})
		items = append(items, appkit.MenuItem{}, copyID, copySQL, s.copySchemaItem(info), console)

		if o.Reveal {
			items = append(items, appkit.MenuItem{}, appkit.MenuItem{Title: "Show in Explorer", Symbol: "sidebar.left", Run: func() { s.RevealObject(info.FullID()) }})
		}

		return items
	case app.KindRoutine:
		return []appkit.MenuItem{
			{Title: "Insert Reference", Symbol: "text.insert", Mirror: true, Run: func() { s.Editor.InsertText(info.SQLName()) }, Enabled: s.editEnabled},
			openWin,
			{},
			copyID, copySQL, console,
		}
	case app.KindModel:
		return []appkit.MenuItem{openWin, {}, copyID, copySQL, console}
	case app.KindRoot, app.KindSection, app.KindPlaceholder:
	}

	return nil
}

// queryable reports an object the Query actions take: one that reads
// as a table.
func queryable(info app.ObjectInfo) bool { return info.CanInsert() && info.Kind != app.KindRoutine }

// commandClickQuery takes a ⌘-click on an object in a tree: a queryable
// one gets a new query (QueryInNewQuery), created after the click
// returns because it rebuilds the trees. It reports whether it took the
// click; other objects leave it to the tree.
func (s *Shell) commandClickQuery(info app.ObjectInfo) bool {
	if !queryable(info) {
		return false
	}

	s.main(func() { s.QueryInNewQuery(info) })

	return true
}

// selectStar is the console's "Query" template; SELECT * is what the
// console generates too, and the user edits it before running.
func selectStar(info app.ObjectInfo) string {
	sql := "SELECT *\nFROM " + info.SQLName() //nolint:unqueryvet // template for the user to edit
	if info.Kind == app.KindShardGroup && len(info.Shards) > 0 {
		newest := info.Shards[0][len(info.Name):]
		sql += "\nWHERE _TABLE_SUFFIX = '" + newest + "'"
	}

	return sql + "\nLIMIT 1000;"
}

// consoleURL links to the object in the BigQuery console.
func consoleURL(info app.ObjectInfo) string {
	q := url.Values{"project": {info.Project}, "p": {info.Project}}

	switch info.Kind {
	case app.KindProject:
		q.Set("page", "project")
	case app.KindDataset:
		q.Set("d", info.Dataset)
		q.Set("page", "dataset")
	case app.KindRoutine:
		q.Set("d", info.Dataset)
		q.Set("r", info.Name)
		q.Set("page", "routine")
	case app.KindModel:
		q.Set("d", info.Dataset)
		q.Set("m", info.Name)
		q.Set("page", "model")
	default:
		q.Set("d", info.Dataset)
		q.Set("t", info.ObjectRef().Table)
		q.Set("page", "table")
	}

	return "https://console.cloud.google.com/bigquery?" + q.Encode()
}

// explorerSource adapts app.Explorer to appkit.OutlineSource.
type explorerSource struct{ p *ExplorerPane }

func (s explorerSource) Children(parent uint64) []uint64 { return s.p.Model.Children(parent) }

func (s explorerSource) Expandable(item uint64) bool { return s.p.Model.Expandable(item) }

func (s explorerSource) Cell(item uint64) appkit.OutlineCell {
	n, _ := s.p.Model.Tree().Node(item)

	symbol := kindSymbol(n.Kind)
	if s.p.Model.IsStarred(item) {
		symbol = "star.fill"
	}

	return appkit.OutlineCell{
		Title:     n.Title,
		Symbol:    symbol,
		ToolTip:   n.Detail,
		Secondary: n.Kind == app.KindPlaceholder,
	}
}

func kindSymbol(k app.NodeKind) string {
	switch k {
	case app.KindProject:
		return "shippingbox"
	case app.KindDataset:
		return "cylinder.split.1x2"
	case app.KindTable:
		return "tablecells"
	case app.KindShardGroup:
		return "square.stack.3d.up"
	case app.KindView:
		return "eye"
	case app.KindMaterializedView:
		return "eye.square"
	case app.KindExternalTable:
		return "externaldrive.connected.to.line.below"
	case app.KindSnapshot:
		return "camera"
	case app.KindRoutine:
		return "function"
	case app.KindModel:
		return "brain"
	case app.KindRoot, app.KindSection, app.KindPlaceholder:
	}

	return ""
}

// Activate acts like a double-click on a node (smoke checks).
func (p *ExplorerPane) Activate(id uint64) { p.onDoubleClick(id) }

// EditorFocused reports whether keyboard focus is in the editor: its
// window is key, or no window is (the app is in the background).
func (s *Shell) EditorFocused() bool {
	// Find, Go to Definition and the command palette would act on a
	// background editor (a results, inspector, Help or Settings window is key).
	if kw := objc.Msg(s.NSApp, "keyWindow"); s.keyResultsWindow() != nil || s.keyInspectorWindow() != nil || (kw != objc.Nil && kw != s.Window) {
		return false
	}

	fr := objc.Msg(s.Window, "firstResponder")

	return fr != objc.Nil && objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSView")) &&
		objc.Send[bool](fr, "isDescendantOf:", s.Editor.Web.View)
}

// onSearchStatus shows the catalog search's progress in the status bar
// and takes the line back when the filter clears.
func (p *ExplorerPane) onSearchStatus(st app.SearchStatus) {
	text, level := app.SearchStatusText(st)

	if text == "" {
		if p.searchText != "" && p.s.Bar != nil {
			p.s.Bar.Retract(p.searchText)
		}
	} else {
		p.s.post(app.NewStatus(level, text))
	}

	p.searchText = text
}

// UseCatalogSearch lets the filter search cs as well as the loaded tree
// (live sessions use the shared stores; smoke checks a fake).
func (p *ExplorerPane) UseCatalogSearch(cs app.CatalogSearch) {
	p.Model.SetCatalogSearch(cs, p.onSearchStatus)
}
