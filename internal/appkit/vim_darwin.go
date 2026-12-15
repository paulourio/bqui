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

// NewHintOverlayWindow creates a transparent, non-activating, click-through
// borderless child NSWindow hosting a BQUIHintOverlayView so hint badges draw
// above NSTitlebarContainerView and toolbar controls (including collapsed
// sidebar/inspector toggles) as well as window content. The returned window is
// retained (+1); release it via DestroyHintOverlayWindow.
func NewHintOverlayWindow(parent objc.ID, draw func(bounds Rect)) (win, view objc.ID) {
	frame := MakeRect(0, 0, 0, 0)
	if parent != objc.Nil {
		frame = objc.Send[Rect](parent, "frame")
	}

	win = objc.Msg(objc.Msg(objc.Cls("NSWindow"), "alloc"),
		"initWithContentRect:styleMask:backing:defer:", frame, uint64(0), backingStoreBuffered, false)
	objc.Msg(win, "setOpaque:", false)
	objc.Msg(win, "setBackgroundColor:", objc.Msg(objc.Cls("NSColor"), "clearColor"))
	objc.Msg(win, "setHasShadow:", false)
	objc.Msg(win, "setIgnoresMouseEvents:", true)
	objc.Msg(win, "setReleasedWhenClosed:", false)
	objc.Msg(win, "setRestorable:", false)
	objc.Msg(win, "setExcludedFromWindowsMenu:", true)
	objc.Msg(win, "setAnimationBehavior:", int64(2)) // NSWindowAnimationBehaviorNone

	view = NewHintOverlay(draw)
	objc.Msg(view, "setTranslatesAutoresizingMaskIntoConstraints:", true)
	objc.Msg(view, "setFrame:", MakeRect(0, 0, frame.Size.Width, frame.Size.Height))
	objc.Msg(win, "setContentView:", view)

	return win, view
}

// ShowHintOverlayWindow aligns overlayWin with parent's frame, attaches it
// above parent as a child window, and marks overlayView for display.
func ShowHintOverlayWindow(parent, overlayWin, overlayView objc.ID) {
	if parent == objc.Nil || overlayWin == objc.Nil {
		return
	}

	frame := objc.Send[Rect](parent, "frame")
	objc.Msg(overlayWin, "setFrame:display:", frame, false)

	if overlayView != objc.Nil {
		objc.Msg(overlayView, "setFrame:", MakeRect(0, 0, frame.Size.Width, frame.Size.Height))
		SetHidden(overlayView, false)
		SetNeedsDisplay(overlayView)
	}

	if objc.Msg(overlayWin, "parentWindow") != parent {
		objc.Msg(parent, "addChildWindow:ordered:", overlayWin, int64(1)) // NSWindowAbove
	}
}

// HideHintOverlayWindow detaches and orders out overlayWin.
func HideHintOverlayWindow(parent, overlayWin, overlayView objc.ID) {
	if overlayView != objc.Nil {
		SetHidden(overlayView, true)
	}

	if overlayWin == objc.Nil {
		return
	}

	if parent != objc.Nil && objc.Msg(overlayWin, "parentWindow") == parent {
		objc.Msg(parent, "removeChildWindow:", overlayWin)
	}

	objc.Msg(overlayWin, "orderOut:", objc.Nil)
}

// DestroyHintOverlayWindow hides, detaches, closes, and releases overlayWin
// and removes overlayView from the overlay callback registry.
func DestroyHintOverlayWindow(parent, overlayWin, overlayView objc.ID) {
	HideHintOverlayWindow(parent, overlayWin, overlayView)

	if overlayView != objc.Nil {
		hintOverlays.Delete(overlayView)
	}

	if overlayWin != objc.Nil {
		objc.Msg(overlayWin, "setContentView:", objc.Nil)
		objc.Msg(overlayWin, "close")
		objc.Release(overlayWin)
	}
}

