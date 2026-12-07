//go:build darwin

package ui

import (
	"slices"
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

// Main thread.
var (
	testApps []*App                  // every App NewApp opened
	watched  = map[*testing.T]bool{} // tests whose leftovers are closed at their end
)

func init() {
	appOpened = func(a *App) { testApps = append(testApps, a) }
}

// closeLeftoversAfter makes t close, when it ends, the Apps opened and
// the windows shown from now on. onMain calls it on the main thread
// before t's first closure runs; later calls do nothing.
func closeLeftoversAfter(t *testing.T) {
	if watched[t] {
		return
	}

	watched[t] = true
	apps := len(testApps)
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

			// Windows of no App (a pane's test window) and closed windows
			// AppKit still shows leave the screen too; their owners free
			// them.
			for _, w := range nsAppWindows() {
				if !before[w] && objc.Send[bool](w, "isVisible") {
					objc.Msg(w, "orderOut:", objc.Nil)
				}
			}
		})

		if closed {
			settleFrees(t)
		}
	})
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

// settleTimeout bounds settleFrees; a guest test Mac frees a closed
// window and its web views in well under a second.
const settleTimeout = 10 * time.Second

// settleFrees waits until the windows and web views that closing a
// test's Apps freed are gone: Shell.Close releases its window, and with
// it the editor's web view, on later turns of the main loop. Without the
// wait those frees land in the next test, and a test that counts WebKit
// owners from its start (TestHelpWindow) sees them. It waits until the
// window count and the WebKit owner counts stay the same over three
// turns, and fails the test past settleTimeout.
func settleFrees(t *testing.T) {
	type counts struct {
		windows int
		owners  webkit.OwnerCounts
	}

	var last counts

	same := 0

	for deadline := time.Now().Add(settleTimeout); ; {
		var now counts

		mainWait(func() { now = counts{len(nsAppWindows()), webkit.Owners()} })

		if now == last {
			if same++; same == 3 {
				return
			}
		} else {
			last, same = now, 0
		}

		if time.Now().After(deadline) {
			t.Errorf("the windows this test left did not finish closing in %v: %d windows, WebKit owners %+v",
				settleTimeout, now.windows, now.owners)

			return
		}

		time.Sleep(10 * time.Millisecond)
	}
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

// A test that leaves its window open, with a Settings window and a bare
// pane window shown, finds them closed once it ends, and so does the
// Shell of a window the test closed itself (the usual objc.Msg(s.Window,
// "close"), which skips Shell.Close). The control: the window its parent
// opened before it stays open and shown until the parent ends.
func TestLeftoverWindowsCloseAfterTest(t *testing.T) {
	kept := newReleaseShell(t)

	var (
		left, shut *Shell
		bare       objc.ID
	)

	onMain(t, func() { objc.Msg(kept.Window, "orderFront:", objc.Nil) })

	t.Run("leaves", func(t *testing.T) {
		left = newReleaseShell(t)

		onMain(t, func() {
			objc.Msg(left.Window, "orderFront:", objc.Nil)
			left.ShowPreferences()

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

		if objc.Send[bool](bare, "isVisible") {
			t.Error("the bare pane window is still shown")
		}

		if kept.closed || !objc.Send[bool](kept.Window, "isVisible") {
			t.Error("the parent's window closed with the subtest")
		}

		if slices.Contains(testApps, left.App) || slices.Contains(testApps, shut.App) || !slices.Contains(testApps, kept.App) {
			t.Error("testApps does not list exactly the open Apps")
		}
	})
}
