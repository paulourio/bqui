//go:build darwin

package ui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Folders and queries get stable tree IDs per path (so selection and expansion
// survive reloads); the table groups use fixed IDs above them (see
// doctables_darwin.go).

// A wbNode is a folder (possibly a compacted chain "a/b/c"), a query, or a
// note saying the tree lists less than the folder holds (exactly one of
// workbook, query or note is set). A note under a folder stands for it
// (noteOf) as a target: ⌘N, its context menu.
type wbNode struct {
	// workbook is the leaf (deepest) folder represented by this row (e.g.
	// Name: "a/b/c", Path: "<root>/a/b/c"). New Query, New Folder…, Show in
	// Finder, Rename… (renaming leaf "c") and drops onto the row target it.
	workbook *store.Workbook
	// topWorkbook is the shallowest folder represented by this row ("a" for a
	// compacted "a/b/c" row, equal to *workbook otherwise). Dragging the row or
	// moving it to the Trash acts on topWorkbook.
	topWorkbook store.Workbook
	folderLabel string // "c" normally, or "a/b/c" when compacted
	parentRel   string // parent RelDir containing topWorkbook or query ("" at root)
	diskName    string // on-disk entry name inside parentRel ("a" or "stem.sql")

	query  *store.Query
	note   *appkit.OutlineCell
	noteOf *store.Workbook
	// draft marks the open draft's row (query) and its placeholder folder
	// (workbook), which exist only in this window, in italics.
	draft bool
}

// maxTreeEntries is the most folder entries (of every kind, not only queries)
// one recursive scan of the folder tree takes before it stops entering more
// subfolders: the same budget as fsbound.DefaultLimits.
const (
	maxTreeEntries       = 20_000
	maxExpandedUI        = 256
	maxMoveMenuLocations = 100
	asyncFastWait        = 5 * time.Millisecond
)

// WorkbooksPane is the Queries folder tree, plus the Destination Tables,
// Referenced Tables and Temp Tables groups of the open query.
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

	ids      map[string]uint64 // path → id
	nodes    map[uint64]wbNode
	parentOf map[uint64]uint64 // child id → parent folder id (0: root)
	next     uint64
	roots    []uint64
	kids     map[uint64][]uint64
	notes    map[uint64][]uint64 // parent (0: the root) → note rows, after its other rows
	loadErr  error

	tree       store.Tree // the last recursive scan, which the filter narrows
	read       bool       // tree holds a scan
	scanGen    uint64     // coalesces background scans on activation
	scanCancel context.CancelFunc

	tables docTables

	libraryReads int // scans applied to the tree (tests)

	// budget is the folder entries one read of the library may take:
	// maxTreeEntries, lowered by tests to cross it with a few files.
	budget int

	newWorkbookBtn, newQueryBtn objc.ID

	// expanded lists the folder RelDirs the user expanded (folders start
	// collapsed except these and the open query's ancestors).
	expanded        []string
	lastExpandedDoc string
}

func newWorkbooksPane(s *Shell) *WorkbooksPane {
	p := &WorkbooksPane{
		s: s, ids: map[string]uint64{}, nodes: map[uint64]wbNode{},
		parentOf: map[uint64]uint64{}, kids: map[uint64][]uint64{},
		budget: maxTreeEntries,
	}

	p.Outline = appkit.NewOutline(workbooksSource{p}, appkit.OutlineOptions{
		OnSelect:            p.onSelect,
		PersistentSelection: true,
		OnDoubleClick:       func(id uint64) { p.s.main(func() { p.open(id) }) },
		Menu:                p.menu,
		OnKey:               p.onKey,
		OnExpand:            func(id uint64) { p.setExpanded(id, true) },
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
			p.setExpanded(id, false)

			if !p.tables.reloading {
				p.scheduleSelectCurrent()
			}
		},
		// The user may select a folder (Return/F2, New Query target) while
		// the tree has focus; afterwards the open query is selected.
		OnBlur: p.selectCurrent,
		Copy:   p.copyText,
		// Table rows drag what they copy, ⌘-click opens a query for them;
		// folders and queries drag locally to move or reorder.
		DragText:       p.copyText,
		DragItem:       p.canDragItem,
		SpringLoad:     p.canSpringLoad,
		ValidateDrop:   p.validateDrop,
		AcceptDrop:     p.acceptDrop,
		OnCommandClick: p.tableCommandClick,
	})
	p.initTables()

	search := appkit.NewSearchField("Filter", p.SetFilter)

	newWorkbook := symbolButton("folder.badge.plus", s.shortcutTip("New Folder…", "bqui.newWorkbook"), func() { s.PromptNewFolder("") })
	newQuery := symbolButton("square.and.pencil", "New Query…", s.PromptNewQuery)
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

func (p *WorkbooksPane) cancelScan() {
	p.scanGen++
	if p.scanCancel != nil {
		p.scanCancel()
		p.scanCancel = nil
	}
}

func (p *WorkbooksPane) treeLimits(lib *store.Library) store.TreeLimits {
	return store.TreeLimits{
		MaxEntries:       p.budget,
		MaxDepth:         store.DefaultTreeLimits.MaxDepth,
		MaxFolderEntries: lib.FolderLimit(),
		ModTimes:         true,
	}
}

// Reload rereads the library (dropping its cached listings) and asks for
// the open query's tables again.
func (p *WorkbooksPane) Reload() {
	p.lastExpandedDoc = ""
	if lib := p.s.Workspace.Library(); lib != nil {
		lib.Invalidate()
	}

	p.rebuild()
	p.tables.loader.Refresh()
}

// rebuild rereads the library from disk synchronously (for direct mutations and
// deterministic tests) and shows it.
func (p *WorkbooksPane) rebuild() {
	p.cancelScan()

	var tree store.Tree
	if lib := p.s.Workspace.Library(); lib != nil {
		tree = lib.ReadTree(context.Background(), p.treeLimits(lib))
	}

	p.applyTree(tree)
}

// refreshAsync rescans the folder tree off the main thread, cancelling any
// superseded in-flight scan so repeated app activations never stall AppKit on
// large or cloud-backed directories. Small local folders that finish within
// asyncFastWait land on the next turn of the main loop.
func (p *WorkbooksPane) refreshAsync() {
	p.cancelScan()
	gen := p.scanGen

	lib := p.s.Workspace.Library()
	if lib == nil {
		p.s.main(func() {
			if gen == p.scanGen {
				p.applyTree(store.Tree{})
			}
		})

		return
	}

	lim := p.treeLimits(lib)
	ctx, cancel := context.WithCancel(context.Background())
	p.scanCancel = cancel
	ch := make(chan store.Tree, 1)

	go func() {
		tree := lib.ReadTree(ctx, lim)
		if ctx.Err() != nil {
			return
		}

		ch <- tree
		p.s.main(func() {
			if gen == p.scanGen {
				p.scanCancel = nil
				p.applyTree(tree)
			}
		})
	}()

	p.s.main(func() {
		if gen != p.scanGen {
			return
		}

		select {
		case tree := <-ch:
			p.scanGen++ // mark consumed so the worker's later post is a no-op
			p.scanCancel = nil
			p.applyTree(tree)
		case <-time.After(asyncFastWait):
		}
	})
}

func (p *WorkbooksPane) applyTree(tree store.Tree) {
	p.tree, p.read = tree, true
	p.libraryReads++

	if lib := p.s.Workspace.Library(); lib != nil {
		// ⌘1–⌘9 then number the queries this read shows.
		lib.Invalidate()
	}

	p.show()
	p.dropLeftStatuses()
	p.s.refreshUnified()
}

