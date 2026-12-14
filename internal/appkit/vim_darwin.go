//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

// TargetRect locates a hintable target in flipped window content-view
// coordinates (origin top-left). Row, Col and Item carry optional table or
// outline metadata for the target.
type TargetRect struct {
	Rect Rect
	Row  int
	Col  string
	Item uint64
}

const (
	hintBadgeFontSize   = 11.0
	hintBadgeFontWeight = 0.4 // NSFontWeightBold
	hintBadgePadX       = 4.0
	hintBadgePadY       = 1.5
	hintBadgeRadius     = 3.5
	hintBadgeBorder     = 1.0
	hintBadgeMargin     = 1.0
)

// HintBadgeColors specifies the NSColor values used to paint a hint badge.
// Nil color fields fall back to system colors, except Border which omits the
// border stroke when nil.
type HintBadgeColors struct {
	BG, Border, FG, FGDim objc.ID
}

var (
	hintOverlays     objc.Registry[func(Rect)]
	hintOverlayClass = objc.LazyClass("BQUIHintOverlayView", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) {
				if draw, ok := hintOverlays.Get(self); ok && draw != nil {
					draw(objc.Send[Rect](self, "bounds"))
				}
			}},
			{Sel: "isFlipped", Fn: func(objc.ID, objc.SEL) bool { return true }},
			{Sel: "hitTest:", Fn: func(objc.ID, objc.SEL) objc.ID { return objc.Nil }},
		}
	})
)

// NewHintOverlay creates a flipped, autoreleased click-through NSView
// (BQUIHintOverlayView) whose drawRect: invokes draw with the view's bounds.
func NewHintOverlay(draw func(bounds Rect)) objc.ID {
	v := objc.Msg(objc.Msg(hintOverlayClass(), "alloc"), "initWithFrame:", MakeRect(0, 0, 0, 0))
	UseAutoLayout(v)

	if draw != nil {
		hintOverlays.Bind(v, draw)
	}

	return objc.Msg(v, "autorelease")
}

// clippedVisibleRect returns view's visibleRect intersected with its bounds.
// On macOS 14+, NSView.clipsToBounds defaults to false, so visibleRect can
// extend outside view.bounds to the enclosing clip or content view.
func clippedVisibleRect(view objc.ID) (Rect, bool) {
	if view == objc.Nil {
		return Rect{}, false
	}

	return intersectRect(objc.Send[Rect](view, "visibleRect"), ViewBounds(view))
}

// ViewRectInContent converts view's visible bounds into flipped
// window.contentView coordinates. It returns false when window or view is nil,
// view is hidden or detached from window, or its visible area is zero or
// outside contentView bounds.
func ViewRectInContent(window, view objc.ID) (Rect, bool) {
	vis, ok := clippedVisibleRect(view)
	if !ok {
		return Rect{}, false
	}

	return rectInContent(window, view, vis)
}

// ViewSubrectInContent clips local (in view's coordinates) against view's
// visible bounds and converts the visible intersection into flipped
// window.contentView coordinates clipped to contentView's bounds.
func ViewSubrectInContent(window, view objc.ID, local Rect) (Rect, bool) {
	if window == objc.Nil || view == objc.Nil || local.Size.Width <= 0 || local.Size.Height <= 0 {
		return Rect{}, false
	}

	vis, ok := clippedVisibleRect(view)
	if !ok {
		return Rect{}, false
	}

	clipped, ok := intersectRect(local, vis)
	if !ok {
		return Rect{}, false
	}

	return rectInContent(window, view, clipped)
}

// rectInContent converts local (in view's coordinates) into flipped
// window.contentView coordinates clipped to contentView's bounds.
func rectInContent(window, view objc.ID, local Rect) (Rect, bool) {
	if window == objc.Nil || view == objc.Nil || local.Size.Width <= 0 || local.Size.Height <= 0 {
		return Rect{}, false
	}

	if !IsVisible(view) || objc.Msg(view, "window") != window {
		return Rect{}, false
	}

	cv := objc.Msg(window, "contentView")
	if cv == objc.Nil {
		return Rect{}, false
	}

	cvBounds := ViewBounds(cv)
	if cvBounds.Size.Width <= 0 || cvBounds.Size.Height <= 0 {
		return Rect{}, false
	}

	inCV := objc.Send[Rect](view, "convertRect:toView:", local, cv)
	if inCV.Size.Width <= 0 || inCV.Size.Height <= 0 {
		return Rect{}, false
	}

	x := inCV.Origin.X - cvBounds.Origin.X
	y := inCV.Origin.Y - cvBounds.Origin.Y
	if !objc.Send[bool](cv, "isFlipped") {
		y = (cvBounds.Origin.Y + cvBounds.Size.Height) - (inCV.Origin.Y + inCV.Size.Height)
	}

	out := MakeRect(x, y, inCV.Size.Width, inCV.Size.Height)

	return intersectRect(out, MakeRect(0, 0, cvBounds.Size.Width, cvBounds.Size.Height))
}

