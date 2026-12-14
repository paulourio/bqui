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

// blurAttempts bounds how many windows TestQueriesBlurAfterSidebarFreed
// closes to see the order it checks.
const blurAttempts = 5

// TestQueriesBlurAfterSidebarFreed closes a window whose Queries outline
// has focus. AppKit frees the unified sidebar's outline with the window's
// views, but can keep the focused Queries outline one turn longer, and the
// Queries pane's blur (selectCurrent) runs in that turn: it must not
// message the freed sidebar outline (that crashed the ui tests on macOS
// 26). queriesReselectHook sees the order as the blur reaches the sidebar;
// a close that does not produce it is repeated with a fresh window, at
// most blurAttempts times, and the test fails only if none did.
func TestQueriesBlurAfterSidebarFreed(t *testing.T) {
	var hit bool

	onMain(t, func() {
		queriesReselectHook = func(queriesAlive, sidebarAlive bool) {
			hit = hit || queriesAlive && !sidebarAlive
		}
	})

	defer onMain(t, func() { queriesReselectHook = nil })

	seen := func() (got bool) {
		mainWait(func() { got = hit })

		return got
	}

	attempts := 0
	for ; attempts < blurAttempts && !seen(); attempts++ {
		closeWithQueriesFocused(t)
	}

	if !seen() {
		t.Errorf("in %d closes the Queries blur never ran with its outline alive and the sidebar's freed, so this test checks nothing", attempts)
	}
}

// closeWithQueriesFocused opens a window, focuses its Queries outline,
// closes the window and waits until both outlines are freed.
func closeWithQueriesFocused(t *testing.T) {
	t.Helper()

	s, _, _ := newLibraryShell(t, "SELECT 1")
	wb, side := s.Workbooks.Outline, s.unified.Outline

	var focused bool

	onMain(t, func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		focused = objc.Send[bool](s.Window, "makeFirstResponder:", wb.View)
	})

	if !focused {
		t.Fatal("the Queries outline did not take focus")
	}

	mainWait(func() { closeApp(s.App) })

	var wbAlive, sideAlive, closed bool

	for deadline := time.Now().Add(freeTimeout); ; {
		mainWait(func() { wbAlive, sideAlive, closed = wb.Alive(), side.Alive(), s.closed })

		if !wbAlive && !sideAlive || time.Now().After(deadline) {
			break
		}

		time.Sleep(time.Millisecond)
	}

	if wbAlive || sideAlive {
		t.Fatalf("after %v the closed window's outlines are alive: Queries %v, sidebar %v (Shell closed %v)",
			freeTimeout, wbAlive, sideAlive, closed)
	}
}
