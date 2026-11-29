//go:build darwin

package appkit

import (
	"github.com/paulourio/bqui/internal/objc"
)

// CanvasHandler draws a Canvas and receives its clicks. Coordinates are
// flipped (origin top-left).
type CanvasHandler interface {
	Draw(bounds Rect)
	MouseDown(p Point)
}

var (
	canvases    objc.Registry[CanvasHandler]
	canvasClass = objc.LazyClass("BQUICanvasView", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			// drawRect: receives the dirty rect; drawing the bounds is simpler
			// and cheap for plan graphs (the rect argument is ignored).
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) {
				if h, ok := canvases.Get(self); ok {
					h.Draw(objc.Send[Rect](self, "bounds"))
				}
			}},
			{Sel: "isFlipped", Fn: func(objc.ID, objc.SEL) bool { return true }},
			{Sel: "acceptsFirstMouse:", Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
			{Sel: "mouseDown:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				h, ok := canvases.Get(self)
				if !ok {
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
		}
	})
)

// CanvasDragHandler is a CanvasHandler that also follows mouse drags.
type CanvasDragHandler interface {
	MouseDragged(p Point)
}

// eventPoint is a mouse event's location in view's coordinates.
func eventPoint(view, event objc.ID) Point {
	win := objc.Send[Point](event, "locationInWindow")

	return objc.Send[Point](view, "convertPoint:fromView:", win, objc.Nil)
}

// NewCanvas creates a flipped, autoreleased view drawn by h (see NewView).
func NewCanvas(h CanvasHandler) objc.ID {
	v := objc.Msg(objc.Msg(canvasClass(), "alloc"), "initWithFrame:", MakeRect(0, 0, 100, 100))
	canvases.Bind(v, h)

	return objc.Msg(v, "autorelease")
}

// SetNeedsDisplay schedules a redraw.
func SetNeedsDisplay(v objc.ID) { objc.Msg(v, "setNeedsDisplay:", true) }

// SetFrameSize resizes a view.
func SetFrameSize(v objc.ID, w, h float64) { objc.Msg(v, "setFrameSize:", Size{Width: w, Height: h}) }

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
func DrawText(s string, r Rect, font, color objc.ID) {
	style := objc.New("NSMutableParagraphStyle")
	defer objc.Release(style)

	objc.Msg(style, "setLineBreakMode:", lineBreakByTruncatingTail)

	attrs := objc.Msg(objc.Cls("NSMutableDictionary"), "dictionary")
	objc.Msg(attrs, "setObject:forKey:", font, constant("NSFontAttributeName", "NSFont"))
	objc.Msg(attrs, "setObject:forKey:", color, constant("NSForegroundColorAttributeName", "NSColor"))
	objc.Msg(attrs, "setObject:forKey:", style, constant("NSParagraphStyleAttributeName", "NSParagraphStyle"))
	objc.Msg(objc.String(s), "drawInRect:withAttributes:", r, attrs)
}

// MagnifyingScroll wraps a document view in an autoreleased scroll view
// with pinch and ⌘-scroll zoom (see NewView).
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

// ScrollDocumentTo scrolls so the document point origin is the visible
// area's top-left corner (flipped documents), and updates the scrollers.
func ScrollDocumentTo(scroll objc.ID, origin Point) {
	clip := objc.Msg(scroll, "contentView")
	objc.Msg(clip, "scrollToPoint:", origin)
	objc.Msg(scroll, "reflectScrolledClipView:", clip)
}
