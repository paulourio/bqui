//go:build darwin

package appkit

import (
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// CanvasHandler draws a Canvas and receives its clicks. Coordinates are
// flipped (origin top-left).
type CanvasHandler interface {
	Draw(bounds Rect)
	MouseDown(p Point)
}

var (
	canvases        objc.Registry[CanvasHandler]
	canvasFocusable objc.Registry[struct{}]
	canvasClass     = objc.LazyClass("BQUICanvasView", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			// drawRect: receives the dirty rect; drawing the bounds is simpler
			// and cheap for plan graphs (the rect argument is ignored).
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) {
				if h, ok := canvases.Get(self); ok && h != nil {
					h.Draw(objc.Send[Rect](self, "bounds"))
				}
			}},
			{Sel: "isFlipped", Fn: func(objc.ID, objc.SEL) bool { return true }},
			{Sel: "acceptsFirstResponder", Fn: func(self objc.ID, _ objc.SEL) bool {
				_, ok := canvasFocusable.Get(self)

				return ok
			}},
			{Sel: "acceptsFirstMouse:", Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
			{Sel: "mouseDown:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				if _, ok := canvasFocusable.Get(self); ok {
					if win := objc.Msg(self, "window"); win != objc.Nil {
						objc.Msg(win, "makeFirstResponder:", self)
					}
				}

				h, ok := canvases.Get(self)
				if !ok || h == nil {
					return
				}

				if c, ok := h.(CanvasClickHandler); ok {
					c.MouseDownClicks(eventPoint(self, event), int(objc.Send[int64](event, "clickCount")))

					return
				}

				h.MouseDown(eventPoint(self, event))
			}},
			{Sel: "mouseDragged:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				if h, ok := canvases.Get(self); ok {
					if d, ok := h.(CanvasDragHandler); ok {
						d.MouseDragged(eventPoint(self, event))
					}
				}
			}},
			{Sel: "mouseMoved:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				if h, ok := canvases.Get(self); ok {
					if m, ok := h.(CanvasHoverHandler); ok {
						m.MouseMoved(eventPoint(self, event))
					}
				}
			}},
			{Sel: "mouseExited:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				if h, ok := canvases.Get(self); ok {
					if m, ok := h.(CanvasHoverHandler); ok {
						m.MouseExited()
					}
				}
			}},
			{Sel: "viewDidEndLiveResize", Fn: func(self objc.ID, _ objc.SEL) {
				if h, ok := canvases.Get(self); ok {
					if r, ok := h.(CanvasLiveResizeHandler); ok {
						r.LiveResizeEnded()
					}
				}
			}},
			// menuForEvent: builds the context menu on demand; AppKit
			// shows it for a right click or a control-click.
			{Sel: "menuForEvent:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) objc.ID {
				h, ok := canvases.Get(self)
				if !ok {
					return objc.Nil
				}

				m, ok := h.(CanvasMenuHandler)
				if !ok {
					return objc.Nil
				}

				items := m.Menu(eventPoint(self, event))
				if len(items) == 0 {
					return objc.Nil
				}

				return objc.Msg(buildMenu(&Menu{Items: items}), "autorelease")
			}},
		}
	})
)

// CanvasHoverHandler is a CanvasHandler that follows the pointer while it
// is over the canvas (without a button held), and hears when it leaves.
type CanvasHoverHandler interface {
	MouseMoved(p Point)
	MouseExited()
}

// CanvasLiveResizeHandler is a CanvasHandler that hears when a live
// resize of its window ends (during one, the view's inLiveResize is
// true).
type CanvasLiveResizeHandler interface {
	LiveResizeEnded()
}

// CanvasMenuHandler is a CanvasHandler with a context menu: Menu returns
// its items for a right click at p (none: no menu).
type CanvasMenuHandler interface {
	Menu(p Point) []MenuItem
}

// trackingMouseMoved is the NSTrackingArea option for mouse-moved events.
const trackingMouseMoved = 0x02

