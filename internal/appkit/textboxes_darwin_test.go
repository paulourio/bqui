//go:build darwin

package appkit

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// boxWindow shows a text view of w×h points holding text, for box tests.
func boxWindow(t *testing.T, text string, w, h float64) *TextView {
	t.Helper()

	var (
		tv  *TextView
		win objc.ID
	)

	onMain(t, func() {
		win = NewWindow("Boxes", MakeRect(100, 100, w, h))
		tv = NewTextView()
		objc.Msg(win, "setContentView:", tv.Scroll)
		tv.SetSpans([]Span{{Text: text}})
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
	})

	t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

	return tv
}

// TestBoxesWrap: a range that wraps gets one rectangle per line, and the
// overlay lets clicks through to the text.
func TestBoxesWrap(t *testing.T) {
	text := "SELECT " + strings.Repeat("x", 120) + " FROM t"
	tv := boxWindow(t, text, 240, 300)

	onMain(t, func() {
		tv.SetBoxes([]Range16{{Start: 7, End: 127}, {Start: 0, End: 6}}, SystemColor("systemOrangeColor"))

		rects := tv.BoxRects()
		if len(rects) < 3 {
			t.Errorf("a wrapped range and a short one gave %d rects, want at least 3", len(rects))
		}

		if objc.Msg(tv.overlay, "hitTest:", Point{X: 10, Y: 10}) != objc.Nil {
			t.Error("the overlay takes clicks")
		}
	})
}

// TestBoxesUTF16: box ranges count UTF-16 units, so a box after 😀 (two
// units) covers its word. The control, a range counted in bytes, misses
// it.
func TestBoxesUTF16(t *testing.T) {
	text := "-- 😀 é\nSELECT word FROM t"
	tv := boxWindow(t, text, 400, 200)

	word := strings.Index(text, "word")
	units := len([]rune(text[:word])) + 1 // 😀 is two UTF-16 units

	onMain(t, func() {
		lm := objc.Msg(tv.View, "layoutManager")
		tc := objc.Msg(tv.View, "textContainer")
		origin := objc.Send[Point](tv.View, "textContainerOrigin")

		glyphs := objc.Send[objc.Range](lm, "glyphRangeForCharacterRange:actualCharacterRange:",
			objc.Range{Location: uint64(units), Length: 4}, objc.Nil)
		want := objc.Send[Rect](lm, "boundingRectForGlyphRange:inTextContainer:", glyphs, tc)

		got := func(start int) Rect {
			tv.SetBoxes([]Range16{{Start: start, End: start + 4}}, SystemColor("systemOrangeColor"))
			rects := tv.BoxRects()

			if len(rects) != 1 {
				t.Errorf("box at %d: %d rects", start, len(rects))

				return Rect{}
			}

			return rects[0]
		}

		if r := got(units); r.Origin.X != want.Origin.X+origin.X-boxOutset || r.Size.Width != want.Size.Width+2*boxOutset {
			t.Errorf("UTF-16 box = %+v, want around %+v", r, want)
		}

		if r := got(word); r.Origin.X == want.Origin.X+origin.X-boxOutset {
			t.Errorf("control: a byte-counted box lands on the word too (%+v)", r)
		}
	})
}

// TestBoxesOffscreen: a box below the visible part costs no layout query
// and draws nothing; a box in view does.
func TestBoxesOffscreen(t *testing.T) {
	var b strings.Builder

	for range 3000 {
		b.WriteString("SELECT col FROM t\n")
	}

	text := b.String()
	tv := boxWindow(t, text, 400, 200)

	onMain(t, func() {
		last := len(text) - len("SELECT col FROM t\n")
		tv.SetBoxes([]Range16{{Start: last, End: last + 6}}, SystemColor("systemOrangeColor"))

		before := boxRectQueries
		if rects := tv.BoxRects(); len(rects) != 0 || boxRectQueries != before {
			t.Errorf("an offscreen box: %d rects, %d queries", len(rects), boxRectQueries-before)
		}

		if tv.BoxInView() {
			t.Error("BoxInView with the box offscreen")
		}

		tv.SetBoxes([]Range16{{Start: 0, End: 6}}, SystemColor("systemOrangeColor"))

		if rects := tv.BoxRects(); len(rects) != 1 || boxRectQueries == before || !tv.BoxInView() {
			t.Errorf("control, a box in view: %d rects, %d queries", len(rects), boxRectQueries-before)
		}

		tv.SetBoxes([]Range16{{Start: last, End: last + 6}}, SystemColor("systemOrangeColor"))
		tv.ScrollToRange(Range16{Start: last, End: last + 6})

		if !tv.BoxInView() {
			t.Error("ScrollToRange did not bring the box into view")
		}

		// A box over the whole text lays out only the visible lines: a few
		// line queries, not one per line of the 3,000.
		tv.ScrollToRange(Range16{})
		tv.SetBoxes([]Range16{{Start: 0, End: len(text)}}, SystemColor("systemOrangeColor"))

		before = boxRectQueries
		rects := tv.BoxRects()

		if n := boxRectQueries - before; len(rects) == 0 || n > 100 {
			t.Errorf("a box over 3,000 lines: %d rects, %d line queries, want the visible lines only", len(rects), n)
		}
	})
}