// DrawHintBadge draws a rounded hint badge at rect's top-left, clamped inside
// bounds (when non-empty), using a bold monospaced NSAttributedString with the
// first typedLen runes rendered in colors.FGDim and the remaining characters
// in colors.FG.
func DrawHintBadge(rect, bounds Rect, fullLabel string, typedLen int, colors HintBadgeColors) {
	if fullLabel == "" {
		return
	}

	objc.WithPool(func() {
		fg := colors.FG
		if fg == objc.Nil {
			fg = SystemColor("labelColor")
		}

		fgDim := colors.FGDim
		if fgDim == objc.Nil {
			fgDim = SystemColor("secondaryLabelColor")
		}

		bg := colors.BG
		if bg == objc.Nil {
			bg = SystemColor("controlBackgroundColor")
		}

		font := UIFont(hintBadgeFontSize, hintBadgeFontWeight, true)
		fontKey, colorKey := attributeKeys()
		attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObjects:forKeys:",
			objc.Array(font, fg), objc.Array(fontKey, colorKey))

		s := nsString(fullLabel)
		attr := objc.Msg(objc.Msg(objc.Cls("NSMutableAttributedString"), "alloc"),
			"initWithString:attributes:", s, attrs)
		defer objc.Release(attr)

		if typedLen > 0 {
			prefixUnits := min(runePrefixUTF16(fullLabel, typedLen), objc.Send[uint64](s, "length"))
			if prefixUnits > 0 {
				objc.Msg(attr, "addAttribute:value:range:", colorKey, fgDim,
					nsRange{Location: 0, Length: prefixUnits})
			}
		}

		textSz := objc.Send[Size](attr, "size")
		badgeW := math.Ceil(textSz.Width) + 2*hintBadgePadX
		badgeH := math.Ceil(textSz.Height) + 2*hintBadgePadY
		x, y := clampBadgeOrigin(rect.Origin, badgeW, badgeH, bounds)

		FillRoundedRect(MakeRect(x, y, badgeW, badgeH), hintBadgeRadius, bg)

		if colors.Border != objc.Nil {
			inset := hintBadgeBorder / 2
			StrokeRoundedRect(
				MakeRect(x+inset, y+inset, max(badgeW-hintBadgeBorder, 0), max(badgeH-hintBadgeBorder, 0)),
				hintBadgeRadius, hintBadgeBorder, colors.Border,
			)
		}

		textX := x + (badgeW-textSz.Width)/2
		textY := y + (badgeH-textSz.Height)/2
		objc.Msg(attr, "drawInRect:", MakeRect(textX, textY, math.Ceil(textSz.Width)+1, math.Ceil(textSz.Height)+1))
	})
}

func intersectRect(a, b Rect) (Rect, bool) {
	x0 := max(a.Origin.X, b.Origin.X)
	y0 := max(a.Origin.Y, b.Origin.Y)
	x1 := min(a.Origin.X+a.Size.Width, b.Origin.X+b.Size.Width)
	y1 := min(a.Origin.Y+a.Size.Height, b.Origin.Y+b.Size.Height)
	if x1 <= x0 || y1 <= y0 {
		return Rect{}, false
	}

	return MakeRect(x0, y0, x1-x0, y1-y0), true
}

func clampBadgeOrigin(origin Point, w, h float64, bounds Rect) (x, y float64) {
	x, y = origin.X, origin.Y
	if bounds.Size.Width > 0 && bounds.Size.Height > 0 {
		minX := bounds.Origin.X + hintBadgeMargin
		minY := bounds.Origin.Y + hintBadgeMargin
		maxX := max(minX, bounds.Origin.X+bounds.Size.Width-w-hintBadgeMargin)
		maxY := max(minY, bounds.Origin.Y+bounds.Size.Height-h-hintBadgeMargin)
		x = min(max(x, minX), maxX)
		y = min(max(y, minY), maxY)
	} else {
		x = max(x, 0)
		y = max(y, 0)
	}

	return math.Floor(x), math.Floor(y)
}

func runePrefixUTF16(s string, runes int) uint64 {
	if runes <= 0 || s == "" {
		return 0
	}

	var (
		count int
		units uint64
	)

	for _, r := range s {
		if count >= runes {
			break
		}

		units++
		if r >= 0x10000 {
			units++
		}

		count++
	}

	return units
}

func clampDelta(halfPages, step, total int) int {
	if halfPages == 0 || step <= 0 || total <= 0 {
		return 0
	}

	maxPages := total/step + 1
	if halfPages >= maxPages {
		return total
	}

	if halfPages <= -maxPages {
		return -total
	}

	return halfPages * step
}

func visibleTableRows(view objc.ID) int {
	const fallbackRows = 10

	vis := objc.Send[Rect](view, "visibleRect")
	if vis.Size.Height > 0 {
		rng := objc.Send[nsRange](view, "rowsInRect:", vis)
		if rng.Length > 0 {
			return int(rng.Length) //nolint:gosec // visible row count fits in int
		}

		if rh := objc.Send[float64](view, "rowHeight"); rh > 0 {
			return max(int(vis.Size.Height/rh), 1)
		}
	}

	return fallbackRows
}
