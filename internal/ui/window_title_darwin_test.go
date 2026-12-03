//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// The window is titled by its query over its workbook, the Window menu
// names both, and the edited dot follows typing and clears after the
// autosave, which runs off the main thread.
func TestWindowDocumentTitle(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	edited := func() bool { return objc.Send[bool](s.Window, "isDocumentEdited") }

	onMain(t, func() {
		q, ok := s.Workspace.CurrentQuery()
		if !ok {
			t.Fatal("no library query open")
		}

		title := objc.GoString(objc.Msg(s.Window, "title"))
		subtitle := objc.GoString(objc.Msg(s.Window, "subtitle"))

		if title != q.Name || subtitle != q.Workbook {
			t.Errorf("window title %q / %q, want the query %q over its workbook %q", title, subtitle, q.Name, q.Workbook)
		}

		// AppKit lists the window as "title (subtitle)": two Untitled-1
		// windows in two workbooks differ. The shell installs the Window
		// menu, so the entry is there.
		if item := appkit.WindowsMenuTitle(s.Window); !strings.HasPrefix(item, q.Name) || !strings.Contains(item, q.Workbook) {
			t.Errorf("Window menu entry %q, want the query %q and its workbook %q", item, q.Name, q.Workbook)
		}

		if edited() {
			t.Error("a fresh query shows the edited dot")
		}

		text := "SELECT 2"
		s.onEdited(Change{Doc: s.Workspace.DocKey(), Text: &text})

		if !edited() {
			t.Error("typing did not show the edited dot")
		}
	})

	if err := s.Workspace.Flush(); err != nil {
		t.Fatal(err)
	}

	waitMain(t, "the edited dot to clear after the autosave", func() bool { return !edited() })
}