// ContentOriginInWindow returns the top-left origin of window.contentView in
// flipped window coordinates (0, 0 for full-size content view windows).
func ContentOriginInWindow(window objc.ID) Point {
	if window == objc.Nil {
		return Point{}
	}

	cv := objc.Msg(window, "contentView")
	if cv == objc.Nil {
		return Point{}
	}

	winFrame := objc.Send[Rect](window, "frame")
	cvInWin := objc.Send[Rect](cv, "convertRect:toView:", ViewBounds(cv), objc.Nil)

	return Point{
		X: cvInWin.Origin.X,
		Y: winFrame.Size.Height - (cvInWin.Origin.Y + cvInWin.Size.Height),
	}
}

// ViewRectInWindow converts view's visible bounds into flipped window
// coordinates (origin top-left of window frame), clipped to the window's
// frame. Use for views that live outside contentView, such as NSToolbar items
// in NSTitlebarContainerView.
func ViewRectInWindow(window, view objc.ID) (Rect, bool) {
	if window == objc.Nil || view == objc.Nil {
		return Rect{}, false
	}

	if !IsVisible(view) || objc.Msg(view, "window") != window {
		return Rect{}, false
	}

	vis, ok := clippedVisibleRect(view)
	if !ok {
		return Rect{}, false
	}

	winFrame := objc.Send[Rect](window, "frame")
	if winFrame.Size.Width <= 0 || winFrame.Size.Height <= 0 {
		return Rect{}, false
	}

	inWin := objc.Send[Rect](view, "convertRect:toView:", vis, objc.Nil)
	if inWin.Size.Width <= 0 || inWin.Size.Height <= 0 {
		return Rect{}, false
	}

	y := winFrame.Size.Height - (inWin.Origin.Y + inWin.Size.Height)
	out := MakeRect(inWin.Origin.X, y, inWin.Size.Width, inWin.Size.Height)

	return intersectRect(out, MakeRect(0, 0, winFrame.Size.Width, winFrame.Size.Height))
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

// WhichKeyRow is one keybinding entry rendered inside a which-key overlay card.
type WhichKeyRow struct {
	Key     string
	Label   string
	IsGroup bool
}

const (
	maxWhichKeyDrawnRows = 64
	whichKeySideMargin   = 14.0
	whichKeyBottomMargin = 32.0
	whichKeyPadX         = 14.0
	whichKeyPadY         = 10.0
	whichKeyHeaderH      = 24.0
	whichKeyRowH         = 20.0
	whichKeyColGap       = 16.0
	whichKeyMinColW      = 230.0
	whichKeyKeyW         = 72.0
	whichKeyArrowW       = 16.0
	whichKeyRadius       = 8.0
)

// DrawWhichKeyCard renders a bottom-anchored, multi-column which-key card
// inside flipped overlay bounds.
func DrawWhichKeyCard(bounds Rect, title, footer string, rows []WhichKeyRow) {
	if len(rows) == 0 || bounds.Size.Width < 160 || bounds.Size.Height < 90 {
		return
	}

	if len(rows) > maxWhichKeyDrawnRows {
		rows = rows[:maxWhichKeyDrawnRows]
	}

	cardW := max(160.0, bounds.Size.Width-2*whichKeySideMargin)
	availW := max(120.0, cardW-2*whichKeyPadX)
	cols := min(max(int((availW+whichKeyColGap)/(whichKeyMinColW+whichKeyColGap)), 1), 4)
	if len(rows) < cols {
		cols = max(len(rows), 1)
	}

	maxAvailH := max(60.0, bounds.Size.Height-whichKeyBottomMargin-whichKeySideMargin)
	maxRowLines := max(int((maxAvailH-2*whichKeyPadY-whichKeyHeaderH)/whichKeyRowH), 1)
	rowsPerCol := min((len(rows)+cols-1)/cols, maxRowLines)
	visibleCount := min(len(rows), rowsPerCol*cols)
	rows = rows[:visibleCount]

	cardH := 2*whichKeyPadY + whichKeyHeaderH + float64(rowsPerCol)*whichKeyRowH
	cardX := bounds.Origin.X + (bounds.Size.Width-cardW)/2
	cardY := max(bounds.Origin.Y+whichKeySideMargin, bounds.Origin.Y+bounds.Size.Height-whichKeyBottomMargin-cardH)
	card := MakeRect(math.Floor(cardX), math.Floor(cardY), math.Floor(cardW), math.Ceil(cardH))

	objc.WithPool(func() {
		bg := objc.Msg(SystemColor("windowBackgroundColor"), "colorWithAlphaComponent:", 0.97)
		border := SystemColor("separatorColor")
		FillRoundedRect(card, whichKeyRadius, bg)
		StrokeRoundedRect(MakeRect(card.Origin.X+0.5, card.Origin.Y+0.5, card.Size.Width-1, card.Size.Height-1),
			whichKeyRadius, 1.0, border)

		drawWhichKeyHeader(card, title, footer, border)

		colW := (availW - float64(cols-1)*whichKeyColGap) / float64(cols)
		bodyTop := card.Origin.Y + whichKeyPadY + whichKeyHeaderH + 4
		for i, r := range rows {
			c := i / rowsPerCol
			line := i % rowsPerCol
			x := card.Origin.X + whichKeyPadX + float64(c)*(colW+whichKeyColGap)
			y := bodyTop + float64(line)*whichKeyRowH
			drawWhichKeyCell(MakeRect(x, y, colW, whichKeyRowH), r)
		}
	})
}

func drawWhichKeyHeader(card Rect, title, footer string, sepColor objc.ID) {
	x := card.Origin.X + whichKeyPadX
	y := card.Origin.Y + whichKeyPadY
	w := card.Size.Width - 2*whichKeyPadX

	drawClippedString(title, MakeRect(x, y, w*0.68, 18), UIFont(12, 0.3, false), SystemColor("labelColor"), false)
	if footer != "" {
		drawClippedString(footer, MakeRect(x+w*0.68, y+1, w*0.32, 16), UIFont(11, 0, false), SystemColor("tertiaryLabelColor"), true)
	}

	sepY := y + whichKeyHeaderH - 3
	FillRoundedRect(MakeRect(x, sepY, w, 1), 0, sepColor)
}

func drawWhichKeyCell(rect Rect, row WhichKeyRow) {
	keyW := min(whichKeyKeyW, rect.Size.Width*0.36)
	drawClippedString(row.Key, MakeRect(rect.Origin.X, rect.Origin.Y+1, keyW, rect.Size.Height-2),
		UIFont(11.5, 0.35, true), SystemColor("controlAccentColor"), true)

	arrowX := rect.Origin.X + keyW + 5
	drawClippedString("➜", MakeRect(arrowX, rect.Origin.Y+1, whichKeyArrowW, rect.Size.Height-2),
		UIFont(11, 0, false), SystemColor("tertiaryLabelColor"), false)

	lblX := arrowX + whichKeyArrowW
	lblW := max(0, rect.Origin.X+rect.Size.Width-lblX)
	lblColor := SystemColor("labelColor")
	weight := 0.0
	if row.IsGroup {
		lblColor = SystemColor("systemBlueColor")
		weight = 0.25
	}
	drawClippedString(row.Label, MakeRect(lblX, rect.Origin.Y+1, lblW, rect.Size.Height-2),
		UIFont(11.5, weight, false), lblColor, false)
}

func drawClippedString(text string, rect Rect, font, color objc.ID, alignRight bool) {
	if text == "" || rect.Size.Width <= 2 || rect.Size.Height <= 2 {
		return
	}

	fontKey, colorKey := attributeKeys()
	style := objc.Msg(objc.New("NSMutableParagraphStyle"), "autorelease")
	objc.Msg(style, "setLineBreakMode:", uint64(4)) // NSLineBreakByTruncatingTail
	if alignRight {
		objc.Msg(style, "setAlignment:", uint64(2)) // NSTextAlignmentRight
	}

	attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObjects:forKeys:",
		objc.Array(font, color, style),
		objc.Array(fontKey, colorKey, objc.StaticString("NSParagraphStyle")))
	objc.Msg(nsString(text), "drawInRect:withAttributes:", rect, attrs)
}
