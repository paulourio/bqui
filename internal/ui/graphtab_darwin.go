//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// statementPaneStore reads and persists a window's Exec Graph
// statement pane state (nil: kept in memory only, as in a Results
// window).
type statementPaneStore interface {
	StatementPane() (width float64, folded bool)
	SetStatementPane(width float64, folded bool)
}

// graphTab is the Exec Graph tab: the statement pane and the graph side
// by side, with a divider between them. The pane folds away with its
// header button and comes back with a button at the tab's bottom-leading
// corner; each main window keeps its own width and fold state across
// launches (app.Window.StatementPane).
//
// The tab places the pane, the divider and the graph by frame, not with
// a split view or constraints: nothing inside it reaches the window's
// layout, so a divider drag or a pane's content never resizes the
// sidebar, the inspector or the editor. An NSSplitView here let a drag
// resize the sidebar (user feedback 2026-12-09).
type graphTab struct {
	View    objc.ID
	graph   objc.ID
	divider objc.ID
	stmt    *StatementPane
	Unfold  objc.ID            // shown while the pane is folded
	state   statementPaneStore // nil: nothing is remembered

	width    float64 // the wanted width, saved; the pane shows statementFit of it
	folded   bool
	restored bool // the tab has had a width and placed its panes
}

// NSView autoresizing masks for the frame-placed panes.
const (
	resizeMaxX   uint64 = 4  // NSViewMaxXMargin
	resizeHeight uint64 = 16 // NSViewHeightSizable
)

// NSEvent masks a divider drag tracks.
const (
	leftMouseUpMask      = uint64(1) << 2
	leftMouseDraggedMask = uint64(1) << 6
	leftMouseUpType      = uint64(2)
)

var (
	statementDividers     objc.Registry[*graphTab]
	statementDividerClass = objc.LazyClass("BQUIStatementDivider", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "acceptsFirstMouse:", Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
			{Sel: "resetCursorRects", Fn: func(self objc.ID, _ objc.SEL) {
				objc.Msg(self, "addCursorRect:cursor:", appkit.ViewBounds(self),
					objc.Msg(objc.Cls("NSCursor"), "resizeLeftRightCursor"))
			}},
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) {
				b := appkit.ViewBounds(self)
				objc.Msg(appkit.SystemColor("separatorColor"), "setFill")
				objc.Msg(objc.Cls("NSBezierPath"), "fillRect:",
					appkit.MakeRect(statementDividerGrab, 0, statementDividerW, b.Size.Height))
			}},
			{Sel: "mouseDown:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				if t, ok := statementDividers.Get(self); ok {
					t.track(event)
				}
			}},
		}
	})
)

// newGraphTab builds the tab.
func newGraphTab(stmt *StatementPane, graph objc.ID, state statementPaneStore) *graphTab {
	t := &graphTab{stmt: stmt, graph: graph, state: state, width: app.StatementWidth}
	if state != nil {
		t.width, t.folded = state.StatementPane()
	}

	t.View = appkit.NewView()
	appkit.SetIdentifier(t.View, "graph-tab")

	t.divider = objc.Msg(objc.Msg(objc.Msg(statementDividerClass(), "alloc"), "initWithFrame:",
		appkit.MakeRect(0, 0, 2*statementDividerGrab+statementDividerW, statementStartHeight)), "autorelease")
	statementDividers.Bind(t.divider, t)
	appkit.SetIdentifier(t.divider, "statement-divider")

	// place sets every pane's x and width, so their masks leave the
	// trailing margin flexible: a fixed one turns the last frames into
	// constraints with a minimum width that follows the tab's last width
	// (the pane plus the graph's minimum), which the job tree's clamp
	// read as room the tab needs.
	for _, v := range []objc.ID{stmt.View, graph, t.divider} {
		objc.Msg(v, "setTranslatesAutoresizingMaskIntoConstraints:", true)
		objc.Msg(v, "setAutoresizingMask:", resizeMaxX|resizeHeight)
	}

	// The divider last, so it takes the clicks on its grab area over
	// the panes' edges.
	for _, v := range []objc.ID{stmt.View, graph, t.divider} {
		objc.Msg(t.View, "addSubview:", v)
	}

	t.Unfold = appkit.IconButton(appkit.Icon{Symbol: "sidebar.left"}, "Show Statement", func() { t.setFolded(false) })
	appkit.SetIdentifier(t.Unfold, "statement-unfold")
	appkit.UseAutoLayout(t.Unfold)
	objc.Msg(t.View, "addSubview:", t.Unfold)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(t.Unfold, "leadingAnchor"), appkit.Anchor(t.View, "leadingAnchor"), statementInset),
		appkit.Equal(appkit.Anchor(t.Unfold, "bottomAnchor"), appkit.Anchor(t.View, "bottomAnchor"), -statementInset),
	)

	stmt.onFold = func() { t.setFolded(true) }
	appkit.SetHidden(stmt.View, t.folded)
	appkit.SetHidden(t.divider, t.folded)
	appkit.SetHidden(t.Unfold, !t.folded)

	appkit.OnFrameChange(t.View, t.place)

	return t
}

