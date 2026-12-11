//go:build darwin

package ui

import (
	"math"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

const (
	testMouseDown    = uint64(1)
	testMouseUp      = uint64(2)
	testMouseDragged = uint64(6)
	testHostW        = 800.0
	testHostH        = 400.0
)

func buildJobListHost() (win, pane, tabBar, content objc.ID, list *JobList) {
	win = appkit.NewWindow("JobList", appkit.MakeRect(100, 100, testHostW, testHostH))
	pane = appkit.NewView()
	objc.Msg(win, "setContentView:", pane)

	list = newJobList(nil)
	tabBar = appkit.NewView()
	content = appkit.NewView()

	for _, v := range []objc.ID{list.View, tabBar, content} {
		appkit.UseAutoLayout(v)
		objc.Msg(pane, "addSubview:", v)
	}

	appkit.Activate(
		appkit.EqualConst(appkit.Anchor(tabBar, "heightAnchor"), 24),
		appkit.Equal(appkit.Anchor(tabBar, "topAnchor"), appkit.Anchor(pane, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(tabBar, "trailingAnchor"), appkit.Anchor(pane, "trailingAnchor"), -10),
		appkit.Equal(appkit.Anchor(content, "topAnchor"), appkit.Anchor(tabBar, "bottomAnchor"), 2),
		appkit.Equal(appkit.Anchor(content, "trailingAnchor"), appkit.Anchor(pane, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "bottomAnchor"), appkit.Anchor(pane, "bottomAnchor"), 0),
	)
	appkit.Activate(list.placeBeside(
		appkit.Anchor(pane, "topAnchor"),
		appkit.Anchor(pane, "bottomAnchor"),
		appkit.Anchor(pane, "leadingAnchor"),
		tabBar, content, 10)...)

	objc.Msg(win, "setContentSize:", appkit.Size{Width: testHostW, Height: testHostH})
	objc.Msg(pane, "layoutSubtreeIfNeeded")

	return win, pane, tabBar, content, list
}

// jobListLabelWidth is the label column's width the tree's clip view
// leaves beside the trailing column.
func jobListLabelWidth(l *JobList) float64 {
	clip := appkit.ViewBounds(objc.Msg(l.outline.Scroll, "contentView")).Size.Width

	return clip - l.trailW - jobListColumnPad
}

func dragJobDivider(div objc.ID, deltas ...float64) {
	win := objc.Msg(div, "window")
	wn := int64(0)
	if win != objc.Nil {
		wn = objc.Send[int64](win, "windowNumber")
	}

	b := appkit.ViewBounds(div)
	mid := appkit.Point{X: b.Size.Width / 2, Y: b.Size.Height / 2}
	start := objc.Send[appkit.Point](div, "convertPoint:toView:", mid, objc.Nil)

	ev := func(kind uint64, pt appkit.Point) objc.ID {
		return objc.Msg(objc.Cls("NSEvent"),
			"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			kind, pt, uint64(0), float64(0), wn, objc.Nil, int64(0), int64(1), float32(1))
	}

	objc.Msg(div, "mouseDown:", ev(testMouseDown, start))

	last := start
	for _, dx := range deltas {
		last = appkit.Point{X: start.X + dx, Y: start.Y}
		objc.Msg(div, "mouseDragged:", ev(testMouseDragged, last))
	}

	objc.Msg(div, "mouseUp:", ev(testMouseUp, last))
}

func TestJobListDividerDrag(t *testing.T) {
	var (
		win, pane, tabBar, content objc.ID
		list                       *JobList
	)

	onMain(t, func() {
		win, pane, tabBar, content, list = buildJobListHost()
		list.SetFolded(false)
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		if got := list.Width(); got != jobListWidth {
			t.Fatalf("initial unfolded width = %v, want %v", got, jobListWidth)
		}

		div := list.Divider()
		if !appkit.IsVisible(div) {
			t.Fatal("divider hidden when unfolded")
		}

		objc.Msg(div, "discardCursorRects")
		objc.Msg(div, "resetCursorRects")

		b := appkit.ViewBounds(div)
		pt := objc.Send[appkit.Point](div, "convertPoint:toView:",
			appkit.Point{X: b.Size.Width / 2, Y: b.Size.Height / 2}, pane)
		if hit := objc.Msg(pane, "hitTest:", pt); hit != div {
			t.Fatalf("hitTest at divider = %#x, want %#x", hit, div)
		}

		// Multi-step positive drag: 220 -> 300.
		dragJobDivider(div, 30, 80)

		if got := list.Width(); got != 300 {
			t.Errorf("after +80 drag: width = %v, want 300", got)
		}

		if got := appkit.ViewBounds(list.View).Size.Width; got != 300 {
			t.Errorf("after +80 drag: view width = %v, want 300", got)
		}

		if got := appkit.ViewFrameIn(tabBar, pane).Origin.X; got != 310 {
			t.Errorf("after +80 drag: tabBar origin X = %v, want 310", got)
		}

		cf := appkit.ViewFrameIn(content, pane)
		if cf.Origin.X != 300 || cf.Size.Width != 500 {
			t.Errorf("after +80 drag: content frame = %+v, want x=300 w=500", cf)
		}

		if got := list.Outline().ColumnWidth("dur"); got != jobListTrailMinWidth {
			t.Errorf("after +80 drag: dur column = %v, want %v", got, jobListTrailMinWidth)
		}

		wantJobW := jobListLabelWidth(list)
		if got := list.Outline().ColumnWidth("job"); got != wantJobW {
			t.Errorf("after +80 drag: job column = %v, want %v", got, wantJobW)
		}

		// Negative drag: 300 -> 180.
		dragJobDivider(div, -120)

		if got := list.Width(); got != 180 {
			t.Errorf("after -120 drag: width = %v, want 180", got)
		}

		if got := appkit.ViewFrameIn(content, pane).Origin.X; got != 180 {
			t.Errorf("after -120 drag: content origin X = %v, want 180", got)
		}

		if got := list.Outline().ColumnWidth("dur"); got != jobListTrailMinWidth {
			t.Errorf("after -120 drag: dur column = %v, want %v", got, jobListTrailMinWidth)
		}

		wantJobW = jobListLabelWidth(list)
		if got := list.Outline().ColumnWidth("job"); got != wantJobW {
			t.Errorf("after -120 drag: job column = %v, want %v", got, wantJobW)
		}
	})

	defer onMain(t, func() { objc.Msg(win, "close") })
}

func TestJobListDividerClamp(t *testing.T) {
	var (
		win, pane objc.ID
		list      *JobList
	)

	onMain(t, func() {
		win, pane, _, _, list = buildJobListHost()
		list.SetFolded(false)
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		div := list.Divider()

		dragJobDivider(div, -500)

		if got := list.Width(); got != jobListMinWidth {
			t.Errorf("min clamp: width = %v, want %v", got, jobListMinWidth)
		}

		dragJobDivider(div, 500)

		if got := list.Width(); got != jobListMaxWidth {
			t.Errorf("max clamp (800 pt pane): width = %v, want %v", got, jobListMaxWidth)
		}

		// Overshoot then drag back in one gesture: dragStartW (480) - 100 = 380.
		dragJobDivider(div, 1000, -100)

		if got := list.Width(); got != 380 {
			t.Errorf("drag back from max: width = %v, want 380", got)
		}

		// Narrower pane (600 pt): max is 600 - 240 = 360.
		objc.Msg(win, "setContentSize:", appkit.Size{Width: 600, Height: 400})
		objc.Msg(pane, "layoutSubtreeIfNeeded")
		dragJobDivider(div, 500)

		if got := list.Width(); got != 360 {
			t.Errorf("pane-relative max clamp (600 pt pane): width = %v, want 360", got)
		}

		// Very narrow pane (300 pt, 300 - 240 < 140): falls back to 140.
		objc.Msg(win, "setContentSize:", appkit.Size{Width: 300, Height: 400})
		objc.Msg(pane, "layoutSubtreeIfNeeded")
		dragJobDivider(div, 100)

		if got := list.Width(); got != jobListMinWidth {
			t.Errorf("small pane fallback (300 pt pane): width = %v, want %v", got, jobListMinWidth)
		}
	})

	defer onMain(t, func() { objc.Msg(win, "close") })
}

func TestJobListDividerFoldPreservesWidthAndDisablesDrag(t *testing.T) {
	var (
		win, pane objc.ID
		list      *JobList
	)

	onMain(t, func() {
		win, pane, _, _, list = buildJobListHost()
		list.SetFolded(false)
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		div := list.Divider()
		dragJobDivider(div, 90) // 220 -> 310

		if got := list.Width(); got != 310 {
			t.Fatalf("dragged width = %v, want 310", got)
		}

		list.SetFolded(true)
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		if got := list.Width(); got != jobListFoldedWidth {
			t.Errorf("folded width = %v, want %v", got, jobListFoldedWidth)
		}

		if appkit.IsVisible(div) {
			t.Error("divider must be hidden while folded")
		}

		// Dragging while folded is a no-op and hitTest does not land on divider.
		lf := appkit.ViewFrameIn(list.View, pane)
		pt := appkit.Point{X: lf.Origin.X + lf.Size.Width - 2, Y: lf.Origin.Y + lf.Size.Height/2}
		if hit := objc.Msg(pane, "hitTest:", pt); hit == div {
			t.Errorf("folded hitTest landed on hidden divider %#x", div)
		}

		dragJobDivider(div, 80)

		if got := list.Width(); got != jobListFoldedWidth {
			t.Errorf("drag while folded changed width to %v", got)
		}

		list.SetFolded(false)
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		if got := list.Width(); got != 310 {
			t.Errorf("unfolded width = %v, want preserved 310", got)
		}

		if !appkit.IsVisible(div) {
			t.Error("divider still hidden after unfolding")
		}

		wantJobW := jobListLabelWidth(list)
		if got := list.Outline().ColumnWidth("job"); got != wantJobW {
			t.Errorf("unfolded job column = %v, want %v", got, wantJobW)
		}

		if got := list.Outline().ColumnWidth("dur"); got != jobListTrailMinWidth {
			t.Errorf("unfolded dur column = %v, want %v", got, jobListTrailMinWidth)
		}
	})

	defer onMain(t, func() { objc.Msg(win, "close") })
}

func TestJobListDividerRegistryCleanup(t *testing.T) {
	var (
		base int
		win  objc.ID
	)

	onMain(t, func() {
		base = jobDividers.Len()
		win, _, _, _, _ = buildJobListHost()

		if got := jobDividers.Len(); got != base+1 {
			t.Fatalf("live dividers = %d, want %d", got, base+1)
		}

		objc.Msg(win, "close")
		appkit.DetachContent(win)
		objc.Release(win)
		win = objc.Nil
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		done := false
		onMain(t, func() {
			done = jobDividers.Len() == base
		})
		if done {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}

	onMain(t, func() {
		t.Errorf("jobDividers leaked: len = %d, want %d", jobDividers.Len(), base)
	})
}

func TestJobListShrinkAndWidenSuperview(t *testing.T) {
	var (
		win, pane, content objc.ID
		list               *JobList
	)

	onMain(t, func() {
		win, pane, _, content, list = buildJobListHost()
		list.SetFolded(false)
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		// Drag unfolded JobList wide (450 pt in an 800 pt host).
		dragJobDivider(list.Divider(), 450-list.Width())
		objc.Msg(pane, "layoutSubtreeIfNeeded")
		if got := list.Width(); got != 450 {
			t.Fatalf("after wide drag: width = %v, want 450", got)
		}

		// Narrow host pane to 420 pt (Shell SplitContent minimum): JobList must
		// clamp to 420 - jobListMinContentW = 180 pt without crushing content < 240 pt.
		objc.Msg(win, "setContentSize:", appkit.Size{Width: 420, Height: testHostH})
		objc.Msg(pane, "layoutSubtreeIfNeeded")
		wantClamped := 420.0 - jobListMinContentW
		if got := list.Width(); got != wantClamped {
			t.Errorf("narrowed host: width = %v, want %v", got, wantClamped)
		}
		if cw := appkit.ViewBounds(content).Size.Width; cw < jobListMinContentW-1 {
			t.Errorf("narrowed host crushed content width to %v, want >= %v", cw, jobListMinContentW)
		}

		// Widening host back to 800 pt restores the user's 450 pt width.
		objc.Msg(win, "setContentSize:", appkit.Size{Width: testHostW, Height: testHostH})
		objc.Msg(pane, "layoutSubtreeIfNeeded")
		if got := list.Width(); got != 450 {
			t.Errorf("widened host: width = %v, want restored 450", got)
		}
	})

	defer onMain(t, func() { objc.Msg(win, "close") })
}

// TestJobTreeBoundCountsOnlyNeeds: the tab beside the tree limits the
// tree by what it needs, not by what it would like. A label that
// truncates (compression resistance 250) leaves the tree its widest,
// however long its text; a button's title (compression resistance 750)
// still holds the tree back. A script's Plan tab once capped the tree
// at 186 pt in a 1280 pt window with its statement labels.
func TestJobTreeBoundCountsOnlyNeeds(t *testing.T) {
	long := strings.Repeat("a statement that truncates ", 24)

	for _, tc := range []struct {
		name string
		view func() objc.ID
		wide bool // a required width the tree must leave
	}{
		{"label", func() objc.ID {
			l := appkit.Label(long, 0)
			appkit.SetCompressionResistance(l, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

			return l
		}, false},
		{"button", func() objc.ID {
			return objc.Msg(objc.Cls("NSButton"), "buttonWithTitle:target:action:", objc.String(long[:70]), objc.Nil, objc.SEL(0))
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onMain(t, func() {
				win, pane, _, content, list := buildJobListHost()
				defer objc.Msg(win, "close")

				v := tc.view()
				appkit.UseAutoLayout(v)
				objc.Msg(content, "addSubview:", v)
				appkit.Activate(
					appkit.Equal(appkit.Anchor(v, "leadingAnchor"), appkit.Anchor(content, "leadingAnchor"), 8),
					appkit.Equal(appkit.Anchor(v, "trailingAnchor"), appkit.Anchor(content, "trailingAnchor"), -8),
					appkit.Equal(appkit.Anchor(v, "topAnchor"), appkit.Anchor(content, "topAnchor"), 8),
				)

				list.SetFolded(false)
				objc.Msg(pane, "layoutSubtreeIfNeeded")

				full := objc.Send[appkit.Size](v, "intrinsicContentSize").Width
				bound := list.MaxWidth()

				if !tc.wide {
					if want := min(jobListMaxWidth, testHostW-jobListMinContentW); bound != want {
						t.Errorf("a %.0f pt truncating label: bound %.1f, want %.1f", full, bound, want)
					}

					return
				}

				if want := testHostW - (full + 16); full+16 <= jobListMinContentW || want >= jobListMaxWidth || math.Abs(bound-want) > 1 {
					t.Errorf("a %.0f pt button: bound %.1f, want %.1f", full, bound, want)
				}
			})
		})
	}
}

// trailRows are a root and n statements whose trailing cells show wide
// values (wide: a note wider than the tree's minimum leaves room for).
func trailRows(n int, wide bool) []app.JobListRow {
	rows := []app.JobListRow{{Stmt: -1, Group: -1, InGroup: -1, Label: "Script", State: app.StatementDone, Note: "1,000 failed"}}
	durs := []time.Duration{100 * time.Hour, 850 * time.Millisecond, 4200 * time.Millisecond}

	for i := range n {
		rows = append(rows, app.JobListRow{
			Stmt: i, Group: -1, InGroup: -1, Label: "statement " + strconv.Itoa(i+1), State: app.StatementDone,
			Duration: durs[i%len(durs)],
		})
	}

	if wide {
		rows[1].Note = "1,000 failed, 1,000 handled, 1,000 cancelled"
	}

	return rows
}

// trailShown checks that the tree's trailing column shows every value in
// full and ends inside the clip view.
func trailShown(t *testing.T, step string, l *JobList) {
	t.Helper()

	need := l.Outline().ContentWidths()["dur"]
	if got := l.Outline().ColumnWidth("dur"); got < need {
		t.Errorf("%s: dur column %.1f, its values need %.1f", step, got, need)
	}

	clip := appkit.ViewBounds(objc.Msg(l.outline.Scroll, "contentView")).Size.Width
	col := objc.Send[int64](l.outline.View, "columnWithIdentifier:", objc.String("dur"))
	r := objc.Send[appkit.Rect](l.outline.View, "rectOfColumn:", col)

	if end := r.Origin.X + r.Size.Width; end > clip+0.5 {
		t.Errorf("%s: dur column ends at %.1f, past the clip view's %.1f", step, end, clip)
	}
}

// The trailing column always shows its values in full: at the tree's
// minimum width, in a pane too narrow for it, with a legacy scroller
// taking room, and at a larger UI size.
func TestJobListTrailNeverTruncates(t *testing.T) {
	var (
		win, pane objc.ID
		list      *JobList
	)

	onMain(t, func() {
		win, pane, _, _, list = buildJobListHost()
		objc.Msg(list.outline.Scroll, "setScrollerStyle:", int64(0)) // NSScrollerStyleLegacy
		objc.Msg(list.outline.Scroll, "setAutohidesScrollers:", false)
		list.SetFolded(false)

		// Control: short values leave today's bound.
		list.Show([]app.JobListRow{{Stmt: -1, Group: -1, InGroup: -1, Label: "Query", Duration: time.Second}}, "")
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		if got, want := list.MaxWidth(), min(jobListMaxWidth, testHostW-jobListMinContentW); got != want {
			t.Errorf("short values: bound %.1f, want %.1f", got, want)
		}

		list.Show(trailRows(40, false), "")
		list.setWidth(jobListMinWidth)
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		if list.Width() != jobListMinWidth {
			t.Errorf("width %.1f, want the minimum %.1f", list.Width(), jobListMinWidth)
		}

		trailShown(t, "minimum width", list)

		// A note wider than the minimum leaves room for: the tree widens
		// to show it with a few characters of the labels.
		list.Show(trailRows(40, true), "")
		objc.Msg(win, "setContentSize:", appkit.Size{Width: 300, Height: testHostH})
		objc.Msg(pane, "layoutSubtreeIfNeeded")

		minW := list.trailW + jobListColumnPad + appkit.UISize(jobListMinLabelWidth)
		if minW <= jobListMinWidth {
			t.Fatalf("the wide note needs %.1f pt only", list.trailW)
		}

		if got := list.Width(); got < minW-0.5 {
			t.Errorf("narrow pane: width %.1f, want at least %.1f", got, minW)
		}

		trailShown(t, "narrow pane", list)

		objc.Msg(win, "setContentSize:", appkit.Size{Width: testHostW, Height: testHostH})
		objc.Msg(pane, "layoutSubtreeIfNeeded")
	})

	onMain(t, func() {
		defer func() { appkit.SetUIFontSize(theme.DefaultUIFontSize); list.rescaleUI() }()

		appkit.SetUIFontSize(theme.DefaultUIFontSize + 6)
		list.rescaleUI()
		objc.Msg(pane, "layoutSubtreeIfNeeded")
		trailShown(t, "larger UI size", list)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })
}

// pastTreeRows are a current run with one statement, then past runs:
// lazy (a script not listed yet) and listed (a script with two
// statements, when listed is set), each with a root at least.
func pastTreeRows(front, lazy, listedID int64, listed bool) []app.JobListRow {
	root := func(past int64, label string, lazy bool) app.JobListRow {
		return app.JobListRow{Stmt: -1, Group: -1, InGroup: -1, Past: past, Label: label, State: app.StatementDone, Lazy: lazy}
	}
	stmt := func(past int64, i int) app.JobListRow {
		return app.JobListRow{Stmt: i, Group: -1, InGroup: -1, Past: past, Label: "statement " + strconv.Itoa(i+1), State: app.StatementDone}
	}

	rows := []app.JobListRow{root(0, "Today 14:32", false), stmt(0, 0)}
	if front != 0 {
		rows = append(rows, root(front, "Today 14:00", false))
	}

	rows = append(rows, root(lazy, "Today 13:10", !listed))
	if listed {
		rows = append(rows, stmt(lazy, 0))
	}

	return append(rows, root(listedID, "Yesterday 17:20", false), stmt(listedID, 0), stmt(listedID, 1))
}

// The tree lists past runs beside the current one: a lazy past script
// unfolds once and asks for its statements, a past statement's pick
// calls back with its node, and a reload that shifts the past runs keeps
// what was unfolded and picked.
func TestJobListPastNodes(t *testing.T) {
	var (
		l        *JobList
		picked   []treeNode
		expanded []int64
	)

	onMain(t, func() {
		l = newJobList(func(n treeNode) { picked = append(picked, n); l.SelectNode(n) })
		l.onExpandPast = func(id int64) { expanded = append(expanded, id) }
		keepView(l.View)
		l.SetFolded(false)
		l.Show(pastTreeRows(0, 7, 5, false), "")

		src := jobListSource{l}
		if got := src.Children(0); len(got) != 3 || got[0] != jobRootItem || got[1] != l.PastItem(7, -1) || got[2] != l.PastItem(5, -1) {
			t.Errorf("roots %v", got)
		}

		if !src.Expandable(l.PastItem(7, -1)) || len(src.Children(l.PastItem(7, -1))) != 0 {
			t.Error("the lazy root is not expandable with no children")
		}

		if len(l.Rows()) != 2 || l.Rows()[0].Past != 0 {
			t.Errorf("current rows %+v", l.Rows())
		}

		l.Outline().Expand(l.PastItem(7, -1), false)

		if len(expanded) != 1 || expanded[0] != 7 {
			t.Errorf("expanding the lazy root asked for %v, want [7]", expanded)
		}

		l.Outline().Expand(l.PastItem(5, -1), false)

		if len(expanded) != 1 {
			t.Errorf("expanding a listed root asked for %v", expanded)
		}

		l.SelectNode(treeNode{past: 5, stmt: 1, group: -1}) // no callback
	})

	time.Sleep(50 * time.Millisecond)

	onMain(t, func() {
		if len(picked) != 0 {
			t.Errorf("SelectNode called back: %v", picked)
		}

		l.Outline().Select(l.PastItem(5, 0)) // as a click does
	})

	waitMain(t, "the past pick", func() bool { return len(picked) == 1 })

	onMain(t, func() {
		if want := (treeNode{past: 5, stmt: 0, group: -1}); picked[0] != want {
			t.Errorf("picked %+v, want %+v", picked[0], want)
		}

		// A new run in front, and the lazy script listed.
		l.Show(pastTreeRows(9, 7, 5, true), "")

		if !l.Outline().IsExpanded(l.PastItem(5, -1)) || l.Outline().Selected() != l.PastItem(5, 0) {
			t.Errorf("after the shift: run 5 expanded %v, selected %#x", l.Outline().IsExpanded(l.PastItem(5, -1)), l.Outline().Selected())
		}

		if !l.Outline().IsExpanded(l.PastItem(7, -1)) {
			t.Error("the past script unfolded before its statements came is folded")
		}

		if l.Outline().IsExpanded(l.PastItem(9, -1)) {
			t.Error("a new past root unfolded by itself")
		}

		if n := l.Picked(); n != pickedPastNode {
			t.Errorf("Picked() = %d with a past node picked", n)
		}

		l.CollapsePast(7)

		if l.Outline().IsExpanded(l.PastItem(7, -1)) {
			t.Error("CollapsePast left run 7 open")
		}
	})
}

// Past runs alone hide "No job yet" and leave the tree folded.
func TestJobListEmptyOnlyWithoutRows(t *testing.T) {
	onMain(t, func() {
		l := newJobList(nil)
		keepView(l.View)

		hidden := func() bool { return objc.Send[bool](l.empty, "isHidden") }

		if hidden() {
			t.Error("an empty tree hides No job yet")
		}

		l.Show(pastTreeRows(0, 7, 5, false)[2:], "")

		if !hidden() || !l.Folded() || len(l.Rows()) != 0 {
			t.Errorf("past rows only: No job yet hidden %v, folded %v, %d current rows", hidden(), l.Folded(), len(l.Rows()))
		}

		l.Show(nil, "")

		if hidden() {
			t.Error("no rows: No job yet hidden")
		}
	})
}

// trailDurRows are a root and n statements: distinct gives each its own
// duration text, else three texts are shared.
func trailDurRows(n int, distinct bool) []app.JobListRow {
	rows := []app.JobListRow{{Stmt: -1, Group: -1, InGroup: -1, Label: "Script", State: app.StatementDone}}

	for i := range n {
		d := time.Duration(i%3+1) * time.Second
		if distinct {
			d = time.Minute + time.Duration(i)*time.Second
		}

		rows = append(rows, app.JobListRow{Stmt: i, Group: -1, InGroup: -1, Label: "s" + strconv.Itoa(i), State: app.StatementDone, Duration: d})
	}

	return rows
}

// The trailing column measures each text once while it stays listed,
// however many there are, and keeps only the texts listed now.
func TestJobListTrailMeasuresOnce(t *testing.T) {
	var (
		win  objc.ID
		list *JobList
	)

	onMain(t, func() {
		win, _, _, _, list = buildJobListHost()
		list.SetFolded(false)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	onMain(t, func() {
		many := trailDurRows(600, true)

		list.Show(many, "")
		first := list.trailMeasured

		if first != 600 {
			t.Errorf("600 texts measured %d times", first)
		}

		list.Show(many, "")
		list.Show(many, "")

		if got := list.trailMeasured - first; got != 0 {
			t.Errorf("showing the same 600 texts again measured %d", got)
		}

		list.Show(trailDurRows(600, false), "")

		if n := len(list.trailCache); n != 3 {
			t.Errorf("the cache keeps %d texts with 3 listed", n)
		}
	})
}
