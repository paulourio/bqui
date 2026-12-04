//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// A dashed rounded outline leaves gaps along its top edge; the solid one
// (no dash, the control) does not.
func TestStrokeRoundedRectDash(t *testing.T) {
	onMain(t, func() {
		black := RGB(0, 0, 0, 1)
		gaps := func(dash []float64) int {
			rep := drawBitmap(t, func() { StrokeRoundedRectDash(MakeRect(5, 5, 90, 90), 4, 3, black, dash) })
			n := 0

			for x := 15; x < 85; x++ {
				if !dark(rep, x, 5) {
					n++
				}
			}

			return n
		}

		if g := gaps([]float64{6, 6}); g < 20 {
			t.Errorf("dashed outline has %d light columns on its top edge", g)
		}

		if g := gaps(nil); g != 0 {
			t.Errorf("solid outline has %d light columns on its top edge", g)
		}
	})
}

// clickCanvas records the click counts a canvas delivers.
type clickCanvas struct{ clicks []int }

func (*clickCanvas) Draw(Rect)                        {}
func (*clickCanvas) MouseDown(Point)                  { panic("MouseDown with a click handler") }
func (c *clickCanvas) MouseDownClicks(_ Point, n int) { c.clicks = append(c.clicks, n) }

func TestCanvasClickCount(t *testing.T) {
	onMain(t, func() {
		c := &clickCanvas{}
		v := NewCanvas(c)
		win := NewWindow("canvas-clicks", MakeRect(0, 0, 200, 200))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), v, 0)

		for _, n := range []int64{1, 2} {
			at := objc.Send[Point](v, "convertPoint:toView:", Point{X: 10, Y: 10}, objc.Nil)
			ev := objc.Msg(objc.Cls("NSEvent"),
				"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
				uint64(1), at, uint64(0), float64(0), objc.Send[int64](win, "windowNumber"), objc.Nil, int64(0), n, float32(1))
			objc.Msg(v, "mouseDown:", ev)
		}

		if len(c.clicks) != 2 || c.clicks[0] != 1 || c.clicks[1] != 2 {
			t.Errorf("click counts %v, want [1 2]", c.clicks)
		}
	})
}

// A hidden item is built hidden; the same item without Hidden shows.
func TestMenuItemHidden(t *testing.T) {
	onMain(t, func() {
		for _, hidden := range []bool{true, false} {
			mi := buildItem(MenuItem{Title: "Lineage", Run: func() {}, Hidden: hidden})

			if got := objc.Send[bool](mi, "isHidden"); got != hidden {
				t.Errorf("Hidden %v built an item with isHidden %v", hidden, got)
			}

			objc.Release(mi)
		}
	})
}

// SetLabels grows and shrinks the control, re-enabling every segment.
func TestSegmentedSetLabels(t *testing.T) {
	onMain(t, func() {
		s := NewSegmented([]string{"A", "B"}, func(int) {})
		s.SetEnabled(1, false)
		s.SetLabels([]string{"A", "L", "B"})

		if s.SegmentCount() != 3 || s.SegmentLabel(1) != "L" || !s.Enabled(1) || !s.Enabled(2) {
			t.Errorf("after growing: %d segments, label %q, enabled %v %v", s.SegmentCount(), s.SegmentLabel(1), s.Enabled(1), s.Enabled(2))
		}

		s.SetLabels([]string{"A", "B"})

		if s.SegmentCount() != 2 || s.SegmentLabel(1) != "B" {
			t.Errorf("after shrinking: %d segments, label %q", s.SegmentCount(), s.SegmentLabel(1))
		}

		v := NewView()
		SetAlpha(v, 0.45)

		if a := Alpha(v); a < 0.449 || a > 0.451 {
			t.Errorf("alpha %v", a)
		}
	})
}
