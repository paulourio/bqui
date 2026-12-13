//go:build darwin

package ui

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/store"
)

// canDragItem reports whether id is a draggable folder or query row (never a
// draft, warning note or table group row).
func (p *WorkbooksPane) canDragItem(id uint64) bool {
	n, ok := p.nodes[id]
	if !ok || n.draft {
		return false
	}

	return n.workbook != nil || n.query != nil
}

// canSpringLoad reports whether hovering a drag over collapsed row target
// should spring-expand it after 500 ms (only non-draft folder rows that do not
// lie inside a dragged folder).
func (p *WorkbooksPane) canSpringLoad(dragged, target uint64) bool {
	tn, ok := p.nodes[target]
	if !ok || tn.draft || tn.workbook == nil {
		return false
	}

	if dn, ok := p.nodes[dragged]; ok && dn.workbook != nil {
		dragTop := dn.topWorkbook.Name
		destRel := tn.workbook.Name
		if destRel == dragTop || strings.HasPrefix(destRel, dragTop+"/") {
			return false
		}
	}

	return true
}

// childList returns the direct child IDs (excluding notes and table groups) of
// parent (0: root).
func (p *WorkbooksPane) childList(parent uint64) []uint64 {
	if parent == 0 {
		return p.roots
	}

	return p.kids[parent]
}

// nonDraftChildren returns the non-draft folder and query child IDs of parent
// (0: root).
func (p *WorkbooksPane) nonDraftChildren(parent uint64) []uint64 {
	raw := p.childList(parent)
	out := make([]uint64, 0, len(raw))

	for _, id := range raw {
		if n, ok := p.nodes[id]; ok && !n.draft && (n.workbook != nil || n.query != nil) {
			out = append(out, id)
		}
	}

	return out
}

// ValidateDrop inspects a proposed outline drop and returns whether it is
// valid along with the retargeted (parent, childIndex) (tests and AppKit).
func (p *WorkbooksPane) ValidateDrop(dragged, target uint64, index int) (ok bool, parent uint64, childIndex int) {
	return p.validateDrop(dragged, target, index)
}

// AcceptDrop executes a validated outline drop (tests and AppKit).
func (p *WorkbooksPane) AcceptDrop(dragged, target uint64, index int) bool {
	return p.acceptDrop(dragged, target, index)
}

func (p *WorkbooksPane) validateDrop(dragged, target uint64, index int) (ok bool, parent uint64, childIndex int) {
	dn, ok := p.nodes[dragged]
	if !ok || dn.draft || (dn.workbook == nil && dn.query == nil) {
		return false, 0, 0
	}

	if p.isTableOutlineItem(target) {
		return false, 0, 0
	}

	ok, parent, childIndex = p.retargetDrop(dragged, target, index)
	if !ok {
		return false, 0, 0
	}

	return p.checkDropSemantics(dragged, dn, parent, childIndex)
}

func (p *WorkbooksPane) isTableOutlineItem(id uint64) bool {
	if _, isTableGroup := tableRole(id); isTableGroup {
		return true
	}

	_, isTableRow := p.tables.byID[id]

	return isTableRow
}

func (p *WorkbooksPane) retargetDrop(dragged, target uint64, index int) (ok bool, parent uint64, childIndex int) {
	if target == 0 {
		limit := len(p.nonDraftChildren(0))
		if index < 0 || index > limit {
			return true, 0, limit
		}

		return true, 0, index
	}

	tn, exists := p.nodes[target]
	if !exists || tn.draft {
		return false, 0, 0
	}

	switch {
	case tn.note != nil:
		parent = p.parentOf[target]

		return true, parent, len(p.nonDraftChildren(parent))

	case tn.query != nil:
		return p.retargetQueryDrop(dragged, target)

	case tn.workbook != nil:
		if index < 0 {
			return true, target, -1
		}

		return true, target, min(index, len(p.nonDraftChildren(target)))

	default:
		return false, 0, 0
	}
}

// retargetQueryDrop converts a drop onto a leaf query row into a sibling
// insertion slot inside its enclosing folder.
func (p *WorkbooksPane) retargetQueryDrop(dragged, target uint64) (ok bool, parent uint64, childIndex int) {
	parent = p.parentOf[target]
	sibs := p.nonDraftChildren(parent)
	pos := slices.Index(sibs, target)
	if pos < 0 {
		return false, 0, 0
	}

	if dragPos := slices.Index(sibs, dragged); dragPos >= 0 && dragPos < pos {
		return true, parent, pos + 1
	}

	return true, parent, pos
}

