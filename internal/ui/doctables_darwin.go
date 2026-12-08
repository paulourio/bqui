//go:build darwin

package ui

import (
	"context"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
)

// Table group item IDs: fixed, above the per-path workbook and query IDs
// and below 2^55 (objc.Number tagged-pointer range). The groups' rows take
// IDs from their keys, out of the pane's shared counter.
const (
	tablesDstID = uint64(1)<<54 + 20
	tablesRefID = tablesDstID + 1
	tablesTmpID = tablesDstID + 2
)

// tableGroupIDs are the groups by role (app.RoleDestination, RoleReference,
// RoleTemp).
var tableGroupIDs = [3]uint64{tablesDstID, tablesRefID, tablesTmpID}

// maxFoldedTableKeys bounds the folded projects and datasets remembered;
// the oldest fold is forgotten and that node opens expanded next time.
const maxFoldedTableKeys = 256

// docTables is the Workbooks pane's Destination Tables, Reference Tables
// and Temp Tables groups: the tables the open query writes, reads and
// creates for itself.
type docTables struct {
	loader *app.DocTablesLoader
	temps  app.TempFinder
	view   app.DocTablesView
	groups [3]app.TableTreeNode
	byID   map[uint64]*app.TableTreeNode
	keyIDs map[string]uint64 // only the keys in the current groups
	// folded lists folded project and dataset keys, oldest first (in
	// memory only); groupsFolded folds the groups (saved).
	folded       []string
	groupsFolded [3]bool
	pending      bool // a reload is posted
	lookups      int  // Preview lookups of temp tables started (previewTemp)
	// reloading is set while the outline reloads: the collapses
	// NSOutlineView reports for rows it drops or reloads under a folded
	// group are not the user's folds.
	reloading bool

	reloads int // group reloads (tests)
}

// initTables creates the loader, which asks the editor's bqls for the
// tables and the statements, and parses the statements that may create
// temp tables (on the loader's goroutine).
func (p *WorkbooksPane) initTables() {
	p.tables.byID = map[uint64]*app.TableTreeNode{}
	p.tables.keyIDs = map[string]uint64{}
	p.tables.loader = app.NewDocTablesLoader(
		func(ctx context.Context, uri string) (app.DocTablesReply, error) {
			// The lineage request as the fetch starts: if the editor moves
			// to another document meanwhile, RunFor builds nothing.
			var req *lineageview.Request
			if l := p.s.lineage; l != nil {
				req = l.pipe.Request()
			}

			tables, err := p.s.Editor.Bridge.DocumentTables(ctx, uri, nil)
			if err != nil {
				return app.DocTablesReply{}, err
			}

			stmts, err := p.s.Editor.Bridge.Statements(ctx, uri)
			if err != nil {
				return app.DocTablesReply{}, err
			}

			reply := app.DocTablesReply{Tables: tables, Temps: p.tables.temps.Temps(stmts)}

			// Lineage builds here only while its tab shows (Run is a no-op
			// otherwise); its errors never fail the tables.
			if l := p.s.lineage; l != nil {
				if res := l.pipe.RunFor(ctx, req, stmts); res != nil {
					p.s.main(func() { l.apply(res) })
				}
			}

			return reply, nil
		},
		p.s.main, p.tablesChanged, app.DocTablesLoaderOptions{})
	p.tables.groups = tableGroups(p.tables.view, "")
}

// tableGroups builds the three groups by role.
func tableGroups(v app.DocTablesView, filter string) [3]app.TableTreeNode {
	g := app.DocTableGroups(v, filter)

	return [3]app.TableTreeNode{g[app.RoleDestination], g[app.RoleReference], app.TempTableGroup(v, filter)}
}

// closeTables stops the loader and any background folder scan when the window
// closes, so no request or reload follows the closed window's diagnostics.
func (p *WorkbooksPane) closeTables() {
	if p != nil {
		p.cancelScan()

		if p.tables.loader != nil {
			p.tables.loader.Close()
		}
	}
}

// tablesChanged posts one reload per main-loop turn, outside the call
// that changed the loader (which may be an outline callback).
func (p *WorkbooksPane) tablesChanged() {
	if p.tables.pending {
		return
	}

	p.tables.pending = true

	p.s.main(func() {
		p.tables.pending = false
		p.reloadTables()
	})
}

