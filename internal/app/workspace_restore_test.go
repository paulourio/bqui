package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/fsbound"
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

// TestWorkspaceRestoreLeavesAnUnreadableQuery relaunches on a linked
// query that is still there but cannot be read (over the size limit, no
// permission): the window opens on an empty unlinked buffer, names the
// file in RestoreErr, and creates no query from the cached text. A file
// at exactly the limit reopens, and a removed file still turns the
// cached text into a new query (controls).
func TestWorkspaceRestoreLeavesAnUnreadableQuery(t *testing.T) {
	cases := []struct {
		name    string
		spoil   func(t *testing.T, path string)
		wantErr error // nil: reopened linked, or a new query when gone
		gone    bool  // the file was removed
	}{
		{"over the limit", func(t *testing.T, path string) { truncate(t, path, store.MaxQueryBytes+1) }, fsbound.ErrTooLarge, false},
		{"no permission", func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads any file")
			}

			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		}, fs.ErrPermission, false},
		{"at the limit", func(t *testing.T, path string) { truncate(t, path, store.MaxQueryBytes) }, nil, false},
		{"removed", func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}, nil, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()

			w, db := openLibraryWorkspace(t, dir)
			w.Edited("SELECT 'stale cached copy'", 0, 0)

			if err := w.Flush(); err != nil {
				t.Fatal(err)
			}

			path := w.Tab().File
			_ = db.Close()

			c.spoil(t, path)

			before := dirNames(t, filepath.Dir(path))
			info, _ := os.Stat(path)

			w2, _ := openLibraryWorkspace(t, dir)
			tab := w2.Tab()

			switch {
			case c.wantErr != nil:
				err := w2.RestoreErr()
				if !errors.Is(err, c.wantErr) || !strings.Contains(err.Error(), filepath.Base(path)) {
					t.Errorf("RestoreErr = %v, want %v naming %s", err, c.wantErr, filepath.Base(path))
				}

				if tab.File != "" || tab.SQL != "" {
					t.Errorf("tab = file %q, %d bytes of text; want an empty unlinked buffer", tab.File, len(tab.SQL))
				}

				if after := dirNames(t, filepath.Dir(path)); !slices.Equal(after, before) {
					t.Errorf("workbook = %v, was %v: a query was created", after, before)
				}

				if now, err := os.Stat(path); err != nil || now.Size() != info.Size() {
					t.Errorf("%s changed: %v", path, err)
				}
			case c.gone:
				if w2.RestoreErr() != nil || tab.File == "" || strings.TrimSpace(tab.SQL) != "SELECT 'stale cached copy'" {
					t.Errorf("removed file: tab = %q %q, RestoreErr = %v; want the cached text in a new query", tab.File, tab.SQL, w2.RestoreErr())
				}
			default:
				if w2.RestoreErr() != nil || tab.File != path {
					t.Errorf("at the limit: tab file %q, RestoreErr %v; want %s reopened", tab.File, w2.RestoreErr(), path)
				}
			}
		})
	}
}

func truncate(t *testing.T, path string, size int64) {
	t.Helper()

	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names
}

// TestWorkspaceRestoresOutsideFile relaunches on a tab row linked to a
// file that saves only with Save. The file reopens as that linked
// document, never as a library query: the row's cached text, when it
// differs, shows as unsaved edits. A safe launch (SkipOutsideFile) reads
// no file and shows the cached text unlinked. A file that is gone still
// turns the cached text into a new query (control).
func TestWorkspaceRestoresOutsideFile(t *testing.T) {
	const disk = "SELECT 'disk'\n"

	cases := []struct {
		name   string
		cached string
		gone   bool
		safe   bool
	}{
		{name: "cached edits", cached: "SELECT 'unsaved edit'"},
		{name: "cached text equal to the file", cached: disk},
		{name: "safe launch", cached: "SELECT 'unsaved edit'", safe: true},
		{name: "file gone", cached: "SELECT 'unsaved edit'", gone: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()

			db, err := store.Open(filepath.Join(dir, "bqui.db"))
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = db.Close() })

			lib, err := store.OpenLibrary(filepath.Join(dir, "libraries"), store.DefaultLibrary)
			if err != nil {
				t.Fatal(err)
			}

			wb, err := lib.CreateWorkbook("wb", time.Now())
			if err != nil {
				t.Fatal(err)
			}

			if _, err = lib.CreateNamedQuery(wb.Name, "a", "SELECT 'a'"); err != nil {
				t.Fatal(err)
			}

			ext := filepath.Join(t.TempDir(), "report.sql")
			if !c.gone {
				if err = os.WriteFile(ext, []byte(disk), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			if err = db.SaveTab(t.Context(), store.Tab{ID: DefaultTabID, File: ext, SQL: c.cached, CursorLine: 1}); err != nil {
				t.Fatal(err)
			}

			wbDir := filepath.Join(lib.Root, wb.Name)
			before := dirNames(t, wbDir)

			w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour, SkipOutsideFile: c.safe})
			if err != nil {
				t.Fatal(err)
			}

			tab, after := w.Tab(), dirNames(t, wbDir)

			switch {
			case c.gone:
				if tab.File == "" || filepath.Dir(tab.File) != wbDir || strings.TrimSpace(tab.SQL) != c.cached || len(after) != len(before)+1 {
					t.Errorf("file gone: tab %q %q, workbook %v; want the cached text in a new query", tab.File, tab.SQL, after)
				}
			case c.safe:
				var skipped *RestoreSkippedError
				if tab.File != "" || tab.SQL != c.cached || !errors.As(w.RestoreErr(), &skipped) || !slices.Equal(after, before) {
					t.Errorf("safe launch: tab %q %q, RestoreErr %v, workbook %v; want the cached text unlinked, no query made",
						tab.File, tab.SQL, w.RestoreErr(), after)
				}
			default:
				wantEdited := c.cached != disk
				if tab.File != ext || w.Autosaves() || w.Unsaved() != wantEdited || !slices.Equal(after, before) || tab.CursorLine != 1 {
					t.Errorf("tab %q (autosaves %v, unsaved %v, line %d), workbook %v; want %s linked, unsaved %v, no query made",
						tab.File, w.Autosaves(), w.Unsaved(), tab.CursorLine, after, ext, wantEdited)
				}

				if wantEdited && (tab.SQL != c.cached || w.DocTitle().Title != "report — Edited") {
					t.Errorf("text %q, title %q: want the cached edits, edited", tab.SQL, w.DocTitle().Title)
				}

				if b, _ := os.ReadFile(ext); string(b) != disk {
					t.Errorf("the file changed: %q", b)
				}
			}
		})
	}
}

// TestWorkspaceRevertToFileSurvivesRelaunch: after Don't Save at the
// quit (RevertToFile), the tab row stores the file's own text, so the
// relaunch shows the file unedited and the declined edits are gone.
func TestWorkspaceRevertToFileSurvivesRelaunch(t *testing.T) {
	dir := t.TempDir()
	ext := filepath.Join(t.TempDir(), "report.sql")

	if err := os.WriteFile(ext, []byte("SELECT 'disk'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, db := openLibraryWorkspace(t, dir)

	if _, err := w.Open(ext); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 'declined'", 0, 0)
	w.RevertToFile()

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	w2, _ := openLibraryWorkspace(t, dir)
	if tab := w2.Tab(); tab.File != ext || tab.SQL != "SELECT 'disk'\n" || w2.Unsaved() {
		t.Errorf("relaunch: tab %q %q, unsaved %v; want the file's own text", tab.File, tab.SQL, w2.Unsaved())
	}
}
