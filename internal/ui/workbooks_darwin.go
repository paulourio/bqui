//go:build darwin

package ui

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Workbooks and queries get stable tree IDs per path (so selection and
// expansion survive reloads); the table groups use fixed IDs above them
// (see doctables_darwin.go).

// A wbNode is a workbook, a query, or a note saying the tree lists less
// than the library holds (exactly one of the three is set). A note under
// a workbook stands for it (noteOf) as a target: ⌘N, its context menu.
type wbNode struct {
	workbook *store.Workbook
	query    *store.Query
	note     *appkit.OutlineCell
	noteOf   *store.Workbook
	// draft marks the open draft's row (query) and its placeholder
	// workbook (workbook), which exist only in this window, in italics.
	draft bool
}

// maxTreeEntries is the most folder entries (of every kind, not only
// queries) one read of the library for the tree takes before it stops
// reading workbooks: the same budget as fsbound.DefaultLimits. Each
// workbook costs at least one entry, so one read takes at most this plus
// one workbook folder (store.MaxFolderEntries) plus the library folder
// itself (store.MaxFolderEntries).
const maxTreeEntries = 20_000

// WorkbooksPane is the Library › Workbook › Query tree, plus the
// Destination Tables and Referenced Tables groups of the open query.
type WorkbooksPane struct {
	View    objc.ID
	Outline *appkit.Outline

	s             *Shell
	filter        string
	selecting     bool // programmatic selection (no switch)
	expanding     bool // bulk programmatic expansion (skip per-row OnExpanded posts)
	selectPending bool // a deferred selectCurrent is already queued
	// statusDirty are the query rows whose run status changed, redrawn on
	// the next turn of the main loop (statusQueued).
	statusDirty  map[string]bool
	statusQueued bool

	ids     map[string]uint64 // path → id
	nodes   map[uint64]wbNode
	next    uint64
	roots   []uint64
	kids    map[uint64][]uint64
	notes   map[uint64][]uint64 // parent (0: the root) → note rows, after its other rows
	loadErr error

	listing libraryListing // the last read, which the filter narrows
	read    bool           // listing holds a read

	tables docTables

	libraryReads int // rebuilds that read the library (tests)

	// budget is the folder entries one read of the library may take:
	// maxTreeEntries, lowered by tests to cross it with a few files.
	budget int

	newWorkbookBtn, newQueryBtn objc.ID

	// collapsed lists the workbooks the user folded (the rest start
	// expanded).
	collapsed []string
}

func newWorkbooksPane(s *Shell) *WorkbooksPane {
	p := &WorkbooksPane{
		s: s, ids: map[string]uint64{}, nodes: map[uint64]wbNode{}, kids: map[uint64][]uint64{},
		budget: maxTreeEntries,
	}

	p.Outline = appkit.NewOutline(workbooksSource{p}, appkit.OutlineOptions{
		OnSelect:            p.onSelect,
		PersistentSelection: true,
		OnDoubleClick:       func(id uint64) { p.s.main(func() { p.open(id) }) },
		Menu:                p.menu,
		OnKey:               p.onKey,
		OnExpand:            func(id uint64) { p.setCollapsed(id, false) },
		// Expanding or collapsing may move the selection (to a folded
		// parent, say): put it back on the open document. An opened
		// table group also reopens its rows (tableGroupOpened).
		OnExpanded: func(id uint64) {
			if p.expanding {
				return
			}

			if _, ok := tableRole(id); ok {
				p.s.main(func() {
					p.tableGroupOpened(id)
					p.selectCurrent()
				})

				return
			}

			p.scheduleSelectCurrent()
		},
		OnCollapse: func(id uint64) {
			p.setCollapsed(id, true)

			if !p.tables.reloading {
				p.scheduleSelectCurrent()
			}
		},
		// The user may select a workbook (F2, New Query target) while
		// the tree has focus; afterwards the open query is selected.
		OnBlur: p.selectCurrent,
		Copy:   p.copyText,
		// Table rows drag what they copy, ⌘-click opens a query for
		// them (queries copy nothing, so they do not drag).
		DragText:       p.copyText,
		OnCommandClick: p.tableCommandClick,
	})
	p.initTables()

	search := appkit.NewSearchField("Filter", p.SetFilter)

	newWorkbook := symbolButton("folder.badge.plus", s.shortcutTip("New Workbook", "bqui.newWorkbook"), s.NewWorkbook)
	newQuery := symbolButton("square.and.pencil", s.shortcutTip("New Query", "bqui.newQuery"), s.NewQuery)
	p.newWorkbookBtn, p.newQueryBtn = newWorkbook, newQuery

	p.View = appkit.NewView()

	for _, v := range []objc.ID{search, newWorkbook, newQuery, p.Outline.Scroll} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	lead, trail := appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(search, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), sidebarInset),
		appkit.Equal(appkit.Anchor(search, "leadingAnchor"), lead, sidebarInset),
		appkit.Equal(appkit.Anchor(search, "trailingAnchor"), appkit.Anchor(newWorkbook, "leadingAnchor"), -sidebarInset/2),
		appkit.Equal(appkit.Anchor(newWorkbook, "centerYAnchor"), appkit.Anchor(search, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(newWorkbook, "trailingAnchor"), appkit.Anchor(newQuery, "leadingAnchor"), -sidebarInset/2),
		appkit.Equal(appkit.Anchor(newQuery, "centerYAnchor"), appkit.Anchor(search, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(newQuery, "trailingAnchor"), trail, -sidebarInset),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "topAnchor"), appkit.Anchor(search, "bottomAnchor"), sidebarInset/2),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	return p
}

