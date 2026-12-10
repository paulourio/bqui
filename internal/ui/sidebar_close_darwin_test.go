//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// freeTimeout bounds how long TestQueriesBlurAfterSidebarFreed waits for
// the closed window's outlines to go; alone, they go in two turns.
const freeTimeout = 10 * time.Second

// TestQueriesBlurAfterSidebarFreed closes a window whose Queries outline
// has focus. AppKit frees the unified sidebar's outline with the window's
// views, but keeps the focused Queries outline one turn longer, and the
// Queries pane's blur (selectCurrent) runs in that turn: it must not
// message the freed sidebar outline (that crashed the ui tests on macOS
// 26). The control: the turn in which the Queries outline is alive and
// the sidebar outline is not must happen, or the test proves nothing.
func TestQueriesBlurAfterSidebarFreed(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	wb, side := s.Workbooks.Outline, s.unified.Outline

	onMain(t, func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)

		if !objc.Send[bool](s.Window, "makeFirstResponder:", wb.View) {
			t.Fatal("the Queries outline did not take focus")
		}
	})

	mainWait(func() { closeApp(s.App) })

	var (
		outlived, wbAlive, sideAlive, closed bool
		turns                                int
	)

	for deadline := time.Now().Add(freeTimeout); ; turns++ {
		mainWait(func() { wbAlive, sideAlive, closed = wb.Alive(), side.Alive(), s.closed })

		outlived = outlived || wbAlive && !sideAlive

		if !wbAlive && !sideAlive || time.Now().After(deadline) {
			break
		}

		time.Sleep(time.Millisecond)
	}

	if wbAlive || sideAlive {
		t.Fatalf("after %v (%d turns) the closed window's outlines are alive: Queries %v, sidebar %v (Shell closed %v)",
			freeTimeout, turns, wbAlive, sideAlive, closed)
	}

	if !outlived {
		t.Error("the focused Queries outline never outlived the sidebar outline: the blur ran before the sidebar was freed, so this test checks nothing")
	}
}
