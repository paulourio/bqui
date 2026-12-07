//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// graphTab is the Exec Graph tab: the statement pane and the graph side
// by side in a split view. The pane folds away with its header button
// and comes back with a button at the tab's bottom-leading corner; its
// width and fold state are shared by every window and kept across
// launches (app.State.StatementPane).
type graphTab struct {
	View   objc.ID
	split  objc.ID
	stmt   *StatementPane
	Unfold objc.ID    // shown while the pane is folded
	state  *app.State // nil: nothing is remembered
	post   func(func())

	width    float64
	folded   bool
	restored bool // the saved width was applied once the split had a size
	moving   bool // restore is moving the divider: not the user's width
}

// Split view settings.
const (
	splitDividerThin     = int64(2) // NSSplitViewDividerStyleThin
	statementHolding     = float32(260)
	graphHolding         = float32(250)
	statementMinGraphW   = 200.0 // the graph keeps at least this much
	statementStartHeight = 100.0
)

// newGraphTab builds the tab; post is the window's main-thread dispatch.
func newGraphTab(stmt *StatementPane, graph objc.ID, state *app.State, post func(func())) *graphTab {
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

// restore applies the saved width once the split has its first size:
// AppKit lays the subviews out proportionally before that. From then on
// record keeps the user's divider moves, in narrow windows too.
func (t *graphTab) restore() {
	w := appkit.ViewBounds(t.split).Size.Width
	if t.restored || w <= 0 {
		return
	}

	t.restored = true

	// In a window too narrow for the saved width, the pane takes what
	// leaves the graph statementMinGraphW, without forgetting the saved
	// width. Inside the layout pass that sized the split, AppKit would
	// undo a new divider position: move it on the next main-loop turn.
	at := max(min(t.width, w-statementMinGraphW), app.MinStatementWidth)

	t.post(func() {
		if !t.folded {
			t.moving = true
			objc.Msg(t.split, "setPosition:ofDividerAtIndex:", at, int64(0))
			t.moving = false
		}
	})
}

// record remembers a divider the user moved.
func (t *graphTab) record() {
	if !t.restored || t.folded || t.moving {
		return
	}

	w := appkit.ViewBounds(t.stmt.View).Size.Width
	if w < app.MinStatementWidth {
		return
	}

	t.width = w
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
		objc.Msg(t.split, "setPosition:ofDividerAtIndex:", t.width, int64(0))
	}

	t.save()
}

// Folded reports whether the statement pane is folded away (smoke
// checks).
func (t *graphTab) Folded() bool { return t.folded }

// StatementWidth is the statement pane's width on screen (smoke checks).
func (t *graphTab) StatementWidth() float64 { return appkit.ViewBounds(t.stmt.View).Size.Width }