func symbolButton(symbol, tip string, fn func()) objc.ID {
	return imageButton(appkit.SymbolImage(symbol, tip), tip, fn)
}

// imageButton is a borderless image-only button whose tooltip names it.
func imageButton(img objc.ID, tip string, fn func()) objc.ID {
	target := objc.NewTarget(func(objc.ID) { fn() })
	b := objc.Msg(objc.Cls("NSButton"), "buttonWithImage:target:action:",
		img, target, objc.Sel(objc.ActionSelector))
	objc.Own(b, target)
	objc.Msg(b, "setBordered:", false)
	objc.Msg(b, "setToolTip:", objc.String(tip))

	return b
}

func (p *WorkbooksPane) id(path string) uint64 {
	if id, ok := p.ids[path]; ok {
		return id
	}

	p.next++
	p.ids[path] = p.next

	return p.next
}

// Reload rereads the library (dropping its cached listings) and asks for
// the open query's tables again.
func (p *WorkbooksPane) Reload() {
	if lib := p.s.Workspace.Library(); lib != nil {
		lib.Invalidate()
	}

	p.rebuild()
	p.tables.loader.Refresh()
}

// rebuild rereads the library from disk (folder listings, bounded by
// maxTreeEntries) and shows it.
func (p *WorkbooksPane) rebuild() {
	p.listing, p.read = libraryListing{}, true
	p.libraryReads++

	if lib := p.s.Workspace.Library(); lib != nil {
		p.listing = readLibrary(lib, p.budget)
		// ⌘1–⌘9 then number the queries this read shows.
		lib.Invalidate()
	}

	p.show()
	p.dropLeftStatuses()
}

// show rebuilds the tree from the last library listing, through the
// filter; it reads nothing from disk.
func (p *WorkbooksPane) show() {
	// A row the user selected in the focused tree survives the reload.
	kept := uint64(0)
	if p.Outline.Focused() {
		kept = p.Outline.Selected()
	}

	p.roots, p.kids, p.notes, p.nodes = nil, map[uint64][]uint64{}, map[uint64][]uint64{}, map[uint64]wbNode{}
	p.loadErr = p.addListing(p.listing)
	p.addDraft()

	if p.filter == "" {
		for path, id := range p.ids {
			if _, ok := p.nodes[id]; !ok {
				delete(p.ids, path)
			}
		}
	}

	p.rebuildTables()
	p.reloadOutline(0)

	prevExpanding := p.expanding
	p.expanding = true
	for _, id := range p.roots {
		if n, ok := p.nodes[id]; !ok || n.workbook == nil || !slices.Contains(p.collapsed, n.workbook.Name) {
			p.Outline.Expand(id, false)
		}
	}

	for role := range tableGroupIDs {
		p.expandTableGroup(role)
	}
	p.expanding = prevExpanding

	if kept != 0 && p.Outline.Selected() != kept {
		p.selecting = true
		p.Outline.Select(kept)
		p.selecting = false
	}

	p.selectCurrent()
}

// setCollapsed records a workbook or a table group row being folded or
// opened.
func (p *WorkbooksPane) setCollapsed(id uint64, collapsed bool) {
	if p.setTableFolded(id, collapsed) {
		return
	}

	n, ok := p.nodes[id]
	if !ok || n.workbook == nil || slices.Contains(p.collapsed, n.workbook.Name) == collapsed {
		return
	}

	if collapsed {
		p.collapsed = append(p.collapsed, n.workbook.Name)
		slices.Sort(p.collapsed)
	} else {
		p.collapsed = slices.DeleteFunc(p.collapsed, func(w string) bool { return w == n.workbook.Name })
	}

	p.s.recordWorkbooksExpansion()
}

// A libraryListing is one read of the library for the tree: the
// workbooks read, in order, and what was left out.
type libraryListing struct {
	root      string
	truncated bool // the library folder is over limit entries
	limit     int  // the library's folder limit (store.Library.FolderLimit)
	workbooks []workbookListing
	skipped   int   // workbooks left unread past budget
	budget    int   // the folder entries the read could take
	err       error // the read that failed (the workbooks before it are kept)
}

type workbookListing struct {
	workbook store.Workbook
	store.Listing
}

// readLibrary reads the library for the tree. It stops reading workbooks
// once budget folder entries were read; each workbook costs the entries
// its folder holds, at least 1.
func readLibrary(lib *store.Library, budget int) libraryListing {
	out := libraryListing{root: lib.Root, limit: lib.FolderLimit(), budget: budget}

	wbs, truncated, err := lib.Workbooks()
	if err != nil {
		out.err = err

		return out
	}

	out.truncated = truncated
	read := 0

	for i, w := range wbs {
		if read >= budget {
			out.skipped = len(wbs) - i

			break
		}

		ls, err := lib.List(w.Name)
		if err != nil {
			out.err = err

			break
		}

		out.workbooks = append(out.workbooks, workbookListing{workbook: w, Listing: ls})
		read += max(ls.Entries, 1)
	}

	return out
}