// reloadTables shows the loader's state, reloading only a group whose
// rows changed. It never rereads the library.
func (p *WorkbooksPane) reloadTables() {
	l := p.tables.loader
	v := app.DocTablesView{Status: l.Status(), Err: l.Err(), SyntaxError: p.s.syntaxError}

	if v.Status == app.DocTablesReady {
		v.Tables = app.DocTablesOf(l.Result().Tables, p.s.explorerObject)
		v.Temps = l.Result().Temps
	}

	p.showTablesView(v)
}

// showTablesView applies a view (reloadTables; tests feed views directly).
func (p *WorkbooksPane) showTablesView(v app.DocTablesView) {
	p.tables.view = v
	groups := tableGroups(v, p.filter)

	var changed [3]bool
	for role := range groups {
		changed[role] = !app.SameTableTree(p.tables.groups[role], groups[role])
	}

	if !slices.Contains(changed[:], true) {
		return
	}

	kept := uint64(0)
	if p.Outline.Focused() {
		kept = p.Outline.Selected()
	}

	p.setTableGroups(groups)

	for role, id := range tableGroupIDs {
		if changed[role] {
			p.tables.reloads++
			p.reloadOutline(id)
			p.expandTableGroup(role)
		}
	}

	if kept != 0 && p.Outline.Selected() != kept {
		p.selecting = true
		p.Outline.Select(kept)
		p.selecting = false
	}

	p.selectCurrent()
}

// rebuildTables recomputes the groups for the filter (rebuild, which
// reloads the whole outline).
func (p *WorkbooksPane) rebuildTables() {
	p.setTableGroups(tableGroups(p.tables.view, p.filter))
}

// setTableGroups indexes the groups' rows by ID. Keys keep their ID while
// they stay in a group; IDs of vanished keys are freed.
func (p *WorkbooksPane) setTableGroups(groups [3]app.TableTreeNode) {
	p.tables.groups = groups
	clear(p.tables.byID)

	live := map[string]uint64{}

	var walk func(n *app.TableTreeNode)

	walk = func(n *app.TableTreeNode) {
		for i := range n.Children {
			k := &n.Children[i]

			id, ok := p.tables.keyIDs[k.Key]
			if !ok {
				p.next++
				id = p.next
			}

			live[k.Key] = id
			p.tables.byID[id] = k
			walk(k)
		}
	}

	for role := range p.tables.groups {
		walk(&p.tables.groups[role])
	}

	p.tables.keyIDs = live
}

// expandTableGroup expands a group and its projects and datasets, except
// what the user folded (everything while filtering).
func (p *WorkbooksPane) expandTableGroup(role int) {
	if p.tables.groupsFolded[role] && p.filter == "" {
		return
	}

	prev := p.expanding
	p.expanding = true
	defer func() { p.expanding = prev }()

	p.Outline.Expand(tableGroupIDs[role], false)

	var walk func(n app.TableTreeNode)

	walk = func(n app.TableTreeNode) {
		for _, k := range n.Children {
			if len(k.Children) == 0 || p.filter == "" && slices.Contains(p.tables.folded, k.Key) {
				continue
			}

			p.Outline.Expand(p.tables.keyIDs[k.Key], false)
			walk(k)
		}
	}

	walk(p.tables.groups[role])
}

// tableGroupOpened expands the projects and datasets of a group the user
// opened: rows that arrived while it was folded start collapsed in
// NSOutlineView, though only what the user folded should stay folded.
func (p *WorkbooksPane) tableGroupOpened(id uint64) {
	if role, ok := tableRole(id); ok {
		p.expandTableGroup(role)
	}
}

// reloadOutline reloads item (0: everything) without recording the
// collapses it causes as folds.
func (p *WorkbooksPane) reloadOutline(item uint64) {
	p.tables.reloading = true
	defer func() { p.tables.reloading = false }()

	p.Outline.Reload(item)
}

// tableAncestorsOpen reports whether the group and every container above
// the row with key are expanded.
func (p *WorkbooksPane) tableAncestorsOpen(key string) bool {
	parts := strings.Split(key, "\x1f")

	role := slices.Index(tableRoleKeys[:], parts[0])
	if role < 0 || !p.Outline.IsExpanded(tableGroupIDs[role]) {
		return false
	}

	for i := 2; i < len(parts); i++ {
		id, ok := p.tables.keyIDs[strings.Join(parts[:i], "\x1f")]
		if !ok || !p.Outline.IsExpanded(id) {
			return false
		}
	}

	return true
}

// tableRoleKeys are the key prefixes of the groups, by role.
var tableRoleKeys = [3]string{app.TableKey(app.RoleDestination), app.TableKey(app.RoleReference), app.TableKey(app.RoleTemp)}