// CanvasMenu is the context menu c's handler builds for a click at p, as
// AppKit would show it (smoke checks; nil when there is none). The menu
// is autoreleased.
func CanvasMenu(c objc.ID, p Point) objc.ID {
	at := objc.Send[Point](c, "convertPoint:toView:", p, objc.Nil)
	win := objc.Msg(c, "window")
	ev := objc.Msg(objc.Cls("NSEvent"),
		"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		uint64(3), at, uint64(0), float64(0), objc.Send[int64](win, "windowNumber"), objc.Nil, int64(0), int64(1), float32(1))

	return objc.Msg(c, "menuForEvent:", ev)
}

// CanvasDragHandler is a CanvasHandler that also follows mouse drags.
type CanvasDragHandler interface {
	MouseDragged(p Point)
}

// CanvasClickHandler is a CanvasHandler that also hears how many
// clicks a mouse-down ends: 2 for a double click. It gets
// MouseDownClicks in place of MouseDown.
type CanvasClickHandler interface {
	MouseDownClicks(p Point, clicks int)
}

// eventPoint is a mouse event's location in view's coordinates.
func eventPoint(view, event objc.ID) Point {
	win := objc.Send[Point](event, "locationInWindow")

	return objc.Send[Point](view, "convertPoint:fromView:", win, objc.Nil)
}

// NewCanvas creates a flipped, autoreleased view drawn by h (see the package doc on ownership).
// A handler that implements CanvasHoverHandler gets mouse-moved and
// exited events over the canvas's visible rect while the app is active.
func NewCanvas(h CanvasHandler) objc.ID {
	v := objc.Msg(objc.Msg(canvasClass(), "alloc"), "initWithFrame:", MakeRect(0, 0, 100, 100))
	if h != nil {
		canvases.Bind(v, h)
	}

	if _, ok := h.(CanvasHoverHandler); ok {
		area := objc.Msg(objc.Msg(objc.Cls("NSTrackingArea"), "alloc"), "initWithRect:options:owner:userInfo:",
			MakeRect(0, 0, 0, 0), uint64(trackingMouseEnteredAndExited|trackingMouseMoved|trackingActiveInActiveApp|trackingInVisibleRect), v, objc.Nil)
		objc.Msg(v, "addTrackingArea:", area)
		objc.Release(area)
	}

	return objc.Msg(v, "autorelease")
}

// SetCanvasFocusable enables or disables first-responder focusability on a
// canvas created by NewCanvas. Focusable canvases return true from
// acceptsFirstResponder and claim first responder on mouseDown:.
func SetCanvasFocusable(canvas objc.ID, on bool) {
	if canvas == objc.Nil {
		return
	}

	if !on {
		canvasFocusable.Delete(canvas)

		return
	}

	if _, ok := canvasFocusable.Get(canvas); !ok {
		canvasFocusable.Bind(canvas, struct{}{})
	}
}

// SetNeedsDisplay schedules a redraw.
func SetNeedsDisplay(v objc.ID) { objc.Msg(v, "setNeedsDisplay:", true) }

// SetFrameSize resizes a view.
func SetFrameSize(v objc.ID, w, h float64) { objc.Msg(v, "setFrameSize:", Size{Width: w, Height: h}) }

// SetBoundsOrigin moves the origin of v's own coordinates: drawing,
// clicks and its document visible rect in a scroll view all shift with
// it. An unchanged origin is not set again.
func SetBoundsOrigin(v objc.ID, origin Point) {
	if objc.Send[Rect](v, "bounds").Origin != origin {
		objc.Msg(v, "setBoundsOrigin:", origin)
	}
}

// DirtyRect is the part of view its drawRect: was asked to draw: the
// union of getRectsBeingDrawn:count:, else the bounds. Call it only
// while view draws. It can reach past the visible rect, as when AppKit
// draws ahead of a scroll and keeps the result: a view that draws only
// its visible part leaves that area blank.
func DirtyRect(view objc.ID) Rect {
	var (
		rects *Rect
		n     int64
	)

	objc.Msg(view, "getRectsBeingDrawn:count:", unsafe.Pointer(&rects), unsafe.Pointer(&n))

	if rects == nil || n <= 0 {
		return objc.Send[Rect](view, "bounds")
	}

	all := unsafe.Slice(rects, n)
	out := all[0]

	for _, r := range all[1:] {
		out = unionRect(out, r)
	}

	return out
}

// SystemColor returns an NSColor class color by selector, e.g. "labelColor".
func SystemColor(name string) objc.ID { return objc.Msg(objc.Cls("NSColor"), name) }

// RGB returns an sRGB NSColor.
func RGB(r, g, b, a float64) objc.ID {
	return objc.Msg(objc.Cls("NSColor"), "colorWithSRGBRed:green:blue:alpha:", r, g, b, a)
}

// WithAlpha returns color with its alpha replaced.
func WithAlpha(color objc.ID, alpha float64) objc.ID {
	return objc.Msg(color, "colorWithAlphaComponent:", alpha)
}

// Blend mixes two colors (0 = a, 1 = b).
func Blend(a, b objc.ID, t float64) objc.ID {
	if c := objc.Msg(a, "blendedColorWithFraction:ofColor:", t, b); c != objc.Nil {
		return c
	}

	return a
}

// ResolveRGBA is c's sRGB components and alpha. A dynamic colour
// resolves against the current drawing appearance: call it inside a
// view's drawRect: or inside DrawAs. ok is false when c is nil or has no
// sRGB form (a pattern colour, say).
func ResolveRGBA(c objc.ID) (r, g, b, a float64, ok bool) {
	if c == objc.Nil {
		return 0, 0, 0, 0, false
	}

	s := objc.Msg(c, "colorUsingColorSpace:", objc.Msg(objc.Cls("NSColorSpace"), "sRGBColorSpace"))
	if s == objc.Nil {
		return 0, 0, 0, 0, false
	}

	return objc.Send[float64](s, "redComponent"), objc.Send[float64](s, "greenComponent"),
		objc.Send[float64](s, "blueComponent"), objc.Send[float64](s, "alphaComponent"), true
}

// SystemFont returns the system font (mono picks the monospaced variant).
func SystemFont(size, weight float64, mono bool) objc.ID {
	if mono {
		return objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", size, weight)
	}

	return objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:weight:", size, weight)
}

// FontWeight values.
const (
	WeightRegular  = 0.0
	WeightMedium   = 0.23
	WeightSemibold = 0.3
)

// FillRoundedRect fills a rounded rectangle (inside Draw).
func FillRoundedRect(r Rect, radius float64, color objc.ID) {
	path := objc.Msg(objc.Cls("NSBezierPath"), "bezierPathWithRoundedRect:xRadius:yRadius:", r, radius, radius)
	objc.Msg(color, "setFill")
	objc.Msg(path, "fill")
}

// StrokeRoundedRect outlines a rounded rectangle (inside Draw).
func StrokeRoundedRect(r Rect, radius, width float64, color objc.ID) {
	path := objc.Msg(objc.Cls("NSBezierPath"), "bezierPathWithRoundedRect:xRadius:yRadius:", r, radius, radius)
	objc.Msg(path, "setLineWidth:", width)
	objc.Msg(color, "setStroke")
	objc.Msg(path, "stroke")
}

// StrokeCurve draws a vertical S-curve from a to b (inside Draw).
func StrokeCurve(a, b Point, width float64, color objc.ID) {
	path := objc.New("NSBezierPath")
	defer objc.Release(path)

	mid := (a.Y + b.Y) / 2
	objc.Msg(path, "moveToPoint:", a)
	objc.Msg(path, "curveToPoint:controlPoint1:controlPoint2:", b, Point{X: a.X, Y: mid}, Point{X: b.X, Y: mid})
	objc.Msg(path, "setLineWidth:", width)
	objc.Msg(color, "setStroke")
	objc.Msg(path, "stroke")
}

// DrawText draws single-line text truncated to r (inside Draw).
func DrawText(s string, r Rect, font, color objc.ID) { DrawTextAligned(s, r, font, color, AlignLeft) }

// MagnifyingScroll wraps a document view in an autoreleased scroll view
// with pinch and ⌘-scroll zoom (see the package doc on ownership).
func MagnifyingScroll(doc objc.ID, minZoom, maxZoom float64) objc.ID {
	sv := objc.New("NSScrollView")
	objc.Msg(sv, "setDocumentView:", doc)
	objc.Msg(sv, "setHasVerticalScroller:", true)
	objc.Msg(sv, "setHasHorizontalScroller:", true)
	objc.Msg(sv, "setAutohidesScrollers:", true)
	objc.Msg(sv, "setAllowsMagnification:", true)
	objc.Msg(sv, "setMinMagnification:", minZoom)
	objc.Msg(sv, "setMaxMagnification:", maxZoom)

	return objc.Msg(sv, "autorelease")
}

// Notifications OnScrollChange observes (their values are their names).
const (
	viewBoundsChanged = "NSViewBoundsDidChangeNotification"
	viewFrameChanged  = "NSViewFrameDidChangeNotification"
)

// OnScrollChange calls fn (main thread) whenever scroll's visible area
// moves, is magnified or resizes. The observer lives as long as scroll,
// so call it once per scroll view.
func OnScrollChange(scroll objc.ID, fn func()) {
	clip := objc.Msg(scroll, "contentView")
	objc.Msg(clip, "setPostsBoundsChangedNotifications:", true)
	objc.Msg(scroll, "setPostsFrameChangedNotifications:", true)

	target := objc.TargetFor(scroll, func(objc.ID) { fn() })
	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	sel := objc.Sel(objc.ActionSelector)

	objc.Msg(center, "addObserver:selector:name:object:", target, sel, objc.String(viewBoundsChanged), clip)
	objc.Msg(center, "addObserver:selector:name:object:", target, sel, objc.String(viewFrameChanged), scroll)
}

// OnFrameChange calls fn (main thread) whenever view's frame changes. The
// observer lives as long as view, so call it once per view.
func OnFrameChange(view objc.ID, fn func()) {
	objc.Msg(view, "setPostsFrameChangedNotifications:", true)

	target := objc.TargetFor(view, func(objc.ID) { fn() })
	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	objc.Msg(center, "addObserver:selector:name:object:", target, objc.Sel(objc.ActionSelector),
		objc.String(viewFrameChanged), view)
}

// ScrollDocumentTo scrolls so the document point origin, in the document
// view's own coordinates, is the visible area's top-left corner (flipped
// documents), kept within the document, and updates the scrollers. A
// document whose bounds origin is not zero (a centred drawing) scrolls
// by its own coordinates all the same.
func ScrollDocumentTo(scroll objc.ID, origin Point) {
	clip := objc.Msg(scroll, "contentView")

	if doc := objc.Msg(scroll, "documentView"); doc != objc.Nil {
		origin = objc.Send[Point](clip, "convertPoint:fromView:", origin, doc)
	}

	want := Rect{Origin: origin, Size: objc.Send[Rect](clip, "bounds").Size}
	objc.Msg(clip, "scrollToPoint:", objc.Send[Rect](clip, "constrainBoundsRect:", want).Origin)
	objc.Msg(scroll, "reflectScrolledClipView:", clip)
}
