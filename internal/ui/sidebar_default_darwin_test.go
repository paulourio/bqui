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

		appkit.WindowResize(s.Window, windowMinWidth, 600)

		if w, collapsed, _ := s.SidebarWidth(); collapsed || w < minW-0.5 {
			t.Errorf("%d pt window: sidebar %.1f pt (collapsed %v), want at least its minimum %.1f",
				windowMinWidth, w, collapsed, minW)
		}

		s.resetInterface(false)

		if w, _, _ := s.SidebarWidth(); math.Abs(w-want) > 1 {
			t.Errorf("after Reset Interface: sidebar %.1f pt, want %.1f", w, want)
		}
	})
}
