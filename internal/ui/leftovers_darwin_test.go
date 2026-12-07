//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/webkit"
)

// Each test closes the windows it opened, whatever its own cleanup did.
// Windows left open stay in NSApp's window list for the rest of the test
// binary: every later interface size change, theme change and main-loop
// turn visits them, and their Apps keep their timers. Left alone, the
// ui tests ran up to 100 times slower near the end of the binary than
// alone (a usage popover test: 1.2 s alone, 104 to 130 s in the binary).
//
// The bookkeeping relies on two rules:
//   - Tests that call onMain never run in parallel: the cleanup closes
//     every App opened since the test started, a parallel sibling's too.
//     closeLeftoversAfter fails a test that runs beside another one.
//   - A cleanup that touches a window is registered after the test's
//     first onMain. Cleanups run last in, first out, and the leftover
//     cleanup is registered at that first onMain, so a cleanup registered
//     before it runs after the windows are freed.

// Main thread.
var (
	testApps []*App                  // every App NewApp opened
	watched  = map[*testing.T]bool{} // tests whose leftovers are closed at their end
)

func init() {
	appOpened = func(a *App) { testApps = append(testApps, a) }
}

// closeLeftoversAfter makes t close, when it ends, the Apps opened from
// now on and, for a top-level test, hide the other windows shown since.
// A subtest hides nothing: a window its parent's App opened meanwhile is
// the parent's. onMain calls it on the main thread before t's first
// closure runs; later calls do nothing.
func closeLeftoversAfter(t *testing.T) {
	if watched[t] {
		return
	}

	for w := range watched {
		if !strings.HasPrefix(t.Name(), w.Name()+"/") {
			t.Errorf("%s runs beside %s: tests that call onMain must not run in parallel", t.Name(), w.Name())
		}
	}

	watched[t] = true
	apps := len(testApps)
	owners0 := webkit.Owners()
	before := map[objc.ID]bool{}

	for _, w := range nsAppWindows() {
		before[w] = true
	}

	t.Cleanup(func() {
		closed := false

		mainWait(func() {
			delete(watched, t)

			if apps < len(testApps) {
				for _, a := range testApps[apps:] {
					closeApp(a)
				}

				testApps = testApps[:apps]
				closed = true
			}

			if !strings.Contains(t.Name(), "/") {
				hideNewWindows(before)
			}
		})

		if closed {
			settleFrees(t, owners0)
		}
	})
}

// hideNewWindows orders out the windows shown that are not in before:
// windows of no App (a pane's test window) and closed windows AppKit
// still shows. Their owners free them.
func hideNewWindows(before map[objc.ID]bool) {
	for _, w := range nsAppWindows() {
		if !before[w] && objc.Send[bool](w, "isVisible") {
			objc.Msg(w, "orderOut:", objc.Nil)
		}
	}
}

// closeApp closes every window of a, for good, as closing them one by one
// would: its results, Help and Settings windows, then its main windows.
func closeApp(a *App) {
	a.closeResultsWindows()
	a.closeAppWindows()

	for _, s := range a.Windows() {
		if !s.closed {
			s.closing = true // skip the close checks; Close still saves
			objc.Msg(s.Window, "close")
		}

		// A window the test closed already gets no second
		// windowWillClose:, so willClose never closed its Shell.
		if !s.closed {
			s.Close()
		}
	}
}

// settleTimeout bounds settleFrees; a test Mac frees a closed window's
// web views in about 0.3 s.
const settleTimeout = 10 * time.Second

// writingToolsGrace is how long settleFrees waits for the frees before it
// looks for a view that Writing Tools holds.
const writingToolsGrace = time.Second

