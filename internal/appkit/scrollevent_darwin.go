//go:build darwin

package appkit

import (
	"sync"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/objc"
)

// Scroll units of CGEventCreateScrollWheelEvent2, and the CGEventField
// numbers naming the window under the pointer (kCGMouseEventWindowUnder…).
const (
	scrollUnitPixel          = uint32(0)
	scrollUnitLine           = uint32(1)
	fieldWindowUnderPointer  = uint32(91)
	fieldWindowThatCanHandle = uint32(92)
)

var (
	scrollOnce        sync.Once
	cgScrollEvent     func(source uintptr, units, wheelCount uint32, wheel1, wheel2, wheel3 int32) uintptr
	cgEventSetFlags   func(event uintptr, flags uint64)
	cgEventSetLoc     func(event uintptr, p Point)
	cgEventSetField   func(event uintptr, field uint32, value int64)
	cfRelease         func(ref uintptr)
	scrollEventsReady bool
)

func loadScrollEvents() {
	h, err := purego.Dlopen(coreGraphics, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return
	}

	syms := []struct {
		fn   any
		name string
	}{
		{&cgScrollEvent, "CGEventCreateScrollWheelEvent2"},
		{&cgEventSetFlags, "CGEventSetFlags"},
		{&cgEventSetLoc, "CGEventSetLocation"},
		{&cgEventSetField, "CGEventSetIntegerValueField"},
		{&cfRelease, "CFRelease"},
	}

	for _, s := range syms {
		if _, err := purego.Dlsym(h, s.name); err != nil {
			return
		}
	}

	for _, s := range syms {
		purego.RegisterLibFunc(s.fn, h, s.name)
	}

	scrollEventsReady = true
}

// SendScroll delivers a synthetic vertical scroll-wheel event to view, as
// the window would, with the pointer at the view's center: dy is in pixels
// when precise (a trackpad), otherwise in lines (mouse wheel notches);
// flags are NSEvent modifier flags. It reports false when CoreGraphics
// cannot build the event (tests and smoke checks).
func SendScroll(view objc.ID, dy int32, precise bool, flags uint64) bool {
	ev := scrollEvent(view, dy, precise, flags)
	if ev == objc.Nil {
		return false
	}

	objc.Msg(view, "scrollWheel:", ev)

	return true
}

// scrollEvent builds SendScroll's event (autoreleased; Nil when
// CoreGraphics cannot build it). Main thread.
func scrollEvent(view objc.ID, dy int32, precise bool, flags uint64) objc.ID {
	scrollOnce.Do(loadScrollEvents)

	if !scrollEventsReady || view == objc.Nil {
		return objc.Nil
	}

	units := scrollUnitLine
	if precise {
		units = scrollUnitPixel
	}

	cg := cgScrollEvent(0, units, 1, dy, 0, 0)
	if cg == 0 {
		return objc.Nil
	}
	defer cfRelease(cg)

	cgEventSetFlags(cg, flags)

	win := objc.Msg(view, "window")
	if win == objc.Nil {
		return objc.Msg(objc.Cls("NSEvent"), "eventWithCGEvent:", objc.ID(cg))
	}

	// Web content hit-tests the pointer: put it over the view, in the
	// view's window.
	b := objc.Send[Rect](view, "bounds")
	center := objc.Send[Point](view, "convertPoint:toView:",
		Point{X: b.Origin.X + b.Size.Width/2, Y: b.Origin.Y + b.Size.Height/2}, objc.Nil)
	screen := objc.Send[Point](win, "convertPointToScreen:", center)

	// CoreGraphics' global space starts at the primary display's top.
	top := 0.0
	if primary := objc.Msg(objc.Msg(objc.Cls("NSScreen"), "screens"), "firstObject"); primary != objc.Nil {
		top = objc.Send[Rect](primary, "frame").Size.Height
	}

	cgEventSetLoc(cg, Point{X: screen.X, Y: top - screen.Y})

	n := objc.Send[int64](win, "windowNumber")
	cgEventSetField(cg, fieldWindowUnderPointer, n)
	cgEventSetField(cg, fieldWindowThatCanHandle, n)

	ev := objc.Msg(objc.Cls("NSEvent"), "eventWithCGEvent:", objc.ID(cg))
	if ev == objc.Nil || objc.Msg(ev, "window") == win {
		return ev
	}

	// macOS 27 no longer attaches the event to the window its fields name:
	// it has no window, and its locationInWindow is the screen point, so a
	// view that hit-tests it (WebKit) misses. Place the pointer where the
	// window-less location reads as the point in the window instead.
	cgEventSetLoc(cg, Point{X: center.X, Y: top - center.Y})

	return objc.Msg(objc.Cls("NSEvent"), "eventWithCGEvent:", objc.ID(cg))
}
