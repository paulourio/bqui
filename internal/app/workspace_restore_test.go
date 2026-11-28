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
