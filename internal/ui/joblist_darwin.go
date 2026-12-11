//go:build darwin

package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Job tree geometry.
const (
	jobListWidth       = 220.0
	jobListMinWidth    = 140.0
	jobListMaxWidth    = 480.0
	jobListMinContentW = 240.0
	jobListFoldedWidth = 28.0
	// jobListTrailMinWidth is the trailing column's floor; it widens to
	// its widest value (measureTrail). jobListMinLabelWidth is what the
	// label column keeps at least: the icon and a few characters.
	jobListTrailMinWidth = 24.0
	jobListMinLabelWidth = 48.0
	jobListColumnPad     = 8.0
	jobListDividerWidth  = 6.0
	jobListEmpty         = "No job yet"

	jobListNoAutoresizing uint64 = 0 // NSTableViewNoColumnAutoresizing
)

var (
	jobDividers     objc.Registry[*JobList]
	jobDividerClass = objc.LazyClass("BQUIJobListDivider", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "acceptsFirstMouse:", Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
			{Sel: "resetCursorRects", Fn: func(self objc.ID, _ objc.SEL) {
				if l, ok := jobDividers.Get(self); ok && !l.isFolded {
					b := objc.Send[appkit.Rect](self, "bounds")
					objc.Msg(self, "addCursorRect:cursor:", b,
						objc.Msg(objc.Cls("NSCursor"), "resizeLeftRightCursor"))
				}
			}},
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) {
				if l, ok := jobDividers.Get(self); ok && !l.isFolded {
					b := objc.Send[appkit.Rect](self, "bounds")
					if b.Size.Width >= 1 && b.Size.Height > 0 {
						objc.Msg(appkit.SystemColor("separatorColor"), "setFill")
						objc.Msg(objc.Cls("NSBezierPath"), "fillRect:",
							appkit.MakeRect(b.Size.Width-1, 0, 1, b.Size.Height))
					}
				}
			}},
			{Sel: "mouseDown:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				if l, ok := jobDividers.Get(self); ok {
					l.dividerMouseDown(event)
				}
			}},
			{Sel: "mouseDragged:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				if l, ok := jobDividers.Get(self); ok {
					l.dividerMouseDragged(event)
				}
			}},
			{Sel: "mouseUp:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				if l, ok := jobDividers.Get(self); ok {
					l.dividerMouseUp(event)
				}
			}},
		}
	})
)

// Job tree item handles. The current run's job is the root, statement i
// is i+2, group g is groupItemBase+g. A past run's items set pastItemBit
// and carry its store ID above pastLocalBits bits that name the node in
// it: 0 its root, 2+i statement i, pastGroupBase+g group g (statements
// and groups are each fewer than app.MaxChildJobs).
const (
	jobRootItem   uint64 = 1
	groupItemBase uint64 = 1 << 40
	pastItemBit   uint64 = 1 << 62
	pastLocalBits        = 12
	pastGroupBase uint64 = 1 << 11
	pastLocalMask uint64 = 1<<pastLocalBits - 1
)

func jobItem(stmt int) uint64 { return uint64(stmt + 2) } //nolint:gosec // stmt ≥ -1

func jobStmt(item uint64) int { return int(item) - 2 } //nolint:gosec // handles are small

func groupItem(g int) uint64 { return groupItemBase + uint64(g) } //nolint:gosec // g ≥ 0

// treeNode names a node of the job tree: a run (past: its store ID, 0
// for the current run), and in it a statement (-1: none) or a group
// (-1: none). The run's root is {past, -1, -1}.
type treeNode struct {
	past  int64
	stmt  int
	group int
}

// runRoot is the root node of run past (0: the current run).
func runRoot(past int64) treeNode { return treeNode{past: past, stmt: -1, group: -1} }

// nodeItem is node n's outline item (0: none, for a statement that left
// the listing, pickGone).
func nodeItem(n treeNode) uint64 {
	if n.group < 0 && n.stmt < -1 {
		return 0
	}

	if n.past == 0 {
		if n.group >= 0 {
			return groupItem(n.group)
		}

		return jobItem(n.stmt)
	}

	var local uint64

	switch {
	case n.group >= 0:
		local = pastGroupBase + uint64(n.group)
	case n.stmt >= 0:
		local = uint64(n.stmt + 2)
	}

	return pastItemBit | uint64(n.past)<<pastLocalBits | local //nolint:gosec // store IDs are positive
}