// addListing shows a library listing through the filter, with a note for
// each cut: a workbook or library folder over the library's folder limit,
// and the workbooks past the budget. It returns the listing's read error.
func (p *WorkbooksPane) addListing(l libraryListing) error {
	if l.truncated {
		p.addNote(0, nil, l.root+"\x00note", "Only "+app.CountInt(int64(l.limit))+" folders of the library are read",
			"The library folder holds more than "+app.CountInt(int64(l.limit))+" entries; workbooks past them are not listed. "+
				"Which ones are read follows the folder's order on disk, not their names.")
	}

	for _, wl := range l.workbooks {
		p.addWorkbook(wl)
	}

	if l.skipped > 0 {
		title := app.CountInt(int64(l.skipped)) + " more workbooks are not listed"
		if l.skipped == 1 {
			title = "1 more workbook is not listed"
		}

		p.addNote(0, nil, l.root+"\x00budget", title,
			"The Workbooks tree reads at most "+app.CountInt(int64(l.budget))+" files across the workbook folders. "+
				"Use Show Library in Finder to see the rest.")
	}

	return l.err
}

// addWorkbook shows a workbook and its queries that pass the filter, with
// a note when its folder is over the library's folder limit.
func (p *WorkbooksPane) addWorkbook(wl workbookListing) {
	w := wl.workbook
	wid := p.id(w.Path)
	wbMatch := p.matches(w.Name)

	for _, q := range wl.Queries {
		if !wbMatch && !p.matches(q.Name) {
			continue
		}

		qid := p.id(q.Path)
		p.nodes[qid] = wbNode{query: &q}
		p.kids[wid] = append(p.kids[wid], qid)
	}

	if !wbMatch && len(p.kids[wid]) == 0 {
		return
	}

	p.nodes[wid] = wbNode{workbook: &w}
	p.roots = append(p.roots, wid)

	if wl.Truncated {
		p.addNote(wid, &w, w.Path+"\x00note", "Only "+app.CountInt(int64(wl.Limit))+" files of this folder are read",
			"The folder holds more than "+app.CountInt(int64(wl.Limit))+" files; queries past them are not listed, "+
				"and ⌘1–⌘9 count only the listed ones. Which ones are read follows the folder's order on disk, not their names. "+
				"Move queries into other workbooks to list them all.")
	}
}

// addDraft shows the window's open draft (Open Job) in italics after the
// queries of its workbook, and its workbook in italics after the others
// while that does not exist yet. The filter applies as to queries.
func (p *WorkbooksPane) addDraft() {
	d, ok := p.s.Workspace.Draft()
	if !ok || !p.matches(d.Name) && !p.matches(d.Workbook) {
		return
	}

	wbPath := filepath.Dir(d.Path)
	wid := p.id(wbPath)

	if _, listed := p.nodes[wid]; !listed {
		w := store.Workbook{Name: d.Workbook, Path: wbPath}
		lib := p.s.Workspace.Library()
		p.nodes[wid] = wbNode{workbook: &w, draft: lib == nil || !lib.WorkbookExists(d.Workbook)}
		p.roots = append(p.roots, wid)
	}

	q := store.Query{Name: d.Name, Path: d.Path, Workbook: d.Workbook}
	qid := p.id(q.Path)
	p.nodes[qid] = wbNode{query: &q, draft: true}
	p.kids[wid] = append(p.kids[wid], qid)
}

// addNote adds a note row under parent (0: the root), after its other
// rows; of is the parent's workbook (nil at the root). key gives the row a
// stable ID across rebuilds.
func (p *WorkbooksPane) addNote(parent uint64, of *store.Workbook, key, title, tip string) {
	id := p.id(key)
	p.nodes[id] = wbNode{note: &appkit.OutlineCell{Title: title, Symbol: "exclamationmark.triangle", ToolTip: tip, Secondary: true}, noteOf: of}
	p.notes[parent] = append(p.notes[parent], id)
}

// Notes lists the titles of a workbook's note rows, or the root's for ""
// (tests and smoke checks).
func (p *WorkbooksPane) Notes(workbook string) []string {
	parent := uint64(0)

	if workbook != "" {
		parent = ^uint64(0)

		for _, id := range p.roots {
			if p.nodes[id].workbook.Name == workbook {
				parent = id
			}
		}
	}

	var out []string
	for _, id := range p.notes[parent] {
		out = append(out, p.nodes[id].note.Title)
	}

	return out
}

func (p *WorkbooksPane) matches(text string) bool {
	return p.filter == "" || strings.Contains(strings.ToLower(text), p.filter)
}

func (p *WorkbooksPane) scheduleSelectCurrent() {
	if p.selectPending {
		return
	}

	p.selectPending = true

	p.s.main(func() {
		p.selectPending = false
		p.selectCurrent()
	})
}

