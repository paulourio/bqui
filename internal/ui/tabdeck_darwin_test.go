//go:build darwin

package ui

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// oldTreeBound is the job tree's bound beside the tabs at the default
// window width while every tab, shown or hidden, counted toward the tab
// content's fitting width: History's header held it at 243 pt on
// macOS 26 and 250 pt on macOS 15 (2026-12-10).
const oldTreeBound = 250.0

// treeShell is a release shell at the default window width after a run,
// with the job tree unfolded beside the tabs.
func treeShell(t *testing.T) (s *Shell, layout func()) {
	t.Helper()

	s = newReleaseShell(t)
	layout = func() {
		for range 5 {
			onMain(t, func() { objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded") })
			time.Sleep(20 * time.Millisecond)
		}
	}

	openGraphTabAt(t, s, defaultWidth)
	onMain(t, func() { s.JobList().SetFolded(false) })
	layout()

	return s, layout
}

// TestHiddenTabsLeaveTreeBound: only the tab shown counts toward the
// width the tab content needs, so the job tree's bound follows the
// visible tab (user feedback 2026-12-10). History's header used to hold
// the tree at about 243 pt in a 1280 pt window from every tab. Switching
// tabs never moves the window's splits: the tree gives way to a tab that
// needs more room and takes a dragged width back when the room returns.
func TestHiddenTabsLeaveTreeBound(t *testing.T) {
	s, layout := treeShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	var start []float64

	onMain(t, func() {
		s.SelectTab(TabResults)
		start = windowSplits(s)
	})
	layout()

	onMain(t, func() {
		list := s.JobList()
		if bound := list.MaxWidth(); bound < oldTreeBound+50 {
			t.Errorf("tree bound beside Results %.1f, want well above %.0f (content needs %.1f)", bound, oldTreeBound, list.contentNeed())
		}

		// A hidden tab keeps the content's width while it needs no more,
		// as it did when its edges were tied to the content's.
		cw := appkit.ViewBounds(list.place.content).Size.Width
		for j, tv := range s.tabDeck.views {
			if w := appkit.ViewBounds(tv).Size.Width; math.Abs(w-cw) > 0.5 {
				t.Errorf("hidden tab %d is %.1f wide, content %.1f", j, w, cw)
			}
		}

		dragJobDivider(list.Divider(), 1000) // to the bound
	})
	layout()

	var dragged float64

	onMain(t, func() {
		list := s.JobList()
		dragged = list.Width()

		if got := windowSplits(s); fmt.Sprint(got) != fmt.Sprint(start) {
			t.Errorf("the drag moved the window's splits: %v, then %v", start, got)
		}

		if math.Abs(dragged-list.MaxWidth()) > 0.5 {
			t.Errorf("dragged to %.1f, want the bound %.1f", dragged, list.MaxWidth())
		}
	})

	// Diagnostics' header needs more than Results: the tree gives way, and
	// takes its width back on Results.
	for _, tab := range []int{TabDiags, TabHistory, TabResults} {
		onMain(t, func() { s.SelectTab(tab) })
		layout()

		onMain(t, func() {
			list := s.JobList()
			content := appkit.ViewBounds(list.place.content).Size.Width
			need := list.contentNeed()

			if got := windowSplits(s); fmt.Sprint(got) != fmt.Sprint(start) {
				t.Errorf("tab %d moved the window's splits: %v, then %v", tab, start, got)
			}

			if want := min(dragged, list.MaxWidth()); math.Abs(list.Width()-want) > 0.5 {
				t.Errorf("tab %d: tree %.1f, want %.1f (dragged %.1f, bound %.1f)", tab, list.Width(), want, dragged, list.MaxWidth())
			}

			if content < need-0.5 {
				t.Errorf("tab %d squeezed to %.1f, needs %.1f", tab, content, need)
			}
		})
	}
}

// historyHeader returns the view that holds History's header controls
// and the part of it in view.
func historyHeader(s *Shell) (row objc.ID, visible appkit.Rect) {
	_, _, _, search := s.History.HeaderViews()
	row = objc.Msg(search, "superview")

	return row, objc.Send[appkit.Rect](row, "visibleRect")
}

// historyHeaderGaps returns the gaps above and below History's header
// controls: the scope control's top under the tab's top, and the list's
// top under the scope control (window coordinates rise upwards).
func historyHeaderGaps(s *Shell) (above, below float64) {
	scope, _, _, _ := s.History.HeaderViews()
	list := s.History.jobs
	if s.History.Scope() == HistoryScopeRuns {
		list = s.History.Runs.View
	}

	tab, sc, l := appkit.ViewFrameIn(s.History.View, objc.Nil), appkit.ViewFrameIn(scope.View, objc.Nil), appkit.ViewFrameIn(list, objc.Nil)

	return tab.Origin.Y + tab.Size.Height - (sc.Origin.Y + sc.Size.Height), sc.Origin.Y - (l.Origin.Y + l.Size.Height)
}

// TestHistoryHeaderScrolls: History's header row scrolls sideways when
// the tab is narrower than the row, instead of asking the window for
// room, and Tab or a click into the search field scrolls it into view.
// At a wide width the header lays out as before: no scrolling, the
// search field at its 220 pt and "?" at the trailing inset.
func TestHistoryHeaderScrolls(t *testing.T) {
	s, layout := treeShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	var start []float64

	onMain(t, func() {
		s.JobList().SetFolded(true)
		s.SelectTab(TabHistory)
	})
	layout()

	onMain(t, func() {
		start = windowSplits(s)
		row, vis := historyHeader(s)
		_, _, _, search := s.History.HeaderViews()
		help, _ := s.History.HelpButton()
		rowW := appkit.ViewBounds(row).Size.Width

		if math.Abs(rowW-vis.Size.Width) > 0.5 || vis.Origin.X != 0 {
			t.Errorf("wide: row %.1f, visible %+v; want no scrolling", rowW, vis)
		}

		if w := appkit.ViewBounds(search).Size.Width; math.Abs(w-historySearchW) > 0.5 {
			t.Errorf("wide: search %.1f wide, want %v", w, historySearchW)
		}

		if f := appkit.ViewFrameIn(help, row); math.Abs(rowW-historyInset-(f.Origin.X+f.Size.Width)) > 0.5 {
			t.Errorf("wide: help ends at %.1f in a %.1f row, want the %v pt inset", f.Origin.X+f.Size.Width, rowW, historyInset)
		}

		if above, below := historyHeaderGaps(s); math.Abs(above-historyInset/2) > 0.5 || math.Abs(below-historyInset/2) > 0.5 {
			t.Errorf("wide: header gaps %.1f above and %.1f below, want %v", above, below, historyInset/2)
		}

		s.JobList().SetFolded(false)
		dragJobDivider(s.JobList().Divider(), 1000) // History to its narrowest
	})
	layout()

	var natural float64

	ok := true

	onMain(t, func() {
		if got := windowSplits(s); fmt.Sprint(got) != fmt.Sprint(start) {
			t.Errorf("narrowing History moved the window's splits: %v, then %v", start, got)
		}

		row, vis := historyHeader(s)
		natural = appkit.ViewBounds(row).Size.Width

		// The scroller, overlay even with a mouse, takes no height.
		if rh := appkit.ViewBounds(row).Size.Height; math.Abs(vis.Size.Height-rh) > 0.5 {
			t.Errorf("narrow: %.1f of the %.1f pt header in view %+v", vis.Size.Height, rh, vis)
		}

		if above, below := historyHeaderGaps(s); math.Abs(above-historyInset/2) > 0.5 || math.Abs(below-historyInset/2) > 0.5 {
			t.Errorf("narrow: header gaps %.1f above and %.1f below, want %v", above, below, historyInset/2)
		}

		if paneW := appkit.ViewBounds(s.History.View).Size.Width; natural <= paneW+0.5 || math.Abs(vis.Size.Width-paneW) > 0.5 {
			t.Errorf("narrow: row %.1f, visible %.1f, History %.1f; want a row wider than the tab (tree %.1f, bound %.1f)",
				natural, vis.Size.Width, paneW, s.JobList().Width(), s.JobList().MaxWidth())
			ok = false

			return
		}

		_, _, _, search := s.History.HeaderViews()
		if f := appkit.ViewFrameIn(search, row); f.Origin.X+f.Size.Width <= vis.Origin.X+vis.Size.Width {
			t.Errorf("narrow: search %+v already in view %+v", f, vis)
			ok = false

			return
		}

		objc.Msg(s.Window, "makeFirstResponder:", search)
	})

	if !ok {
		return // t.Fatal must not run inside onMain
	}

	layout()

	onMain(t, func() {
		row, vis := historyHeader(s)
		_, _, _, search := s.History.HeaderViews()
		f := appkit.ViewFrameIn(search, row)

		if f.Origin.X < vis.Origin.X-0.5 || f.Origin.X+f.Size.Width > vis.Origin.X+vis.Size.Width+0.5 {
			t.Errorf("focused search %+v not in view %+v", f, vis)
		}

		if got := windowSplits(s); fmt.Sprint(got) != fmt.Sprint(start) {
			t.Errorf("focusing search moved the window's splits: %v, then %v", start, got)
		}
	})
}