// show rebuilds the outline from the last scanned tree, through the filter; it
// reads nothing from disk.
func (p *WorkbooksPane) show() {
	// A row the user selected in the focused tree survives the reload.
	kept := uint64(0)
	if p.Outline.Focused() {
		kept = p.Outline.Selected()
	}

	p.ensureActiveAncestorsExpanded()

	p.roots = nil
	p.kids = map[uint64][]uint64{}
	p.notes = map[uint64][]uint64{}
	p.nodes = map[uint64]wbNode{}
	p.parentOf = map[uint64]uint64{}

	p.loadErr = p.addTree(p.filteredTree(p.tree))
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
	p.syncFolderExpansion(p.roots)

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

func (p *WorkbooksPane) ensureActiveAncestorsExpanded() bool {
	if p.s == nil || !p.s.layoutRestored {
		return false
	}

	var curPath, curRel string

	if d, ok := p.s.Workspace.Draft(); ok {
		curPath, curRel = d.Path, d.Workbook
	} else if q, ok := p.s.Workspace.CurrentQuery(); ok {
		curPath, curRel = q.Path, q.Workbook
	}

	if curPath == "" || curPath == p.lastExpandedDoc {
		return false
	}

	p.lastExpandedDoc = curPath
	if curRel != "" && p.rememberExpandedRel(curRel) {
		p.s.recordWorkbooksExpansion()
	}

	return true
}

func (p *WorkbooksPane) rememberExpandedRel(relDir string) bool {
	if relDir == "" {
		return false
	}

	changed := false
	parts := strings.Split(relDir, "/")
	for i := 1; i <= len(parts); i++ {
		prefix := strings.Join(parts[:i], "/")
		if !slices.Contains(p.expanded, prefix) {
			p.expanded = append(p.expanded, prefix)
			changed = true
		}
	}

	if len(p.expanded) > maxExpandedUI {
		p.expanded = slices.Clone(p.expanded[len(p.expanded)-maxExpandedUI:])
		changed = true
	}

	return changed
}

func (p *WorkbooksPane) isFolderNodeExpanded(n wbNode) bool {
	if p.filter != "" || n.draft {
		return true
	}

	if n.workbook == nil {
		return false
	}

	return slices.Contains(p.expanded, n.workbook.Name)
}

func (p *WorkbooksPane) syncFolderExpansion(ids []uint64) {
	for _, id := range ids {
		n, ok := p.nodes[id]
		if !ok || n.workbook == nil {
			continue
		}

		if p.isFolderNodeExpanded(n) {
			p.Outline.Expand(id, false)
			p.syncFolderExpansion(p.kids[id])
		} else if p.Outline.IsExpanded(id) {
			p.Outline.Collapse(id, false)
		}
	}
}

func (p *WorkbooksPane) folderAncestorsOpen(id uint64) bool {
	for cur := p.parentOf[id]; cur != 0; cur = p.parentOf[cur] {
		if !p.Outline.IsExpanded(cur) {
			return false
		}
	}

	return true
}

// setExpanded records a folder or table group row being opened or folded.
func (p *WorkbooksPane) setExpanded(id uint64, open bool) {
	if p.setTableFolded(id, !open) {
		return
	}

	if p.expanding || p.filter != "" || p.tables.reloading {
		return
	}

	n, ok := p.nodes[id]
	if !ok || n.workbook == nil {
		return
	}

	// Collapsing an outer folder causes NSOutlineView to report open nested
	// subfolders as collapsed too; keep their saved state unless the row itself
	// had open ancestors.
	if !open && !p.folderAncestorsOpen(id) {
		return
	}

	rel := n.workbook.Name
	has := slices.Contains(p.expanded, rel)
	if has == open {
		return
	}

	if open {
		p.rememberExpandedRel(rel)
	} else {
		p.expanded = slices.DeleteFunc(p.expanded, func(r string) bool {
			return r == rel || (n.topWorkbook.Name != "" && n.topWorkbook.Name != rel && strings.HasPrefix(r, n.topWorkbook.Name+"/") && strings.HasPrefix(rel, r+"/"))
		})
	}

	p.s.recordWorkbooksExpansion()
}

func (p *WorkbooksPane) rewriteExpandedPrefix(oldRel, newRel string) {
	if oldRel == "" || oldRel == newRel {
		return
	}

	changed := false
	for i, r := range p.expanded {
		switch {
		case r == oldRel:
			p.expanded[i] = newRel
			changed = true
		case strings.HasPrefix(r, oldRel+"/"):
			p.expanded[i] = newRel + strings.TrimPrefix(r, oldRel)
			changed = true
		}
	}

	if changed {
		p.s.recordWorkbooksExpansion()
	}
}

func (p *WorkbooksPane) filteredTree(t store.Tree) store.Tree {
	if p.filter == "" {
		return t
	}

	out := t
	out.Dirs, out.Queries, out.Children = p.filterChildren(t.Dirs, t.Queries, t.Children, false)

	return out
}

func (p *WorkbooksPane) filterChildren(dirs []store.DirNode, queries []store.Query, children []store.TreeChild, ancestorMatched bool) ([]store.DirNode, []store.Query, []store.TreeChild) {
	var outDirs []store.DirNode
	var outQueries []store.Query
	var outChildren []store.TreeChild

	emitDir := func(d store.DirNode) {
		dirMatch := ancestorMatched || p.matches(d.Name) || p.matches(d.RelDir)
		subDirs, subQueries, subChildren := p.filterChildren(d.Dirs, d.Queries, d.Children, dirMatch)
		if !dirMatch && len(subDirs) == 0 && len(subQueries) == 0 {
			return
		}

		nd := d
		nd.Dirs, nd.Queries, nd.Children = subDirs, subQueries, subChildren
		idx := len(outDirs)
		outDirs = append(outDirs, nd)
		outChildren = append(outChildren, store.TreeChild{IsDir: true, Index: idx})
	}

	emitQuery := func(q store.Query) {
		if !ancestorMatched && !p.queryMatches(q) {
			return
		}

		idx := len(outQueries)
		outQueries = append(outQueries, q)
		outChildren = append(outChildren, store.TreeChild{IsDir: false, Index: idx})
	}

	if len(children) == 0 {
		for _, d := range dirs {
			emitDir(d)
		}

		for _, q := range queries {
			emitQuery(q)
		}

		return outDirs, outQueries, outChildren
	}

	for _, c := range children {
		if c.IsDir {
			emitDir(dirs[c.Index])
		} else {
			emitQuery(queries[c.Index])
		}
	}

	return outDirs, outQueries, outChildren
}

func (p *WorkbooksPane) queryMatches(q store.Query) bool {
	if p.matches(q.DisplayTitle()) || p.matches(q.Name) {
		return true
	}

	if q.Workbook != "" {
		return p.matches(q.Workbook+"/"+q.Name) || p.matches(q.Workbook+"/"+q.DisplayTitle())
	}

	return false
}

// addTree populates the outline nodes from t (already narrowed by p.filter),
// compacting single-child folder chains ("a/b/c") that hold no direct queries
// and adding truncation notes where bounds were reached.
func (p *WorkbooksPane) addTree(t store.Tree) error {
	if t.RootTruncated {
		p.addNote(0, nil, t.Root+"\x00note", "Only "+app.CountInt(int64(t.FolderLimit))+" folders of the library are read",
			"The root folder holds more than "+app.CountInt(int64(t.FolderLimit))+" entries; items past them are not listed. "+
				"Which ones are read follows the folder's order on disk, not their names.")
	}

	draftRel := ""
	hasDraft := false
	if d, ok := p.s.Workspace.Draft(); ok {
		draftRel, hasDraft = d.Workbook, true
	}

	p.addLevelChildren(0, "", t.Dirs, t.Queries, t.Children, hasDraft, draftRel)

	if t.SkippedDirs > 0 {
		title := app.CountInt(int64(t.SkippedDirs)) + " more folders are not listed"
		if t.SkippedDirs == 1 {
			title = "1 more folder is not listed"
		}

		p.addNote(0, nil, t.Root+"\x00budget", title,
			"The Queries tree reads at most "+app.CountInt(int64(t.EntryBudget))+" entries across folders. "+
				"Use Show Folder in Finder to see the rest.")
	}

	if t.HitDepthLimit {
		p.addNote(0, nil, t.Root+"\x00depth", "Folders deeper than "+strconv.Itoa(t.MaxDepth)+" levels are not listed",
			"The Queries tree descends at most "+strconv.Itoa(t.MaxDepth)+" folder levels below the opened root folder.")
	}

	return t.Err
}

func (p *WorkbooksPane) addLevelChildren(parentID uint64, parentRel string, dirs []store.DirNode, queries []store.Query, children []store.TreeChild, hasDraft bool, draftRel string) {
	appendChild := func(cid uint64) {
		p.parentOf[cid] = parentID
		if parentID == 0 {
			p.roots = append(p.roots, cid)
		} else {
			p.kids[parentID] = append(p.kids[parentID], cid)
		}
	}

	emitDir := func(d store.DirNode) {
		top := store.Workbook{Name: d.RelDir, Path: d.Path}
		diskName := d.Name
		labels := []string{d.Name}

		cur := d
		for len(cur.Queries) == 0 && len(cur.Dirs) == 1 && !cur.Truncated && (!hasDraft || cur.RelDir != draftRel) {
			cur = cur.Dirs[0]
			labels = append(labels, cur.Name)
		}

		leaf := store.Workbook{Name: cur.RelDir, Path: cur.Path}
		wid := p.id(leaf.Path)
		p.nodes[wid] = wbNode{
			workbook:    &leaf,
			topWorkbook: top,
			folderLabel: strings.Join(labels, "/"),
			parentRel:   parentRel,
			diskName:    diskName,
		}
		appendChild(wid)

		p.addLevelChildren(wid, leaf.Name, cur.Dirs, cur.Queries, cur.Children, hasDraft, draftRel)

		if cur.Truncated {
			p.addNote(wid, &leaf, leaf.Path+"\x00note", "Only "+app.CountInt(int64(cur.Limit))+" files of this folder are read",
				"The folder holds more than "+app.CountInt(int64(cur.Limit))+" files; queries past them are not listed, "+
					"and ⌘1–⌘9 count only the listed ones. Which ones are read follows the folder's order on disk, not their names. "+
					"Move queries into subfolders to list them all.")
		}
	}

	emitQuery := func(q store.Query) {
		qc := q
		qid := p.id(qc.Path)
		p.nodes[qid] = wbNode{
			query:     &qc,
			parentRel: parentRel,
			diskName:  filepath.Base(qc.Path),
		}
		appendChild(qid)
	}

	if len(children) == 0 {
		for _, d := range dirs {
			emitDir(d)
		}

		for _, q := range queries {
			emitQuery(q)
		}

		return
	}

	for _, c := range children {
		if c.IsDir {
			emitDir(dirs[c.Index])
		} else {
			emitQuery(queries[c.Index])
		}
	}
}

// addDraft shows the window's open draft (Open Job) in italics after the
// queries of its folder, and its folder in italics after the others while that
// folder does not exist yet. The filter applies as to queries.
func (p *WorkbooksPane) addDraft() {
	d, ok := p.s.Workspace.Draft()
	if !ok || !p.matches(d.Name) && !p.matches(d.Workbook) {
		return
	}

	q := store.Query{Name: d.Name, Path: d.Path, Workbook: d.Workbook}
	qid := p.id(q.Path)

	if d.Workbook == "" {
		p.nodes[qid] = wbNode{query: &q, draft: true, parentRel: "", diskName: filepath.Base(q.Path)}
		p.parentOf[qid] = 0
		p.roots = append(p.roots, qid)

		return
	}

	wid, listed := p.folderIDByRel(d.Workbook)
	if !listed {
		ancID, ancRel := p.deepestFolderAncestor(d.Workbook)
		relLabel := d.Workbook
		if ancRel != "" {
			relLabel = strings.TrimPrefix(d.Workbook, ancRel+"/")
		}

		firstSeg, _, _ := strings.Cut(relLabel, "/")
		topRel := firstSeg
		if ancRel != "" {
			topRel = ancRel + "/" + firstSeg
		}

		wbPath := filepath.Dir(d.Path)
		topPath := wbPath
		if lib := p.s.Workspace.Library(); lib != nil && lib.Root != "" {
			topPath = filepath.Join(lib.Root, filepath.FromSlash(topRel))
		}

		w := store.Workbook{Name: d.Workbook, Path: wbPath}
		top := store.Workbook{Name: topRel, Path: topPath}
		lib := p.s.Workspace.Library()
		wid = p.id(wbPath)
		p.nodes[wid] = wbNode{
			workbook:    &w,
			topWorkbook: top,
			folderLabel: relLabel,
			parentRel:   ancRel,
			diskName:    firstSeg,
			draft:       lib == nil || !lib.WorkbookExists(d.Workbook),
		}
		p.parentOf[wid] = ancID
		if ancID == 0 {
			p.roots = append(p.roots, wid)
		} else {
			p.kids[ancID] = append(p.kids[ancID], wid)
		}
	}

	p.nodes[qid] = wbNode{query: &q, draft: true, parentRel: d.Workbook, diskName: filepath.Base(q.Path)}
	p.parentOf[qid] = wid
	p.kids[wid] = append(p.kids[wid], qid)
}

func (p *WorkbooksPane) folderIDByRel(relDir string) (uint64, bool) {
	for id, n := range p.nodes {
		if n.workbook != nil && n.workbook.Name == relDir {
			return id, true
		}
	}

	return 0, false
}

func (p *WorkbooksPane) deepestFolderAncestor(relDir string) (uint64, string) {
	var bestID uint64
	var bestRel string

	for id, n := range p.nodes {
		if n.workbook == nil {
			continue
		}

		cand := n.workbook.Name
		if strings.HasPrefix(relDir, cand+"/") && len(cand) > len(bestRel) {
			bestID, bestRel = id, cand
		}
	}

	return bestID, bestRel
}

// addNote adds a note row under parent (0: the root), after its other rows; of
// is the parent's folder (nil at the root). key gives the row a stable ID
// across rebuilds.
func (p *WorkbooksPane) addNote(parent uint64, of *store.Workbook, key, title, tip string) {
	id := p.id(key)
	p.nodes[id] = wbNode{note: &appkit.OutlineCell{Title: title, Symbol: "exclamationmark.triangle", ToolTip: tip, Secondary: true}, noteOf: of}
	p.parentOf[id] = parent
	p.notes[parent] = append(p.notes[parent], id)
}

// Notes lists the titles of a folder's note rows, or the root's for "" (tests
// and smoke checks).
func (p *WorkbooksPane) Notes(workbook string) []string {
	parent := uint64(0)

	if workbook != "" {
		parent = ^uint64(0)

		for id, n := range p.nodes {
			if n.workbook != nil && (n.workbook.Name == workbook || n.topWorkbook.Name == workbook) {
				parent = id

				break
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

// queriesReselectHook, nil outside tests, hears each selectCurrent right
// before it reaches the unified sidebar: whether the Queries outline and
// the sidebar outline are alive then (main thread).
var queriesReselectHook func(queriesAlive, sidebarAlive bool)

// selectCurrent selects the open document's row, with the tree's native
// selection: the open query. Nothing is selected when that row is hidden
// (folded, filtered out) or when an unlinked buffer is open. It does not switch
// documents (the row is already open).
func (p *WorkbooksPane) selectCurrent() {
	// The unified sidebar follows the open query on every path out.
	defer func() {
		if queriesReselectHook != nil && p.s.unified != nil {
			queriesReselectHook(p.Outline.Alive(), p.s.unified.Outline.Alive())
		}

		p.s.unifiedSelectOpen()
	}()

	switched := p.ensureActiveAncestorsExpanded()

	id, ok := p.currentRow()
	sel := p.Outline.Selected()

	if ok && sel == id || sel != 0 && p.Outline.Focused() {
		return
	}

	// Ensure ancestors in the outline are expanded only when the active
	// document switched to a query inside a collapsed folder; collapsing the
	// current query's folder must stay collapsed with nothing selected.
	if ok && switched {
		var chain []uint64
		for anc := p.parentOf[id]; anc != 0; anc = p.parentOf[anc] {
			if !p.Outline.IsExpanded(anc) {
				chain = append(chain, anc)
			}
		}

		if len(chain) > 0 {
			slices.Reverse(chain)
			prev := p.expanding
			p.expanding = true
			p.Outline.ExpandAll(chain)
			p.expanding = prev
		}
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

// DraftRow reports whether the open draft has a row in the tree and whether
// that row and its folder's are drawn in italics (smoke checks).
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
	var wbItalic bool
	if wid, ok := p.ID(filepath.Dir(d.Path)); ok {
		wbItalic, _ = p.Outline.TitleItalic(wid)
	}

	return shown, italic, wbItalic
}

// Workbooks returns the listed folder paths in display order (smoke checks).
func (p *WorkbooksPane) Workbooks() []string {
	var out []string

	var walk func(ids []uint64)
	walk = func(ids []uint64) {
		for _, id := range ids {
			if n, ok := p.nodes[id]; ok && n.workbook != nil {
				out = append(out, n.workbook.Name)
				walk(p.kids[id])
			}
		}
	}
	walk(p.roots)

	return out
}

// FolderLabels returns the rendered titles of folder rows at parentRel ("" for
// root), including compacted labels such as "a/b/c" (tests).
func (p *WorkbooksPane) FolderLabels(parentRel string) []string {
	ids := p.roots
	if parentRel != "" {
		wid, ok := p.folderIDByRel(parentRel)
		if !ok {
			return nil
		}

		ids = p.kids[wid]
	}

	var out []string
	for _, id := range ids {
		if n, ok := p.nodes[id]; ok && n.workbook != nil {
			out = append(out, n.folderLabel)
		}
	}

	return out
}

// Queries lists the shown direct query titles of a folder ("" for root queries;
// smoke checks and tests).
func (p *WorkbooksPane) Queries(workbook string) []string {
	ids := p.roots
	if workbook != "" {
		wid, ok := p.folderIDByRel(workbook)
		if !ok {
			return nil
		}

		ids = p.kids[wid]
	}

	var out []string
	for _, q := range ids {
		if n, ok := p.nodes[q]; ok && n.query != nil {
			out = append(out, n.query.DisplayTitle())
		}
	}

	return out
}

// ID returns the tree item of a folder or query path (smoke checks). For a
// compacted folder chain "a/b/c", passing the path of "a", "a/b" or "a/b/c"
// resolves to the compacted row's ID. Symlinked prefixes (such as /var ->
// /private/var on macOS) are canonicalized automatically.
func (p *WorkbooksPane) ID(path string) (uint64, bool) {
	if path == "" {
		return 0, false
	}

	if id, ok := p.lookupShownID(path); ok {
		return id, true
	}

	canon := store.CanonicalPath(path)
	if canon != path {
		if id, ok := p.lookupShownID(canon); ok {
			return id, true
		}
	}

	clean := filepath.Clean(path)
	sep := string(filepath.Separator)
	for id, n := range p.nodes {
		if n.workbook == nil {
			continue
		}

		top := filepath.Clean(n.topWorkbook.Path)
		leaf := filepath.Clean(n.workbook.Path)
		if inFolderChain(clean, top, leaf, sep) || (canon != clean && inFolderChain(canon, top, leaf, sep)) {
			return id, true
		}
	}

	return 0, false
}

func (p *WorkbooksPane) lookupShownID(path string) (uint64, bool) {
	if id, ok := p.ids[path]; ok {
		if _, shown := p.nodes[id]; shown {
			return id, true
		}
	}

	return 0, false
}

func inFolderChain(target, top, leaf, sep string) bool {
	return target == top || target == leaf ||
		(strings.HasPrefix(target, top+sep) && strings.HasPrefix(leaf, target+sep))
}

func (p *WorkbooksPane) unifiedSelectedWorkbook() (string, bool) {
	if p.Outline.Focused() || p.s == nil || p.s.unified == nil {
		return "", false
	}

	u := p.s.unified
	n, ok := u.nodes[u.Outline.Selected()]
	if !ok || n.header || n.kind.Source != app.SourceQueries {
		return "", false
	}

	if rel, ok := strings.CutPrefix(n.key, "dir:"); ok {
		return rel, true
	}

	if wid, ok := u.queriesID(n); ok {
		if wn, ok := p.nodes[wid]; ok {
			return workbookOfNode(wn)
		}
	}

	if n.kind.Query == app.QueryDraft {
		if d, ok := p.s.Workspace.Draft(); ok {
			return d.Workbook, true
		}
	}

	return "", false
}

func workbookOfNode(n wbNode) (string, bool) {
	switch {
	case n.workbook != nil:
		return n.workbook.Name, true
	case n.query != nil:
		return n.query.Workbook, true
	case n.noteOf != nil:
		return n.noteOf.Name, true
	default:
		return "", false
	}
}

// SelectedWorkbook is the target folder RelDir of the selection, or of the open
// query ("" when at the library root).
func (p *WorkbooksPane) SelectedWorkbook() string {
	if wb, ok := p.unifiedSelectedWorkbook(); ok {
		return wb
	}

	if n, ok := p.nodes[p.Outline.Selected()]; ok {
		if wb, ok := workbookOfNode(n); ok {
			return wb
		}
	}

	if d, ok := p.s.Workspace.Draft(); ok {
		return d.Workbook
	}

	if q, ok := p.s.Workspace.CurrentQuery(); ok {
		return q.Workbook
	}

	lib := p.s.Workspace.Library()
	if lib != nil && !lib.Managed {
		return ""
	}

	for _, id := range p.roots {
		if n := p.nodes[id]; n.workbook != nil {
			return n.workbook.Name
		}
	}

	return ""
}

// selectedFocusedFolder returns the selected folder's RelDir only when the
// outline itself has keyboard focus on a folder row.
func (p *WorkbooksPane) selectedFocusedFolder() (string, bool) {
	if p.s != nil && p.s.unified != nil && p.s.unified.Outline.Focused() {
		u := p.s.unified
		n, ok := u.nodes[u.Outline.Selected()]
		if !ok || n.header || n.kind.Source != app.SourceQueries {
			return "", false
		}

		if rel, ok := strings.CutPrefix(n.key, "dir:"); ok && n.kind.Query != app.QueryDraftFolder {
			return rel, true
		}

		if wid, ok := u.queriesID(n); ok {
			if wn, ok := p.nodes[wid]; ok && wn.noteOf != nil {
				return wn.noteOf.Name, true
			}
		}

		return "", false
	}

	if !p.Outline.Focused() {
		return "", false
	}

	n, ok := p.nodes[p.Outline.Selected()]
	if !ok {
		return "", false
	}

	if n.workbook != nil && !n.draft {
		return n.workbook.Name, true
	}

	if n.noteOf != nil {
		return n.noteOf.Name, true
	}

	return "", false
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

// onKey handles macOS outline keyboard shortcuts: Return or F2 renames the
// selected folder or query; ⌘⌫ moves it to the Trash.
func (p *WorkbooksPane) onKey(id uint64, key appkit.Key) bool {
	n, ok := p.nodes[id]
	if !ok {
		return false
	}

	switch {
	case key.Plain(appkit.KeyF2) || key.Plain(appkit.KeyReturn):
		// Ask after the key event is handled (the prompt is modal).
		switch {
		case n.draft && n.query != nil:
			p.s.main(p.s.renameDraft)
		case n.draft:
			return false // a placeholder folder: nothing to rename yet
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

	case key.Command(appkit.KeyDelete):
		switch {
		case n.draft && n.query != nil:
			p.s.main(p.s.discardDraft)
		case n.draft:
			return false
		case n.workbook != nil:
			top := n.topWorkbook
			p.s.main(func() { p.s.TrashWorkbook(top) })
		case n.query != nil:
			q := *n.query
			p.s.main(func() { p.s.TrashQuery(q) })
		default:
			return false
		}

		return true
	}

	return false
}

func (p *WorkbooksPane) open(id uint64) {
	p.tableActivate(id)
}

func (p *WorkbooksPane) menu(id uint64) []appkit.MenuItem {
	lib := p.s.Workspace.Library()
	newFolderRoot := appkit.MenuItem{Title: "New Folder…", Symbol: "folder.badge.plus", Run: func() { p.s.PromptNewFolder("") }}
	refresh := appkit.MenuItem{Title: "Refresh", Symbol: "arrow.clockwise", Run: p.Reload}

	if items, ok := p.tableMenu(id); ok {
		return items
	}

	n, ok := p.nodes[id]
	if ok && n.noteOf != nil {
		n = wbNode{workbook: n.noteOf, topWorkbook: *n.noteOf, folderLabel: n.noteOf.LeafName()}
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
		return []appkit.MenuItem{newFolderRoot, refresh}
	case ok && n.workbook != nil:
		leaf := *n.workbook
		top := n.topWorkbook
		if top.Path == "" {
			top = leaf
		}

		return []appkit.MenuItem{
			{Title: "New Query…", Symbol: "square.and.pencil", Run: func() { p.s.PromptNewQueryIn(leaf.Name) }},
			{Title: "New Folder…", Symbol: "folder.badge.plus", Run: func() { p.s.PromptNewFolder(leaf.Name) }},
			{},
			{Title: "Rename…", Symbol: "pencil", Run: func() { p.s.RenameWorkbook(leaf) }},
			{Title: "Show in Finder", Symbol: "folder", Run: func() { appkit.RevealInFinder(leaf.Path) }},
			p.sortByNameItem(lib, leaf.Name),
			{},
			{Title: "Move to Trash…", Symbol: "trash", Run: func() { p.s.TrashWorkbook(top) }},
			{},
			refresh,
		}
	case ok && n.query != nil:
		return p.queryMenu(*n.query)
	}

	return []appkit.MenuItem{
		{Title: "New Query…", Symbol: "square.and.pencil", Run: func() { p.s.PromptNewQueryIn("") }},
		newFolderRoot,
		refresh,
		p.sortByNameItem(lib, ""),
		{Title: "Show Folder in Finder", Symbol: "folder", Run: func() {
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
		label := n.folderLabel
		if label == "" {
			label = n.workbook.LeafName()
		}

		return appkit.OutlineCell{Title: label, Symbol: "folder", Italic: true, ToolTip: draftWorkbookTip}
	case ok && n.workbook != nil:
		label := n.folderLabel
		if label == "" {
			label = n.workbook.LeafName()
		}

		return appkit.OutlineCell{Title: label, Symbol: "folder", ToolTip: n.workbook.Path}
	case ok && n.query != nil && n.draft:
		return appkit.OutlineCell{Title: n.query.DisplayTitle(), Symbol: "doc.text", Italic: true, ToolTip: draftTip}
	case ok && n.query != nil:
		sym, tip := p.s.queryStatusCell(n.query.Path)

		return appkit.OutlineCell{Title: n.query.DisplayTitle(), Symbol: sym, ToolTip: p.s.queryTip(*n.query) + tip}
	case ok && n.note != nil:
		return *n.note
	}

	return appkit.OutlineCell{}
}

// Tooltips of the open draft's row and its placeholder folder's.
const (
	draftTip         = "Not saved yet: edit, save or run it to keep it."
	draftWorkbookTip = "Created when the query in it is kept."
)

// queryTip describes a query file for its tooltip (relative on-disk path and
// last run).
func (s *Shell) queryTip(q store.Query) string {
	tip := filepath.Base(q.Path)
	if q.Workbook != "" {
		tip = q.Workbook + "/" + tip
	}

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
// is saved first, or asked about when only Save writes it: leaveFile).
// The open query only gets the focus.
func (s *Shell) OpenLibraryQuery(path string) {
	if lib := s.Workspace.Library(); lib != nil {
		if q, ok := lib.Find(path); ok {
			path = q.Path
		}
	}

	if s.isOpenQuery(path) {
		s.Editor.Focus()

		return
	}

	s.leaveFile(func() {
		if _, err := s.Workspace.Switch(path); err != nil {
			s.fail("", err)

			return
		}

		s.showLibraryDocument()
	})
}

func (s *Shell) showLibraryDocument() {
	s.showDocument()
	s.updateTitle()
	s.Workbooks.selectCurrent()
	s.Runs.Reload()
}

// NewQuery creates Untitled-N in the selected folder, or at the folder root
// when none is selected (⌘N).
func (s *Shell) NewQuery() { s.NewQueryIn(s.Workbooks.SelectedWorkbook()) }

// NewQueryIn creates Untitled-N in workbook ("" for the library root), opens it
// and shows it in the Queries tree.
func (s *Shell) NewQueryIn(workbook string) {
	s.createQuery(workbook, "", "", "", func() { s.SelectSidebar(SidebarWorkbooks) })
}

// PromptNewQuery asks for a new query name in the selected folder (or at the
// folder root when none is selected), creates it and shows it in the Queries
// tree.
func (s *Shell) PromptNewQuery() { s.PromptNewQueryIn(s.Workbooks.SelectedWorkbook()) }

// PromptNewQueryIn asks for a new query name in workbook ("" for the library
// root) using the same prompt and naming rules as RenameQuery, then creates
// and opens it. Cancelling creates nothing on disk.
func (s *Shell) PromptNewQueryIn(workbook string) {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	title := "New Query"
	if workbook != "" {
		title = "New Query in “" + workbook + "”"
	}

	raw, ok := s.prompt(title, "", lib.FreeUntitledName(workbook))
	if !ok {
		return
	}

	s.CreateNamedQueryIn(workbook, raw)
}

// CreateNamedQueryIn creates a query named raw in workbook ("" for the library
// root) using RenameQuery's naming and collision rules, opens it, and shows it
// in the Queries tree. It reports whether the query was created.
func (s *Shell) CreateNamedQueryIn(workbook, raw string) bool {
	if s.Workspace.Library() == nil {
		return false
	}

	if _, _, _, err := store.SanitizeQueryStem(raw); err != nil {
		s.failText(queryNameError(err))

		return false
	}

	return s.createQueryWith(workbook, raw, "", "", true, func() { s.SelectSidebar(SidebarWorkbooks) })
}

// QueryInNewQuery creates Untitled-N holding the Query template of a table
// (⌘-click on it) in the selected folder and opens it. The sidebar stays as it
// is, so the user can ⌘-click one table after another.
func (s *Shell) QueryInNewQuery(info app.ObjectInfo) {
	s.createQuery(s.Workbooks.SelectedWorkbook(), "", selectStar(info), "", nil)
}

// createQuery creates a query holding text in workbook ("" for the root folder,
// or a new dated folder when a managed library is completely empty), opens it
// with the editor focused, and then runs then (when not nil). The open
// document is settled first (leaveFile), which may ask or wait; nothing
// runs when the query is not created.
func (s *Shell) createQuery(workbook, name, text, what string, then func()) {
	s.createQueryWith(workbook, name, text, what, false, then)
}

// createQueryWith is createQuery with exact naming (the name as typed, refused
// when taken) when exact is set. It reports whether the query was created at
// once; it is false when creation failed or waits on leaveFile's question, in
// which case then runs later if the query is created.
func (s *Shell) createQueryWith(workbook, name, text, what string, exact bool, then func()) bool {
	lib := s.Workspace.Library()
	if lib == nil {
		return false
	}

	created := false

	s.leaveFile(func() {
		created = s.createQueryNow(lib, workbook, name, text, what, exact)
		if created && then != nil {
			then()
		}
	})

	return created
}

// createQueryNow is createQuery's work once the open document may go; it
// reports whether it created and opened the query.
func (s *Shell) createQueryNow(lib *store.Library, workbook, name, text, what string, exact bool) bool {
	targetWb, ok := s.resolveCreateTargetWorkbook(lib, workbook, what)
	if !ok {
		return false
	}

	var err error
	switch {
	case exact:
		_, err = s.Workspace.NewExactQuery(targetWb, name, text)
	case name == "":
		_, err = s.Workspace.NewQuery(targetWb, text)
	default:
		_, err = s.Workspace.NewNamedQuery(targetWb, name, text)
	}

	if err != nil {
		if exact && (errors.Is(err, store.ErrExists) || errors.Is(err, store.ErrBadName)) {
			s.failText(queryNameError(err))
		} else {
			s.fail(what, err)
		}

		return false
	}

	if targetWb != "" && s.Workbooks.rememberExpandedRel(targetWb) {
		s.recordWorkbooksExpansion()
	}

	s.showDocument()
	s.updateTitle()
	s.Workbooks.rebuild()
	s.libraryEdited(nil)
	s.Runs.Reload()
	s.Editor.Focus()

	return true
}

func (s *Shell) resolveCreateTargetWorkbook(lib *store.Library, workbook, what string) (string, bool) {
	if workbook == "" && lib.Managed {
		cur, hasCur := s.Workspace.CurrentQuery()
		if !hasCur || cur.Workbook != "" {
			if _, anyQuery, _ := lib.HasAnyQuery(); !anyQuery {
				w, err := lib.CreateWorkbook("", time.Now())
				if err != nil {
					s.fail(what, err)

					return "", false
				}

				workbook = w.Name
			}
		}
	}

	// The open draft's folder may not exist yet (its placeholder row).
	if d, ok := s.Workspace.Draft(); ok && workbook != "" && d.Workbook == workbook {
		if err := s.Workspace.EnsureDraftWorkbook(time.Now()); err != nil {
			s.fail(what, err)

			return "", false
		}
	}

	return workbook, true
}

// PromptNewFolder asks for a folder name (or nested path such as "finance/q4")
// relative to parentRel (or the focused folder selection when parentRel == ""),
// creates it along with its first query Untitled-1.sql, and focuses the editor.
func (s *Shell) PromptNewFolder(parentRel string) {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	if parentRel == "" {
		if sel, ok := s.Workbooks.selectedFocusedFolder(); ok {
			parentRel = sel
		}
	}

	title := "New Folder"
	info := "Enter a folder name or nested path (for example finance or analytics/finance)."
	initial := lib.FreeWorkbookName(time.Now())
	if parentRel != "" {
		title = "New Folder in “" + parentRel + "”"
		info = "Enter a subfolder name or nested path (for example q4 or 2026/q4)."
		initial = ""
	}

	raw, ok := s.prompt(title, info, initial)
	if !ok {
		return
	}

	s.CreateFolderWithQuery(parentRel, raw)
}

// CreateFolderWithQuery creates rel (under parentRel) and opens its first
// query Untitled-1.sql. If the folder already exists on disk with no queries
// (so it was hidden from the pruned tree), creating Untitled-1.sql reveals it.
func (s *Shell) CreateFolderWithQuery(parentRel, raw string) bool {
	lib := s.Workspace.Library()
	if lib == nil {
		return false
	}

	raw = strings.TrimSpace(raw)
	if err := store.ValidNewRelDir(raw); err != nil {
		s.failText(folderNameError(err))

		return false
	}

	targetRel := raw
	if parentRel != "" {
		targetRel = parentRel + "/" + raw
	}

	if err := store.ValidNewRelDir(targetRel); err != nil {
		s.failText(folderNameError(err))

		return false
	}

	_, err := lib.CreateDir(targetRel)
	if errors.Is(err, store.ErrExists) {
		// Allow bringing an already-existing empty directory to life with its
		// first query; reject if it already contains queries in the tree.
		if folderHasAnyQuery(lib, targetRel) {
			s.failText(folderNameError(err))

			return false
		}
	} else if err != nil {
		s.failText(folderNameError(err))

		return false
	}

	s.NewQueryIn(targetRel)

	return true
}

func folderHasAnyQuery(lib *store.Library, relDir string) bool {
	t := lib.ReadTree(context.Background(), store.TreeLimits{
		MaxEntries:       store.DefaultTreeLimits.MaxEntries,
		MaxDepth:         store.DefaultTreeLimits.MaxDepth,
		MaxFolderEntries: lib.FolderLimit(),
	})

	found := false
	t.WalkQueries(func(q store.Query) bool {
		if q.Workbook == relDir || strings.HasPrefix(q.Workbook, relDir+"/") {
			found = true

			return false
		}

		return true
	})

	return found
}

// NewWorkbook creates workbook-YYYY-MM-DD at the root with its first query
// (used by deterministic smoke flows and empty managed libraries).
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

// RenameWorkbook asks for a new folder leaf name.
func (s *Shell) RenameWorkbook(w store.Workbook) {
	name, ok := s.prompt("Rename Folder", "", w.LeafName())
	if ok {
		s.RenameWorkbookTo(w, name)
	}
}

// RenameWorkbookTo renames a folder's leaf segment, following open queries and
// nested subfolders across windows.
func (s *Shell) RenameWorkbookTo(w store.Workbook, name string) {
	name = strings.TrimSpace(name)
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	s.flushOpenUnderDir(w.Path)

	var nw store.Workbook
	err := s.Workspace.Sidecars().MoveDir(w.Path, func() (string, error) {
		var err error
		nw, err = lib.RenameDir(w.Name, name)

		return nw.Path, err
	})
	if err != nil {
		s.failText(folderNameError(err))

		return
	}

	s.finishDirMove(w, nw)
}

func (s *Shell) flushOpenUnderDir(dirPath string) {
	cleanDir := filepath.Clean(dirPath)
	prefix := cleanDir + string(filepath.Separator)

	for _, win := range s.windows {
		f := filepath.Clean(win.Workspace.Tab().File)
		if strings.HasPrefix(f, prefix) {
			_ = win.Workspace.AutosaveNow() // a file only Save writes keeps its edits unwritten
		}
	}
}

func (s *Shell) finishDirMove(from, to store.Workbook) {
	if qs := s.queryStatus(); qs != nil {
		qs.MovedDir(from.Path, to.Path)
	}

	cleanFrom := filepath.Clean(from.Path)
	prefix := cleanFrom + string(filepath.Separator)

	follow := func(o *Shell) {
		if o.Workbooks != nil {
			o.Workbooks.rewriteExpandedPrefix(from.Name, to.Name)
		}

		f := o.Workspace.Tab().File
		if f == "" {
			return
		}

		cleanFile := filepath.Clean(f)
		if !strings.HasPrefix(cleanFile, prefix) {
			return
		}

		rel, err := filepath.Rel(cleanFrom, cleanFile)
		if err != nil {
			return
		}

		newPath := filepath.Join(to.Path, rel)
		if oLib := o.Workspace.Library(); oLib != nil {
			if nq, ok := oLib.Find(newPath); ok {
				o.Workspace.Relink(store.Query{Path: f}, nq)

				return
			}
		}

		stem := strings.TrimSuffix(filepath.Base(newPath), filepath.Ext(newPath))
		o.Workspace.Relink(store.Query{Path: f}, store.Query{Name: stem, Path: newPath})
	}

	follow(s)
	s.afterLibraryChange(follow)
}

// RenameQuery asks for a new query display title (invalid path characters are
// sanitized for the on-disk filename while keeping the exact title in
// .bqlang/bqui/tree.json).
func (s *Shell) RenameQuery(q store.Query) {
	name, ok := s.prompt("Rename Query", "", q.DisplayTitle())
	if ok {
		s.MoveQuery(q, q.Workbook, name)
	}
}

// MoveQuery renames and/or moves a query, following it if it is open.
func (s *Shell) MoveQuery(q store.Query, workbook, name string) {
	for _, win := range s.windows {
		if win.Workspace.Tab().File == q.Path {
			_ = win.Workspace.AutosaveNow() // a file only Save writes keeps its edits unwritten
		}
	}

	// The sidecar moves with the query; what is kept for it follows.
	var nq store.Query

	err := s.Workspace.Sidecars().Move(q.Path, func() (string, error) {
		var err error
		nq, err = s.Workspace.Library().MoveQuery(q, workbook, name)

		return nq.Path, err
	})
	if err != nil {
		s.failText(queryNameError(err))

		return
	}

	if workbook != "" && workbook != q.Workbook && s.Workbooks.rememberExpandedRel(workbook) {
		s.recordWorkbooksExpansion()
	}

	follow := func(o *Shell) { o.Workspace.Relink(q, nq) } // only the window showing q moves

	if qs := s.queryStatus(); qs != nil {
		qs.Moved(q.Path, nq.Path)
	}

	follow(s)
	s.afterLibraryChange(follow)
}

// DuplicateQuery copies a query next to itself, with its sidecar (column styles
// and chart picks, pending changes included) and custom title.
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
// before the file is moved to the Trash, checking open windows, sidecar
// bindings, headers, and SQLite file_identities.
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

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	for _, path := range paths {
		if id, ok := openIDs[path]; ok {
			add(id)

			continue
		}

		add(s.Workspace.FileIDForPath(ctx, path))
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
		if w != s && !librariesOverlap(lib, w.Workspace.Library()) {
			continue
		}

		w.forgetQueryPanes(keys...)
		w.closeComposeDocs(keys...)
	}
}

// confirmTrash asks for confirmation before moving a query or folder to the
// Trash (or discarding a draft). Tests answer through s.confirm.
func (s *Shell) confirmTrash(message, info, action string) bool {
	if s.confirm != nil {
		return s.confirm(message, info, action, "Cancel") == appkit.AlertFirst
	}

	if s.opts.Deterministic {
		return true
	}

	return appkit.Confirm(message, info, action, "Cancel") == appkit.AlertFirst
}

// ConfirmTrashQuery asks for confirmation before moving a query to the Trash.
func (s *Shell) ConfirmTrashQuery(q store.Query) {
	if !s.confirmTrash("Move “"+q.DisplayTitle()+"” to the Trash?",
		"You can restore it from the Trash.", "Move to Trash") {
		return
	}

	s.TrashQuery(q)
}

// ConfirmDiscardDraft asks for confirmation before discarding the current draft.
func (s *Shell) ConfirmDiscardDraft(title string) {
	msg := "Discard this draft?"
	if title != "" {
		msg = "Discard “" + title + "”?"
	}

	if !s.confirmTrash(msg, "Unsaved changes in this draft will be lost.", "Discard") {
		return
	}

	s.discardDraft()
}

// TrashQuery moves a query to the Trash; the open query is replaced by another
// remaining query (or an empty unlinked buffer when none remain).
func (s *Shell) TrashQuery(q store.Query) {
	keys := s.queryDocKeys(q.Path)
	lib := s.Workspace.Library()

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

	if lib != nil {
		lib.ForgetMeta(q.Path, false)
	}

	s.forgetTrashedQueries(keys)

	if s.Workspace.Tab().File == q.Path {
		s.openAfterRemoval(q.Workbook)
	}

	s.status("Moved “" + q.DisplayTitle() + "” to the Trash.")
	s.afterLibraryChange(func(o *Shell) {
		if o.Workspace.Tab().File == q.Path {
			o.openAfterRemoval(q.Workbook)
		}
	})
}

// trashWorkbookDetail is the Move to Trash confirmation's detail for a folder's
// listing; a listing cut at its limit does not know the count, so it gives the
// bound (of files: subfolders count too).
func trashWorkbookDetail(ls store.Listing) string {
	goes := app.CountInt(int64(len(ls.Queries))) + " queries go with it."
	if ls.Truncated {
		goes = "More than " + app.CountInt(int64(ls.Limit)) + " files go with it."
	}

	return goes + " You can restore it from the Trash."
}

func isUnderWorkbook(rel, target string) bool {
	return rel == target || strings.HasPrefix(rel, target+"/")
}

// TrashWorkbook moves a folder to the Trash after verifying it contains no
// files other than queries and confirming with the user.
func (s *Shell) TrashWorkbook(w store.Workbook) {
	lib := s.Workspace.Library()
	if lib == nil || s.rejectFolderTrashIfNonQuery(lib, w) {
		return
	}

	ls := folderTrashListing(lib, w.Name)
	if !s.confirmTrash("Move “"+w.Name+"” to the Trash?", trashWorkbookDetail(ls), "Move to Trash") {
		return
	}

	dirPrefix := filepath.Clean(w.Path) + string(filepath.Separator)
	paths := s.collectFolderTrashPaths(lib, dirPrefix, ls.Queries)
	keys := s.queryDocKeys(paths...)

	if err := s.trashFolderAndSidecars(w.Path, paths); err != nil {
		s.fail("", err)

		return
	}

	lib.ForgetMeta(w.Path, true)
	s.forgetTrashedQueries(keys)

	fileUnderTrashed := func(o *Shell) bool {
		f := o.Workspace.Tab().File

		return f != "" && strings.HasPrefix(filepath.Clean(f), dirPrefix)
	}

	if fileUnderTrashed(s) || (s.Workspace.Tab().File == "" && lib.Managed) {
		s.openAfterRemoval("")
	}

	s.afterLibraryChange(func(o *Shell) {
		if fileUnderTrashed(o) {
			o.openAfterRemoval("")
		}
	})
}

func (s *Shell) rejectFolderTrashIfNonQuery(lib *store.Library, w store.Workbook) bool {
	hasOther, _, err := lib.FolderHasNonQueryFiles(w.Path)
	if err != nil {
		s.fail("", err)

		return true
	}

	if !hasOther {
		return false
	}

	msg := "Folder “" + w.Name + "” contains files other than queries."
	if s.opts.Deterministic {
		s.failText(msg)

		return true
	}

	if appkit.Confirm("Can't move “"+w.Name+"” to the Trash",
		msg+" Move or delete the other files in Finder first.",
		"Show in Finder", "Cancel") == appkit.AlertFirst {
		appkit.RevealInFinder(w.Path)
	}

	return true
}

func folderTrashListing(lib *store.Library, relDir string) store.Listing {
	tree := lib.ReadTree(context.Background(), store.TreeLimits{
		MaxEntries:       store.DefaultTreeLimits.MaxEntries,
		MaxDepth:         store.DefaultTreeLimits.MaxDepth,
		MaxFolderEntries: lib.FolderLimit(),
	})

	var qs []store.Query
	tree.WalkQueries(func(q store.Query) bool {
		if isUnderWorkbook(q.Workbook, relDir) {
			qs = append(qs, q)
		}

		return true
	})

	return store.Listing{
		Queries:   qs,
		Truncated: tree.HitEntryLimit || tree.HitDepthLimit,
		Limit:     lib.FolderLimit(),
	}
}

func (s *Shell) collectFolderTrashPaths(lib *store.Library, dirPrefix string, qs []store.Query) []string {
	paths := make([]string, 0, len(qs)+len(s.windows))
	for _, q := range qs {
		paths = append(paths, q.Path)
	}

	for _, win := range s.windows {
		if win != s && !librariesOverlap(lib, win.Workspace.Library()) {
			continue
		}

		if f := win.Workspace.Tab().File; f != "" && strings.HasPrefix(filepath.Clean(f), dirPrefix) {
			paths = append(paths, f)
		}
	}

	return paths
}

func (s *Shell) trashFolderAndSidecars(dirPath string, queryPaths []string) error {
	return s.Workspace.Sidecars().Remove(dirPath, func() error {
		// List the sidecars before the folder goes: which older names a
		// query owns depends on the files beside it.
		var sidecars []string
		for _, p := range queryPaths {
			sidecars = append(sidecars, store.TrashQueryFiles(p)[1:]...)
		}

		if err := appkit.Trash(dirPath); err != nil {
			return err
		}

		for _, sc := range sidecars {
			_ = appkit.Trash(sc)
		}

		return nil
	})
}

// openAfterRemoval opens another existing query in workbook, or the first
// remaining query anywhere in the tree. When no queries remain at all, an
// opened folder (!lib.Managed) switches to an empty unlinked buffer without
// creating files on disk; a managed default library creates its dated folder.
func (s *Shell) openAfterRemoval(workbook string) {
	lib := s.Workspace.Library()
	if lib == nil {
		s.openEmptyBuffer()

		return
	}

	if qs, _, err := lib.Queries(workbook); err == nil && len(qs) > 0 {
		s.openWithoutSaving(qs[0].Path)

		return
	}

	if first, ok, err := lib.HasAnyQuery(); err == nil && ok {
		s.openWithoutSaving(first.Path)

		return
	}

	if !lib.Managed {
		s.openEmptyBuffer()

		return
	}

	s.NewWorkbook()
}

func (s *Shell) openEmptyBuffer() {
	s.Workspace.New()
	s.showDocument()
	s.updateTitle()
	s.Runs.Reload()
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

func folderNameError(err error) string {
	switch {
	case errors.Is(err, store.ErrExists):
		return "An item with that name already exists."
	case errors.Is(err, store.ErrBadName):
		return "Folder names can't be empty, start with a dot, use reserved dependency names, or contain : or \\."
	}

	return err.Error()
}

func queryNameError(err error) string {
	switch {
	case errors.Is(err, store.ErrExists):
		return "A query with that name already exists in this folder."
	case errors.Is(err, store.ErrBadName):
		return "Query names can't be empty."
	}

	return err.Error()
}

func (p *WorkbooksPane) moveMenuItems(q store.Query) []appkit.MenuItem {
	lib := p.s.Workspace.Library()
	if lib == nil {
		return nil
	}

	var targets []string
	if q.Workbook != "" {
		targets = append(targets, "")
	}

	tree := p.tree
	if !p.read {
		tree = lib.ReadTree(context.Background(), p.treeLimits(lib))
	}

	var collect func(dirs []store.DirNode)
	collect = func(dirs []store.DirNode) {
		for _, d := range dirs {
			if len(targets) >= maxMoveMenuLocations {
				return
			}

			if d.RelDir != q.Workbook {
				targets = append(targets, d.RelDir)
			}

			collect(d.Dirs)
		}
	}
	collect(tree.Dirs)

	moves := make([]appkit.MenuItem, 0, len(targets))
	for _, to := range targets {
		dest := to
		label := dest
		if dest == "" {
			label = lib.Name + " (Root)"
		}

		moves = append(moves, appkit.MenuItem{
			Title: label,
			Run:   func() { p.s.MoveQuery(q, dest, q.DisplayTitle()) },
		})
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

	// The window may close while the editor's reports are awaited.
	s.afterEditorReports(func() {
		if !s.closed {
			copyText()
		}
	})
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
	objc.Msg(p.newWorkbookBtn, "setToolTip:", objc.String(p.s.shortcutTip("New Folder…", "bqui.newWorkbook")))
	objc.Msg(p.newQueryBtn, "setToolTip:", objc.String("New Query…"))
}

// sortByNameItem is the menu item that clears relDir's drag-and-drop order,
// listing it in the default order again; it is greyed out when relDir has none.
func (p *WorkbooksPane) sortByNameItem(lib *store.Library, relDir string) appkit.MenuItem {
	return appkit.MenuItem{
		Title: "Sort by Name", Symbol: "arrow.up.arrow.down",
		Disabled: lib == nil || !lib.HasOrder(relDir),
		Run:      func() { p.s.SortByName(relDir) },
	}
}

// SortByName clears the custom order of folder relDir ("" for the library
// root), so its folders and queries list in the default order again.
func (s *Shell) SortByName(relDir string) {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	if err := lib.Reorder(relDir, nil); err != nil {
		s.fail("", err)

		return
	}

	s.afterLibraryChange(nil)
}
