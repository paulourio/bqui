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
	openGraphTabAt(t, s, 1400)
}

// openGraphTabAt is openGraphTab with a window content width.
func openGraphTabAt(t *testing.T, s *Shell, width float64) {
	t.Helper()

	onMain(t, func() {
		objc.Msg(s.Window, "setContentSize:", appkit.Size{Width: width, Height: 800})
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

// horizontalConstraints describes the constraints that affect v's
// horizontal layout, one a line (failure reports).
func horizontalConstraints(v objc.ID) string {
	var lines []string

	for _, c := range objc.ArrayItems(objc.Msg(v, "constraintsAffectingLayoutForOrientation:", int64(0))) {
		lines = append(lines, objc.GoString(objc.Msg(c, "description")))
	}

	return strings.Join(lines, "\n")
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

// TestJobTreeDividerDragKeepsWindowSplits: unfolding the job tree beside
// the Exec Graph tab and dragging its divider either way change the tree
// and the tabs beside it, never the window's sidebar, inspector or
// editor (user feedback 2026-12-07, item 3). Unfolding, a drag and
// folding and unfolding again all clamp to the same bound, so the tree
// unfolds at its default width when that fits and keeps a dragged width.
// At the default window width the folded tree used to leave the graph
// tab wide enough for its frame-placed panes to claim 40 pt more than the
// tab needs: the tree unfolded at 203 pt, below its 220 pt default.
func TestJobTreeDividerDragKeepsWindowSplits(t *testing.T) {
	for _, width := range []float64{1400, defaultWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) { testJobTreeDividerDrag(t, width) })
	}
}

func testJobTreeDividerDrag(t *testing.T, width float64) {
	s := newReleaseShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	layout := func() {
		for range 5 {
			onMain(t, func() { objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded") })
			time.Sleep(20 * time.Millisecond)
		}
	}

	refold := func() {
		onMain(t, func() { s.JobList().SetFolded(true) })
		layout()
		onMain(t, func() { s.JobList().SetFolded(false) })
		layout()
	}

	var start []float64

	openGraphTabAt(t, s, width)

	layout()

	onMain(t, func() {
		start = windowSplits(s)
		s.JobList().SetFolded(false)
	})

	layout()

	onMain(t, func() {
		if got := windowSplits(s); fmt.Sprint(got) != fmt.Sprint(start) {
			t.Errorf("unfolding the job tree moved the window's splits: %v, then %v", start, got)
		}

		list := s.JobList()
		if got, want := list.Width(), min(appkit.UISize(jobListWidth), list.MaxWidth()); math.Abs(got-want) > 0.5 {
			t.Errorf("unfolded tree %.1f, want %.1f (default %v, bound %.1f)", got, want, jobListWidth, list.MaxWidth())
		}
	})

	for _, dx := range []float64{150, -60} {
		var (
			before []float64
			w0     float64
		)

		onMain(t, func() {
			list := s.JobList()
			before, w0 = windowSplits(s), list.Width()
			dragJobDivider(list.Divider(), dx)
		})

		layout()

		var dragged float64

		onMain(t, func() {
			if got := windowSplits(s); fmt.Sprint(got) != fmt.Sprint(before) {
				t.Errorf("job tree drag %+.0f moved the window's splits: %v, then %v", dx, before, got)
			}

			// The tree follows the drag up to the bound, and keeps the
			// width it shows.
			list := s.JobList()
			got, shown, bound := list.Width(), appkit.ViewBounds(list.View).Size.Width, list.MaxWidth()
			dragged = got

			if want := min(w0+dx, bound); math.Abs(got-want) > 0.5 || math.Abs(shown-got) > 0.5 {
				t.Errorf("job tree drag %+.0f: tree %.1f to %.1f (shown %.1f), want %.1f (bound %.1f); horizontal constraints:\n%s",
					dx, w0, got, shown, want, bound, horizontalConstraints(list.View))
			}
		})

		refold()

		onMain(t, func() {
			if got := s.JobList().Width(); math.Abs(got-dragged) > 0.5 {
				t.Errorf("after drag %+.0f, folding and unfolding the tree took it from %.1f to %.1f", dx, dragged, got)
			}

			if got := windowSplits(s); fmt.Sprint(got) != fmt.Sprint(before) {
				t.Errorf("folding and unfolding after drag %+.0f moved the window's splits: %v, then %v", dx, before, got)
			}
		})
	}
}
