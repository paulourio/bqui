//go:build darwin

package ui

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestWindowShrinkKeepsSplitRatio shrinks a window from its default size
// to the narrowest one the layout checks use: the editor and the results
// keep their ratio, so the results do not drop to their minimum and leave
// the Chart tab no plot.
func TestWindowShrinkKeepsSplitRatio(t *testing.T) {
	s := newChartShell(t)

	heights := func() (editor, results float64) {
		panes := objc.ArrayItems(objc.Msg(objc.Msg(s.contentSplit, "splitView"), "arrangedSubviews"))
		if len(panes) != 2 {
			t.Fatalf("%d panes in the content split, want 2", len(panes))
		}

		return appkit.ViewBounds(panes[0]).Size.Height, appkit.ViewBounds(panes[1]).Size.Height
	}

	onMain(t, func() {
		defer objc.Msg(s.Window, "close")

		appkit.WindowResize(s.Window, defaultWidth, defaultHeight)
		e0, r0 := heights()

		appkit.WindowResize(s.Window, windowMinWidth, 600)
		e1, r1 := heights()

		share0, share1 := r0/(e0+r0), r1/(e1+r1)
		if math.Abs(share1-share0) > 0.02 || e1 >= e0 || r1 >= r0 {
			t.Errorf("results share %.3f → %.3f (editor %.0f → %.0f pt, results %.0f → %.0f pt); want both smaller, same share",
				share0, share1, e0, e1, r0, r1)
		}
	})
}
