//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestGraphTabRestoreBounded: a split that keeps resizing while the pane
// cannot reach its width (here a split narrower than the pane's minimum,
// so every move misses) gets at most one pending divider move and stops
// moving after maxRestoreMisses misses, instead of a move per frame
// change. A wide split, where the first move lands, is the control.
func TestGraphTabRestoreBounded(t *testing.T) {
	for _, tc := range []struct {
		name     string
		width    float64
		maxMoves int
	}{
		{"unreachable", 120, 1 + maxRestoreMisses},
		{"reachable", 900, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				tab   *graphTab
				win   objc.ID
				moves int
			)

			post := func(fn func()) {
				moves++

				objc.Main(fn)
			}

			onMain(t, func() {
				win = appkit.NewWindow("Bounded graph tab", appkit.MakeRect(100, 100, tc.width, 300))
				tab = newGraphTab(newStatementPane(nil), appkit.NewView(), nil, post)
				objc.Msg(win, "setContentView:", tab.View)
				objc.Msg(win, "orderFront:", objc.Nil)
				objc.Msg(tab.View, "layoutSubtreeIfNeeded")
			})

			defer onMain(t, func() { objc.Msg(win, "close") })

			if !pumpUntil(t, func() bool { return tab.Restored() }) {
				t.Fatal("the split never restored its width")
			}

			// Twenty frame changes, each in its own main-loop turn, as a
			// layout that resizes the split back does; a few in a row
			// with a move still pending.
			for range 20 {
				onMain(t, func() {
					tab.restore()
					tab.restore()
				})
				time.Sleep(5 * time.Millisecond)
			}

			pumpUntil(t, func() bool { return !tab.pending })

			onMain(t, func() {
				if moves > tc.maxMoves {
					t.Errorf("%d divider moves for 40 frame changes, want at most %d (pane %v, split %v)",
						moves, tc.maxMoves, tab.StatementWidth(), appkit.ViewBounds(tab.split).Size.Width)
				}
			})
		})
	}
}