// itemNode is the node of outline item item.
func itemNode(item uint64) treeNode {
	if item&pastItemBit != 0 {
		n := runRoot(int64((item &^ pastItemBit) >> pastLocalBits))

		switch local := item & pastLocalMask; {
		case local >= pastGroupBase:
			n.group = int(local - pastGroupBase)
		case local > 0:
			n.stmt = int(local) - 2
		}

		return n
	}

	if item >= groupItemBase {
		return treeNode{stmt: -1, group: int(item - groupItemBase)} //nolint:gosec // small
	}

	return treeNode{stmt: jobStmt(item), group: -1}
}

var (
	foldJobsIcon   = appkit.Icon{Symbol: "chevron.left.2"}
	unfoldJobsIcon = appkit.Icon{Symbol: "chevron.right.2"}
)

const (
	foldJobsTip   = "Hide the job tree"
	unfoldJobsTip = "Jobs: show the run's job and its statements"
)

// JobList is the job tree at the leading edge of the bottom pane: the
// run's job as the root, a script's statements as its children, each with
// a status icon and duration. It starts folded to a narrow strip; picking
// a node calls onPick with the node.
type JobList struct {
	View    objc.ID
	outline *appkit.Outline

	expanded, folded   objc.ID // the tree with its header; the strip
	divider            objc.ID // the trailing resize handle, shown when unfolded
	foldBtn, unfoldBtn objc.ID
	note, empty        objc.ID
	width              objc.ID // the width constraint (unfolded or jobListFoldedWidth)
	treeWidth          objc.ID // the tree's own width (unfolded), clipped while folded
	userWidth          float64 // dragged unfolded width (0: default jobListWidth)
	dragging           bool
	dragStartX         float64
	dragStartW         float64
	// place is the tree's placement beside the tabs (placeBeside).
	place        treePlace
	measured     int // contentNeed calls (tests: a folded tree measures nothing)
	observedHost objc.ID
	isFolded     bool
	// trailW is the trailing column's width: its widest value, at least
	// jobListTrailMinWidth (measureTrail); trailCache holds the widths of
	// the trailing texts the last Show listed, in the current font, and
	// trailMeasured counts the texts measured (tests).
	trailW        float64
	trailCache    map[string]float64
	trailMeasured int

	// all are the listed nodes (app.JobTree.Rows); rows are the current
	// run's, in order, and items their outline items.
	all    []app.JobListRow
	rows   []app.JobListRow
	items  []uint64
	picked treeNode
	// pending is a selection made in the outline that selected has not
	// handled yet (0: none).
	pending       uint64
	onPick        func(treeNode)
	onReclick     func(treeNode)
	onDoubleClick func(treeNode)
	// onExpandPast lists a past script's statements when the user
	// unfolds its node (Lazy); opening holds those nodes until their
	// statements arrive, to keep them unfolded across the reload.
	onExpandPast func(runID int64)
	opening      map[uint64]bool
	// tree is all as outline items: the run roots in order, each node's
	// children (a root's top rows, a group's runs), the past roots whose
	// statements are not listed yet, and the row in all of each item.
	roots []uint64
	kids  map[uint64][]uint64
	lazy  map[uint64]bool
	rowOf map[uint64]int
	shape string // the tree's structure, to reload only when it changes
	// menu builds a node's context menu (nil: none).
	menu func(treeNode) []appkit.MenuItem
}

