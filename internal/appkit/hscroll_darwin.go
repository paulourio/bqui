//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// HScrollFitPrio is the priority with which an HScroll row matches the
// visible width: below NSLayoutPriorityFittingSizeCompression (50), so a
// fitting width taken around the scroll view ignores the row, and above
// any wish inside the row that should give way before the row scrolls
// (such as a search field's preferred width, which must sit below it).
const HScrollFitPrio = float32(49)

// Scroller styles and elasticity (NSScrollerStyle, NSScrollElasticity).
const (
	scrollerStyleOverlay = int64(1)
	scrollElasticityNone = int64(1)
)

// overlayScrollClass is NSScrollView that keeps the overlay scroller
// style. AppKit gives a scroll view the preferred style, legacy with a
// mouse or with "Show scroll bars: Always", and a legacy scroller takes
// its height from the content, which would hide most of a one-line row.
var overlayScrollClass = objc.LazyClass("BQUIOverlayScrollView", "NSScrollView", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "setScrollerStyle:", Fn: func(self objc.ID, cmd objc.SEL, _ int64) {
			objc.SendSuperOf[objc.ID](self, objc.Cls("NSScrollView"), cmd, scrollerStyleOverlay)
		}},
	}
})

// revealInHScroll scrolls responder into view when it sits in an
// HScroll row: a control that takes focus by a click, Tab (with Full
// Keyboard Access, any button) or code shows instead of staying out of
// sight. Windows made by NewWindow call it from makeFirstResponder:.
func revealInHScroll(responder objc.ID) {
	if responder == objc.Nil || !objc.Send[bool](responder, "isKindOfClass:", objc.Cls("NSView")) {
		return
	}

	for v := objc.Msg(responder, "superview"); v != objc.Nil; v = objc.Msg(v, "superview") {
		if objc.Send[bool](v, "isKindOfClass:", overlayScrollClass()) {
			objc.Send[bool](responder, "scrollRectToVisible:", ViewBounds(responder))

			return
		}
	}
}

// HScroll puts row, laid out by Auto Layout, in an autoreleased scroll
// view that scrolls sideways only, behind an overlay scroller that shows
// only while scrolling. The row is as wide as the visible area, or as
// wide as its own constraints above HScrollFitPrio need if that is more,
// and it scrolls then. So the scroll view needs no minimum width from
// the view holding it. Its height is the row's: pin the scroll view's
// edges but not its height.
func HScroll(row objc.ID) objc.ID {
	sv := objc.Msg(objc.Msg(objc.Msg(overlayScrollClass(), "alloc"), "init"), "autorelease") // see the package doc on ownership
	UseAutoLayout(sv)
	objc.Msg(sv, "setBorderType:", uint64(0))
	objc.Msg(sv, "setDrawsBackground:", false)
	objc.Msg(sv, "setHasVerticalScroller:", false)
	objc.Msg(sv, "setHasHorizontalScroller:", true)
	objc.Msg(sv, "setAutohidesScrollers:", true)
	objc.Msg(sv, "setScrollerStyle:", scrollerStyleOverlay)
	objc.Msg(sv, "setVerticalScrollElasticity:", scrollElasticityNone)
	// A row that fits must not rubber-band sideways; one that scrolls
	// stops at its ends.
	objc.Msg(sv, "setHorizontalScrollElasticity:", scrollElasticityNone)

	// VoiceOver reads the row's controls as the scroll view's parent's
	// own, without a scroll area or a scroll bar around them.
	objc.Msg(sv, "setAccessibilityElement:", false)
	objc.Msg(objc.Msg(sv, "horizontalScroller"), "setAccessibilityElement:", false)

	clip := objc.Msg(sv, "contentView")
	objc.Msg(clip, "setDrawsBackground:", false)

	UseAutoLayout(row)
	objc.Msg(sv, "setDocumentView:", row)

	fit := EqualRatio(Anchor(row, "widthAnchor"), Anchor(clip, "widthAnchor"), 1)
	objc.Msg(fit, "setPriority:", HScrollFitPrio)
	Activate(
		Equal(Anchor(row, "leadingAnchor"), Anchor(clip, "leadingAnchor"), 0),
		Equal(Anchor(row, "topAnchor"), Anchor(clip, "topAnchor"), 0),
		GreaterOrEqual(Anchor(row, "widthAnchor"), Anchor(clip, "widthAnchor"), 0),
		fit,
		Equal(Anchor(sv, "heightAnchor"), Anchor(row, "heightAnchor"), 0),
	)

	return sv
}