// tableRole returns the group of a group ID.
func tableRole(id uint64) (int, bool) {
	i := slices.Index(tableGroupIDs[:], id)

	return i, i >= 0
}

// setTableFolded records a group or container being folded or opened; it
// reports whether id belongs to the table groups. Folds made while
// filtering are not the user's and are not recorded.
func (p *WorkbooksPane) setTableFolded(id uint64, folded bool) bool {
	if role, ok := tableRole(id); ok {
		if p.filter == "" && p.tables.groupsFolded[role] != folded {
			p.tables.groupsFolded[role] = folded
			p.s.recordTableGroupsExpansion()
			p.s.syncDocTablesVisible()
		}

		return true
	}

	n, ok := p.tables.byID[id]
	if !ok {
		return false
	}

	// Folding a group (or a project) makes NSOutlineView report its open
	// descendants as collapsed too: only a row the user could see and click
	// records a fold.
	if p.filter != "" || p.tables.reloading || folded && !p.tableAncestorsOpen(n.Key) {
		return true
	}

	p.tables.folded = slices.DeleteFunc(p.tables.folded, func(k string) bool { return k == n.Key })
	if folded {
		p.tables.folded = append(p.tables.folded, n.Key)

		if len(p.tables.folded) > maxFoldedTableKeys {
			p.tables.folded = slices.Delete(p.tables.folded, 0, len(p.tables.folded)-maxFoldedTableKeys)
		}
	}

	return true
}

// resetTableFolds unfolds everything (Reset Layout).
func (p *WorkbooksPane) resetTableFolds() {
	p.tables.groupsFolded = [3]bool{}
	p.tables.folded = nil
	p.s.syncDocTablesVisible()
}

// collapsedTableGroups names the folded groups for the saved layout.
func (p *WorkbooksPane) collapsedTableGroups() []string {
	var out []string

	for role, folded := range p.tables.groupsFolded {
		if folded {
			out = append(out, app.RoleName(role))
		}
	}

	return out
}

// restoreTableGroups folds the saved groups; unknown names are ignored.
func (p *WorkbooksPane) restoreTableGroups(names []string) {
	p.tables.groupsFolded = [3]bool{}

	for _, n := range names {
		if role, ok := app.RoleOf(n); ok {
			p.tables.groupsFolded[role] = true
		}
	}

	p.s.syncDocTablesVisible()
}

func (p *WorkbooksPane) tableChildren(id uint64) ([]uint64, bool) {
	var kids []app.TableTreeNode

	if role, ok := tableRole(id); ok {
		kids = p.tables.groups[role].Children
	} else if n, ok := p.tables.byID[id]; ok {
		kids = n.Children
	} else {
		return nil, false
	}

	ids := make([]uint64, 0, len(kids))
	for _, k := range kids {
		ids = append(ids, p.tables.keyIDs[k.Key])
	}

	return ids, true
}

func (p *WorkbooksPane) tableExpandable(id uint64) (bool, bool) {
	if _, ok := tableRole(id); ok {
		return true, true
	}

	if n, ok := p.tables.byID[id]; ok {
		return len(n.Children) > 0, true
	}

	return false, false
}

// tableCell renders the table groups' rows; ok is false for other items.
func (p *WorkbooksPane) tableCell(id uint64) (appkit.OutlineCell, bool) {
	if role, ok := tableRole(id); ok {
		g := p.tables.groups[role]

		return appkit.OutlineCell{Title: g.Title, Group: true, ToolTip: g.Detail}, true
	}

	n, ok := p.tables.byID[id]
	if !ok {
		return appkit.OutlineCell{}, false
	}

	return appkit.OutlineCell{Title: n.Title, Symbol: kindSymbol(n.Kind), ToolTip: n.Detail, Secondary: n.Secondary}, true
}

// unresolvedName reports a table row whose name bqpls could not complete.
func unresolvedName(n *app.TableTreeNode) bool {
	return n.Kind == app.KindPlaceholder && n.Object.Name != ""
}

