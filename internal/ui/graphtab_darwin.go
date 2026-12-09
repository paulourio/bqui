//go:build darwin

package ui

import (
	"math"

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
// by side in a split view. The pane folds away with its header button
// and comes back with a button at the tab's bottom-leading corner; each
// main window keeps its own width and fold state across launches
// (app.Window.StatementPane).
type graphTab struct {
	View   objc.ID
	split  objc.ID
	stmt   *StatementPane
	Unfold objc.ID            // shown while the pane is folded
	state  statementPaneStore // nil: nothing is remembered
	post   func(func())

	width    float64
	folded   bool
	restored bool    // the saved width was applied once the split had a size
	moving   bool    // restore is moving the divider: not the user's width
	splitW   float64 // the split's width at the last record
	pending  bool    // a divider move restore posted has not run yet
	misses   int     // restore's moves in a row that left the pane off its width
}

// Split view settings.
const (
	splitDividerThin     = int64(2) // NSSplitViewDividerStyleThin
	statementHolding     = float32(260)
	graphHolding         = float32(250)
	statementMinGraphW   = 200.0 // the graph keeps at least this much
	statementStartHeight = 100.0
	// maxRestoreMisses bounds restore's divider moves in a row that do
	// not reach the width (a split too narrow for the pane's minimum, or
	// a layout that resizes the split back each time the divider moves):
	// past it restore stops moving the divider until the user moves it or
	// unfolds the pane, instead of a move per layout pass forever.
	maxRestoreMisses = 3
)

// newGraphTab builds the tab; post is the window's main-thread dispatch.
func newGraphTab(stmt *StatementPane, graph objc.ID, state statementPaneStore, post func(func())) *graphTab {
	t := &graphTab{stmt: stmt, state: state, post: orMain(post), width: app.StatementWidth}
	if state != nil {
		t.width, t.folded = state.StatementPane()
	}

	t.split = objc.Msg(objc.New("NSSplitView"), "autorelease")
	objc.Msg(t.split, "setVertical:", true)
	objc.Msg(t.split, "setDividerStyle:", splitDividerThin)
	appkit.SetIdentifier(t.split, "graph-tab-split")

	// Starting frames in the saved proportion: AppKit scales them to the
	// split's first size, and restore then sets the exact width.
	for i, v := range []objc.ID{stmt.View, graph} {
		objc.Msg(v, "setTranslatesAutoresizingMaskIntoConstraints:", true)
		objc.Msg(v, "setFrame:", appkit.MakeRect(0, 0, []float64{t.width, t.width * 2}[i], statementStartHeight))
		objc.Msg(t.split, "addSubview:", v)
	}

	objc.Msg(t.split, "setHoldingPriority:forSubviewAtIndex:", statementHolding, int64(0))
	objc.Msg(t.split, "setHoldingPriority:forSubviewAtIndex:", graphHolding, int64(1))

	t.View = appkit.NewView()
	appkit.AddFilling(t.View, t.split, 0)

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
	appkit.SetHidden(t.Unfold, !t.folded)

	appkit.OnFrameChange(t.split, t.restore)

	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	objc.Msg(center, "addObserver:selector:name:object:", objc.TargetFor(t.split, func(objc.ID) { t.record() }),
		objc.Sel(objc.ActionSelector), objc.String("NSSplitViewDidResizeSubviewsNotification"), t.split)

	return t
}

// restore applies the saved width whenever the split changes size:
// AppKit lays the subviews out proportionally before the first size, and
// on a resize it takes the width from the graph first (its holding
// priority is lower), so a narrower split, such as one beside an
// unfolded job tree, would leave the graph a sliver. From the first size
// on, record keeps the user's divider moves, in narrow windows too.
func (t *graphTab) restore() {
	w := appkit.ViewBounds(t.split).Size.Width
	if w <= 0 {
		return
	}

	first := !t.restored

	if !first && (t.folded || math.Abs(t.StatementWidth()-t.fitWidth()) < 0.5) {
		t.splitW = w
		t.misses = 0

		return
	}

	// One move at a time, and none past maxRestoreMisses: each frame
	// change would otherwise post another move, and a layout that keeps
	// resizing the split flooded the main queue.
	if t.pending || (!first && t.misses >= maxRestoreMisses) {
		t.splitW = w

		return
	}

	// Inside the layout pass that sized the split, AppKit would undo a
	// new divider position: move it on the next main-loop turn, to the
	// width the split has room for then.
	t.pending = true

	t.post(func() {
		t.pending = false

		if !t.folded {
			at := t.fitWidth()

			t.moving = true
			objc.Msg(t.split, "setPosition:ofDividerAtIndex:", at, int64(0))
			t.moving = false

			if math.Abs(t.StatementWidth()-at) < 0.5 {
				t.misses = 0
			} else {
				t.misses++
			}
		}

		t.splitW = appkit.ViewBounds(t.split).Size.Width
		t.restored = true
	})
}

// fitWidth is the pane's width in the split: the saved width or, in a
// split too narrow for it, what leaves the graph statementMinGraphW,
// without forgetting the saved width.
func (t *graphTab) fitWidth() float64 {
	w := appkit.ViewBounds(t.split).Size.Width

	return max(min(t.width, w-statementMinGraphW), app.MinStatementWidth)
}

// record remembers a divider the user moved. A resize of the split itself
// (the window, or a job tree beside the tabs) is not a move: AppKit
// resizes the subviews then, and restore sets the divider.
func (t *graphTab) record() {
	sw := appkit.ViewBounds(t.split).Size.Width
	resized := sw != t.splitW
	t.splitW = sw

	if !t.restored || t.folded || t.moving || resized {
		return
	}

	w := appkit.ViewBounds(t.stmt.View).Size.Width
	if w < app.MinStatementWidth {
		return
	}

	t.width = w
	t.misses = 0
	t.save()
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
	appkit.SetHidden(t.Unfold, !folded)
	objc.Msg(t.split, "adjustSubviews")

	if !folded {
		// Back at the saved width, or what the split has room for.
		t.misses = 0
		t.moving = true
		objc.Msg(t.split, "setPosition:ofDividerAtIndex:", t.fitWidth(), int64(0))
		t.moving = false
		objc.Msg(t.split, "layoutSubtreeIfNeeded")
		t.stmt.Revealed()
	}

	t.save()
}

// Folded reports whether the statement pane is folded away (smoke
// checks).
func (t *graphTab) Folded() bool { return t.folded }

// StatementWidth is the statement pane's width on screen (smoke checks).
func (t *graphTab) StatementWidth() float64 { return appkit.ViewBounds(t.stmt.View).Size.Width }

// Restored reports whether the split view has received its initial size
// and applied the saved divider position (smoke checks).
func (t *graphTab) Restored() bool { return t.restored }

// SetStatementWidth moves the split divider to w (as if dragged by the
// user), recording and saving the new width when restored (smoke checks).
func (t *graphTab) SetStatementWidth(w float64) {
	if t.restored {
		t.splitW = appkit.ViewBounds(t.split).Size.Width
	}

	objc.Msg(t.split, "setPosition:ofDividerAtIndex:", w, int64(0))
	objc.Msg(t.split, "layoutSubtreeIfNeeded")
}