// selectCurrent selects the open document's row, with the tree's native
// selection: the open query. Nothing is selected when that row is hidden
// (folded, filtered out) or when a job document is open. It does not switch documents (the row is already open).
//
// It leaves the tree alone when the open row is already selected (no
// scroll on every edit report or save), and while the tree has focus with
// a row selected: the user may have picked a workbook (F2, New Query
// target). OnBlur reselects afterwards.
func (p *WorkbooksPane) selectCurrent() {
	id, ok := p.currentRow()
	sel := p.Outline.Selected()

	if ok && sel == id || sel != 0 && p.Outline.Focused() {
		return
	}

	p.selecting = true
	defer func() { p.selecting = false }()

	if !ok || !p.Outline.Select(id) {
		p.Outline.Deselect()
	}
}

// currentRow is the tree item of the open document, a draft's included.
func (p *WorkbooksPane) currentRow() (uint64, bool) {
	if d, ok := p.s.Workspace.Draft(); ok {
		return p.ID(d.Path)
	}

	return p.ID(p.s.Workspace.Tab().File)
}

// DraftRow reports whether the open draft has a row in the tree and
// whether that row and its workbook's are drawn in italics (smoke
// checks).
func (p *WorkbooksPane) DraftRow() (shown, italic, workbookItalic bool) {
	d, ok := p.s.Workspace.Draft()
	if !ok {
		return false, false, false
	}

	qid, ok := p.ID(d.Path)
	if !ok {
		return false, false, false
	}

	italic, shown = p.Outline.TitleItalic(qid)
	wbItalic, _ := p.Outline.TitleItalic(p.ids[filepath.Dir(d.Path)])

	return shown, italic, wbItalic
}

// Workbooks returns the listed workbooks; Queries a workbook's queries
// (smoke checks).
func (p *WorkbooksPane) Workbooks() []string {
	var out []string
	for _, id := range p.roots {
		out = append(out, p.nodes[id].workbook.Name)
	}

	return out
}

// Queries lists the shown query names of a workbook (smoke checks).
func (p *WorkbooksPane) Queries(workbook string) []string {
	var out []string

	for _, id := range p.roots {
		if p.nodes[id].workbook.Name != workbook {
			continue
		}

		for _, q := range p.kids[id] {
			out = append(out, p.nodes[q].query.Name)
		}
	}

	return out
}

// ID returns the tree item of a workbook or query path (smoke checks).
func (p *WorkbooksPane) ID(path string) (uint64, bool) {
	id, ok := p.ids[path]
	if _, shown := p.nodes[id]; !shown {
		return 0, false
	}

	return id, ok
}

// SelectedQuery returns the query selected in the tree (smoke checks).
func (p *WorkbooksPane) SelectedQuery() (store.Query, bool) {
	n, ok := p.nodes[p.Outline.Selected()]
	if !ok || n.query == nil {
		return store.Query{}, false
	}

	return *n.query, true
}

// SelectedWorkbook is the workbook of the selection, or of the open query.
func (p *WorkbooksPane) SelectedWorkbook() string {
	if n, ok := p.nodes[p.Outline.Selected()]; ok {
		if n.workbook != nil {
			return n.workbook.Name
		}

		if n.query != nil {
			return n.query.Workbook
		}

		if n.noteOf != nil {
			return n.noteOf.Name
		}
	}

	if w := p.s.Workspace.Workbook(); w != "" {
		return w
	}

	if len(p.roots) > 0 {
		return p.nodes[p.roots[0]].workbook.Name
	}

	return ""
}

// onSelect opens a query when it is selected (one click, like a file
// browser); selecting the open query again does nothing.
func (p *WorkbooksPane) onSelect(id uint64) {
	if p.tableSelect(id) || p.selecting {
		return
	}

	if n, ok := p.nodes[id]; ok && n.query != nil && !n.draft && n.query.Path != p.s.Workspace.Tab().File {
		p.s.OpenLibraryQuery(n.query.Path)
	}
}

// onKey renames the selected workbook or query on F2.
func (p *WorkbooksPane) onKey(id uint64, key appkit.Key) bool {
	if !key.Plain(appkit.KeyF2) {
		return false
	}

	n, ok := p.nodes[id]
	if !ok {
		return false
	}

	// Ask after the key event is handled (the prompt is modal).
	switch {
	case n.draft && n.query != nil:
		p.s.main(p.s.renameDraft)
	case n.draft:
		return false // a placeholder workbook: nothing to rename yet
	case n.workbook != nil:
		w := *n.workbook
		p.s.main(func() { p.s.RenameWorkbook(w) })
	case n.query != nil:
		q := *n.query
		p.s.main(func() { p.s.RenameQuery(q) })
	default:
		return false
	}

	return true
}

func (p *WorkbooksPane) open(id uint64) {
	p.tableActivate(id)
}