// newJobList builds a folded, empty job tree.
func newJobList(onPick func(treeNode)) *JobList {
	l := &JobList{picked: runRoot(0), onPick: onPick, isFolded: true, trailW: appkit.UISize(jobListTrailMinWidth)}

	l.outline = appkit.NewOutline(jobListSource{l}, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "job", Width: jobListWidth - jobListTrailMinWidth - jobListColumnPad},
			{ID: "dur", Width: jobListTrailMinWidth},
		},
		OnSelect:           l.selected,
		OnExpand:           l.expanding,
		OnCollapse:         func(item uint64) { delete(l.opening, item) },
		OnSelectNow:        l.selecting,
		OnReclick:          l.reclicked,
		OnDoubleClick:      l.doubleClicked,
		NoHorizontalScroll: true,
		Menu: func(item uint64) []appkit.MenuItem {
			if l.menu == nil || item == 0 {
				return nil
			}

			return l.menu(itemNode(item))
		},
	})
	objc.Msg(l.outline.View, "setHeaderView:", objc.Nil)
	objc.Msg(l.outline.View, "setColumnAutoresizingStyle:", jobListNoAutoresizing)
	// A legacy scroller appearing as rows overflow narrows the clip view:
	// the columns fit it again. Column widths do not move the clip view
	// (no horizontal scrolling), so this cannot loop.
	appkit.OnFrameChange(objc.Msg(l.outline.Scroll, "contentView"), func() {
		if !l.isFolded {
			l.fitColumns(l.Width())
		}
	})

	title := appkit.SecondaryLabel("Jobs")
	fold := appkit.IconButton(foldJobsIcon, foldJobsTip, func() { l.SetFolded(true) })
	appkit.SetIdentifier(fold, "job-list-fold")
	l.foldBtn = fold
	spacer := appkit.NewView()
	appkit.SetHuggingPriority(spacer, appkit.OrientHorizontal, 1)
	header := appkit.HStack(4, title, spacer, fold)

	l.note = appkit.SecondaryLabel("")
	objc.Msg(l.note, "setLineBreakMode:", lineBreakTruncatingTail)
	appkit.SetHidden(l.note, true)
	l.empty = appkit.SecondaryLabel(jobListEmpty)

	l.expanded = appkit.NewView()
	for _, v := range []objc.ID{header, l.outline.Scroll, l.note} {
		appkit.UseAutoLayout(v)
		objc.Msg(l.expanded, "addSubview:", v)
	}

	appkit.AddCenteredWrapping(l.expanded, l.empty, 8)

	lead, trail := appkit.Anchor(l.expanded, "leadingAnchor"), appkit.Anchor(l.expanded, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(header, "topAnchor"), appkit.Anchor(l.expanded, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(header, "leadingAnchor"), lead, 10),
		appkit.Equal(appkit.Anchor(header, "trailingAnchor"), trail, -jobListDividerWidth),
		appkit.Equal(appkit.Anchor(l.outline.Scroll, "topAnchor"), appkit.Anchor(header, "bottomAnchor"), 4),
		appkit.Equal(appkit.Anchor(l.outline.Scroll, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(l.outline.Scroll, "trailingAnchor"), trail, -1),
		appkit.Equal(appkit.Anchor(l.note, "topAnchor"), appkit.Anchor(l.outline.Scroll, "bottomAnchor"), 2),
		appkit.Equal(appkit.Anchor(l.note, "leadingAnchor"), lead, 10),
		appkit.LessOrEqual(appkit.Anchor(l.note, "trailingAnchor"), trail, -jobListDividerWidth),
		appkit.Equal(appkit.Anchor(l.note, "bottomAnchor"), appkit.Anchor(l.expanded, "bottomAnchor"), -4),
	)

	unfold := appkit.IconButton(unfoldJobsIcon, unfoldJobsTip, func() { l.SetFolded(false) })
	appkit.SetIdentifier(unfold, "job-list-unfold")
	l.unfoldBtn = unfold
	l.folded = appkit.NewView()
	objc.Msg(l.folded, "addSubview:", unfold)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(unfold, "topAnchor"), appkit.Anchor(l.folded, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(unfold, "centerXAnchor"), appkit.Anchor(l.folded, "centerXAnchor"), 0),
	)

	l.View = appkit.NewView()
	appkit.SetIdentifier(l.View, "job-list")
	appkit.UseAutoLayout(l.View)
	// The tree keeps its full width when folded, clipped by the strip: a
	// header squeezed into 28 pt would get a negative width, which AppKit
	// traps on.
	appkit.UseAutoLayout(l.expanded)
	objc.Msg(l.View, "addSubview:", l.expanded)
	l.treeWidth = appkit.EqualConst(appkit.Anchor(l.expanded, "widthAnchor"), appkit.UISize(jobListWidth))
	objc.Msg(l.View, "setClipsToBounds:", true)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(l.expanded, "topAnchor"), appkit.Anchor(l.View, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(l.expanded, "bottomAnchor"), appkit.Anchor(l.View, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(l.expanded, "leadingAnchor"), appkit.Anchor(l.View, "leadingAnchor"), 0),
		l.treeWidth,
	)
	appkit.AddFilling(l.View, l.folded, 0)

	l.divider = newJobDivider(l)
	appkit.SetIdentifier(l.divider, "job-list-divider")
	objc.Msg(l.View, "addSubview:", l.divider)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(l.divider, "topAnchor"), appkit.Anchor(l.View, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(l.divider, "bottomAnchor"), appkit.Anchor(l.View, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(l.divider, "trailingAnchor"), appkit.Anchor(l.View, "trailingAnchor"), 0),
		appkit.EqualConst(appkit.Anchor(l.divider, "widthAnchor"), jobListDividerWidth),
	)

	l.width = appkit.EqualConst(appkit.Anchor(l.View, "widthAnchor"), jobListFoldedWidth)
	appkit.Activate(l.width)
	l.syncFold()
	l.syncEmpty()

	return l
}

func newJobDivider(l *JobList) objc.ID {
	v := objc.Msg(objc.Msg(jobDividerClass(), "alloc"), "initWithFrame:", appkit.MakeRect(0, 0, jobListDividerWidth, 100))
	appkit.UseAutoLayout(v)
	jobDividers.Bind(v, l)

	return objc.Msg(v, "autorelease")
}

