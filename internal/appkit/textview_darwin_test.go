//go:build darwin

package appkit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// NewTextView is on TextKit 1 with non-contiguous layout: TextKit 2 took
// over a second for 1 MiB of JSON, and contiguous layout 645 ms to scroll
// to its end (TestSpansCostProbe). The control is NSTextView's default.
func TestTextViewTextKit1(t *testing.T) {
	onMain(t, func() {
		tv := NewTextView()

		if objc.Msg(tv.View, "textLayoutManager") != objc.Nil {
			t.Error("NewTextView is on TextKit 2")
		}

		if !objc.Send[bool](objc.Msg(tv.View, "layoutManager"), "allowsNonContiguousLayout") {
			t.Error("NewTextView lays out contiguously")
		}

		control := objc.Msg(objc.Msg(objc.Cls("NSTextView"), "scrollableTextView"), "documentView")
		if objc.Msg(control, "textLayoutManager") == objc.Nil {
			t.Error("control: NSTextView's default is not TextKit 2, so this test checks nothing")
		}
	})
}

func TestTextViewSetSpans(t *testing.T) {
	onMain(t, func() {
		red := objc.Retain(RGB(0.8, 0.1, 0.1, 1))
		defer objc.Release(red)

		tv := NewTextView()

		tv.SetSpans([]Span{{Text: "{\n  "}, {Text: `"key"`, Color: red}, {Text: ": 1\n}"}})

		if got, want := tv.String(), "{\n  \"key\": 1\n}"; got != want {
			t.Fatalf("String = %q, want %q", got, want)
		}

		if c := tv.ColorAt(4); c != red {
			t.Errorf("color at the key = %v, want %v", c, red)
		}

		if c := tv.ColorAt(0); c == red || c == objc.Nil {
			t.Errorf("color at the brace = %v, want the label color", c)
		}

		if c := tv.ColorAt(1000); c != objc.Nil {
			t.Errorf("color past the end = %v", c)
		}

		if objc.Send[bool](tv.View, "isEditable") || !objc.Send[bool](tv.View, "isSelectable") {
			t.Error("want read-only, selectable text")
		}

		tv.SetSpans([]Span{{Text: "second"}})

		if got := tv.String(); got != "second" {
			t.Errorf("after a second SetSpans: %q", got)
		}
	})
}

// TestReadOnlyTextMenu checks that right-clicking a TextView offers only
// Copy and Select All, not AppKit's editing items (spelling, speech, fonts,
// substitutions), and that spell checking is off.
func TestReadOnlyTextMenu(t *testing.T) {
	onMain(t, func() {
		tv := NewTextView()
		del := objc.Msg(tv.View, "delegate")

		if del == objc.Nil {
			t.Fatal("text view has no delegate")
		}

		menu := objc.Msg(del, "textView:menu:forEvent:atIndex:", tv.View, objc.Msg(tv.View, "menu"), objc.Nil, uint64(0))

		var got []string
		for i := range objc.Send[int64](menu, "numberOfItems") {
			mi := objc.Msg(menu, "itemAtIndex:", i)
			action := "?"

			for _, sel := range []string{"copy:", "selectAll:"} {
				if objc.Send[objc.SEL](mi, "action") == objc.Sel(sel) {
					action = sel
				}
			}

			got = append(got, objc.GoString(objc.Msg(mi, "title"))+"→"+action)
		}

		if want := []string{"Copy→copy:", "Select All→selectAll:"}; !slices.Equal(got, want) {
			t.Errorf("menu = %q, want %q", got, want)
		}

		if objc.Send[bool](tv.View, "isContinuousSpellCheckingEnabled") {
			t.Error("spell checking is on in a read-only view")
		}
	})
}