func (p *WorkbooksPane) menu(id uint64) []appkit.MenuItem {
	lib := p.s.Workspace.Library()
	newWorkbook := appkit.MenuItem{Title: "New Workbook", Symbol: "folder.badge.plus", Run: p.s.NewWorkbook}
	refresh := appkit.MenuItem{Title: "Refresh", Symbol: "arrow.clockwise", Run: p.Reload}

	if items, ok := p.tableMenu(id); ok {
		return items
	}

	n, ok := p.nodes[id]
	if ok && n.noteOf != nil {
		n = wbNode{workbook: n.noteOf} // a workbook's note acts for it
	}

	switch {
	case ok && n.query != nil && n.draft:
		return []appkit.MenuItem{
			{Title: "Keep", Symbol: "square.and.arrow.down", Run: func() { p.s.keepDraft("") }},
			{Title: "Rename…", Symbol: "pencil", Run: p.s.renameDraft},
			{},
			{Title: "Discard", Symbol: "trash", Run: p.s.discardDraft},
		}
	case ok && n.workbook != nil && n.draft:
		return []appkit.MenuItem{newWorkbook, refresh}
	case ok && n.workbook != nil:
		w := *n.workbook

		return []appkit.MenuItem{
			{Title: "New Query", Symbol: "square.and.pencil", Run: func() { p.s.NewQueryIn(w.Name) }},
			{},
			{Title: "Rename…", Symbol: "pencil", Run: func() { p.s.RenameWorkbook(w) }},
			{Title: "Show in Finder", Symbol: "folder", Run: func() { appkit.RevealInFinder(w.Path) }},
			{},
			{Title: "Move to Trash…", Symbol: "trash", Run: func() { p.s.TrashWorkbook(w) }},
			{},
			newWorkbook, refresh,
		}
	case ok && n.query != nil:
		return p.queryMenu(*n.query)
	}

	return []appkit.MenuItem{
		newWorkbook, refresh,
		{Title: "Show Library in Finder", Symbol: "folder", Run: func() {
			if lib != nil {
				appkit.RevealInFinder(lib.Root)
			}
		}},
	}
}

type workbooksSource struct{ p *WorkbooksPane }

func (s workbooksSource) Children(parent uint64) []uint64 {
	p := s.p

	if parent == 0 {
		return slices.Concat(p.roots, p.notes[0], tableGroupIDs[:])
	}

	if ids, ok := p.tableChildren(parent); ok {
		return ids
	}

	if len(p.notes[parent]) == 0 {
		return p.kids[parent]
	}

	return slices.Concat(p.kids[parent], p.notes[parent])
}

func (s workbooksSource) Expandable(id uint64) bool {
	if exp, ok := s.p.tableExpandable(id); ok {
		return exp
	}

	n, ok := s.p.nodes[id]

	return ok && n.workbook != nil
}

func (s workbooksSource) Cell(id uint64) appkit.OutlineCell {
	p := s.p

	if cell, ok := p.tableCell(id); ok {
		return cell
	}

	n, ok := p.nodes[id]

	switch {
	case ok && n.workbook != nil && n.draft:
		return appkit.OutlineCell{Title: n.workbook.Name, Symbol: "folder", Italic: true, ToolTip: draftWorkbookTip}
	case ok && n.workbook != nil:
		return appkit.OutlineCell{Title: n.workbook.Name, Symbol: "folder", ToolTip: n.workbook.Path}
	case ok && n.query != nil && n.draft:
		return appkit.OutlineCell{Title: n.query.Name, Symbol: "doc.text", Italic: true, ToolTip: draftTip}
	case ok && n.query != nil:
		sym, tip := p.s.queryStatusCell(n.query.Path)

		return appkit.OutlineCell{Title: n.query.Name, Symbol: sym, ToolTip: p.s.queryTip(*n.query) + tip}
	case ok && n.note != nil:
		return *n.note
	}

	return appkit.OutlineCell{}
}

// Tooltips of the open draft's row and its placeholder workbook's.
const (
	draftTip         = "Not saved yet: edit, save or run it to keep it."
	draftWorkbookTip = "Created when the query in it is kept."
)

// queryTip describes a query file for its tooltip (path and last run).
func (s *Shell) queryTip(q store.Query) string {
	tip := q.Workbook + "/" + filepath.Base(q.Path)

	if !q.Modified.IsZero() {
		tip += "\nEdited " + q.Modified.Local().Format("2006-01-02 15:04")
	}

	if last, ok := s.lastRuns[q.Path]; ok {
		tip += "\nLast run " + last.Started.Local().Format("2006-01-02 15:04") + " · " + last.State
	}

	return tip
}

// --- Shell actions ---------------------------------------------------------

// OpenLibraryQuery switches the editor to a library query (the current one
// is saved first). The open query only gets the focus.
func (s *Shell) OpenLibraryQuery(path string) {
	if s.isOpenQuery(path) {
		s.Editor.Focus()

		return
	}

	if _, err := s.Workspace.Switch(path); err != nil {
		s.fail("", err)

		return
	}

	s.showLibraryDocument()
}

func (s *Shell) showLibraryDocument() {
	s.showDocument()
	s.updateTitle()
	s.Workbooks.selectCurrent()
	s.Runs.Reload()
}

// NewQuery creates Untitled-N in the selected workbook (⌘N).
func (s *Shell) NewQuery() { s.NewQueryIn(s.Workbooks.SelectedWorkbook()) }

