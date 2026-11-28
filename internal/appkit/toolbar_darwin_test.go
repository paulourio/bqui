//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestToolbarOverflowReportsHiddenItems is ToolbarOverflow's negative
// control: a toolbar too wide for its window must report the item AppKit
// moved to the overflow menu, and none once the window is wide enough.
func TestToolbarOverflowReportsHiddenItems(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("toolbar-test", MakeRect(0, 0, 420, 200))
		defer objc.Msg(win, "close")

		wide := objc.Msg(objc.Msg(objc.Cls("NSView"), "alloc"), "init")
		UseAutoLayout(wide)
		Activate(EqualConst(Anchor(wide, "widthAnchor"), 600), EqualConst(Anchor(wide, "heightAnchor"), 22))

		// A unique identifier: toolbars sharing one keep their items in sync.
		SetToolbar(win, "BQUIToolbarOverflowTest", []*ToolbarItem{
			{ID: "one", Kind: ToolbarButton, Label: "One", Symbol: "play.fill", VisibilityPriority: ToolbarVisibilityHigh},
			{ID: "two", Kind: ToolbarButton, Label: "Two", Symbol: "stop.fill", VisibilityPriority: ToolbarVisibilityHigh},
			{ID: "wide", Kind: ToolbarCustomView, Label: "Wide", View: wide, VisibilityPriority: ToolbarVisibilityLow},
		})
		objc.Msg(win, "orderFront:", objc.Nil)

		WindowResize(win, 420, 200)

		total, visible, overflowed := ToolbarOverflow(win)
		if total != 3 || !slices.Contains(overflowed, "wide") || visible >= total {
			t.Errorf("at 420 pt: total=%d visible=%d overflowed=%v, want 3 items with wide overflowed",
				total, visible, overflowed)
		}

		WindowResize(win, 1400, 200)

		total, visible, overflowed = ToolbarOverflow(win)
		if total != 3 || visible != total || len(overflowed) != 0 {
			t.Errorf("at 1400 pt: total=%d visible=%d overflowed=%v, want all 3 visible",
				total, visible, overflowed)
		}
	})
}