// settleFrees waits until the web views of the Apps the cleanup closed
// are freed, that is until the WebKit owner counts are back to owners0,
// what they were when the test began. Shell.Close releases its window,
// and WebKit lets go of the editor's handlers about 0.3 s later, after a
// quiet spell of the main loop, so no wait for the counts to stop
// changing would see it. Without the wait those frees land in the next
// test, and a test that counts WebKit owners from its start
// (TestHelpWindow) sees them. Past settleTimeout it fails the test.
//
// On a Mac with Apple Intelligence (the Mini, not the guests), Writing
// Tools keeps the last view that showed a selection of some length, a
// closed editor's too, until a selection elsewhere replaces it; a test
// that leaves the editor's text selected (Query in the inspector selects
// the template it appends) leaves that view alive. When the counts look
// like that view (heldByWritingTools), settleFrees gives Writing Tools
// another selection (releaseWritingTools), so the view goes and the
// check stays strict for every other leftover.
func settleFrees(t *testing.T, owners0 webkit.OwnerCounts) {
	back := func(o webkit.OwnerCounts) bool {
		return o.Scheme <= owners0.Scheme && o.Message <= owners0.Message && o.Navigation <= owners0.Navigation
	}

	var throwaway objc.ID

	defer func() {
		if throwaway != objc.Nil {
			mainWait(func() { closeThrowaway(throwaway) })
		}
	}()

	start := time.Now()

	for deadline := start.Add(settleTimeout); ; {
		var now webkit.OwnerCounts

		mainWait(func() {
			now = webkit.Owners()

			if throwaway == objc.Nil && !back(now) && time.Since(start) > writingToolsGrace && heldByWritingTools(now, owners0) {
				throwaway = releaseWritingTools()
			}
		})

		if back(now) {
			return
		}

		if time.Now().After(deadline) {
			t.Errorf("the web views of the windows this test left were not freed in %v: WebKit owners %+v, %+v when the test began (Writing Tools given another selection: %v)",
				settleTimeout, now, owners0, throwaway != objc.Nil)

			return
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// heldByWritingTools reports whether the owners past owners0 are the one
// closed view Writing Tools may hold: a single scheme handler whose view
// was closed (WebView.Close removed its message handler and navigation
// delegate), while Writing Tools' affordance window exists. Main thread.
func heldByWritingTools(now, owners0 webkit.OwnerCounts) bool {
	if now.Scheme != owners0.Scheme+1 || now.Message > owners0.Message || now.Navigation > owners0.Navigation {
		return false
	}

	return slices.ContainsFunc(nsAppWindows(), func(w objc.ID) bool {
		return objc.GoString(objc.Msg(w, "className")) == "WTAffordanceWindow"
	})
}

// releaseWritingTools selects all of a text view in a window that is
// never shown. Writing Tools takes that selection's view in place of the
// one it held, which frees it within about 0.15 s on the Mini; a
// 1-character selection does not. It returns the window for
// closeThrowaway. Main thread.
func releaseWritingTools() objc.ID {
	win := appkit.NewWindow("writing tools", appkit.MakeRect(0, 0, 400, 300))
	tv := objc.Msg(objc.Msg(objc.Cls("NSTextView"), "alloc"), "initWithFrame:", appkit.MakeRect(0, 0, 400, 300))
	objc.Msg(tv, "setString:", objc.String(strings.Repeat("Writing Tools takes this selection. ", 8)))
	objc.Msg(objc.Msg(win, "contentView"), "addSubview:", tv)
	objc.Release(tv)
	objc.Msg(win, "makeFirstResponder:", tv)
	objc.Msg(tv, "selectAll:", objc.Nil)

	return win
}

// closeThrowaway closes the window releaseWritingTools made. Its text view
// leaves the window first: Writing Tools keeps it. Main thread.
func closeThrowaway(win objc.ID) {
	objc.Msg(win, "makeFirstResponder:", objc.Nil)

	for _, v := range objc.ArrayItems(objc.Msg(objc.Msg(win, "contentView"), "subviews")) {
		objc.Msg(v, "removeFromSuperview")
	}

	objc.Msg(win, "close")
	objc.Release(win)
}

// mainWait runs fn on the main thread and waits for it, like onMain
// without its bookkeeping.
func mainWait(fn func()) {
	done := make(chan struct{})

	objc.Main(func() {
		defer close(done)

		fn()
	})
	<-done
}

func nsAppWindows() []objc.ID {
	return objc.ArrayItems(objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "windows"))
}

// A subtest that leaves its window open, with a Settings window shown,
// finds them closed once it ends, and so does the Shell of a window the
// subtest closed itself (the usual objc.Msg(s.Window, "close"), which
// skips Shell.Close). The controls: the window its parent opened before
// it, and the Settings window of the parent's App it opened, stay open
// and shown; a bare pane window it showed stays shown until a top-level
// test ends, when hideNewWindows hides it.
func TestLeftoverWindowsCloseAfterTest(t *testing.T) {
	kept := newReleaseShell(t)

	var (
		left, shut *Shell
		bare       objc.ID
		before     map[objc.ID]bool
	)

	onMain(t, func() { objc.Msg(kept.Window, "orderFront:", objc.Nil) })

	t.Run("leaves", func(t *testing.T) {
		left = newReleaseShell(t)

		onMain(t, func() {
			objc.Msg(left.Window, "orderFront:", objc.Nil)
			left.ShowPreferences()
			kept.ShowPreferences()

			before = map[objc.ID]bool{}
			for _, w := range nsAppWindows() {
				before[w] = true
			}

			bare = appkit.NewWindow("leftover", appkit.MakeRect(0, 0, 200, 100))
			objc.Msg(bare, "orderFront:", objc.Nil)
		})

		shut = newReleaseShell(t)

		onMain(t, func() { objc.Msg(shut.Window, "close") })
	})

	t.Cleanup(func() {
		onMain(t, func() {
			objc.Msg(bare, "close")
			objc.Release(bare)
		})
	})

	onMain(t, func() {
		if !left.closed {
			t.Error("the window the subtest left open is still open")
		}

		if !shut.closed {
			t.Error("the Shell of the window the subtest closed was not closed")
		}

		if w := left.PreferencesWindow(); w != objc.Nil && objc.Send[bool](w, "isVisible") {
			t.Error("the Settings window is still shown")
		}

		if kept.closed || !objc.Send[bool](kept.Window, "isVisible") {
			t.Error("the parent's window closed with the subtest")
		}

		if w := kept.PreferencesWindow(); w == objc.Nil || !objc.Send[bool](w, "isVisible") {
			t.Error("the parent App's Settings window closed with the subtest")
		}

		if !objc.Send[bool](bare, "isVisible") {
			t.Error("the subtest hid the bare pane window")
		}

		hideNewWindows(before)

		if objc.Send[bool](bare, "isVisible") {
			t.Error("hideNewWindows left the bare pane window shown")
		}

		if !objc.Send[bool](kept.Window, "isVisible") {
			t.Error("hideNewWindows hid a window shown before")
		}

		if slices.Contains(testApps, left.App) || slices.Contains(testApps, shut.App) || !slices.Contains(testApps, kept.App) {
			t.Error("testApps does not list exactly the open Apps")
		}
	})
}
