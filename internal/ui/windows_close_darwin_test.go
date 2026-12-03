//go:build darwin

package ui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// Closing a window whose query cannot be saved keeps the window, with the
// error, instead of dropping the edits with its tab.
func TestCloseKeepsWindowWhenSaveFails(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(20*time.Second) {
		t.Fatal("no second window")
	}

	var path string

	onMain(t, func() {
		path = w.Workspace.Tab().File
		text := "SELECT 'edited'"
		w.onEdited(Change{Doc: w.Workspace.DocKey(), Text: &text})
	})

	// The query file becomes a folder: it cannot be written.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	// A second ⌘W while the first waits for the save must not skip it.
	onMain(t, func() {
		objc.Msg(w.Window, "performClose:", objc.Nil)
		objc.Msg(w.Window, "performClose:", objc.Nil)
	})

	waitMain(t, "the save error", func() bool { return w.Message().Level == app.StatusError })
	time.Sleep(500 * time.Millisecond) // a close would have happened by now

	onMain(t, func() {
		if w.Closed() || !objc.Send[bool](w.Window, "isVisible") {
			t.Fatal("the window closed with its edits unsaved")
		}

		if m := w.Message(); !strings.HasPrefix(m.Text, "Could not save ") || !w.Results.Banner.Visible() {
			t.Errorf("bar %+v, banner %v: want the save error", m, w.Results.Banner.Visible())
		}

		if w.Workspace.Tab().SQL != "SELECT 'edited'" {
			t.Errorf("the edits went: %q", w.Workspace.Tab().SQL)
		}
	})

	// Once the file can be written, the window closes.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() { objc.Msg(w.Window, "performClose:", objc.Nil) })
	waitMain(t, "the close", w.Closed)
}
