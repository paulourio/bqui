//go:build darwin

package ui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// A focus request from the app (a document switch, Go to Definition)
// reaches the page after Focus made the web view first responder. When
// another view took the first responder in between, the page must leave
// it there: its own focus state lags AppKit's, so it asks Go first
// (wantFocus), and Go answers only while the web view still has the
// first responder. The smoke check editor-focus-switch failed about one
// run in three while the page decided by itself.
func TestEditorFocusRequestKeepsOtherView(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})

	key := func() bool {
		var ok bool

		onMain(t, func() { ok = objc.Send[bool](s.Window, "isKeyWindow") })

		return ok
	}

	if !waitFor(5*time.Second, key) {
		t.Skip("the window cannot become key in this process: focus requests are not answered")
	}

	// Control: with nothing in between, the request focuses Monaco.
	onMain(t, s.Editor.Focus)

	if !waitFor(2*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("a focus request with the web view first responder left Monaco unfocused")
	}

	const rounds = 10

	stolen := 0

	for range rounds {
		// The request and the other view's focus in one main-thread turn,
		// as a slot key from the tree followed by a click on the tree.
		onMain(t, func() {
			s.Editor.Focus()
			s.Workbooks.Outline.Focus()
		})

		time.Sleep(300 * time.Millisecond) // past the page's answer

		onMain(t, func() {
			if !s.Workbooks.Outline.Focused() {
				stolen++
				s.Workbooks.Outline.Focus()
			}
		})
	}

	if stolen != 0 {
		t.Errorf("the editor took the focus back from the tree in %d of %d rounds", stolen, rounds)
	}
}

// editorTextFocus reports whether Monaco's text has the DOM focus, from
// the page's key probe.
func editorTextFocus(t *testing.T, s *Shell) bool {
	t.Helper()

	raw, err := s.Editor.ProbeKeys(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}

	var k struct {
		TextFocus bool `json:"textFocus"`
	}

	if err := json.Unmarshal(raw, &k); err != nil {
		t.Fatal(err)
	}

	return k.TextFocus
}

// waitFor polls cond off the main thread until it holds or timeout.
func waitFor(timeout time.Duration, cond func() bool) bool {
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return true
		}
	}

	return false
}
