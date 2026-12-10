//go:build darwin

package ui

import (
	"math"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
)

// TestBottomTabsMoreButton checks that the bottom tabs show a More Tabs
// button only while they do not fit the pane, that the tabs end before it
// instead of running under it, and that its menu lists every tab and
// switches to the one chosen.
func TestBottomTabsMoreButton(t *testing.T) {
	// narrow is a window narrower than windowMinWidth: the panes keep their
	// minimums, so the bottom pane gets less than the compact tabs need,
	// as on a small screen with the inspector open.
	const narrow = 700.0

	s := newReleaseShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	// resize lays the window out at width, lets the More button follow on
	// the next turn, and reports whether it shows, with a fault when the
	// tabs run under it or, hidden, it takes their room.
	resize := func(width float64) bool {
		onMain(t, func() {
			appkit.WindowResize(s.Window, width, defaultHeight)
			objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
			s.fitBottomTabs(false)
		})
		pumpMain(t)

		var shown bool

		onMain(t, func() {
			objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

			pane := objc.Msg(s.tabScroll, "superview")
			paneW := appkit.ViewBounds(pane).Size.Width
			tabs := appkit.ViewFrameIn(s.tabScroll, pane)
			more := appkit.ViewFrameIn(s.tabMore, pane)
			shown = s.tabsOverflow()

			switch {
			case shown && (more.Size.Width < 10 || tabs.Origin.X+tabs.Size.Width > more.Origin.X+0.5 || more.Origin.X+more.Size.Width > paneW+0.5):
				t.Errorf("%.0f pt window: tabs %+v, More %+v in a %.0f pt pane", width, tabs, more, paneW)
			case !shown && math.Abs(tabs.Origin.X+tabs.Size.Width-(paneW-bottomTabTrailing)) > 0.5:
				t.Errorf("%.0f pt window: More hidden, but the tabs end at %.1f in a %.0f pt pane", width, tabs.Origin.X+tabs.Size.Width, paneW)
			}
		})

		return shown
	}

	if resize(defaultWidth) {
		t.Errorf("%d pt window: More Tabs shows though the tabs fit", defaultWidth)
	}

	// The most tabs and the widest labels, Lineage on and a count on Diags,
	// as the narrow window's smoke capture had them clipped.
	onMain(t, func() {
		s.SetLineageOn(true)
		s.ApplyDiagnostics(editor.DiagnosticList{URI: "file:///bqui/tab-1.sql", Total: 3, Errors: 3})
		objc.Msg(s.Window, "setMinSize:", appkit.Size{Width: narrow / 2, Height: 300})
	})
	defer onMain(t, func() { s.ApplyDiagnostics(editor.DiagnosticList{}) })

	if !resize(narrow) {
		t.Fatalf("%.0f pt window: no More Tabs button though the tabs do not fit", narrow)
	}

	onMain(t, func() {
		items := s.tabMenuItems()

		titles := make([]string, len(items))
		for i, it := range items {
			titles[i] = it.Title
		}

		if want := s.bottomLabels(); !slices.Equal(titles, want) {
			t.Errorf("More Tabs menu %q, want every tab %q", titles, want)
		}

		history := segOf(s.tabOrder, TabHistory)
		items[history].Run()

		if s.SelectedTab() != TabHistory || !items[history].Checked() || items[segOf(s.tabOrder, TabResults)].Checked() {
			t.Errorf("after choosing History: tab %d selected", s.SelectedTab())
		}
	})

	if resize(defaultWidth) {
		t.Errorf("back at %d pt: More Tabs still shows", defaultWidth)
	}
}