// NewQueryIn creates Untitled-N in a workbook, opens it and shows it in
// the Workbooks tree.
func (s *Shell) NewQueryIn(workbook string) {
	if s.createQuery(workbook, "", "", "") {
		s.SelectSidebar(SidebarWorkbooks)
	}
}

// QueryInNewQuery creates Untitled-N holding the Query template of a
// table (⌘-click on it) in the selected workbook and opens it. The
// sidebar stays as it is, so the user can ⌘-click one table after another.
func (s *Shell) QueryInNewQuery(info app.ObjectInfo) {
	s.createQuery(s.Workbooks.SelectedWorkbook(), "", selectStar(info), "")
}

// createQuery creates a query holding text in a workbook, or in a new
// workbook when none is given, and opens it with the editor focused; it
// reports whether it did. The query is Untitled-N when name is "", else
// name, with -2, -3, … when taken (Workspace.NewNamedQuery, which removes
// a file it cannot open). It leaves the sidebar to the caller. A failure
// shows as an error, with what ("" for none) as its context.
func (s *Shell) createQuery(workbook, name, text, what string) bool {
	lib := s.Workspace.Library()
	if lib == nil {
		return false
	}

	if workbook == "" {
		w, err := lib.CreateWorkbook("", time.Now())
		if err != nil {
			s.fail(what, err)

			return false
		}

		workbook = w.Name
	}

	// The open draft's workbook may not exist yet (its placeholder row).
	if d, ok := s.Workspace.Draft(); ok && d.Workbook == workbook {
		if err := s.Workspace.EnsureDraftWorkbook(time.Now()); err != nil {
			s.fail(what, err)

			return false
		}
	}

	var err error
	if name == "" {
		_, err = s.Workspace.NewQuery(workbook, text)
	} else {
		_, err = s.Workspace.NewNamedQuery(workbook, name, text)
	}

	if err != nil {
		s.fail(what, err)

		return false
	}

	s.showDocument()
	s.updateTitle()
	s.Workbooks.rebuild()
	s.libraryEdited(nil)
	s.Runs.Reload()
	s.Editor.Focus()

	return true
}

// NewWorkbook creates workbook-YYYY-MM-DD with its first query.
func (s *Shell) NewWorkbook() {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	w, err := lib.CreateWorkbook("", time.Now())
	if err != nil {
		s.fail("", err)

		return
	}

	s.NewQueryIn(w.Name)
}

// RenameWorkbook asks for a new workbook name.
func (s *Shell) RenameWorkbook(w store.Workbook) {
	name, ok := s.prompt("Rename Workbook", "", w.Name)
	if ok {
		s.RenameWorkbookTo(w, name)
	}
}

// RenameWorkbookTo renames a workbook folder, following the open query.
func (s *Shell) RenameWorkbookTo(w store.Workbook, name string) {
	name = strings.TrimSpace(name)

	nw, err := s.Workspace.Library().RenameWorkbook(w.Name, name)
	if err != nil {
		s.failText(renameError(err))

		return
	}

	// A run of one of its queries ends on the query's new path.
	if qs := s.queryStatus(); qs != nil {
		qs.MovedDir(w.Path, nw.Path)
	}

	// Every window with a query of the workbook open follows it.
	follow := func(o *Shell) {
		if q, ok := o.Workspace.CurrentQuery(); ok && q.Workbook == w.Name {
			o.Workspace.Relink(q, store.Query{Name: q.Name, Workbook: nw.Name, Path: filepath.Join(nw.Path, filepath.Base(q.Path))})
		}
	}

	follow(s)
	s.afterLibraryChange(follow)
}

// RenameQuery asks for a new query name (without .sql).
func (s *Shell) RenameQuery(q store.Query) {
	name, ok := s.prompt("Rename Query", "", q.Name)
	if ok {
		s.MoveQuery(q, q.Workbook, name)
	}
}

// MoveQuery renames and/or moves a query, following it if it is open.
func (s *Shell) MoveQuery(q store.Query, workbook, name string) {
	if s.Workspace.Tab().File == q.Path && s.Workspace.Dirty() {
		_ = s.Workspace.Save()
	}

	// The sidecar moves with the query; what is kept for it follows.
	var nq store.Query

	err := s.Workspace.Sidecars().Move(q.Path, func() (string, error) {
		var err error
		nq, err = s.Workspace.Library().MoveQuery(q, workbook, name)

		return nq.Path, err
	})
	if err != nil {
		s.failText(renameError(err))

		return
	}

	follow := func(o *Shell) { o.Workspace.Relink(q, nq) } // only the window showing q moves

	if qs := s.queryStatus(); qs != nil {
		qs.Moved(q.Path, nq.Path)
	}

	follow(s)
	s.afterLibraryChange(follow)
}

// DuplicateQuery copies a query next to itself, with its sidecar
// (column styles and chart picks, pending changes included).
func (s *Shell) DuplicateQuery(q store.Query) {
	err := s.Workspace.Sidecars().Copy(q.Path, func() error {
		_, err := s.Workspace.Library().DuplicateQuery(q)

		return err
	})
	if err != nil {
		s.fail("", err)

		return
	}

	s.afterLibraryChange(nil)
}

