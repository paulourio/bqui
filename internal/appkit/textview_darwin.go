//go:build darwin

package appkit

import (
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// TextView is read-only, selectable monospaced text that wraps to its
// width in a vertical scroller (NSTextView on TextKit 1), or scrolls both
// ways after DisableWrapping. Copy and Select All work through the Edit
// menu while it is first responder.
type TextView struct {
	Scroll, View objc.ID

	// family is the text's font family ("": the system's monospaced font).
	family string

	// boxes and overlay draw SetBoxes' outlines (nil until first used).
	boxes   *textBoxes
	overlay objc.ID

	// pendingY and hasPendingY hold a vertical scroll position deferred while
	// ReplaceSpans ran on a hidden or narrow (<= minLayoutWidth) view; savedY
	// and hasSavedY record the last scroll origin observed while CanLayout was
	// true so collapsing a split pane to 0 width before ReplaceSpans does not
	// overwrite the pre-collapse scroll offset with the clamped inset origin.
	pendingY    float64
	hasPendingY bool
	savedY      float64
	hasSavedY   bool
}

// SetFontFamily draws the next SetSpans text in a font family at the mono
// cell size ("": the system's monospaced font). A family that is not
// monospaced keeps the system's, so lines laid out by columns stay
// aligned.
func (t *TextView) SetFontFamily(family string) { t.family = family }

// font is the text's font: the family's mono cell font, which is the
// family itself when it is monospaced (see newGridFonts).
func (t *TextView) font() objc.ID {
	if t.family == "" {
		return monoTextFont()
	}

	// A font set's mono font is one point under its size.
	return fontsAt(t.family, UISize(monoFontSize)+1).mono
}

var (
	textViewFont    objc.ID
	readOnlyText    objc.ID // the shared delegate; text views do not retain it
	textScrollViews objc.Registry[*TextView]

	textScrollClass = objc.LazyClass("BQUITextScrollView", "NSScrollView", nil, func() []objc.Method {
		return []objc.Method{{
			Sel: "viewDidUnhide",
			Fn: func(self objc.ID, cmd objc.SEL) {
				objc.SendSuperOf[objc.ID](self, objc.Cls("NSScrollView"), cmd)
				if t, ok := textScrollViews.Get(self); ok {
					t.RestorePendingScroll()
				}
			},
		}}
	})

	readOnlyTextClass = objc.LazyClass("BQUIReadOnlyTextDelegate", "NSObject", []string{"NSTextViewDelegate"}, func() []objc.Method {
		return []objc.Method{{
			Sel: "textView:menu:forEvent:atIndex:",
			Fn: func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, uint64) objc.ID {
				return readOnlyTextMenu()
			},
		}}
	})
)

// readOnlyTextDelegate returns the delegate that swaps AppKit's text
// context menu (spelling, substitutions, speech, fonts, AutoFill, Writing
// Tools...) for the two items that make sense on read-only text.
func readOnlyTextDelegate() objc.ID {
	if readOnlyText == objc.Nil {
		readOnlyText = objc.Msg(objc.Msg(readOnlyTextClass(), "alloc"), "init")
	}

	return readOnlyText
}

// readOnlyTextMenu returns an autoreleased Copy / Select All menu; both
// items go to the clicked view through the responder chain.
func readOnlyTextMenu() objc.ID {
	menu := objc.Msg(newMenu(""), "autorelease")
	addItem(menu, MenuItem{Title: "Copy", Symbol: "doc.on.doc", Action: "copy:"})
	addItem(menu, MenuItem{Title: "Select All", Symbol: "selection.pin.in.out", Action: "selectAll:"})

	return menu
}

