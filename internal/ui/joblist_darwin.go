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
	// jobListTrailCacheMax bounds the measured trailing texts kept
	// (running statements' durations change every second).
	jobListTrailCacheMax = 512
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

// Job tree item handles: the run's job is the root, statement i is i+2,
// group g is groupItemBase+g.
const (
	jobRootItem   uint64 = 1
	groupItemBase uint64 = 1 << 40
)

func jobItem(stmt int) uint64 { return uint64(stmt + 2) } //nolint:gosec // stmt ≥ -1

func jobStmt(item uint64) int { return int(item) - 2 } //nolint:gosec // handles are small

func groupItem(g int) uint64 { return groupItemBase + uint64(g) } //nolint:gosec // g ≥ 0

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
// a node calls onPick with the statement's index (-1: the root).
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
	// jobListTrailMinWidth (measureTrail); trailCache holds the measured
	// texts' widths in the current font.
	trailW     float64
	trailCache map[string]float64

	rows   []app.JobListRow
	picked int // -1: the root (or a group: pickedGroup)
	// pickedGroup is the picked group node (-1: none).
	pickedGroup int
	// pending is a selection made in the outline that selected has not
	// handled yet (0: none).
	pending            uint64
	onPick             func(stmt int)
	onPickGroup        func(g int)
	onReclick          func(stmt int)
	onReclickGroup     func(g int)
	onDoubleClick      func(stmt int)
	onDoubleClickGroup func(g int)
	// tree is rows as outline items: each row's item, the root's
	// children, a group's runs, and the row of each item.
	items []uint64
	top   []uint64
	runs  map[uint64][]uint64
	rowOf map[uint64]int
	shape string // the tree's structure, to reload only when it changes
	// menu builds a node's context menu (nil: none).
	menu func(stmt int) []appkit.MenuItem
}

