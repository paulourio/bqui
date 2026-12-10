//go:build darwin

package ui

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestInspectorEmptyStateCentred checks that the inspector opens on a
// centred "No Selection" state, as macOS inspectors do, with an empty
// header, and that showing anything replaces it.
func TestInspectorEmptyStateCentred(t *testing.T) {
	s := newReleaseShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	onMain(t, func() {
		p := s.Inspector
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		if !p.EmptyStateShown() {
			t.Fatal("a new inspector does not show its empty state")
		}

		if title := appkit.StringValue(p.title); title != "" {
			t.Errorf("empty inspector header title %q, want none", title)
		}

		view := appkit.ViewBounds(p.View)
		box := appkit.ViewFrameIn(p.empty, p.View)
		dx := box.Origin.X + box.Size.Width/2 - view.Size.Width/2
		dy := box.Origin.Y + box.Size.Height/2 - view.Size.Height/2

		if view.Size.Width > 0 && (math.Abs(dx) > 1 || math.Abs(dy) > 1) {
			t.Errorf("empty state %+v is %.1f, %.1f pt off the centre of a %+v inspector", box, dx, dy, view.Size)
		}

		p.ShowSections("Stage 1", "plan stage", nil)

		if p.EmptyStateShown() {
			t.Error("the empty state still shows after a plan stage is shown")
		}
	})
}