// tableMenu is the context menu of the table groups' rows: the explorer's
// for objects, Refresh for headers and notes.
func (p *WorkbooksPane) tableMenu(id uint64) ([]appkit.MenuItem, bool) {
	refresh := []appkit.MenuItem{{Title: "Refresh", Symbol: "arrow.clockwise", Run: p.tables.loader.Refresh}}

	if _, ok := tableRole(id); ok {
		return refresh, true
	}

	n, ok := p.tables.byID[id]
	if !ok {
		return nil, false
	}

	if n.Temp != nil {
		return p.tempMenu(*n.Temp), true
	}

	if unresolvedName(n) {
		name := n.Title

		return []appkit.MenuItem{{Title: "Copy Name", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(name) }}}, true
	}

	if items := p.s.objectMenu(n.Object, objectMenuOptions{Reveal: true, Starred: p.s.isStarred(n.Object)}); len(items) > 0 {
		return items, true
	}

	return refresh, true
}

// isStarred reports a starred dataset.
func (s *Shell) isStarred(info app.ObjectInfo) bool {
	return info.Kind == app.KindDataset && slices.Contains(s.settings.Starred, info.Project+"."+info.Dataset)
}

// tableSelect shows a selected object in the inspector; it reports
// whether id belongs to the table groups.
func (p *WorkbooksPane) tableSelect(id uint64) bool {
	if _, ok := tableRole(id); ok {
		return true
	}

	n, ok := p.tables.byID[id]
	if !ok {
		return false
	}

	// A temp table or the result goes to its statement in the editor.
	if n.Temp != nil {
		if !p.selecting {
			p.goToTemp(*n.Temp)
		}

		return true
	}

	// Notes, status rows and unresolved names have nothing to inspect.
	if p.selecting || n.Kind == app.KindPlaceholder || n.Object.Kind == app.KindPlaceholder {
		return true
	}

	p.s.Inspect(n.Object)

	// Clicking a folded project or dataset opens it, as in the explorer.
	if len(n.Children) > 0 && !p.Outline.IsExpanded(id) {
		p.Outline.Expand(id, false)
	}

	return true
}

// tableActivate toggles a project or dataset on double-click; tables do
// nothing, as in the explorer.
func (p *WorkbooksPane) tableActivate(id uint64) bool {
	n, ok := p.tables.byID[id]
	if !ok {
		_, ok = tableRole(id)

		return ok
	}

	if len(n.Children) > 0 {
		if p.Outline.IsExpanded(id) {
			p.Outline.Collapse(id, false)
		} else {
			p.Outline.Expand(id, false)
		}
	}

	return true
}

// tableCommandClick opens a new query for a ⌘-clicked table row; other
// rows leave the click to the tree.
func (p *WorkbooksPane) tableCommandClick(id uint64) bool {
	n, ok := p.tables.byID[id]

	return ok && n.Temp == nil && p.s.commandClickQuery(n.Object)
}

// copyText is what ⌘C copies: an object row's SQL reference (a
// project's ID), an unresolved name as written; nothing for queries and
// other rows.
func (p *WorkbooksPane) copyText(id uint64) string {
	if n, ok := p.tables.byID[id]; ok {
		if n.Temp != nil {
			return n.Temp.Name // a temp table's name; nothing for the result
		}

		if unresolvedName(n) {
			return n.Title
		}

		return n.Object.CopyText()
	}

	return ""
}

// explorerObject finds what the explorer lists under a name.
func (s *Shell) explorerObject(project, dataset, name string) (app.ObjectInfo, bool) {
	id, ok := s.Explorer.Model.Find(project, dataset, name)
	if !ok {
		return app.ObjectInfo{}, false
	}

	return s.Explorer.Model.Info(id)
}

// onDiagnostics hears that bqpls analysed a document (main thread).
func (s *Shell) onDiagnostics(uri string) {
	s.noteDiagnosticURI(uri)

	if s.Workbooks != nil {
		s.Workbooks.tables.loader.Analyzed(uri)
	}

	if s.uriMatchesOpenDoc(uri) {
		s.refreshDiagnostics()
	}
}

// followDocument points the table groups and diagnostics at the editor's document.
func (s *Shell) followDocument() {
	if s.Workbooks != nil {
		s.Workbooks.tables.loader.SetDocument(s.docPath)
	}

	if s.lineage != nil {
		s.lineage.follow(s.Workspace.DocKey())
	}

	s.refreshDiagnostics()
}

// docTablesVisible reports whether any surface displaying DocTablesLoader's
// output is currently visible (an expanded Workbooks table group or Lineage).
func (s *Shell) docTablesVisible() bool {
	if s.lineage != nil && s.lineage.visible() {
		return true
	}

	if s.Workbooks == nil || s.sideTabs == nil {
		return false
	}

	if s.Split != objc.Nil && s.paneCollapsed(sidebarItem) {
		return false
	}

	if s.sideTabs.Selected() != SidebarWorkbooks {
		return false
	}

	p := s.Workbooks
	if p.filter != "" {
		return true
	}

	return !p.tables.groupsFolded[0] || !p.tables.groupsFolded[1] || !p.tables.groupsFolded[2]
}