// newJobList builds a folded, empty job tree.
func newJobList(onPick func(int)) *JobList {
	l := &JobList{picked: -1, pickedGroup: -1, onPick: onPick, isFolded: true, trailW: appkit.UISize(jobListTrailMinWidth)}

	l.outline = appkit.NewOutline(jobListSource{l}, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "job", Width: jobListWidth - jobListTrailMinWidth - jobListColumnPad},
			{ID: "dur", Width: jobListTrailMinWidth},
		},
		OnSelect:           l.selected,
		OnSelectNow:        l.selecting,
		OnReclick:          l.reclicked,
		OnDoubleClick:      l.doubleClicked,
		NoHorizontalScroll: true,
		Menu: func(item uint64) []appkit.MenuItem {
			if l.menu == nil || item == 0 {
				return nil
			}

			return l.menu(jobStmt(item))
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
// columns), in the cell font. Texts measured before come from
// trailCache.
func (l *JobList) measureTrail() {
	if len(l.trailCache) > jobListTrailCacheMax {
		l.trailCache = nil
	}

	if l.trailCache == nil {
		l.trailCache = map[string]float64{}
	}

	widest := 0.0
	cell := appkit.CellText{Secondary: true, Right: true}

	for _, r := range l.rows {
		t := trailText(r)
		if t == "" {
			continue
		}

		w, ok := l.trailCache[t]
		if !ok {
			w = l.outline.CellTextWidth([]string{t}, cell)
			l.trailCache[t] = w
		}

		widest = max(widest, w)
	}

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
	empty := len(l.rows) == 0
	appkit.SetHidden(l.empty, !empty)
	appkit.SetHidden(l.outline.Scroll, empty)
}

// Show lists rows (app.JobListRows: the root first) with note under the
// tree, keeps the picked node selected and expanded into view, and
// expands the root. Nil rows show "No job yet". The tree reloads only
// when its shape changes; otherwise the rows on screen redraw.
func (l *JobList) Show(rows []app.JobListRow, note string) {
	l.rows = rows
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

	if len(rows) > 1 && !l.outline.IsExpanded(jobRootItem) {
		l.outline.Expand(jobRootItem, false)
	}

	switch {
	case l.pending != 0: // a selection on its way to selected: leave it
	case l.pickedGroup >= 0:
		l.SelectGroup(l.pickedGroup)
	default:
		l.Select(l.picked)
	}
}

// index maps rows to outline items and returns the tree's shape.
func (l *JobList) index() string {
	l.items, l.top = l.items[:0], l.top[:0]
	l.runs, l.rowOf = map[uint64][]uint64{}, make(map[uint64]int, len(l.rows))

	var shape strings.Builder

	for i, r := range l.rows {
		item := jobRootItem

		switch {
		case i == 0:
		case r.Group >= 0:
			item = groupItem(r.Group)
			l.top = append(l.top, item)
		case r.InGroup >= 0:
			item = jobItem(r.Stmt)
			g := groupItem(r.InGroup)
			l.runs[g] = append(l.runs[g], item)
		default:
			item = jobItem(r.Stmt)
			l.top = append(l.top, item)
		}

		l.items = append(l.items, item)
		l.rowOf[item] = i
		fmt.Fprintf(&shape, "%d.%d,", item, r.InGroup)
	}

	return shape.String()
}

// Select selects node stmt (-1: the root) without calling onPick,
// expanding its group if it is a run.
func (l *JobList) Select(stmt int) {
	l.picked, l.pickedGroup = stmt, -1

	i, ok := l.rowOf[jobItem(stmt)]
	if !ok {
		l.outline.Deselect() // a pick no longer listed: mark nothing

		return
	}

	if g := l.rows[i].InGroup; g >= 0 && !l.outline.IsExpanded(groupItem(g)) {
		l.outline.Expand(groupItem(g), false)
	}

	if l.outline.Selected() != jobItem(stmt) {
		l.outline.Select(jobItem(stmt))
	}
}

// SelectGroup selects group node g without calling back.
func (l *JobList) SelectGroup(g int) {
	l.picked, l.pickedGroup = -1, g

	if _, ok := l.rowOf[groupItem(g)]; ok && l.outline.Selected() != groupItem(g) {
		l.outline.Select(groupItem(g))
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
func (l *JobList) pickedItem() uint64 {
	if l.pickedGroup >= 0 {
		return groupItem(l.pickedGroup)
	}

	return jobItem(l.picked)
}

func (l *JobList) selected(item uint64) {
	l.pending = 0

	if item == 0 {
		return
	}

	if item >= groupItemBase {
		if g := int(item - groupItemBase); g != l.pickedGroup && l.onPickGroup != nil { //nolint:gosec // small
			l.onPickGroup(g)
		}

		return
	}

	if stmt := jobStmt(item); (stmt != l.picked || l.pickedGroup >= 0) && l.onPick != nil {
		l.onPick(stmt)
	}
}

func (l *JobList) reclicked(item uint64) {
	if item == 0 {
		return
	}

	if item >= groupItemBase {
		if l.onReclickGroup != nil {
			l.onReclickGroup(int(item - groupItemBase)) //nolint:gosec // small
		}

		return
	}

	if stmt := jobStmt(item); stmt >= 0 && l.onReclick != nil {
		l.onReclick(stmt)
	}
}

func (l *JobList) doubleClicked(item uint64) {
	if item == 0 {
		return
	}

	if item >= groupItemBase {
		if l.onDoubleClickGroup != nil {
			l.onDoubleClickGroup(int(item - groupItemBase)) //nolint:gosec // small
		}

		return
	}

	if stmt := jobStmt(item); stmt >= 0 && l.onDoubleClick != nil {
		l.onDoubleClick(stmt)
	}
}

// GroupItem is the outline item of group g (smoke checks).
func (l *JobList) GroupItem(g int) uint64 { return groupItem(g) }

// PickedGroup is the picked group (-1: none; smoke checks).
func (l *JobList) PickedGroup() int { return l.pickedGroup }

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

// Rows returns the listed nodes, the root first (smoke checks).
func (l *JobList) Rows() []app.JobListRow { return l.rows }

// Picked is the picked node: a statement's index, -1 for the root.
func (l *JobList) Picked() int { return l.picked }

// Outline is the tree's outline view (smoke checks drive it).
func (l *JobList) Outline() *appkit.Outline { return l.outline }

// Item is the outline item of node stmt (-1: the root).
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

// Menu is node stmt's context menu (smoke checks).
func (l *JobList) Menu(stmt int) []appkit.MenuItem {
	if l.menu == nil {
		return nil
	}

	return l.menu(stmt)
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
	switch {
	case parent == 0 && len(s.l.rows) > 0:
		return []uint64{jobRootItem}
	case parent == jobRootItem:
		return s.l.top
	}

	return s.l.runs[parent]
}

func (s jobListSource) Expandable(item uint64) bool {
	return item == jobRootItem && len(s.l.top) > 0 || len(s.l.runs[item]) > 0
}

func (s jobListSource) row(item uint64) (app.JobListRow, bool) {
	i, ok := s.l.rowOf[item]
	if !ok {
		return app.JobListRow{}, false
	}

	return s.l.rows[i], true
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
