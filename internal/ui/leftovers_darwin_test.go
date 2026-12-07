//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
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
		done := make(chan struct{})

		objc.Main(func() {
			defer close(done)

			delete(watched, t)

			if apps < len(testApps) {
				for _, a := range testApps[apps:] {
					closeApp(a)
				}

				testApps = testApps[:apps]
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
		<-done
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
	}
}

func nsAppWindows() []objc.ID {
	return objc.ArrayItems(objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "windows"))
}

// A test that leaves its window open, with a Settings window and a bare
// pane window shown, finds them closed once it ends. The control: the
// window its parent opened before it stays open and shown until the
// parent ends.
func TestLeftoverWindowsCloseAfterTest(t *testing.T) {
	kept := newReleaseShell(t)

	var (
		left *Shell
		bare objc.ID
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

		if w := left.PreferencesWindow(); w != objc.Nil && objc.Send[bool](w, "isVisible") {
			t.Error("the Settings window is still shown")
		}

		if objc.Send[bool](bare, "isVisible") {
			t.Error("the bare pane window is still shown")
		}

		if kept.closed || !objc.Send[bool](kept.Window, "isVisible") {
			t.Error("the parent's window closed with the subtest")
		}

		if slices.Contains(testApps, left.App) || !slices.Contains(testApps, kept.App) {
			t.Error("testApps does not list exactly the open Apps")
		}
	})
}