// TestTextViewReplaceSpans checks that ReplaceSpans replaces text and colors,
// clears the selection, keeps the vertical scroll position up to the new
// text's end, and resets horizontal scroll, while SetSpans scrolls to 0.
func TestTextViewReplaceSpans(t *testing.T) {
	onMain(t, func() {
		SharedApplication()

		red := objc.Retain(RGB(0.8, 0.1, 0.1, 1))
		blue := objc.Retain(RGB(0.1, 0.3, 0.9, 1))

		defer objc.Release(red)
		defer objc.Release(blue)

		win := NewWindow("textview-replace", MakeRect(0, 0, 320, 200))
		defer objc.Msg(win, "close")

		tv := NewTextView()

		tv.DisableWrapping()
		AddFilling(objc.Msg(win, "contentView"), tv.Scroll, 0)
		objc.Msg(win, "orderFront:", objc.Nil)

		manyLines := func(tag string, color objc.ID, n int) []Span {
			spans := make([]Span, 0, 2*n)
			for i := range n {
				spans = append(spans,
					Span{Text: fmt.Sprintf("%s-%03d", tag, i), Color: color},
					Span{Text: ": " + strings.Repeat("x", 80) + "\n"},
				)
			}

			return spans
		}

		tv.SetSpans(manyLines("first", red, 200))
		objc.Msg(win, "displayIfNeeded")

		clip := objc.Msg(tv.Scroll, "contentView")
		topOrigin := objc.Send[Rect](clip, "bounds").Origin

		ScrollDocumentTo(tv.Scroll, Point{X: 40, Y: 600})
		objc.Msg(tv.View, "setSelectedRange:", objc.Range{Location: 2, Length: 5})
		objc.Msg(win, "displayIfNeeded")

		if got := objc.Send[Rect](clip, "bounds").Origin.Y; got != 600 {
			t.Fatalf("initial scroll Y = %v, want 600", got)
		}

		tv.ReplaceSpans(manyLines("second", blue, 200))
		objc.Msg(win, "displayIfNeeded")

		if !strings.HasPrefix(tv.String(), "second-000:") || tv.ColorAt(0) != blue {
			t.Errorf("after ReplaceSpans: prefix %.20q, color %v (want %v)", tv.String(), tv.ColorAt(0), blue)
		}

		if sel := objc.Send[objc.Range](tv.View, "selectedRange"); sel != (objc.Range{}) {
			t.Errorf("selectedRange = %+v, want empty", sel)
		}

		if origin := objc.Send[Rect](clip, "bounds").Origin; origin.Y != 600 || origin.X != 0 {
			t.Errorf("after ReplaceSpans: origin = %+v, want {X:0 Y:600}", origin)
		}

		// Control: SetSpans scrolls back to the top.
		tv.SetSpans(manyLines("third", red, 200))
		objc.Msg(win, "displayIfNeeded")

		if origin := objc.Send[Rect](clip, "bounds").Origin; origin != topOrigin {
			t.Errorf("after SetSpans: origin = %+v, want %+v", origin, topOrigin)
		}

		// Shorter replacement clamps vertical scroll to the new end: here
		// the top, which sits above 0 by the clip view's top inset.
		ScrollDocumentTo(tv.Scroll, Point{Y: 600})
		objc.Msg(win, "displayIfNeeded")
		tv.ReplaceSpans(manyLines("short", blue, 3))
		objc.Msg(win, "displayIfNeeded")

		if got := objc.Send[Rect](clip, "bounds").Origin.Y; got != topOrigin.Y {
			t.Errorf("after shrinking ReplaceSpans: scroll Y = %v, want the top, %v", got, topOrigin.Y)
		}
	})
}

// TestTextViewReplaceColoredSpansFast guards against NSMutableAttributedString's
// quadratic in-place setAttributedString: when replacing one large colored
// span list with another in SetSpans and ReplaceSpans (at 60,000 colored runs
// unemptied replacement takes ~1.5 s per call on an M4, vs ~25 ms emptied).
func TestTextViewReplaceColoredSpansFast(t *testing.T) {
	const (
		coloredRuns = 60_000
		maxPerCall  = 400 * time.Millisecond
	)

	build := func(tag string, c0, c1 objc.ID) []Span {
		spans := make([]Span, 0, 2*coloredRuns+2)
		spans = append(spans, Span{Text: "[\n"})

		for i := range coloredRuns / 2 {
			spans = append(spans,
				Span{Text: `  {"k": `},
				Span{Text: `"` + tag + strconv.Itoa(i) + `"`, Color: c0},
				Span{Text: ", \"n\": "},
				Span{Text: strconv.Itoa(i), Color: c1},
				Span{Text: "},\n"},
			)
		}

		return append(spans, Span{Text: "]"})
	}

	var (
		win            objc.ID
		tv             *TextView
		red, blue      objc.ID
		first, second  []Span
		setD, replaceD time.Duration
	)

	onMain(t, func() {
		SharedApplication()

		red = objc.Retain(RGB(0.8, 0.1, 0.1, 1))
		blue = objc.Retain(RGB(0.1, 0.3, 0.9, 1))

		win = NewWindow("textview-replace-fast", MakeRect(0, 0, 440, 600))
		tv = NewTextView()
		tv.DisableWrapping()
		AddFilling(objc.Msg(win, "contentView"), tv.Scroll, 0)
		objc.Msg(win, "orderFront:", objc.Nil)

		first = build("a", red, blue)
		second = build("b", blue, red)

		tv.SetSpans(first)
		objc.Msg(win, "displayIfNeeded")

		start := time.Now()
		tv.SetSpans(second)
		setD = time.Since(start)

		objc.Msg(tv.View, "scrollToEndOfDocument:", objc.Nil)
		objc.Msg(win, "displayIfNeeded")

		start = time.Now()
		tv.ReplaceSpans(first)
		replaceD = time.Since(start)
	})

	defer onMain(t, func() {
		objc.Msg(win, "close")
		DetachContent(win)
		objc.Release(red)
		objc.Release(blue)
	})

	if setD > maxPerCall {
		t.Errorf("SetSpans on a filled %d-run view took %v, want <= %v", coloredRuns, setD, maxPerCall)
	}

	if replaceD > maxPerCall {
		t.Errorf("ReplaceSpans on a filled %d-run view took %v, want <= %v", coloredRuns, replaceD, maxPerCall)
	}

	onMain(t, func() {
		if !strings.HasPrefix(tv.String(), "[\n  {\"k\": \"a0\"") || tv.ColorAt(10) != red {
			t.Errorf("unexpected text %.30q or color %v (want %v)", tv.String(), tv.ColorAt(10), red)
		}
	})
}