// SetFolded folds the tree to its strip, or unfolds it.
func (l *JobList) SetFolded(folded bool) {
	if l.isFolded == folded {
		return
	}

	l.isFolded = folded
	l.syncFold()
}

func (l *JobList) unfoldedWidth() float64 {
	if l.userWidth > 0 {
		return l.userWidth
	}

	return appkit.UISize(jobListWidth)
}

func (l *JobList) paneWidth() float64 {
	if l.View == objc.Nil {
		return 0
	}

	sv := objc.Msg(l.View, "superview")
	if sv == objc.Nil {
		return 0
	}

	return appkit.ViewBounds(sv).Size.Width
}

// clampWidth bounds an unfolded width: the tabs beside the tree keep
// jobListMinContentW, or the width their content needs if more (a tab's
// toolbar), so the tree never takes room the pane does not have, which
// AppKit would take from the window's sidebar or inspector instead
// (user feedback 2026-12-07).
//
// The tree is never narrower than its trailing column, which shows
// every value in full, plus a few characters of the labels: a pane too
// narrow for that lets the minimum win, as jobListMinWidth does.
func (l *JobList) clampWidth(w float64) float64 {
	minW := max(jobListMinWidth, l.trailW+jobListColumnPad+appkit.UISize(jobListMinLabelWidth))

	maxW := max(jobListMaxWidth, minW)
	if pw := l.paneWidth(); pw > 0 {
		maxW = min(jobListMaxWidth, pw-max(jobListMinContentW, l.contentNeed()))
		if maxW < minW {
			maxW = minW
		}
	}

	return min(max(w, minW), maxW)
}

// needProbePrio is the priority at which contentNeed squeezes the tab
// content: above NSLayoutPriorityDefaultLow (250), so what a tab would
// merely like gives way, such as a label that truncates or a search
// field's preferred width; below the compression resistance of a button
// or a segmented control (750), so their widths still count.
const needProbePrio = appkit.PriorityDefaultLow + 1

// contentNeed is the width the tab content beside the tree needs (0
// before placeBeside): its fitting width while a probe squeezes it at
// needProbePrio. The fitting width alone counts every wish above
// priority 50, and a shown tab's truncating labels then claimed their
// full text (414 pt for a script's Plan tab, which requires 36 pt).
func (l *JobList) contentNeed() float64 {
	if l.place.content == objc.Nil {
		return 0
	}

	l.measured++
	objc.Msg(l.place.needProbe, "setActive:", true)
	defer objc.Msg(l.place.needProbe, "setActive:", false)

	return objc.Send[appkit.Size](l.place.content, "fittingSize").Width
}

// fitColumns splits the tree's width w between its columns: the
// trailing one gets its measured width (trailW), the labels the rest of
// the clip view, which a legacy vertical scroller narrows.
func (l *JobList) fitColumns(w float64) {
	if l.outline == nil || l.outline.View == objc.Nil {
		return
	}

	avail := w - 1 // the scroll view's trailing inset
	if cw := appkit.ViewBounds(objc.Msg(l.outline.Scroll, "contentView")).Size.Width; cw > 0 {
		avail = cw
	}

	l.outline.SetColumnWidth("job", max(0.0, avail-l.trailW-jobListColumnPad))
	l.outline.SetColumnWidth("dur", l.trailW)
}

// trailText is what a row's trailing cell shows: its note, else its
// duration ("" none).
func trailText(r app.JobListRow) string {
	switch {
	case r.Note != "":
		return r.Note
	case r.Duration > 0:
		return shortDuration(r.Duration)
	}

	return ""
}

// measureTrail sets trailW to the widest trailing text of the listed
// rows, collapsed ones included (unfolding a group never changes the
// columns), in the cell font. The texts of the last Show keep their
// widths; the new ones are measured together. The cache holds only the
// texts listed now, so it is bounded by the rows.
func (l *JobList) measureTrail() {
	next := make(map[string]float64, len(l.trailCache))

	var missing []string

	for _, r := range l.all {
		t := trailText(r)
		if t == "" {
			continue
		}

		if _, seen := next[t]; seen {
			continue
		}

		w, ok := l.trailCache[t]
		if !ok {
			missing = append(missing, t)
			w = -1
		}

		next[t] = w
	}

	if len(missing) > 0 {
		for i, w := range l.outline.CellTextWidths(missing, appkit.CellText{Secondary: true, Right: true}) {
			next[missing[i]] = w
		}

		l.trailMeasured += len(missing)
	}

	widest := 0.0
	for _, w := range next {
		widest = max(widest, w)
	}

	l.trailCache = next
	l.trailW = max(appkit.UISize(jobListTrailMinWidth), widest)
}