// queryDocKeys resolves each query path to its stable document key (file ID)
// before the file is moved to the Trash, checking open windows first to avoid
// unnecessary disk reads.
func (s *Shell) queryDocKeys(paths ...string) []string {
	if len(paths) == 0 {
		return nil
	}

	openIDs := make(map[string]string, len(s.windows))
	for _, w := range s.windows {
		if f := w.Workspace.Tab().File; f != "" {
			if id := w.Workspace.FileID(); id != "" {
				openIDs[f] = id
			}
		}
	}

	keys := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))

	add := func(id string) {
		if id == "" {
			return
		}

		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			keys = append(keys, id)
		}
	}

	for _, path := range paths {
		if id, ok := openIDs[path]; ok {
			add(id)

			continue
		}

		if meta, _, err := store.ReadQuery(path); err == nil && meta.ID != "" {
			add(meta.ID)
		}
	}

	return keys
}

// forgetTrashedQueries cancels and forgets parked/active runs and active
// Compose sessions for trashed queries across every window sharing s's library.
func (s *Shell) forgetTrashedQueries(keys []string) {
	if len(keys) == 0 {
		return
	}

	lib := s.Workspace.Library()
	for _, w := range s.windows {
		if w != s && (lib == nil || w.Workspace.Library() != lib) {
			continue
		}

		w.forgetQueryPanes(keys...)
		w.closeComposeDocs(keys...)
	}
}

