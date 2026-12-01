//go:build darwin

package appkit

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestScrollEventAtViewCenter checks that SendScroll's event reads as a
// pointer at the view's center for a view that hit-tests it, as WebKit
// does: its locationInWindow, converted to the view, is the center. On
// macOS 27 the event no longer gets the window, and without the fallback
// the location was the screen point (the editor's ⌘-scroll smoke check
// sent the page no wheel event).
func TestScrollEventAtViewCenter(t *testing.T) {
	onMain(t, func() {
		SharedApplication()

		win := NewWindow("scroll-test", MakeRect(300, 200, 600, 400))
		defer objc.Msg(win, "close")

		objc.Msg(win, "makeKeyAndOrderFront:", objc.Nil)

		content := objc.Msg(win, "contentView")
		view := objc.Msg(objc.Msg(objc.Cls("NSView"), "alloc"), "initWithFrame:", MakeRect(40, 30, 200, 100))
		objc.Msg(content, "addSubview:", view)
		objc.Release(view)

		for _, precise := range []bool{false, true} {
			ev := scrollEvent(view, 1, precise, ModCommand)
			if ev == objc.Nil {
				t.Skip("CoreGraphics cannot build scroll events here")
			}

			at := objc.Send[Point](view, "convertPoint:fromView:", objc.Send[Point](ev, "locationInWindow"), objc.Nil)
			if math.Abs(at.X-100) > 0.5 || math.Abs(at.Y-50) > 0.5 {
				t.Errorf("precise %v: pointer at %+v in the view, want its center {100 50}", precise, at)
			}

			if objc.Send[uint64](ev, "modifierFlags")&ModCommand == 0 {
				t.Errorf("precise %v: the event lost the command flag", precise)
			}
		}
	})
}