// NewTextView returns an empty text view; add t.Scroll to a parent.
//
// The view is on TextKit 1. On TextKit 2 (NSTextView's default since
// macOS 13) setting indented JSON cost about 1.3 ms per KiB with colors
// and 0.8 ms per KiB without on an M4, so a 1 MiB row blocked the main
// thread for over a second. TextKit 1 takes about 0.06 ms per KiB with
// colors and 0.003 ms per KiB without (TestSpansCostProbe).
func NewTextView() *TextView {
	sv := objc.Msg(objc.Msg(objc.Msg(textScrollClass(), "alloc"), "initWithFrame:", MakeRect(0, 0, 100, 100)), "autorelease")
	objc.Msg(sv, "setHasVerticalScroller:", true)

	// Apple's recipe for a text view in a scroll view ("Putting an
	// NSTextView Object in an NSScrollView"), with TextKit 1 chosen at
	// init, before anything can ask for a TextKit 2 layout manager.
	size := objc.Send[Size](sv, "contentSize")
	tv := objc.Msg(objc.Msg(objc.Cls("NSTextView"), "alloc"), "initUsingTextLayoutManager:", false)
	objc.Msg(tv, "setFrame:", MakeRect(0, 0, size.Width, size.Height))
	objc.Msg(tv, "setMinSize:", Size{Width: 0, Height: size.Height})
	objc.Msg(tv, "setMaxSize:", Size{Width: noWrapSize, Height: noWrapSize})
	objc.Msg(tv, "setVerticallyResizable:", true)
	objc.Msg(tv, "setHorizontallyResizable:", false)
	objc.Msg(tv, "setAutoresizingMask:", autoresizeWidth)

	container := objc.Msg(tv, "textContainer")
	objc.Msg(container, "setContainerSize:", Size{Width: size.Width, Height: noWrapSize})
	objc.Msg(container, "setWidthTracksTextView:", true)
	objc.Msg(sv, "setDocumentView:", tv)
	objc.Release(tv) // the scroll view holds it

	// Lay out only what is drawn: with contiguous layout, scrolling to
	// the end of 1 MiB of JSON laid out all of it (645 ms on an M4).
	objc.Msg(objc.Msg(tv, "layoutManager"), "setAllowsNonContiguousLayout:", true)

	objc.Msg(tv, "setEditable:", false)
	objc.Msg(tv, "setSelectable:", true)
	objc.Msg(tv, "setRichText:", false)
	objc.Msg(tv, "setContinuousSpellCheckingEnabled:", false)
	objc.Msg(tv, "setGrammarCheckingEnabled:", false)
	objc.Msg(tv, "setDelegate:", readOnlyTextDelegate())
	objc.Msg(tv, "setDrawsBackground:", false)
	objc.Msg(tv, "setTextContainerInset:", Size{Width: 6, Height: 6})
	objc.Msg(sv, "setDrawsBackground:", false)
	objc.Msg(sv, "setAutohidesScrollers:", true)

	// sv is autoreleased so its superview owns it and releases it when the
	// window tears down, matching NewTable and NewOutline.
	out := &TextView{Scroll: sv, View: tv}
	textScrollViews.Bind(sv, out)
	OnScrollChange(sv, out.onScrollOrResize)

	return out
}

