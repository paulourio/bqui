//go:build darwin

package ui

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// A new layout gives the sidebar sidebarWidth (scaled with the interface
// size) so names fit at the default window; a narrow window still keeps
// the sidebar's minimum, and Reset Interface returns to the default.
func TestDefaultSidebar(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		defer objc.Msg(s.Window, "close")

		want := appkit.UISize(sidebarWidth)
		minW, _ := s.SidebarFit()

		if w, _, _ := s.SidebarWidth(); math.Abs(w-want) > 1 {
			t.Errorf("new layout: sidebar %.1f pt, want %.1f", w, want)
		}

		// The Search field heads the sidebar at its inset, and the star
		// button follows it inside the sidebar.
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
		side := objc.Msg(s.SidebarHead(), "superview")
		sw := appkit.ViewFrameIn(s.SidebarHead(), side)
		star := appkit.ViewFrameIn(s.SidebarStar(), side)
		width := appkit.ViewBounds(side).Size.Width

		if math.Abs(sw.Origin.X-sidebarInset) > 1 || star.Origin.X < sw.Origin.X+sw.Size.Width-0.5 ||
			star.Origin.X+star.Size.Width > width+0.5 {
			t.Errorf("search %+v and star %+v in a %.1f pt sidebar, want the search at x=%.0f before the star",
				sw, star, width, float64(sidebarInset))
		}

		// A saved or dragged width just above the minimum keeps: the
		// switch's inset gives way instead of widening the sidebar to
		// switch + inset. Layout is forced and the window resized and back
		// so nothing is left pending.
		// The divider sets the sidebar item's width. On macOS 26 the item
		// holds the sidebar's content inset (8 pt), so the divider goes at
		// the wanted content width plus that inset.
		outer := objc.Msg(s.Split, "splitView")
		item, _, _ := s.SidebarWidth()
		inset := item - width
		for _, pos := range []float64{math.Ceil(minW), math.Ceil(minW) + 4} {
			objc.Msg(outer, "setPosition:ofDividerAtIndex:", pos+inset, int64(0))
			appkit.WindowResize(s.Window, defaultWidth-80, defaultHeight)
			appkit.WindowResize(s.Window, defaultWidth, defaultHeight)

			w := appkit.ViewBounds(side).Size.Width
			if sw = appkit.ViewFrameIn(s.SidebarHead(), side); math.Abs(w-pos) > 0.5 || sw.Origin.X < -0.5 || sw.Origin.X+sw.Size.Width > w+0.5 {
				t.Errorf("sidebar set to %.0f pt: %.1f pt wide, switch %+v", pos, w, sw)
			}
		}

		appkit.WindowResize(s.Window, windowMinWidth, 600)

		// Nothing in the sidebar holds the window wider than its minimum.
		if cw := appkit.ViewBounds(objc.Msg(s.Window, "contentView")).Size.Width; math.Abs(cw-windowMinWidth) > 1.5 {
			t.Errorf("window content %.1f pt wide after resizing to %d pt", cw, windowMinWidth)
		}

		if w, collapsed, _ := s.SidebarWidth(); collapsed || w < minW-0.5 {
			t.Errorf("%d pt window: sidebar %.1f pt (collapsed %v), want at least its minimum %.1f",
				windowMinWidth, w, collapsed, minW)
		}

		// At the minimum the switch slides toward the edge, uncut.
		w := appkit.ViewBounds(side).Size.Width
		if sw = appkit.ViewFrameIn(s.SidebarHead(), side); sw.Origin.X < -0.5 || sw.Origin.X+sw.Size.Width > w+0.5 {
			t.Errorf("%d pt window: switch %+v outside the %.1f pt sidebar", windowMinWidth, sw, w)
		}

		s.resetInterface(false)

		if w, _, _ := s.SidebarWidth(); math.Abs(w-want) > 1 {
			t.Errorf("after Reset Interface: sidebar %.1f pt, want %.1f", w, want)
		}
	})
}

// At the largest interface size the default sidebar still fits its switch
// uncut and leaves the content its minimum.
func TestDefaultSidebarLargeFont(t *testing.T) {
	var old float64

	onMain(t, func() {
		old = appkit.UIFontSize()
		appkit.SetUIFontSize(24)
	})
	t.Cleanup(func() { onMain(t, func() { appkit.SetUIFontSize(old) }) })

	s := newReleaseShell(t)

	onMain(t, func() {
		defer objc.Msg(s.Window, "close")

		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		w, _, _ := s.SidebarWidth()
		side := objc.Msg(s.SidebarHead(), "superview")
		sw := appkit.ViewFrameIn(s.SidebarHead(), side)
		outer := objc.ArrayItems(objc.Msg(objc.Msg(s.Split, "splitView"), "arrangedSubviews"))
		content := appkit.ViewBounds(outer[contentItem]).Size.Width

		if w <= appkit.UISize(sidebarMin) || sw.Origin.X < -0.5 || sw.Origin.X+sw.Size.Width > w+0.5 || content < contentMin-0.5 {
			t.Errorf("24 pt: sidebar %.1f pt, switch %+v, content %.1f pt (minimum %d)", w, sw, content, contentMin)
		}
	})
}
