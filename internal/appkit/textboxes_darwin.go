//go:build darwin

package appkit

import (
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// Range16 is a run of text in UTF-16 code units, as NSString counts.
type Range16 struct{ Start, End int }

// textBoxes is the state of a text view's box overlay.
type textBoxes struct {
	tv     *TextView
	ranges []Range16
	stroke objc.ID
}

// Box outline geometry, in points.
const (
	boxOutset = 1.5 // around the glyphs
	boxRadius = 3.0
	boxLine   = 1.0
)

var (
	boxOverlays     objc.Registry[*textBoxes]
	boxRectQueries  int // line-fragment queries, for tests
	boxOverlayClass = objc.LazyClass("BQUITextBoxesView", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) {
				if b, ok := boxOverlays.Get(self); ok {
					b.draw(self)
				}
			}},
			{Sel: "isFlipped", Fn: func(objc.ID, objc.SEL) bool { return true }},
			// Clicks, drags and the cursor go to the text underneath, so
			// selection and Copy work through the overlay.
			{Sel: "hitTest:", Fn: func(objc.ID, objc.SEL) objc.ID { return objc.Nil }},
		}
	})
)

// SetBoxes outlines ranges of the text with stroke, one rounded rectangle
// per line a range crosses, as the BigQuery console boxes the SQL a stage
// computes. The ranges must be sorted. Only boxes in the visible part are
// laid out and drawn, so the cost follows what is on screen, not the
// text's length. nil ranges remove the boxes.
func (t *TextView) SetBoxes(ranges []Range16, stroke objc.ID) {
	if t.boxes == nil {
		if len(ranges) == 0 {
			return
		}

		t.boxes = &textBoxes{tv: t}
		t.overlay = objc.Msg(objc.Msg(boxOverlayClass(), "alloc"), "initWithFrame:", ViewBounds(t.View))
		objc.Msg(t.overlay, "setAutoresizingMask:", autoresizeWidth|autoresizeHeight)
		boxOverlays.Bind(t.overlay, t.boxes)
		objc.Msg(t.View, "addSubview:", t.overlay)
		objc.Release(t.overlay) // the text view holds it
	}

	t.boxes.ranges = ranges
	t.boxes.stroke = stroke
	SetNeedsDisplay(t.overlay)
}

// Boxes are the ranges SetBoxes outlines.
func (t *TextView) Boxes() []Range16 {
	if t.boxes == nil {
		return nil
	}

	return t.boxes.ranges
}

// BoxRects are the rectangles drawn for the boxes in view, in the text
// view's coordinates (tests and smoke checks).
func (t *TextView) BoxRects() []Rect {
	if t.boxes == nil {
		return nil
	}

	return t.boxes.rects(t.overlay)
}

// visibleChars is the run of characters laid out in the visible rect,
// as [start, end).
func (b *textBoxes) visibleChars(overlay objc.ID) (start, end int) {
	if !b.tv.CanLayout() {
		return 0, 0
	}

	tv := b.tv.View
	lm := objc.Msg(tv, "layoutManager")
	tc := objc.Msg(tv, "textContainer")
	origin := objc.Send[Point](tv, "textContainerOrigin")

	vis := objc.Send[Rect](overlay, "visibleRect")
	vis.Origin.X -= origin.X
	vis.Origin.Y -= origin.Y

	glyphs := objc.Send[objc.Range](lm, "glyphRangeForBoundingRect:inTextContainer:", vis, tc)

	chars := objc.Send[objc.Range](lm, "characterRangeForGlyphRange:actualGlyphRange:", glyphs, unsafe.Pointer(nil))

	return int(chars.Location), int(chars.Location + chars.Length) //nolint:gosec // a string's length fits an int
}

// rects lays out the visible boxes: one rectangle per line fragment.
func (b *textBoxes) rects(overlay objc.ID) []Rect {
	if len(b.ranges) == 0 || !b.tv.CanLayout() {
		return nil
	}

	tv := b.tv.View
	lm := objc.Msg(tv, "layoutManager")
	tc := objc.Msg(tv, "textContainer")
	origin := objc.Send[Point](tv, "textContainerOrigin")
	visStart, visEnd := b.visibleChars(overlay)

	var out []Rect

	for _, r := range b.ranges {
		if r.End <= visStart || r.Start >= visEnd || r.End <= r.Start {
			continue
		}

		// A box that reaches past the visible lines (a JOIN over a long
		// subquery) is laid out only where it is visible.
		start, end := max(r.Start, visStart), min(r.End, visEnd)
		chars := objc.Range{Location: uint64(start), Length: uint64(end - start)} //nolint:gosec // sorted, non-negative ranges
		glyphs := objc.Send[objc.Range](lm, "glyphRangeForCharacterRange:actualCharacterRange:", chars, unsafe.Pointer(nil))
		out = append(out, lineRects(lm, tc, glyphs, origin)...)
	}

	return out
}

// lineRects splits a glyph range at line fragments and bounds each part.
func lineRects(lm, tc objc.ID, glyphs objc.Range, origin Point) []Rect {
	var out []Rect

	end := glyphs.Location + glyphs.Length

	for g := glyphs.Location; g < end; {
		var line objc.Range

		boxRectQueries++
		_ = objc.Send[Rect](lm, "lineFragmentRectForGlyphAtIndex:effectiveRange:", g, unsafe.Pointer(&line))

		lineEnd := line.Location + line.Length
		if lineEnd <= g {
			break // no layout for g: stop rather than loop
		}

		part := objc.Range{Location: g, Length: min(end, lineEnd) - g}
		r := objc.Send[Rect](lm, "boundingRectForGlyphRange:inTextContainer:", part, tc)
		r.Origin.X += origin.X - boxOutset
		r.Origin.Y += origin.Y - boxOutset
		r.Size.Width += 2 * boxOutset
		r.Size.Height += 2 * boxOutset
		out = append(out, r)

		g = lineEnd
	}

	return out
}

func (b *textBoxes) draw(overlay objc.ID) {
	if b.stroke == objc.Nil {
		return
	}

	for _, r := range b.rects(overlay) {
		StrokeRoundedRect(r, boxRadius, boxLine, b.stroke)
	}
}

// BoxInView reports whether any box lies in the visible part of the text.
func (t *TextView) BoxInView() bool {
	if t.boxes == nil || !t.CanLayout() {
		return false
	}

	start, end := t.boxes.visibleChars(t.overlay)

	for _, r := range t.boxes.ranges {
		if r.End > start && r.Start < end {
			return true
		}
	}

	return false
}

// ScrollToRange scrolls the text so that a range is visible.
func (t *TextView) ScrollToRange(r Range16) {
	if !t.CanLayout() || r.Start < 0 || r.End < 0 || r.End < r.Start {
		return
	}

	n := objc.Send[uint64](objc.Msg(t.View, "textStorage"), "length")
	start := min(uint64(r.Start), n)
	end := min(uint64(r.End), n)

	t.pendingY, t.hasPendingY = 0, false
	objc.Msg(t.View, "scrollRangeToVisible:", objc.Range{Location: start, Length: end - start})
}
