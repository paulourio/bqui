//go:build darwin

package ui

import (
	"path/filepath"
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
		if _, ok := s.Workspace.CurrentQuery(); !ok {
			t.Fatal("no library query open")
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