// refitTrail measures the trailing column of the unfolded tree and, when
// its width changed, applies the tree's width and columns again.
func (l *JobList) refitTrail() {
	if l.isFolded {
		return
	}

	old := l.trailW
	if l.measureTrail(); math.Abs(l.trailW-old) < 0.5 {
		return
	}

	w := l.clampWidth(l.unfoldedWidth())
	objc.Msg(l.width, "setConstant:", w)
	objc.Msg(l.treeWidth, "setConstant:", w)
	l.place.sync(false, w)
	l.fitColumns(w)
}

func (l *JobList) setWidth(w float64) {
	if l.isFolded {
		return
	}

	w = l.clampWidth(w)
	l.userWidth = w

	objc.Msg(l.width, "setConstant:", w)
	objc.Msg(l.treeWidth, "setConstant:", w)
	l.place.sync(false, w)
	l.fitColumns(w)

	if sv := objc.Msg(l.View, "superview"); sv != objc.Nil {
		objc.Msg(sv, "layoutSubtreeIfNeeded")
	}
}

func (l *JobList) dividerMouseDown(event objc.ID) {
	if l.isFolded {
		l.dragging = false

		return
	}

	l.dragging = true
	l.dragStartX = objc.Send[appkit.Point](event, "locationInWindow").X
	l.dragStartW = l.Width()
}

func (l *JobList) dividerMouseDragged(event objc.ID) {
	if !l.dragging || l.isFolded {
		return
	}

	x := objc.Send[appkit.Point](event, "locationInWindow").X
	l.setWidth(l.dragStartW + (x - l.dragStartX))
}

func (l *JobList) dividerMouseUp(objc.ID) {
	l.dragging = false
}

func (l *JobList) syncFold() {
	if l.isFolded {
		l.dragging = false
	} else {
		l.measureTrail()
	}

	unfolded := l.clampWidth(l.unfoldedWidth())
	w := unfolded
	if l.isFolded {
		w = appkit.UISize(jobListFoldedWidth)
	}

	objc.Msg(l.width, "setConstant:", w)
	objc.Msg(l.treeWidth, "setConstant:", unfolded)
	appkit.SetHidden(l.expanded, l.isFolded)
	appkit.SetHidden(l.folded, !l.isFolded)
	if l.divider != objc.Nil {
		appkit.SetHidden(l.divider, l.isFolded)
		if win := objc.Msg(l.divider, "window"); win != objc.Nil {
			objc.Msg(win, "invalidateCursorRectsForView:", l.divider)
		}
	}
	l.place.sync(l.isFolded, w)

	if !l.isFolded {
		l.fitColumns(unfolded)
	}
}

// fitSuperview re-clamps the unfolded tree after its pane or the tab
// beside it changed (a resize, a tab switch). A folded tree is a fixed
// strip and measures nothing: unfolding clamps (syncFold), so a tab
// switch while folded costs no fitting pass.
func (l *JobList) fitSuperview() {
	if l.isFolded {
		return
	}

	w := l.clampWidth(l.unfoldedWidth())
	if math.Abs(l.Width()-w) < 0.5 {
		return
	}

	objc.Msg(l.width, "setConstant:", w)
	objc.Msg(l.treeWidth, "setConstant:", w)
	l.place.sync(false, w)
	l.fitColumns(w)
}

func (l *JobList) rescaleUI() {
	l.trailCache = nil // measured in the old font
	l.syncFold()
}

// Placement priorities: folded, the tree's top follows the tab content;
// unfolded, the pane's top wins over it.
const (
	treeTopPane          = float32(500)
	treeTopContentFolded = float32(999)
	treeTopContentOpen   = float32(250)
)

// treePlace holds the constraints that move the tree between its two
// placements; they stay active, only their priority and constant change.
type treePlace struct {
	topContent objc.ID // tree top == content top
	tabLead    objc.ID // tab bar leading == pane leading + inset (+ the tree)
	content    objc.ID // the tab content beside the tree
	needProbe  objc.ID // content width == 0 at needProbePrio, active only in contentNeed
	inset      float64
}

func (p treePlace) sync(folded bool, width float64) {
	if p.topContent == objc.Nil {
		return
	}

	prio, lead := treeTopContentOpen, p.inset+width
	if folded {
		prio, lead = treeTopContentFolded, p.inset
	}

	objc.Msg(p.topContent, "setPriority:", prio)
	objc.Msg(p.tabLead, "setConstant:", lead)
}

