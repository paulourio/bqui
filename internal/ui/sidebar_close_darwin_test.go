//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// freeTimeout bounds how long TestQueriesBlurAfterSidebarFreed waits for
// a closed window's outlines to go; alone, they go in two turns.
const freeTimeout = 10 * time.Second

// TestQueriesBlurAfterSidebarFreed closes a window whose Queries outline
// has focus. AppKit frees the unified sidebar's outline with the window's
// views, but can keep the focused Queries outline one turn longer, and the
// Queries pane's blur (selectCurrent) runs in that turn: it must not
// message the freed sidebar outline (that crashed the ui tests on macOS
// 26). Whether AppKit keeps the Queries outline that turn depends on the
// macOS version and on timing (bqui-vm1 on macOS 27 never did in 40
// blurs), so the test holds the Queries outline itself, waits until the
// sidebar outline is freed and then runs the blur. queriesReselectHook
// confirms the blur reached the sidebar in that order.
func TestQueriesBlurAfterSidebarFreed(t *testing.T) {
	var hit bool

	onMain(t, func() {
		queriesReselectHook = func(queriesAlive, sidebarAlive bool) {
			hit = hit || queriesAlive && !sidebarAlive
		}
	})

	defer onMain(t, func() { queriesReselectHook = nil })

	s, _, _ := newLibraryShell(t, "SELECT 1")
	wb, side := s.Workbooks.Outline, s.unified.Outline

	var focused bool

	onMain(t, func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		focused = objc.Send[bool](s.Window, "makeFirstResponder:", wb.View)
		objc.Retain(wb.View) // the Queries outline outlives the window, as AppKit may keep it
	})

	if !focused {
		t.Fatal("the Queries outline did not take focus")
	}

	mainWait(func() { closeApp(s.App) })

	waitFreed(t, "sidebar", side.Alive)

	var order bool

	mainWait(func() {
		if wb.Alive() && !side.Alive() {
			s.Workbooks.selectCurrent() // the deferred blur, in the turn it crashed in
			order = hit
		}

		objc.Release(wb.View)
	})

	waitFreed(t, "Queries", wb.Alive)

	if !order {
		t.Error("the Queries blur did not run with its outline alive and the sidebar's freed, so this test checks nothing")
	}
}

// waitFreed waits until alive, read on the main thread, reports false.
func waitFreed(t *testing.T, what string, alive func() bool) {
	t.Helper()

	for deadline := time.Now().Add(freeTimeout); ; {
		var a bool

		mainWait(func() { a = alive() })

		if !a {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("after %v the closed window's %s outline is alive", freeTimeout, what)
		}

		time.Sleep(time.Millisecond)
	}
}
