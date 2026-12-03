//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// The usage popover pads its content on every side, separates the header,
// separator and chart, and is as tall as its content needs.
func TestUsagePopoverSpacing(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		u := s.usageBar
		if u == nil {
			t.Fatal("no usage segment")
		}

		u.ensurePopover()
		u.syncPopover(s.UsageSummary())

		size := objc.Send[appkit.Size](u.pop.ID(), "contentSize")
		objc.Msg(u.root, "setFrameSize:", size)
		objc.Msg(u.root, "layoutSubtreeIfNeeded")

		if fit := objc.Send[appkit.Size](u.root, "fittingSize").Height; size.Height != fit {
			t.Errorf("popover is %.1f tall, its content needs %.1f", size.Height, fit)
		}

		body := objc.Send[objc.ID](objc.Msg(u.root, "subviews"), "firstObject")
		bf := objc.Send[appkit.Rect](body, "frame")

		// Unflipped: the root's top edge is at its height.
		insets := []struct {
			side string
			got  float64
		}{
			{"top", size.Height - (bf.Origin.Y + bf.Size.Height)},
			{"bottom", bf.Origin.Y},
			{"left", bf.Origin.X},
			{"right", size.Width - (bf.Origin.X + bf.Size.Width)},
		}

		for _, in := range insets {
			if in.got < usagePopInset-0.5 {
				t.Errorf("content inset %s %.1f, want at least %.1f", in.side, in.got, usagePopInset)
			}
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

			if gap := upper.Origin.Y - (lower.Origin.Y + lower.Size.Height); gap < usageSectionGap-0.5 {
				t.Errorf("views %d and %d are %.1f apart, want %.1f", i-1, i, gap, usageSectionGap)
			}
		}

		if h := objc.Send[appkit.Rect](u.canvas, "frame").Size.Height; h != usageChartH {
			t.Errorf("chart is %.1f tall, want %.1f", h, usageChartH)
		}

		t.Logf("popover %.0f×%.0f, %d stacked views", size.Width, size.Height, n)
	})
}
