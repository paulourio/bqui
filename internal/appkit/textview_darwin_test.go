//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// NewTextView is on TextKit 1 with non-contiguous layout: TextKit 2 took
// over a second for 1 MiB of JSON, and contiguous layout 645 ms to scroll
// to its end (TestSpansCostProbe). The control is NSTextView's default.
func TestTextViewTextKit1(t *testing.T) {
	onMain(t, func() {
		tv := NewTextView()
		defer objc.Release(tv.Scroll)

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
		defer objc.Release(tv.Scroll)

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