func (p *WorkbooksPane) checkDropSemantics(dragged uint64, dn wbNode, parent uint64, childIndex int) (ok bool, outParent uint64, outIndex int) {
	destRel, validParent := p.dropParentRel(parent)
	if !validParent {
		return false, 0, 0
	}

	// Never move a folder into itself or one of its own descendants.
	if dn.workbook != nil {
		dragTop := dn.topWorkbook.Name
		if parent == dragged || destRel == dragTop || strings.HasPrefix(destRel, dragTop+"/") {
			return false, 0, 0
		}
	}

	// While a filter narrows the tree, sibling order cannot be edited; allow
	// cross-folder moves only.
	if p.filter != "" {
		if destRel == dn.parentRel {
			return false, 0, 0
		}

		if parent != 0 {
			childIndex = -1
		}

		return true, parent, childIndex
	}

	// Same-parent drops: reject drop-onto-current-parent (-1) and no-op slots
	// immediately before or after the dragged item's own current position.
	if destRel == dn.parentRel {
		if !p.isValidSiblingReorder(dragged, parent, childIndex) {
			return false, 0, 0
		}
	}

	return true, parent, childIndex
}

func (p *WorkbooksPane) dropParentRel(parent uint64) (string, bool) {
	if parent == 0 {
		return "", true
	}

	pn, exists := p.nodes[parent]
	if !exists || pn.workbook == nil || pn.draft {
		return "", false
	}

	return pn.workbook.Name, true
}

func (p *WorkbooksPane) isValidSiblingReorder(dragged, parent uint64, childIndex int) bool {
	if childIndex < 0 {
		return false
	}

	sibs := p.nonDraftChildren(parent)
	dragPos := slices.Index(sibs, dragged)

	return dragPos < 0 || (childIndex != dragPos && childIndex != dragPos+1)
}

func (p *WorkbooksPane) acceptDrop(dragged, target uint64, index int) bool {
	ok, parent, childIndex := p.validateDrop(dragged, target, index)
	if !ok {
		return false
	}

	lib := p.s.Workspace.Library()
	if lib == nil {
		return false
	}

	dn := p.nodes[dragged]
	destRel := ""
	if parent != 0 {
		destRel = p.nodes[parent].workbook.Name
	}

	if destRel == dn.parentRel {
		return p.acceptSameParentReorder(lib, destRel, dragged, parent, childIndex, dn)
	}

	saveOrder := p.captureInsertionOrder(lib, destRel, parent, childIndex)
	if dn.query != nil {
		return p.acceptCrossParentQueryMove(lib, *dn.query, destRel, saveOrder)
	}

	return p.acceptCrossParentFolderMove(lib, dn.topWorkbook, destRel, saveOrder)
}

// finishDropUI defers NSOutlineView reloads when called inside an AppKit
// data-source delegate callback so zero reentrant table mutations occur.
func (p *WorkbooksPane) finishDropUI(fn func()) {
	if appkit.InDelegate() {
		p.s.main(fn)
	} else {
		fn()
	}
}

func (p *WorkbooksPane) acceptSameParentReorder(lib *store.Library, destRel string, dragged, parent uint64, childIndex int, dn wbNode) bool {
	sibs := p.nonDraftChildren(parent)
	dragPos := slices.Index(sibs, dragged)
	if dragPos < 0 {
		return false
	}

	without := make([]uint64, 0, len(sibs)-1)
	for i, id := range sibs {
		if i != dragPos {
			without = append(without, id)
		}
	}

	insertAt := childIndex
	if dragPos < childIndex {
		insertAt--
	}
	insertAt = min(max(insertAt, 0), len(without))

	reordered := make([]string, 0, len(sibs))
	for _, id := range without[:insertAt] {
		reordered = append(reordered, p.nodes[id].diskName)
	}
	reordered = append(reordered, dn.diskName)
	for _, id := range without[insertAt:] {
		reordered = append(reordered, p.nodes[id].diskName)
	}

	if err := lib.Reorder(destRel, reordered); err != nil {
		p.finishDropUI(func() { p.s.fail("", err) })

		return false
	}

	p.finishDropUI(func() { p.s.afterLibraryChange(nil) })

	return true
}

