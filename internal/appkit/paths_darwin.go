//go:build darwin

package appkit

import (
	"runtime"
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// Drawing primitives for charts (inside Draw). Each call builds one
// NSBezierPath, so the cost is one path per call whatever its size.

// StrokePolyline strokes the open path through pts. dash, when set, is
// the on/off pattern in points.
func StrokePolyline(pts []Point, width float64, color objc.ID, dash []float64) {
	if len(pts) < 2 {
		return
	}

	path := objc.New("NSBezierPath")
	defer objc.Release(path)

	// One call appends every point (NSPoint is two doubles, as Point).
	objc.Msg(path, "appendBezierPathWithPoints:count:", unsafe.Pointer(&pts[0]), int64(len(pts)))
	runtime.KeepAlive(pts)
	stroke(path, width, color, dash)
}

// StrokeLine strokes the segment from a to b (see StrokePolyline).
func StrokeLine(a, b Point, width float64, color objc.ID, dash []float64) {
	StrokePolyline([]Point{a, b}, width, color, dash)
}

func stroke(path objc.ID, width float64, color objc.ID, dash []float64) {
	objc.Msg(path, "setLineWidth:", width)
	objc.Msg(path, "setLineJoinStyle:", uint64(1)) // NSLineJoinStyleRound: no spikes at sharp turns

	if len(dash) > 0 {
		objc.Msg(path, "setLineDash:count:phase:", unsafe.Pointer(&dash[0]), int64(len(dash)), float64(0))
		runtime.KeepAlive(dash)
	}

	objc.Msg(color, "setStroke")
	objc.Msg(path, "stroke")
}

// FillRect fills r.
func FillRect(r Rect, color objc.ID) {
	objc.Msg(color, "setFill")
	objc.Msg(objc.Cls("NSBezierPath"), "fillRect:", r)
}

// StrokeRect outlines r with a line of width centred on its edge.
func StrokeRect(r Rect, width float64, color objc.ID) {
	path := objc.Msg(objc.Cls("NSBezierPath"), "bezierPathWithRect:", r)
	objc.Msg(path, "setLineWidth:", width)
	objc.Msg(color, "setStroke")
	objc.Msg(path, "stroke")
}

// FillCircle fills the circle of radius around c.
func FillCircle(c Point, radius float64, color objc.ID) {
	path := objc.Msg(objc.Cls("NSBezierPath"), "bezierPathWithOvalInRect:",
		MakeRect(c.X-radius, c.Y-radius, 2*radius, 2*radius))
	objc.Msg(color, "setFill")
	objc.Msg(path, "fill")
}

// Text alignments for DrawTextAligned.
const (
	AlignLeft = iota
	AlignRight
	AlignCenter
)

// DrawTextAligned draws single-line text in r, truncated with "…", aligned
// left, right or centred.
func DrawTextAligned(s string, r Rect, font, color objc.ID, align int) {
	style := objc.New("NSMutableParagraphStyle")
	defer objc.Release(style)

	objc.Msg(style, "setLineBreakMode:", lineBreakByTruncatingTail)

	switch align {
	case AlignRight:
		objc.Msg(style, "setAlignment:", TextAlignmentRight)
	case AlignCenter:
		objc.Msg(style, "setAlignment:", TextAlignmentCenter)
	}

	attrs := objc.Msg(objc.Cls("NSMutableDictionary"), "dictionary")
	objc.Msg(attrs, "setObject:forKey:", font, constant("NSFontAttributeName", "NSFont"))
	objc.Msg(attrs, "setObject:forKey:", color, constant("NSForegroundColorAttributeName", "NSColor"))
	objc.Msg(attrs, "setObject:forKey:", style, constant("NSParagraphStyleAttributeName", "NSParagraphStyle"))
	objc.Msg(objc.String(s), "drawInRect:withAttributes:", r, attrs)
}
