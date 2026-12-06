package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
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

func TestWorkspaceRoutesReportsByDocument(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())

	first, firstKey := w.Tab().File, w.DocKey()
	if firstKey == "" {
		t.Fatal("a library query must have a document key")
	}

	q, _ := w.CurrentQuery()

	second, err := w.Library().CreateQuery(q.Workbook, "SELECT 'second'")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Switch(second.Path); err != nil {
		t.Fatal(err)
	}

	late := "SELECT 1 -- typed just before switching"
	w.EditedDoc(firstKey, &late, 0, 5)

	if w.Tab().SQL != "SELECT 'second'\n" {
		t.Fatalf("a late report changed the open query: %q", w.Tab().SQL)
	}

	if _, body, _ := store.ReadQuery(first); body != late+"\n" {
		t.Fatalf("late edit not saved to the first query: %q", body)
	}

	stale := "SELECT 'stale'"
	w.EditedDoc("some-older-doc", &stale, 0, 0)
	w.EditedDoc(firstKey, nil, 9, 9) // a late cursor move is dropped

	if tab := w.Tab(); tab.SQL != "SELECT 'second'\n" || tab.CursorLine != 0 {
		t.Fatalf("stale reports applied: %+v", tab)
	}

	text := "SELECT 'edited'"
	w.EditedDoc(w.DocKey(), &text, 0, 3)
	w.EditedDoc(w.DocKey(), nil, 0, 7)

	if tab := w.Tab(); tab.SQL != text || tab.CursorCol != 7 {
		t.Fatalf("current reports = %+v", tab)
	}
}

func TestWorkspaceDocPath(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())

	if got, want := w.DocPath(), w.Tab().File; got != want || want == "" {
		t.Fatalf("library query DocPath = %q, want its file %q", got, want)
	}

	q, _ := w.CurrentQuery()
	if err := w.OpenDraft(bq.JobRef{Project: "p", JobID: "j1"}, q.Workbook, "SELECT 42", time.Now()); err != nil {
		t.Fatal(err)
	}

	want := filepath.Join(w.Library().Root, q.Workbook, "Copy of j1.sql")
	if got := w.DocPath(); got != want {
		t.Fatalf("draft DocPath = %q, want %q (the file it will be)", got, want)
	}
}
