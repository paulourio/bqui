//go:build darwin

package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// dragStatementDivider drags the Exec Graph divider by dx with mouse
// events through the window's hit test: the drag events are queued
// before the press, so a divider that tracks the mouse in its mouseDown:
// (as NSSplitView does) reads them there. It returns the view the press
// reached.
func dragStatementDivider(t *testing.T, tab *graphTab, dx float64) objc.ID {
	t.Helper()

	win := objc.Msg(tab.View, "window")
	wn := objc.Send[int64](win, "windowNumber")
	f := appkit.ViewFrameIn(tab.stmt.View, objc.Nil)
	// Near the pane's bottom: a tab with no run centres its empty-state
	// label over the panes.
	start := appkit.Point{X: f.Origin.X + f.Size.Width + 0.5, Y: f.Origin.Y + min(40, f.Size.Height/4)}
	now := objc.Send[float64](objc.Msg(objc.Cls("NSProcessInfo"), "processInfo"), "systemUptime")

	ev := func(kind uint64, x float64, i int) objc.ID {
		return objc.Msg(objc.Cls("NSEvent"),
			"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			kind, appkit.Point{X: x, Y: start.Y}, uint64(0), now+float64(i)*0.01, wn, objc.Nil, int64(i), int64(1), float32(1))
	}

	nsApp := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
	for i, x := range []float64{start.X + dx/2, start.X + dx} {
		objc.Msg(nsApp, "postEvent:atStart:", ev(testMouseDragged, x, i+1), false)
	}

	objc.Msg(nsApp, "postEvent:atStart:", ev(testMouseUp, start.X+dx, 3), false)

	frame := objc.Msg(objc.Msg(win, "contentView"), "superview")
	hit := objc.Msg(frame, "hitTest:", objc.Send[appkit.Point](frame, "convertPoint:fromView:", start, objc.Nil))

	if hit != objc.Nil {
		objc.Msg(hit, "mouseDown:", ev(testMouseDown, start.X, 0))
	}

	// Drop what the press did not read.
	for {
		e := objc.Msg(nsApp, "nextEventMatchingMask:untilDate:inMode:dequeue:", ^uint64(0), objc.Nil,
			objc.String("kCFRunLoopDefaultMode"), true)
		if e == objc.Nil {
			break
		}
	}

	return hit
}

// viewChain names v and its ancestors, with their frames in the window.
func viewChain(v objc.ID) string {
	var parts []string

	for ; v != objc.Nil; v = objc.Msg(v, "superview") {
		cls := objc.GoString(objc.Msg(objc.Msg(v, "className"), "description"))
		id := objc.GoString(objc.Msg(v, "identifier"))
		parts = append(parts, fmt.Sprintf("%s(%s)%+v", cls, id, appkit.ViewFrameIn(v, objc.Nil)))
	}

	return strings.Join(parts, " < ")
}

// openGraphTab sizes the main window, runs a query (the Exec Graph tab
// is disabled without a job) and shows the tab.
func openGraphTab(t *testing.T, s *Shell) {
	t.Helper()

	onMain(t, func() {
		objc.Msg(s.Window, "setContentSize:", appkit.Size{Width: 1400, Height: 800})
		objc.Msg(s.Window, "orderFront:", objc.Nil)
	})

	runToEnd(t, s, "SELECT order_id FROM orders LIMIT 100")

	shown := false

	onMain(t, func() {
		s.SelectTab(TabGraph)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
		shown = appkit.IsVisible(s.GraphTab.View)
	})

	if !shown {
		t.Fatal("the Exec Graph tab is not shown after a run")
	}
}

// windowSplits lists the widths of the main window's outer panes
// (sidebar, content, inspector) and the height of the editor above the
// results.
func windowSplits(s *Shell) []float64 {
	var out []float64

	for _, v := range objc.ArrayItems(objc.Msg(objc.Msg(s.Split, "splitView"), "arrangedSubviews")) {
		out = append(out, math.Round(appkit.ViewBounds(v).Size.Width*2)/2)
	}

	for _, v := range objc.ArrayItems(objc.Msg(objc.Msg(s.contentSplit, "splitView"), "arrangedSubviews")) {
		out = append(out, math.Round(appkit.ViewBounds(v).Size.Height*2)/2)
	}

	return out
}

// TestGraphTabDividerDragOnlyMovesPane: dragging the divider between the
// statement pane and the graph, either way, changes the pane's width by
// the drag and nothing else in the main window: the sidebar, content,
// inspector and editor keep their sizes (user feedback 2026-12-09: the
// drag resized the explorer).
func TestGraphTabDividerDragOnlyMovesPane(t *testing.T) {
	s := newReleaseShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	tab := s.GraphTab

	openGraphTab(t, s)

	if !pumpUntil(t, tab.Restored) {
		t.Fatal("the graph tab never restored its width")
	}

	settle := func() {
		for range 5 {
			onMain(t, func() { objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded") })
			time.Sleep(20 * time.Millisecond)
		}
	}

	settle()

	for _, dx := range []float64{140, -200, 60} {
		var (
			before, after []float64
			w0, w1        float64
			hit           objc.ID
		)

		onMain(t, func() {
			before, w0 = windowSplits(s), tab.StatementWidth()
			hit = dragStatementDivider(t, tab, dx)
		})

		settle()

		onMain(t, func() {
			after, w1 = windowSplits(s), tab.StatementWidth()

			cls := "nil"
			if hit != objc.Nil {
				cls = objc.GoString(objc.Msg(objc.Msg(hit, "className"), "description"))
			}

			if fmt.Sprint(before) != fmt.Sprint(after) {
				t.Errorf("drag %+.0f (press on %s) moved the window's splits: %v, then %v", dx, cls, before, after)
			}

			// The pane follows the drag until the graph is down to its
			// minimum.
			want := statementFit(appkit.ViewBounds(tab.View).Size.Width, w0+dx)
			if math.Abs(w1-want) > 1.5 || math.Abs(tab.width-w1) > 1.5 {
				t.Errorf("drag %+.0f (press on %s): pane %.1f to %.1f, saved %.1f; want %.1f",
					dx, cls, w0, w1, tab.width, want)
			}

			if hit != tab.divider {
				t.Errorf("the press at the divider reached %s; pane at %+v in the window", viewChain(hit),
					appkit.ViewFrameIn(tab.stmt.View, objc.Nil))
			}
		})
	}
}