// TrashQuery moves a query to the Trash; the open query is replaced by
// another one in its workbook (or a new one).
func (s *Shell) TrashQuery(q store.Query) {
	keys := s.queryDocKeys(q.Path)

	err := s.Workspace.Sidecars().Remove(q.Path, func() error {
		for _, f := range store.TrashQueryFiles(q.Path) { // the query first
			if err := appkit.Trash(f); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		s.fail("", err)

		return
	}

	s.forgetTrashedQueries(keys)

	if s.Workspace.Tab().File == q.Path {
		s.openAfterRemoval(q.Workbook)
	}

	s.status("Moved “" + q.Name + "” to the Trash.")
	s.afterLibraryChange(func(o *Shell) {
		if o.Workspace.Tab().File == q.Path {
			o.openAfterRemoval(q.Workbook)
		}
	})
}

// trashWorkbookDetail is the Move to Trash confirmation's detail for a
// workbook's listing; a listing cut at its limit does not know the count,
// so it gives the bound (of files: subfolders count too).
func trashWorkbookDetail(ls store.Listing) string {
	goes := app.CountInt(int64(len(ls.Queries))) + " queries go with it."
	if ls.Truncated {
		goes = "More than " + app.CountInt(int64(ls.Limit)) + " files go with it."
	}

	return goes + " You can restore it from the Trash."
}

// TrashWorkbook moves a workbook folder to the Trash (after confirming).
func (s *Shell) TrashWorkbook(w store.Workbook) {
	ls, _ := s.Workspace.Library().List(w.Name)
	qs := ls.Queries

	if !s.opts.Deterministic && appkit.Confirm("Move “"+w.Name+"” to the Trash?",
		trashWorkbookDetail(ls), "Move to Trash", "Cancel") != appkit.AlertFirst {
		return
	}

	paths := make([]string, 0, len(qs)+len(s.windows))
	for _, q := range qs {
		paths = append(paths, q.Path)
	}

	lib := s.Workspace.Library()
	for _, win := range s.windows {
		if win != s && (lib == nil || win.Workspace.Library() != lib) {
			continue
		}

		if q, ok := win.Workspace.CurrentQuery(); ok && q.Workbook == w.Name {
			paths = append(paths, q.Path)
		}
	}

	keys := s.queryDocKeys(paths...)

	if err := s.Workspace.Sidecars().Remove(w.Path, func() error { return appkit.Trash(w.Path) }); err != nil {
		s.fail("", err)

		return
	}

	s.forgetTrashedQueries(keys)

	if q, ok := s.Workspace.CurrentQuery(); ok && q.Workbook == w.Name || s.Workspace.Tab().File == "" {
		s.openAfterRemoval("")
	}

	s.afterLibraryChange(func(o *Shell) {
		if q, ok := o.Workspace.CurrentQuery(); ok && q.Workbook == w.Name {
			o.openAfterRemoval("")
		}
	})
}

// openAfterRemoval opens the first query of a workbook (or anywhere), or
// creates one, after the open query was removed.
func (s *Shell) openAfterRemoval(workbook string) {
	lib := s.Workspace.Library()

	wbs, _, _ := lib.Workbooks()
	for _, w := range wbs {
		if workbook != "" && w.Name != workbook {
			continue
		}

		if qs, _, _ := lib.Queries(w.Name); len(qs) > 0 {
			s.openWithoutSaving(qs[0].Path)

			return
		}
	}

	if workbook != "" {
		s.NewQueryIn(workbook)

		return
	}

	if len(wbs) > 0 {
		s.NewQueryIn(wbs[0].Name)

		return
	}

	s.NewWorkbook()
}

// openWithoutSaving opens a query when the open file no longer exists.
func (s *Shell) openWithoutSaving(path string) {
	if _, err := s.Workspace.Open(path); err != nil {
		s.fail("", err)

		return
	}

	s.showDocument()
	s.updateTitle()
	s.Runs.Reload()
}

// afterLibraryChange shows a change s made to its library, and passes it
// to the other windows on that library with follow (see libraryEdited).
func (s *Shell) afterLibraryChange(follow func(o *Shell)) {
	s.updateTitle()
	s.Workbooks.rebuild()
	s.libraryEdited(follow)
}

func renameError(err error) string {
	switch {
	case errors.Is(err, store.ErrExists):
		return "An item with that name already exists."
	case errors.Is(err, store.ErrBadName):
		return "Names can't be empty, start with a dot, or contain / or :."
	}

	return err.Error()
}

func (p *WorkbooksPane) moveMenuItems(q store.Query) []appkit.MenuItem {
	var moves []appkit.MenuItem

	if p.read {
		for _, wl := range p.listing.workbooks {
			if wl.workbook.Name != q.Workbook {
				to := wl.workbook.Name
				moves = append(moves, appkit.MenuItem{Title: to, Run: func() { p.s.MoveQuery(q, to, q.Name) }})
			}
		}

		return moves
	}

	if lib := p.s.Workspace.Library(); lib != nil {
		if wbs, _, err := lib.Workbooks(); err == nil {
			for _, w := range wbs {
				if w.Name != q.Workbook {
					to := w.Name
					moves = append(moves, appkit.MenuItem{Title: to, Run: func() { p.s.MoveQuery(q, to, q.Name) }})
				}
			}
		}
	}

	return moves
}

func (p *WorkbooksPane) runQueryFromMenu(q store.Query) {
	if p.s.runBlocked() {
		return
	}

	if p.s.Workspace.Tab().File == q.Path {
		p.s.RunFileSQL(p.s.Workspace.Tab().SQL, q.Path)

		return
	}

	path := q.Path
	go func() {
		if _, body, err := store.ReadQuery(path); err == nil {
			p.s.main(func() {
				if !p.s.runBlocked() {
					p.s.RunFileSQL(body, path)
				}
			})
		}
	}()
}

// queryMenu is the context menu of a library query.
func (p *WorkbooksPane) queryMenu(q store.Query) []appkit.MenuItem {
	moves := p.moveMenuItems(q)

	items := []appkit.MenuItem{
		{Title: "Open", Symbol: "doc.text", Run: func() { p.s.OpenLibraryQuery(q.Path) }},
		{Title: "Run", Symbol: "play.fill", Run: func() { p.runQueryFromMenu(q) }},
		{},
		{Title: "Rename…", Symbol: "pencil", Run: func() { p.s.RenameQuery(q) }},
		{Title: "Duplicate", Symbol: "plus.square.on.square", Run: func() { p.s.DuplicateQuery(q) }},
		p.snapshotsItem(q),
	}

	if len(moves) > 0 {
		items = append(items, appkit.MenuItem{Title: "Move to", Symbol: "arrow.right.doc.on.clipboard", Submenu: &appkit.Menu{Title: "Move to", Items: moves}})
	}

	return append(items,
		appkit.MenuItem{},
		appkit.MenuItem{Title: "Show in Finder", Symbol: "folder", Run: func() { appkit.RevealInFinder(q.Path) }},
		appkit.MenuItem{Title: "Copy Path", Symbol: "link", Run: func() { appkit.CopyToPasteboard(q.Path) }},
		appkit.MenuItem{Title: "Copy Contents", Symbol: "doc.on.doc", Run: func() { p.s.CopyQueryContents(q.Path) }},
		appkit.MenuItem{},
		appkit.MenuItem{Title: "Move to Trash", Symbol: "trash", Run: func() { p.s.TrashQuery(q) }},
	)
}

// CopyQueryContents copies a query's SQL (without the file header). For the
// open query it first collects keystrokes still in the editor's debounce,
// giving up after quitFlushTimeout.
func (s *Shell) CopyQueryContents(path string) {
	copyText := func() {
		sql, err := s.Workspace.QueryText(path)
		if err != nil {
			s.fail("", err)

			return
		}

		appkit.CopyToPasteboard(sql)
	}

	if path != s.Workspace.Tab().File {
		copyText()

		return
	}

	s.afterEditorReports(copyText)
}

// QueryMenu returns a library query's context menu (smoke checks).
func (p *WorkbooksPane) QueryMenu(path string) []appkit.MenuItem {
	if lib := p.s.Workspace.Library(); lib != nil {
		if q, ok := lib.Find(path); ok {
			return p.queryMenu(q)
		}
	}

	return nil
}

// setShortcutTips shows the keymap's shortcuts in the buttons' tooltips.
func (p *WorkbooksPane) setShortcutTips() {
	objc.Msg(p.newWorkbookBtn, "setToolTip:", objc.String(p.s.shortcutTip("New Workbook", "bqui.newWorkbook")))
	objc.Msg(p.newQueryBtn, "setToolTip:", objc.String(p.s.shortcutTip("New Query", "bqui.newQuery")))
}