func monoTextFont() objc.ID {
	if textViewFont == objc.Nil {
		textViewFont = objc.Retain(objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", UISize(monoFontSize), 0.0))
	}

	return textViewFont
}

const (
	// replaceEnsureMaxY caps how far from the top ReplaceSpans lays out
	// contiguously to keep an exact scroll offset (about 1,100 lines, a few
	// milliseconds); deeper offsets stay on non-contiguous layout so multi-MiB
	// rows never lay out from the top.
	replaceEnsureMaxY = 16_384

	// minLayoutWidth is the smallest clip/container width at which TextKit 1
	// line layout is allowed to run (narrower containers force glyph-by-glyph
	// line-fragment subdivision on multi-KiB text).
	minLayoutWidth = 16.0
)

// CanLayout reports whether the text view is visible in a window with a
// clip view and text container wide enough to lay out safely.
func (t *TextView) CanLayout() bool {
	if t == nil || t.Scroll == objc.Nil || t.View == objc.Nil {
		return false
	}

	if objc.Send[bool](t.Scroll, "isHiddenOrHasHiddenAncestor") || objc.Msg(t.View, "window") == objc.Nil {
		return false
	}

	if ViewBounds(t.Scroll).Size.Width <= minLayoutWidth {
		return false
	}

	clip := objc.Msg(t.Scroll, "contentView")
	clipSize := objc.Send[Rect](clip, "bounds").Size
	tvWidth := ViewBounds(t.View).Size.Width
	tc := objc.Msg(t.View, "textContainer")
	tcSize := objc.Send[Size](tc, "containerSize")

	return clipSize.Width > minLayoutWidth && clipSize.Height > 0 &&
		tvWidth > minLayoutWidth && tcSize.Width > minLayoutWidth
}

func (t *TextView) onScrollOrResize() {
	if !t.CanLayout() {
		return
	}

	if t.hasPendingY {
		t.RestorePendingScroll()

		return
	}

	clip := objc.Msg(t.Scroll, "contentView")
	t.savedY, t.hasSavedY = objc.Send[Rect](clip, "bounds").Origin.Y, true
}

// SetSpans replaces the text with spans in the monospaced font (a nil
// color is the label color), scrolls to the top and clears the selection.
func (t *TextView) SetSpans(spans []Span) {
	t.pendingY, t.hasPendingY = 0, false
	t.savedY, t.hasSavedY = 0, false

	objc.WithPool(func() {
		t.replaceStorage(spans)
		if t.CanLayout() {
			objc.Msg(t.View, "scrollRangeToVisible:", objc.Range{})
		}
	})
}

// ReplaceSpans replaces the text like SetSpans but keeps the vertical
// scroll position, as far as the new text reaches (the same text laid
// out again at another width).
func (t *TextView) ReplaceSpans(spans []Span) {
	clip := objc.Msg(t.Scroll, "contentView")
	canLayout := t.CanLayout()

	y := objc.Send[Rect](clip, "bounds").Origin.Y
	if t.hasPendingY {
		y = t.pendingY
	} else if !canLayout && t.hasSavedY {
		y = t.savedY
	}

	objc.WithPool(func() { t.replaceStorage(spans) })

	if !canLayout {
		t.pendingY, t.hasPendingY = y, true

		return
	}

	t.pendingY, t.hasPendingY = 0, false
	t.restoreScrollY(y)
}

// RestorePendingScroll applies any vertical scroll position deferred while
// ReplaceSpans ran on a hidden or narrow view.
func (t *TextView) RestorePendingScroll() {
	if !t.hasPendingY || !t.CanLayout() {
		return
	}

	y := t.pendingY
	t.pendingY, t.hasPendingY = 0, false
	t.restoreScrollY(y)
}

func (t *TextView) restoreScrollY(y float64) {
	clip := objc.Msg(t.Scroll, "contentView")
	clipSize := objc.Send[Rect](clip, "bounds").Size
	tc := objc.Msg(t.View, "textContainer")

	if objc.Send[bool](tc, "widthTracksTextView") {
		inset := objc.Send[Size](t.View, "textContainerInset")
		if wantW := ViewBounds(t.View).Size.Width - 2*inset.Width; wantW > minLayoutWidth {
			if cur := objc.Send[Size](tc, "containerSize"); cur.Width != wantW {
				objc.Msg(tc, "setContainerSize:", Size{Width: wantW, Height: cur.Height})
			}
		}
	}

	if y > 0 && y <= replaceEnsureMaxY {
		// Emptying the storage clears the layout above y; without laying
		// out up to y+clipH first, non-contiguous layout shifts the scroll
		// origin when the next display resolves line heights.
		lm := objc.Msg(t.View, "layoutManager")
		objc.Msg(lm, "ensureLayoutForBoundingRect:inTextContainer:", MakeRect(0, 0, clipSize.Width, y+clipSize.Height), tc)
		_ = objc.Send[Rect](lm, "usedRectForTextContainer:", tc)
	}

	objc.Msg(t.View, "sizeToFit")
	objc.Msg(t.View, "layoutSubtreeIfNeeded")
	maxY := max(0, ViewBounds(t.View).Size.Height-clipSize.Height)
	ScrollDocumentTo(t.Scroll, Point{Y: min(y, maxY)})
	t.savedY, t.hasSavedY = objc.Send[Rect](clip, "bounds").Origin.Y, true
}

// replaceStorage sets spans into the text storage and clears the
// selection. Emptying the storage first avoids NSMutableAttributedString's
// quadratic replace when both the old and new text hold many color runs
// (4.4 s at 100,000 colored values on an M4; under 1 ms to empty, then
// about 35 ms to set).
func (t *TextView) replaceStorage(spans []Span) {
	storage := objc.Msg(t.View, "textStorage")
	if n := objc.Send[uint64](storage, "length"); n > 0 {
		objc.Msg(storage, "deleteCharactersInRange:", objc.Range{Length: n})
	}

	objc.Msg(storage, "setAttributedString:", attributed(spans, t.font()))
	objc.Msg(t.View, "setSelectedRange:", objc.Range{})
}

// VisibleColumns is how many characters of the text's font fit across
// the visible width, the insets and line padding taken out (≤ 0 while
// the view has no width).
func (t *TextView) VisibleColumns() float64 {
	w := objc.Send[Size](t.Scroll, "contentSize").Width
	w -= 2 * objc.Send[Size](t.View, "textContainerInset").Width
	w -= 2 * objc.Send[float64](objc.Msg(t.View, "textContainer"), "lineFragmentPadding")

	if w <= 0 {
		return 0
	}

	const probe = 64

	return w * probe / measureStringWithFont(strings.Repeat("0", probe), t.font()).Width
}

// noWrapSize is the text container's size when lines do not wrap: far
// past any line (a 1,000-column JSON line is under 10,000 points).
// Apple's no-wrap example uses FLT_MAX.
const noWrapSize = 1e7

// DisableWrapping keeps each line on one line, scrolling sideways past
// the view's edge, for text laid out to its own width (JSON). Call it
// once, before setting text.
func (t *TextView) DisableWrapping() {
	container := objc.Msg(t.View, "textContainer")
	objc.Msg(container, "setWidthTracksTextView:", false)
	objc.Msg(container, "setContainerSize:", Size{Width: noWrapSize, Height: noWrapSize})
	objc.Msg(t.View, "setHorizontallyResizable:", true)
	objc.Msg(t.View, "setMaxSize:", Size{Width: noWrapSize, Height: noWrapSize})
	objc.Msg(t.Scroll, "setHasHorizontalScroller:", true)
}

// Wraps reports whether lines wrap at the view's width (tests).
func (t *TextView) Wraps() bool {
	return objc.Send[bool](objc.Msg(t.View, "textContainer"), "widthTracksTextView")
}

// String returns the shown text.
func (t *TextView) String() string {
	var s string

	objc.WithPool(func() { s = objc.GoString(objc.Msg(t.View, "string")) })

	return s
}

// ColorAt returns the foreground color at UTF-16 index i, or nil past the
// end.
func (t *TextView) ColorAt(i int) objc.ID {
	storage := objc.Msg(t.View, "textStorage")
	if i < 0 || uint64(i) >= objc.Send[uint64](storage, "length") {
		return objc.Nil
	}

	_, colorKey := attributeKeys()

	return objc.Msg(storage, "attribute:atIndex:effectiveRange:", colorKey, uint64(i), objc.Nil)
}