// captureInsertionOrder snapshots target sibling disk names before mutating
// disk when a cross-parent drop specified an explicit sibling insertion slot.
func (p *WorkbooksPane) captureInsertionOrder(lib *store.Library, destRel string, parent uint64, childIndex int) func(newDiskName string) {
	if p.filter != "" || childIndex < 0 {
		return func(string) {}
	}

	sibs := p.nonDraftChildren(parent)
	targetDiskNames := make([]string, 0, len(sibs))
	for _, id := range sibs {
		targetDiskNames = append(targetDiskNames, p.nodes[id].diskName)
	}

	return func(newDiskName string) {
		if newDiskName == "" {
			return
		}

		insertAt := min(max(childIndex, 0), len(targetDiskNames))
		ordered := make([]string, 0, len(targetDiskNames)+1)
		ordered = append(ordered, targetDiskNames[:insertAt]...)
		ordered = append(ordered, newDiskName)
		ordered = append(ordered, targetDiskNames[insertAt:]...)
		_ = lib.Reorder(destRel, ordered)
	}
}

func (p *WorkbooksPane) acceptCrossParentQueryMove(lib *store.Library, q store.Query, destRel string, saveOrder func(string)) bool {
	for _, win := range p.s.windows {
		if win.Workspace.Tab().File == q.Path {
			_ = win.Workspace.AutosaveNow() // a file only Save writes keeps its edits unwritten
		}
	}

	var nq store.Query
	err := p.s.Workspace.Sidecars().Move(q.Path, func() (string, error) {
		var merr error
		nq, merr = lib.MoveQuery(q, destRel, q.DisplayTitle())

		return nq.Path, merr
	})
	if err != nil {
		msg := queryNameError(err)
		p.finishDropUI(func() { p.s.failText(msg) })

		return false
	}

	saveOrder(filepath.Base(nq.Path))

	if qs := p.s.queryStatus(); qs != nil {
		qs.Moved(q.Path, nq.Path)
	}

	// Relink workspaces immediately so no concurrent autosave timer writes back
	// to q.Path before the next main-loop turn.
	p.s.Workspace.Relink(q, nq)
	for _, win := range p.s.windows {
		if win != p.s && librariesOverlap(lib, win.Workspace.Library()) {
			win.Workspace.Relink(q, nq)
		}
	}

	p.finishDropUI(func() {
		if destRel != "" && p.rememberExpandedRel(destRel) {
			p.s.recordWorkbooksExpansion()
		}

		p.s.afterLibraryChange(func(o *Shell) { o.Workspace.Relink(q, nq) })
	})

	return true
}

func (p *WorkbooksPane) acceptCrossParentFolderMove(lib *store.Library, top store.Workbook, destRel string, saveOrder func(string)) bool {
	p.s.flushOpenUnderDir(top.Path)

	var nw store.Workbook
	err := p.s.Workspace.Sidecars().MoveDir(top.Path, func() (string, error) {
		var merr error
		nw, merr = lib.MoveDir(top.Name, destRel)

		return nw.Path, merr
	})
	if err != nil {
		msg := folderNameError(err)
		p.finishDropUI(func() { p.s.failText(msg) })

		return false
	}

	saveOrder(filepath.Base(nw.Path))

	cleanFrom := filepath.Clean(top.Path)
	prefix := cleanFrom + string(filepath.Separator)
	relinkWindowUnderMovedDir(p.s, cleanFrom, prefix, nw.Path)
	for _, win := range p.s.windows {
		if win != p.s && librariesOverlap(lib, win.Workspace.Library()) {
			relinkWindowUnderMovedDir(win, cleanFrom, prefix, nw.Path)
		}
	}

	p.finishDropUI(func() {
		if destRel != "" && p.rememberExpandedRel(destRel) {
			p.s.recordWorkbooksExpansion()
		}

		p.s.finishDirMove(top, nw)
	})

	return true
}

func relinkWindowUnderMovedDir(o *Shell, cleanFrom, prefix, newDirPath string) {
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

	newPath := filepath.Join(newDirPath, rel)
	if oLib := o.Workspace.Library(); oLib != nil {
		if nq, found := oLib.Find(newPath); found {
			o.Workspace.Relink(store.Query{Path: f}, nq)

			return
		}
	}

	stem := strings.TrimSuffix(filepath.Base(newPath), filepath.Ext(newPath))
	o.Workspace.Relink(store.Query{Path: f}, store.Query{Name: stem, Path: newPath})
}
