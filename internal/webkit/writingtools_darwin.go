//go:build darwin

package webkit

import (
	"strings"
	"sync/atomic"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// On a Mac with Apple Intelligence (macOS 27.2.1 on the test Mini),
// Writing Tools keeps the last view that showed a selection of some
// length, through a block its affordance window holds, until a selection
// elsewhere replaces it. writingToolsBehavior set to None does not stop
// it. When that view is a closed web view, the view and its WebContent
// process (80 to 98 MB measured) stay alive for as long. A selection in
// another text view replaces it: releaseWritingTools makes one, in a
// window that is never shown, and Writing Tools lets the closed view go
// within about 0.15 s.

const (
	// heldCheckDelay is how long after Close a view that is still alive
	// counts as held: an unheld closed view goes at once.
	heldCheckDelay = 0.5
	// throwawayPoll and throwawayTurns bound how long the throwaway
	// window lives: until the held view goes, or 2 s.
	throwawayPoll  = 0.05
	throwawayTurns = 40
	// affordanceWindowClass is the class of Writing Tools' affordance
	// window, which exists once Writing Tools has shown for a selection.
	affordanceWindowClass = "WTAffordanceWindow"
)

// throwawayText is long enough for Writing Tools to take its selection
// (a 1-character selection is not).
var throwawayText = strings.Repeat("Writing Tools takes this selection. ", 8)

// throwawayWin is the one throwaway window, Nil when there is none (main
// thread).
var throwawayWin objc.ID

// maxHeldWhileThrowaway bounds heldWhileThrowaway: views closed in the 2 s
// a throwaway lives. Past it the oldest flag is dropped, and that view is
// not checked again.
const maxHeldWhileThrowaway = 16

// heldWhileThrowaway are the gone flags of views that closed, still held,
// while a throwaway window lived: closeThrowaway checks each again (main
// thread).
var heldWhileThrowaway []*atomic.Bool

// releaseHeldAfterClose checks, heldCheckDelay after a Close, whether the
// closed view is still alive while Writing Tools' affordance window
// exists, and if so gives Writing Tools another selection. gone reports
// the closed view's deallocation. Main thread.
func releaseHeldAfterClose(gone *atomic.Bool) {
	appkit.After(heldCheckDelay, func() {
		if gone.Load() || !writingToolsShown() {
			return
		}

		releaseWritingTools(gone)
	})
}

// writingToolsShown reports whether Writing Tools' affordance window
// exists in the app. Main thread. A variable so tests can say it is up.
var writingToolsShown = func() bool {
	for _, w := range objc.ArrayItems(objc.Msg(appkit.SharedApplication(), "windows")) {
		if objc.GoString(objc.Msg(w, "className")) == affordanceWindowClass {
			return true
		}
	}

	return false
}

// releaseWritingTools selects all of a text view in a window that is
// never shown (no focus or key window changes), keeps that window until
// the held view goes or throwawayTurns polls pass, and then closes it.
// Writing Tools keeps the small text view in place of the web view. One
// throwaway at a time: a second call while one lives only remembers gone,
// and closeThrowaway checks that view again, since Writing Tools may have
// taken it after the throwaway's selection. Main thread.
func releaseWritingTools(gone *atomic.Bool) {
	if throwawayWin != objc.Nil {
		if len(heldWhileThrowaway) == maxHeldWhileThrowaway {
			heldWhileThrowaway = heldWhileThrowaway[1:]
		}

		heldWhileThrowaway = append(heldWhileThrowaway, gone)

		return
	}

	const styleTitled = 1 << 0

	frame := appkit.MakeRect(0, 0, 400, 300)
	win := objc.Msg(objc.Msg(objc.Cls("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
		frame, uint64(styleTitled), uint64(2), false)
	objc.Msg(win, "setReleasedWhenClosed:", false)
	objc.Msg(win, "setExcludedFromWindowsMenu:", true)

	tv := objc.Msg(objc.Msg(objc.Cls("NSTextView"), "alloc"), "initWithFrame:", frame)
	objc.Msg(tv, "setString:", objc.String(throwawayText))
	objc.Msg(objc.Msg(win, "contentView"), "addSubview:", tv)
	objc.Release(tv)
	objc.Msg(win, "makeFirstResponder:", tv)
	objc.Msg(tv, "selectAll:", objc.Nil)

	throwawayWin = win

	var poll func(turn int)

	poll = func(turn int) {
		if !gone.Load() && turn < throwawayTurns {
			appkit.After(throwawayPoll, func() { poll(turn + 1) })

			return
		}

		closeThrowaway()
	}

	appkit.After(throwawayPoll, func() { poll(1) })
}

// closeThrowaway closes the throwaway window and checks again each view
// that closed while it lived. Its text view leaves the window first, as
// Writing Tools keeps it. Main thread.
func closeThrowaway() {
	defer func() {
		held := heldWhileThrowaway
		heldWhileThrowaway = nil

		for _, g := range held {
			if !g.Load() {
				releaseHeldAfterClose(g)
			}
		}
	}()

	win := throwawayWin
	throwawayWin = objc.Nil

	objc.Msg(win, "makeFirstResponder:", objc.Nil)

	for _, v := range objc.ArrayItems(objc.Msg(objc.Msg(win, "contentView"), "subviews")) {
		objc.Msg(v, "removeFromSuperview")
	}

	objc.Msg(win, "close")
	objc.Release(win)
}
