//go:build darwin

package appkit

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// hoverCanvas records what a canvas delivers to its handler.
type hoverCanvas struct {
	moved  []Point
	exited int
	menuAt []Point
}

func (*hoverCanvas) Draw(Rect)            {}
func (*hoverCanvas) MouseDown(Point)      {}
func (h *hoverCanvas) MouseMoved(p Point) { h.moved = append(h.moved, p) }
func (h *hoverCanvas) MouseExited()       { h.exited++ }

func (h *hoverCanvas) Menu(p Point) []MenuItem {
	h.menuAt = append(h.menuAt, p)

	return []MenuItem{{Title: "Palette", Submenu: &Menu{Items: []MenuItem{{Title: "A", Run: func() {}}}}}}
}

// plainCanvas has neither hover nor a menu.
type plainCanvas struct{}

func (plainCanvas) Draw(Rect)       {}
func (plainCanvas) MouseDown(Point) {}

// sendCanvasEvent delivers a mouse event of type typ at p (view points).
func sendCanvasEvent(v objc.ID, typ uint64, sel string, p Point) {
	at := objc.Send[Point](v, "convertPoint:toView:", p, objc.Nil)
	win := objc.Msg(v, "window")
	ev := objc.Msg(objc.Cls("NSEvent"),
		"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		typ, at, uint64(0), float64(0), objc.Send[int64](win, "windowNumber"), objc.Nil, int64(0), int64(1), float32(1))
	objc.Msg(v, sel, ev)
}

func trackingOptions(v objc.ID) []uint64 {
	areas := objc.Msg(v, "trackingAreas")
	n := objc.Send[uint64](areas, "count")
	out := make([]uint64, 0, n)

	for i := range n {
		out = append(out, objc.Send[uint64](objc.Msg(areas, "objectAtIndex:", i), "options"))
	}

	return out
}

// A hover handler gets a tracking area for mouse moves over the visible
// rect, its moves in flipped view points, and the exit; a plain canvas
// gets no tracking area (the control).
func TestCanvasHover(t *testing.T) {
	onMain(t, func() {
		h := &hoverCanvas{}
		v := NewCanvas(h)
		win := NewWindow("canvas-hover", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), v, 0)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		opts := trackingOptions(v)
		if len(opts) != 1 || opts[0]&trackingMouseMoved == 0 || opts[0]&trackingInVisibleRect == 0 {
			t.Errorf("tracking areas %v; want one with mouse-moved over the visible rect", opts)

			return
		}

		sendCanvasEvent(v, 5, "mouseMoved:", Point{X: 30, Y: 40}) // NSEventTypeMouseMoved
		objc.Msg(v, "mouseExited:", objc.Nil)                     // an exit event carries no location

		if len(h.moved) != 1 || math.Abs(h.moved[0].X-30) > 0.5 || math.Abs(h.moved[0].Y-40) > 0.5 || h.exited != 1 {
			t.Errorf("moved %v, exited %d", h.moved, h.exited)

			return
		}

		if got := trackingOptions(NewCanvas(plainCanvas{})); len(got) != 0 {
			t.Errorf("plain canvas tracking areas %v", got)

			return
		}
	})
}

// A menu handler's items become the canvas's context menu, built for the
// click point; a canvas without one has no menu.
func TestCanvasMenu(t *testing.T) {
	onMain(t, func() {
		h := &hoverCanvas{}
		v := NewCanvas(h)
		win := NewWindow("canvas-menu", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), v, 0)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		m := CanvasMenu(v, Point{X: 12, Y: 20})
		if m == objc.Nil || objc.Send[int64](m, "numberOfItems") != 1 || len(h.menuAt) != 1 {
			t.Errorf("menu %v, asked at %v", m, h.menuAt)

			return
		}

		sub := objc.Msg(objc.Msg(m, "itemAtIndex:", int64(0)), "submenu")
		if sub == objc.Nil || objc.Send[int64](sub, "numberOfItems") != 1 {
			t.Error("submenu missing")

			return
		}

		if math.Abs(h.menuAt[0].X-12) > 0.5 || math.Abs(h.menuAt[0].Y-20) > 0.5 {
			t.Errorf("menu asked at %v, want (12, 20)", h.menuAt[0])

			return
		}

		plain := NewCanvas(plainCanvas{})
		AddFilling(objc.Msg(win, "contentView"), plain, 0)

		if m := CanvasMenu(plain, Point{X: 1, Y: 1}); m != objc.Nil {
			t.Error("a canvas without a menu handler has a menu")

			return
		}
	})
}

// resizeCanvas counts the ends of live resizes.
type resizeCanvas struct{ ended int }

func (*resizeCanvas) Draw(Rect)          {}
func (*resizeCanvas) MouseDown(Point)    {}
func (r *resizeCanvas) LiveResizeEnded() { r.ended++ }

// The end of a live resize reaches a handler that asks for it; a plain
// canvas takes the message without one (the control).
func TestCanvasLiveResizeEnded(t *testing.T) {
	onMain(t, func() {
		h := &resizeCanvas{}
		v := NewCanvas(h)
		objc.Msg(v, "viewDidEndLiveResize")

		if h.ended != 1 {
			t.Errorf("handler heard %d ends", h.ended)
		}

		objc.Msg(NewCanvas(plainCanvas{}), "viewDidEndLiveResize")
	})
}
