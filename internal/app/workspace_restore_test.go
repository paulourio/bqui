package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// openLibraryWorkspace opens a workspace over a database and library in dir,
// like a launch of the app.
func openLibraryWorkspace(t *testing.T, dir string) (*Workspace, *store.DB) {
	t.Helper()

	db, err := store.Open(filepath.Join(dir, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(filepath.Join(dir, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	return w, db
}

func TestWorkspaceRestoresTheCursorOfALibraryQuery(t *testing.T) {
	dir := t.TempDir()

	w, db := openLibraryWorkspace(t, dir)
	w.Edited("SELECT 1\nFROM t\nWHERE x", 2, 4)

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	w2, _ := openLibraryWorkspace(t, dir)
	if tab := w2.Tab(); tab.CursorLine != 2 || tab.CursorCol != 4 || !strings.HasPrefix(tab.SQL, "SELECT 1\nFROM t") {
		t.Fatalf("relaunch cursor = %d:%d (text %q), want 2:4", tab.CursorLine, tab.CursorCol, tab.SQL)
	}
}

func TestWorkspaceCursorMovesSaveOnlyTheCursor(t *testing.T) {
	dir := t.TempDir()

	w, db := openLibraryWorkspace(t, dir)
	if err := w.Flush(); err != nil { // first save writes the whole tab
		t.Fatal(err)
	}

	path := w.Tab().File

	w.Moved(0, 3)
	w.Moved(0, 3) // unchanged: nothing more to do

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	tabs, err := db.Tabs(t.Context())
	if err != nil || len(tabs) != 1 || tabs[0].CursorCol != 3 || tabs[0].File != path {
		t.Fatalf("tabs = %+v, %v", tabs, err)
	}

	// A text edit after a move still writes the text.
	w.Moved(0, 1)
	w.Edited("SELECT 2", 0, 8)

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	if tabs, _ = db.Tabs(t.Context()); tabs[0].SQL != "SELECT 2" || tabs[0].CursorCol != 8 {
		t.Fatalf("after edit = %+v", tabs[0])
	}
}
