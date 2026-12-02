//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// The health popover pads its content on every side, separates its rows,
// drops empty detail lines and is as tall as its rows need.
func TestHealthPopoverSpacing(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		h := s.healthBar
		if h == nil {
			t.Fatal("no health segment")
		}

		h.ensurePopover()
		h.syncPopover(app.HealthSnapshot{Services: []app.ServiceHealth{
			{Name: "BigQuery", State: app.HealthError, Detail: "Could not list projects: permission denied"},
			{Name: "bqpls", State: app.HealthOK},
			{Name: "Compose", State: app.HealthDisabled},
			{Name: "Autocomplete", State: app.HealthOK},
		}})

		size := objc.Send[appkit.Size](h.pop.ID(), "contentSize")
		objc.Msg(h.root, "setFrameSize:", size)
		objc.Msg(h.root, "layoutSubtreeIfNeeded")

		if fit := objc.Send[appkit.Size](h.root, "fittingSize").Height; size.Height != fit {
			t.Errorf("popover is %.1f tall, its content needs %.1f", size.Height, fit)
		}

		body := objc.Send[objc.ID](objc.Msg(h.root, "subviews"), "firstObject")
		bf := objc.Send[appkit.Rect](body, "frame")

		// Unflipped: the root's top edge is at its height.
		if top, bottom := size.Height-(bf.Origin.Y+bf.Size.Height), bf.Origin.Y; top < healthPopInset || bottom < healthPopInset {
			t.Errorf("content inset top %.1f, bottom %.1f, want at least %.1f", top, bottom, healthPopInset)
		}

		views := objc.Msg(body, "arrangedSubviews")
		n := int(objc.Send[uint64](views, "count"))

		// The stack spaces alignment rectangles; the separator's frame
		// is taller than its line.
		align := func(i int) appkit.Rect {
			v := objc.Msg(views, "objectAtIndex:", uint64(i))

			return objc.Send[appkit.Rect](v, "alignmentRectForFrame:", objc.Send[appkit.Rect](v, "frame"))
		}

		for i := 1; i < n; i++ {
			upper, lower := align(i-1), align(i)

			if gap := upper.Origin.Y - (lower.Origin.Y + lower.Size.Height); gap < healthRowSpacing-0.5 {
				t.Errorf("views %d and %d are %.1f apart, want %.1f", i-1, i, gap, healthRowSpacing)
			}
		}

		for i, r := range h.rows {
			if hidden, want := objc.Send[bool](r.detail, "isHidden"), i != 0; hidden != want {
				t.Errorf("row %d detail hidden %v, want %v", i, hidden, want)
			}
		}

		t.Logf("popover %.0f×%.0f, %d stacked views", size.Width, size.Height, n)
	})
}
