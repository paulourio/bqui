//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

type scrollCall struct {
	dy      float64
	precise bool
}

// A Command-scroll reaches OnCommandScroll instead of scrolling the table;
// a plain scroll (the control) scrolls and is not reported.
func TestTableCommandScroll(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		var calls []scrollCall

		tbl := NewTable(echoSrc{rows: 500}, TableOptions{OnCommandScroll: func(dy float64, precise bool) {
			calls = append(calls, scrollCall{dy, precise})
		}})
		win := NewWindow("table-scroll-test", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "a", Title: "A", Width: 100}})
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		clip := objc.Msg(tbl.Scroll, "contentView")
		top := func() float64 { return objc.Send[Rect](clip, "bounds").Origin.Y }

		if !SendScroll(tbl.View, -3, false, 0) {
			t.Skip("CoreGraphics cannot build scroll events here")
		}

		scrolled := top()
		if scrolled == 0 || len(calls) != 0 {
			t.Fatalf("plain scroll: origin %v, %d zoom calls; want scrolled and none", scrolled, len(calls))
		}

		SendScroll(tbl.View, 2, false, ModCommand)
		SendScroll(tbl.View, -40, true, ModCommand)

		if top() != scrolled {
			t.Errorf("Command-scroll moved the table from %v to %v", scrolled, top())
		}

		if len(calls) != 2 || calls[0].dy <= 0 || calls[0].precise || calls[1].dy >= 0 || !calls[1].precise {
			t.Errorf("zoom calls = %+v, want one positive line delta, then a negative precise one", calls)
		}

		// Without a handler, Command-scroll scrolls as usual.
		if tbl.commandScroll(ModCommand, 1, false, 0) != true {
			t.Error("commandScroll did not consume a Command-scroll")
		}

		tbl.opts.OnCommandScroll = nil
		if tbl.commandScroll(ModCommand, 1, false, 0) {
			t.Error("commandScroll consumed a scroll with no handler")
		}
	})
}

// Momentum events after a swipe are swallowed without zooming.
func TestTableCommandScrollMomentum(t *testing.T) {
	n := 0
	tbl := &Table{opts: TableOptions{OnCommandScroll: func(float64, bool) { n++ }}}

	if !tbl.commandScroll(ModCommand, 5, true, 1) || n != 0 {
		t.Errorf("momentum event: consumed=%v, calls=%d; want consumed, none", true, n)
	}

	if tbl.commandScroll(0, 5, true, 0) || n != 0 {
		t.Errorf("plain scroll consumed or reported (%d calls)", n)
	}
}
