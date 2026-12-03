//go:build darwin

package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// libraryShell is a Shell over the fake backend whose workspace opens a
// library query. Autosave waits an hour: the test flushes by hand.
func libraryShell(t *testing.T) *Shell {
	t.Helper()

	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	return s
}

// The edited dot follows typing and clears after the autosave, which
// runs off the main thread.
func TestWindowDocumentTitle(t *testing.T) {
	s := libraryShell(t)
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
		// windows in two workbooks differ.
		if item, found := windowsMenuItem(s.Window); !found {
			t.Log("no Window menu in this process: its entry is not checked")
		} else if !strings.HasPrefix(item, q.Name) || !strings.Contains(item, q.Workbook) {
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

// windowsMenuItem returns the title of window's entry in the app's Window
// menu, and whether there is one.
func windowsMenuItem(window objc.ID) (string, bool) {
	menu := objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "windowsMenu")
	if menu == objc.Nil {
		return "", false
	}

	for _, it := range objc.ArrayItems(objc.Msg(menu, "itemArray")) {
		if objc.Msg(it, "target") == window {
			return objc.GoString(objc.Msg(it, "title")), true
		}
	}

	return "", false
}
