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
		for j, tv := range s.tabViews {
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
