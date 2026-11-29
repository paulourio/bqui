//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// TextView is read-only, selectable monospaced text that wraps to its
// width in a vertical scroller (NSTextView on TextKit 2). Copy and Select
// All work through the Edit menu while it is first responder.
type TextView struct{ Scroll, View objc.ID }

var textViewFont objc.ID

// NewTextView returns an empty text view; add t.Scroll to a parent.
func NewTextView() *TextView {
	sv := objc.Msg(objc.Cls("NSTextView"), "scrollableTextView")
	tv := objc.Msg(sv, "documentView")

	objc.Msg(tv, "setEditable:", false)
	objc.Msg(tv, "setSelectable:", true)
	objc.Msg(tv, "setRichText:", false)
	objc.Msg(tv, "setDrawsBackground:", false)
	objc.Msg(tv, "setTextContainerInset:", Size{Width: 6, Height: 6})
	objc.Msg(sv, "setDrawsBackground:", false)
	objc.Msg(sv, "setAutohidesScrollers:", true)

	// Retained for the life of the app, like the panes that hold it.
	return &TextView{Scroll: objc.Retain(sv), View: tv}
}

func monoTextFont() objc.ID {
	if textViewFont == objc.Nil {
		textViewFont = objc.Retain(objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", monoFontSize, 0.0))
	}

	return textViewFont
}

// SetSpans replaces the text with spans in the monospaced font (a nil
// color is the label color), scrolls to the top and clears the selection.
func (t *TextView) SetSpans(spans []Span) {
	objc.WithPool(func() {
		storage := objc.Msg(t.View, "textStorage")
		objc.Msg(storage, "setAttributedString:", attributed(spans, monoTextFont()))
		objc.Msg(t.View, "setSelectedRange:", objc.Range{})
		objc.Msg(t.View, "scrollRangeToVisible:", objc.Range{})
	})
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