// Starting height of the panes before the tab has a size.
const statementStartHeight = 100.0

// place sets the panes' frames for the tab's size: the pane at
// statementFit of the saved width, the divider at its trailing edge and
// the graph in the rest, or the graph alone while the pane is folded.
func (t *graphTab) place() {
	b := appkit.ViewBounds(t.View)
	total, h := b.Size.Width, b.Size.Height

	if total <= 0 {
		return
	}

	t.restored = true

	if t.folded {
		objc.Msg(t.graph, "setFrame:", appkit.MakeRect(0, 0, total, h))

		return
	}

	w := statementFit(total, t.width)
	objc.Msg(t.stmt.View, "setFrame:", appkit.MakeRect(0, 0, w, h))
	objc.Msg(t.divider, "setFrame:", appkit.MakeRect(w-statementDividerGrab, 0, 2*statementDividerGrab+statementDividerW, h))
	objc.Msg(t.graph, "setFrame:", appkit.MakeRect(w+statementDividerW, 0, max(total-w-statementDividerW, 0), h))

	if win := objc.Msg(t.View, "window"); win != objc.Nil {
		objc.Msg(win, "invalidateCursorRectsForView:", t.divider)
	}
}

// track follows a divider drag from its mouse-down event until the button
// comes up, as NSSplitView does, and saves the width it ends at.
func (t *graphTab) track(down objc.ID) {
	if t.folded {
		return
	}

	nsApp := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
	until := objc.Msg(objc.Cls("NSDate"), "distantFuture")
	mode := objc.String("NSEventTrackingRunLoopMode")
	startX := objc.Send[appkit.Point](down, "locationInWindow").X
	startW := t.StatementWidth()

	for {
		e := objc.Msg(nsApp, "nextEventMatchingMask:untilDate:inMode:dequeue:",
			leftMouseDraggedMask|leftMouseUpMask, until, mode, true)
		if e == objc.Nil {
			break
		}

		t.resize(startW + objc.Send[appkit.Point](e, "locationInWindow").X - startX)

		if objc.Send[uint64](e, "type") == leftMouseUpType {
			break
		}
	}

	t.save()
}

// resize shows the pane at w, or at what the tab has room for, and takes
// that as the wanted width.
func (t *graphTab) resize(w float64) {
	if total := appkit.ViewBounds(t.View).Size.Width; total > 0 {
		w = statementFit(total, w)
	}

	t.width = min(max(w, app.MinStatementWidth), app.MaxStatementWidth)
	t.place()
}

func (t *graphTab) save() {
	if t.state != nil {
		t.state.SetStatementPane(t.width, t.folded)
	}
}

// setFolded folds the statement pane away or brings it back at its
// width.
func (t *graphTab) setFolded(folded bool) {
	if folded == t.folded {
		return
	}

	t.folded = folded
	appkit.SetHidden(t.stmt.View, folded)
	appkit.SetHidden(t.divider, folded)
	appkit.SetHidden(t.Unfold, !folded)
	t.place()

	if !folded {
		objc.Msg(t.stmt.View, "layoutSubtreeIfNeeded")
		t.stmt.Revealed()
	}

	t.save()
}

// Folded reports whether the statement pane is folded away (smoke
// checks).
func (t *graphTab) Folded() bool { return t.folded }

// StatementWidth is the statement pane's width on screen (smoke checks).
func (t *graphTab) StatementWidth() float64 { return appkit.ViewBounds(t.stmt.View).Size.Width }

// Restored reports whether the tab has had a size and placed its panes
// (smoke checks).
func (t *graphTab) Restored() bool { return t.restored }

// SetStatementWidth sets the pane's width to w as a divider drag ending
// there does, and saves it (smoke checks).
func (t *graphTab) SetStatementWidth(w float64) {
	t.resize(w)
	t.save()
}