// placeBeside lays the tree out at a pane's leading edge (lead) beside
// its tab bar and the tab content below it, and returns the constraints
// to activate. Unfolded, the tree spans the pane from its top (top) to
// its bottom and the tab bar starts after it; folded, its strip runs
// beside the content only, so the tab bar keeps the pane's whole width
// (the 900 pt window fits every tab).
func (l *JobList) placeBeside(top, bottom, lead, tabBar, content objc.ID, tabInset float64) []objc.ID {
	l.place = treePlace{
		topContent: appkit.Equal(appkit.Anchor(l.View, "topAnchor"), appkit.Anchor(content, "topAnchor"), 0),
		tabLead:    appkit.Equal(appkit.Anchor(tabBar, "leadingAnchor"), lead, tabInset),
		content:    content,
		// Kept while inactive: the content owns it.
		needProbe: objc.Own(content, objc.Retain(appkit.EqualConst(appkit.Anchor(content, "widthAnchor"), 0))),
		inset:     tabInset,
	}
	objc.Msg(l.place.needProbe, "setPriority:", needProbePrio)

	topPane := appkit.Equal(appkit.Anchor(l.View, "topAnchor"), top, 0)
	objc.Msg(topPane, "setPriority:", treeTopPane)
	objc.Msg(l.place.topContent, "setPriority:", treeTopContentFolded)

	cs := []objc.ID{
		l.place.topContent, topPane, l.place.tabLead,
		appkit.GreaterOrEqual(appkit.Anchor(l.View, "topAnchor"), top, 0),
		appkit.Equal(appkit.Anchor(l.View, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(l.View, "bottomAnchor"), bottom, 0),
		appkit.Equal(appkit.Anchor(content, "leadingAnchor"), appkit.Anchor(l.View, "trailingAnchor"), 0),
	}

	w := appkit.UISize(jobListFoldedWidth)
	if !l.isFolded {
		w = l.clampWidth(l.unfoldedWidth())
	}

	l.place.sync(l.isFolded, w)

	if sv := objc.Msg(l.View, "superview"); sv != objc.Nil && sv != l.observedHost {
		l.observedHost = sv
		appkit.OnFrameChange(sv, l.fitSuperview)
	}

	return cs
}

func (l *JobList) syncEmpty() {
	empty := len(l.all) == 0
	appkit.SetHidden(l.empty, !empty)
	appkit.SetHidden(l.outline.Scroll, empty)
}

// Show lists rows (app.JobTree.Rows: each run's root followed by its
// nodes) with note under the tree, keeps the picked node selected and
// expanded into view, and expands the current run's root when it has
// statements. Nil rows show "No job yet". The tree reloads only when its
// shape changes; otherwise the rows on screen redraw.
func (l *JobList) Show(rows []app.JobListRow, note string) {
	l.all = rows
	shape := l.index()
	l.refitTrail()

	appkit.SetString(l.note, note)
	appkit.SetHidden(l.note, note == "")
	l.syncEmpty()

	if shape != l.shape {
		l.shape = shape
		l.outline.Reload(0)
	} else {
		l.outline.RedrawVisible()
	}

	if len(l.kids[jobRootItem]) > 0 && !l.outline.IsExpanded(jobRootItem) {
		l.outline.Expand(jobRootItem, false)
	}

	for item := range l.opening {
		if !l.lazy[item] {
			delete(l.opening, item)

			if len(l.kids[item]) > 0 && !l.outline.IsExpanded(item) {
				l.outline.Expand(item, false)
			}
		}
	}

	if l.pending == 0 { // else a selection on its way to selected: leave it
		l.SelectNode(l.picked)
	}
}

// index maps rows to outline items and returns the tree's shape.
func (l *JobList) index() string {
	l.rows, l.items, l.roots = l.rows[:0], l.items[:0], l.roots[:0]
	l.kids, l.lazy, l.rowOf = map[uint64][]uint64{}, map[uint64]bool{}, make(map[uint64]int, len(l.all))

	var shape strings.Builder

	for i, r := range l.all {
		item := nodeItem(treeNode{past: r.Past, stmt: r.Stmt, group: r.Group})

		switch {
		case r.Stmt < 0 && r.Group < 0:
			l.roots = append(l.roots, item)
			l.lazy[item] = r.Lazy
		case r.InGroup >= 0:
			g := nodeItem(treeNode{past: r.Past, stmt: -1, group: r.InGroup})
			l.kids[g] = append(l.kids[g], item)
		default:
			root := nodeItem(runRoot(r.Past))
			l.kids[root] = append(l.kids[root], item)
		}

		if r.Past == 0 {
			l.rows = append(l.rows, r)
			l.items = append(l.items, item)
		}

		l.rowOf[item] = i
		fmt.Fprintf(&shape, "%d.%d.%t,", item, r.InGroup, r.Lazy)
	}

	return shape.String()
}

// expanding lists a past script's statements when its node unfolds
// before they are listed.
func (l *JobList) expanding(item uint64) {
	if !l.lazy[item] {
		return
	}

	if l.opening == nil {
		l.opening = map[uint64]bool{}
	}

	l.opening[item] = true

	if l.onExpandPast != nil {
		l.onExpandPast(itemNode(item).past)
	}
}

// CollapsePast folds past run id's node (its statements were dropped, or
// could not be listed).
func (l *JobList) CollapsePast(id int64) {
	item := nodeItem(runRoot(id))
	delete(l.opening, item)

	if l.outline.IsExpanded(item) {
		l.outline.Collapse(item, false)
	}
}

// Select selects the current run's node stmt (-1: the root) without
// calling onPick, expanding its group if it is a run.
func (l *JobList) Select(stmt int) { l.SelectNode(treeNode{stmt: stmt, group: -1}) }

// SelectGroup selects the current run's group node g without calling
// back.
func (l *JobList) SelectGroup(g int) { l.SelectNode(treeNode{stmt: -1, group: g}) }

// SelectNode selects node n without calling onPick, expanding its run's
// root (a past run's) and its group into view.
func (l *JobList) SelectNode(n treeNode) {
	l.picked = n
	item := nodeItem(n)

	i, ok := l.rowOf[item]
	if !ok {
		if n.group < 0 {
			l.outline.Deselect() // a pick no longer listed: mark nothing
		}

		return
	}

	if root := nodeItem(runRoot(n.past)); n.past != 0 && item != root && !l.outline.IsExpanded(root) {
		l.outline.Expand(root, false)
	}

	if g := l.all[i].InGroup; g >= 0 {
		if gi := nodeItem(treeNode{past: n.past, stmt: -1, group: g}); !l.outline.IsExpanded(gi) {
			l.outline.Expand(gi, false)
		}
	}

	if l.outline.Selected() != item {
		l.outline.Select(item)
	}
}

// selected follows a selection the user made (OnSelect runs after
// AppKit's selection change, also for Select's: those are the picked
// node already and are ignored). The pick is the panes': onPick selects
// what they show, the node or back the one before.
// selecting notes a selection the pick has not seen yet (a click, or a
// smoke check's select): Show must not put the old pick back over it
// before selected runs.
func (l *JobList) selecting(item uint64) {
	if item != 0 && item != l.pickedItem() {
		l.pending = item
	}
}

// pickedItem is the item of the pick the tree shows.
func (l *JobList) pickedItem() uint64 { return nodeItem(l.picked) }

func (l *JobList) selected(item uint64) {
	l.pending = 0

	if item == 0 {
		return
	}

	if n := itemNode(item); n != l.picked && l.onPick != nil {
		l.onPick(n)
	}
}

func (l *JobList) reclicked(item uint64) {
	if item != 0 && l.onReclick != nil {
		l.onReclick(itemNode(item))
	}
}

func (l *JobList) doubleClicked(item uint64) {
	if item != 0 && l.onDoubleClick != nil {
		l.onDoubleClick(itemNode(item))
	}
}

// GroupItem is the outline item of the current run's group g (smoke
// checks).
func (l *JobList) GroupItem(g int) uint64 { return groupItem(g) }

// PickedGroup is the current run's picked group (-1: none; smoke
// checks).
func (l *JobList) PickedGroup() int {
	if l.picked.past != 0 {
		return -1
	}

	return l.picked.group
}

// IsExpanded reports whether group g shows its runs (smoke checks).
func (l *JobList) IsExpanded(g int) bool { return l.outline.IsExpanded(groupItem(g)) }

// FoldButton is the « button (smoke checks click it).
func (l *JobList) FoldButton() objc.ID { return l.foldBtn }

// UnfoldButton is the folded strip's button (smoke checks click it).
func (l *JobList) UnfoldButton() objc.ID { return l.unfoldBtn }

// Folded reports whether the tree is folded to its strip (smoke checks).
func (l *JobList) Folded() bool { return l.isFolded }

// Width is the tree's width constraint (smoke checks).
func (l *JobList) Width() float64 { return objc.Send[float64](l.width, "constant") }

// TrailWidth is the trailing column's measured width (tests and smoke
// checks).
func (l *JobList) TrailWidth() float64 { return l.trailW }

// MaxWidth is the widest the unfolded tree may be in its pane now: the
// bound clampWidth applies to unfolding, a drag, a resize and a restore
// alike (tests and smoke checks).
func (l *JobList) MaxWidth() float64 { return l.clampWidth(jobListMaxWidth) }

// Divider is the tree's trailing resize handle (tests and smoke checks).
func (l *JobList) Divider() objc.ID { return l.divider }

// Rows returns the current run's nodes, its root first (smoke checks).
func (l *JobList) Rows() []app.JobListRow { return l.rows }

// PastRows returns the past runs' nodes in tree order (smoke checks).
func (l *JobList) PastRows() []app.JobListRow {
	var out []app.JobListRow

	for _, r := range l.all {
		if r.Past != 0 {
			out = append(out, r)
		}
	}

	return out
}

// PastItem is the outline item of past run runID's node stmt (-1: its
// root; tests and smoke checks).
func (l *JobList) PastItem(runID int64, stmt int) uint64 {
	return nodeItem(treeNode{past: runID, stmt: stmt, group: -1})
}

// PastSymbol is the status icon past run runID's root shows on screen
// ("" when it is not listed; smoke checks).
func (l *JobList) PastSymbol(runID int64) string {
	item := nodeItem(runRoot(runID))

	i, ok := l.rowOf[item]
	if !ok {
		return ""
	}

	if sym, shown := l.outline.ShownSymbol(item); shown {
		return sym
	}

	return treeSymbol(l.all[i].State)
}

// TrailText is what the trailing column shows for row r (smoke checks).
func TrailText(r app.JobListRow) string { return trailText(r) }

// pickedPastNode is what Picked gives while a past run's node is picked.
const pickedPastNode = -3

// Picked is the current run's picked node: a statement's index, -1 for
// the root or a group; pickedPastNode while a past run's node is picked.
func (l *JobList) Picked() int {
	if l.picked.past != 0 {
		return pickedPastNode
	}

	if l.picked.group >= 0 {
		return -1
	}

	return l.picked.stmt
}

// Outline is the tree's outline view (smoke checks drive it).
func (l *JobList) Outline() *appkit.Outline { return l.outline }

// Item is the outline item of the current run's node stmt (-1: the
// root).
func (l *JobList) Item(stmt int) uint64 { return jobItem(stmt) }

// Symbol is the status icon node i (0: the root) shows on screen; a node
// in a folded group, which has no row, gives its state's icon (smoke
// checks).
func (l *JobList) Symbol(i int) string {
	if i < 0 || i >= len(l.rows) || i >= len(l.items) {
		return ""
	}

	if sym, ok := l.outline.ShownSymbol(l.items[i]); ok {
		return sym
	}

	return treeSymbol(l.rows[i].State)
}

// Note is the line under the tree (smoke checks).
func (l *JobList) Note() string { return appkit.StringValue(l.note) }

// Menu is the current run's node stmt's context menu (smoke checks).
func (l *JobList) Menu(stmt int) []appkit.MenuItem {
	if l.menu == nil {
		return nil
	}

	return l.menu(treeNode{stmt: stmt, group: -1})
}

// treeSymbol is the SF Symbol of a job state.
func treeSymbol(state string) string {
	switch state {
	case app.StatementDone:
		return "checkmark.circle"
	case app.StatementRunning:
		return "circle.dotted"
	case app.StatementFailed:
		return "xmark.octagon"
	case app.StatementCancelled:
		return "slash.circle"
	case app.StatementUnknown:
		return "questionmark.circle"
	case app.GroupHandled:
		return "exclamationmark.circle"
	}

	return "clock"
}

// jobListSource feeds the tree.
type jobListSource struct{ l *JobList }

func (s jobListSource) Children(parent uint64) []uint64 {
	if parent == 0 {
		return s.l.roots
	}

	return s.l.kids[parent]
}

func (s jobListSource) Expandable(item uint64) bool {
	return len(s.l.kids[item]) > 0 || s.l.lazy[item]
}

func (s jobListSource) row(item uint64) (app.JobListRow, bool) {
	i, ok := s.l.rowOf[item]
	if !ok {
		return app.JobListRow{}, false
	}

	return s.l.all[i], true
}

func (s jobListSource) Cell(item uint64) appkit.OutlineCell {
	r, ok := s.row(item)
	if !ok {
		return appkit.OutlineCell{}
	}

	return appkit.OutlineCell{Title: r.Label, Symbol: treeSymbol(r.State), ToolTip: r.ToolTip, Secondary: r.Expression}
}

func (s jobListSource) CellText(item uint64, column string) appkit.CellText {
	r, ok := s.row(item)
	if !ok || column != "dur" {
		return appkit.CellText{}
	}

	t := trailText(r)
	if t == "" {
		return appkit.CellText{}
	}

	return appkit.CellText{Text: t, Secondary: true, Right: true}
}

// shortDuration is a duration in the tree: "850 ms", "4.2 s", "3m5s".
func shortDuration(d time.Duration) string {
	if d < time.Minute {
		return seconds(d)
	}

	return d.Truncate(time.Second).String()
}