// syncDocTablesVisible updates DocTablesLoader's visibility so hidden panes
// defer bqpls documentTables/statements RPCs until revealed.
func (s *Shell) syncDocTablesVisible() {
	if s != nil && s.Workbooks != nil && s.Workbooks.tables.loader != nil {
		s.Workbooks.tables.loader.SetVisible(s.docTablesVisible())
	}
}

// refreshTables asks for the open query's tables again (the billing
// project or default dataset changed).
func (s *Shell) refreshTables() {
	if s.Workbooks != nil {
		s.Workbooks.tables.loader.Refresh()
	}
}

// --- Accessors for smoke and VM tests ---------------------------------------

func roleIndex(role string) int {
	r, _ := app.RoleOf(role)

	return r
}

// TableGroup lists a group's tables as "project/dataset/table"
// ("Unresolved/name" for incomplete names).
func (p *WorkbooksPane) TableGroup(role string) []string {
	var out []string

	var walk func(n app.TableTreeNode, path []string)

	walk = func(n app.TableTreeNode, path []string) {
		for _, k := range n.Children {
			sub := append(slices.Clone(path), k.Title)

			switch {
			case len(k.Children) > 0:
				walk(k, sub)
			case k.Kind != app.KindPlaceholder || unresolvedName(&k):
				out = append(out, strings.Join(sub, "/"))
			}
		}
	}

	walk(p.tables.groups[roleIndex(role)], nil)

	return out
}

// TableRowID returns the row of a listed project, dataset or table, by
// its path components.
func (p *WorkbooksPane) TableRowID(role string, path ...string) (uint64, bool) {
	id, ok := p.tables.keyIDs[app.TableKey(roleIndex(role), path...)]

	return id, ok
}

// TableNotes lists a group's status and note rows.
func (p *WorkbooksPane) TableNotes(role string) []string {
	var out []string

	for _, k := range p.tables.groups[roleIndex(role)].Children {
		if k.Kind == app.KindPlaceholder {
			out = append(out, k.Title)
		}
	}

	return out
}

// TableGroupExpanded reports whether a group is expanded.
func (p *WorkbooksPane) TableGroupExpanded(role string) bool {
	return p.Outline.IsExpanded(tableGroupIDs[roleIndex(role)])
}

// CollapseTableGroup folds a group, as clicking its disclosure arrow would.
func (p *WorkbooksPane) CollapseTableGroup(role string) {
	p.Outline.Collapse(tableGroupIDs[roleIndex(role)], false)
}

// ExpandTableGroup opens a group, as clicking its disclosure arrow would.
func (p *WorkbooksPane) ExpandTableGroup(role string) {
	p.Outline.Expand(tableGroupIDs[roleIndex(role)], false)
}

// TablesMenu returns a table group row's context menu.
func (p *WorkbooksPane) TablesMenu(id uint64) []appkit.MenuItem {
	items, _ := p.tableMenu(id)

	return items
}

// RootTitles lists the titles of the tree's top-level rows.
func (p *WorkbooksPane) RootTitles() []string {
	src := workbooksSource{p}

	var out []string
	for _, id := range src.Children(0) {
		out = append(out, src.Cell(id).Title)
	}

	return out
}

// SetFilter filters the tree as typing in its search field does. It
// narrows the last library listing, so a keystroke reads nothing from
// disk; Reload, the app's writes and coming to the front read it again.
func (p *WorkbooksPane) SetFilter(q string) {
	p.filter = strings.ToLower(strings.TrimSpace(q))
	p.s.syncDocTablesVisible()

	if !p.read {
		p.rebuild()

		return
	}

	p.show()
}

// TablesStatus reports the loader's state.
func (p *WorkbooksPane) TablesStatus() app.DocTablesStatus { return p.tables.loader.Status() }

// TableReloads counts the group reloads so far.
func (p *WorkbooksPane) TableReloads() int { return p.tables.reloads }

// CopyRow returns what ⌘C copies for a row.
func (p *WorkbooksPane) CopyRow(id uint64) string { return p.copyText(id) }

// Menu returns an explorer node's context menu.
func (p *ExplorerPane) Menu(id uint64) []appkit.MenuItem { return p.menu(id) }
