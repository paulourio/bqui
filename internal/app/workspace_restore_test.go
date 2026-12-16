package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	t.Cleanup(w.Stop)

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
// document, never as a library query:
//   - a row stored clean reopens the file as it is now, even when the
//     file changed elsewhere since (its cached text is older);
//   - a row with unsaved edits shows them; when the file changed on disk
//     since they began, the restore says so and Save must ask;
//   - a safe launch (SkipOutsideFile) reads no file and shows the cached
//     text unlinked;
//   - a file that is gone still turns the cached text into a new query
//     (control).
func TestWorkspaceRestoresOutsideFile(t *testing.T) {
	const disk = "SELECT 'disk'\n"

	cases := []struct {
		name    string
		cached  string
		dirty   bool
		base    string // the file text the edits started from
		gone    bool
		safe    bool
		edits   bool // the cached text shows as unsaved edits
		changed bool // and the file changed on disk since
	}{
		{name: "unsaved edits", cached: "SELECT 'unsaved edit'", dirty: true, base: disk, edits: true},
		{name: "unsaved edits, file changed since", cached: "SELECT 'unsaved edit'", dirty: true, base: "SELECT 'older'\n", edits: true, changed: true},
		{name: "clean at quit, file changed since", cached: "SELECT 'older'\n", base: "SELECT 'older'\n"},
		{name: "cached text equal to the file", cached: disk, dirty: true, base: disk},
		{name: "safe launch", cached: "SELECT 'unsaved edit'", dirty: true, base: disk, safe: true},
		{name: "file gone", cached: "SELECT 'unsaved edit'", dirty: true, base: disk, gone: true},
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

			row := store.Tab{ID: DefaultTabID, File: ext, SQL: c.cached, CursorLine: 1, FileDirty: c.dirty, FileHash: textHash(c.base)}
			if err = db.SaveTab(t.Context(), row); err != nil {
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
				if tab.File != ext || w.Autosaves() || w.Unsaved() != c.edits || !slices.Equal(after, before) || tab.CursorLine != 1 {
					t.Errorf("tab %q (autosaves %v, unsaved %v, line %d), workbook %v; want %s linked, unsaved %v, no query made",
						tab.File, w.Autosaves(), w.Unsaved(), tab.CursorLine, after, ext, c.edits)
				}

				wantText := disk
				if c.edits {
					wantText = c.cached
				}

				if tab.SQL != wantText || c.edits && w.DocTitle().Title != "report — Edited" {
					t.Errorf("text %q, title %q: want %q", tab.SQL, w.DocTitle().Title, wantText)
				}

				var changed *FileChangedError
				if w.ChangedOnDisk() != c.changed || errors.As(w.RestoreErr(), &changed) != c.changed {
					t.Errorf("changed on disk %v, RestoreErr %v; want %v", w.ChangedOnDisk(), w.RestoreErr(), c.changed)
				}

				if b, _ := os.ReadFile(ext); string(b) != disk {
					t.Errorf("the file changed: %q", b)
				}
			}
		})
	}
}

// TestWorkspaceRestoreReadOnlyKeepsEdits: a tab restored with unsaved
// edits to a library query that turned read-only shows them editable
// (read-only, not locked). Controls: the same file restored clean is
// locked, and a safe launch shows the edits unlinked, not read-only.
func TestWorkspaceRestoreReadOnlyKeepsEdits(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any file")
	}

	seed := func(t *testing.T, edited bool) (dir, path string) {
		t.Helper()

		dir = t.TempDir()
		w, db := openLibraryWorkspace(t, dir)
		path = w.Tab().File

		if edited {
			w.Edited("SELECT 'kept'", 0, 0)
		}

		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

		// Autosave skips the read-only file: the row keeps its edits.
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}

		_ = db.Close()

		return dir, path
	}

	reopen := func(t *testing.T, dir string, safe bool) *Workspace {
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

		w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour, SkipOutsideFile: safe})
		if err != nil {
			t.Fatal(err)
		}

		return w
	}

	t.Run("edits", func(t *testing.T) {
		dir, path := seed(t, true)
		w := reopen(t, dir, false)

		if tab := w.Tab(); tab.File != path || tab.SQL != "SELECT 'kept'" || !w.Unsaved() {
			t.Fatalf("tab %q %q, unsaved %v; want the edits on %s", tab.File, tab.SQL, w.Unsaved(), path)
		}

		if a := w.Access(); a != (Access{ReadOnly: true}) {
			t.Errorf("Access = %+v, want read-only, unlocked", a)
		}
	})

	t.Run("clean", func(t *testing.T) {
		dir, _ := seed(t, false)
		w := reopen(t, dir, false)

		if a := w.Access(); a != (Access{ReadOnly: true, Locked: true}) {
			t.Errorf("Access = %+v, want locked", a)
		}
	})

	t.Run("safe launch", func(t *testing.T) {
		dir, _ := seed(t, true)
		w := reopen(t, dir, true)

		var skipped *RestoreSkippedError
		if tab := w.Tab(); tab.File != "" || tab.SQL != "SELECT 'kept'" || !errors.As(w.RestoreErr(), &skipped) {
			t.Errorf("tab %q %q, RestoreErr %v; want the edits unlinked", tab.File, tab.SQL, w.RestoreErr())
		}

		if a := w.Access(); a != (Access{}) {
			t.Errorf("Access = %+v, want none", a)
		}
	})
}

// TestWorkspaceRowRecordsUnsavedEdits: the tab row says whether its text
// held unsaved edits and which file text they started from; a save makes
// it clean again. A restore that found the file changed keeps the older
// base in the row until a save, so the next launch still warns.
func TestWorkspaceRowRecordsUnsavedEdits(t *testing.T) {
	dir := t.TempDir()
	ext := filepath.Join(t.TempDir(), "report.sql")

	if err := os.WriteFile(ext, []byte("SELECT 'disk'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, db := openLibraryWorkspace(t, dir)

	if _, err := w.Open(ext); err != nil {
		t.Fatal(err)
	}

	row := func() store.Tab {
		t.Helper()

		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}

		tab, _, err := db.Tab(t.Context(), DefaultTabID)
		if err != nil {
			t.Fatal(err)
		}

		return tab
	}

	if r := row(); r.FileDirty || r.FileHash != textHash("SELECT 'disk'\n") {
		t.Errorf("clean: %+v", r)
	}

	w.Edited("SELECT 'edit'", 0, 0)

	if r := row(); !r.FileDirty || r.FileHash != textHash("SELECT 'disk'\n") {
		t.Errorf("edited: %+v", r)
	}

	// Another editor changes the file; the relaunch warns, and the next
	// launch still would.
	if err := os.WriteFile(ext, []byte("SELECT 'newer'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	w, db = openLibraryWorkspace(t, dir)
	if !w.ChangedOnDisk() || w.Tab().SQL != "SELECT 'edit'" {
		t.Fatalf("relaunch: changed %v, text %q", w.ChangedOnDisk(), w.Tab().SQL)
	}

	if r := row(); !r.FileDirty || r.FileHash != textHash("SELECT 'disk'\n") {
		t.Errorf("after the warning: %+v, want the older base kept", r)
	}

	if err := w.Save(); err != nil {
		t.Fatal(err)
	}

	if r := row(); r.FileDirty || w.ChangedOnDisk() {
		t.Errorf("after Save: %+v, changed %v", r, w.ChangedOnDisk())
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

// TestSafeLaunchKeepsTheLink: a safe launch shows a restored outside
// file's cached edits unlinked, but its tab row stays linked to the
// file, so the next normal launch reopens the file with those edits (or
// with edits made meanwhile), and no query is made from them.
func TestSafeLaunchKeepsTheLink(t *testing.T) {
	for _, edit := range []string{"", "SELECT 'edited in safe mode'"} {
		t.Run("edit="+edit, func(t *testing.T) {
			dir := t.TempDir()
			ext := filepath.Join(t.TempDir(), "report.sql")

			if err := os.WriteFile(ext, []byte("SELECT 'disk'\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			open := func(safe bool) (*Workspace, *store.DB, *store.Library) {
				t.Helper()

				db, err := store.Open(filepath.Join(dir, "bqui.db"))
				if err != nil {
					t.Fatal(err)
				}

				lib, err := store.OpenLibrary(filepath.Join(dir, "libraries"), store.DefaultLibrary)
				if err != nil {
					t.Fatal(err)
				}

				w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour, InitialSQL: "SELECT 1", SkipOutsideFile: safe})
				if err != nil {
					t.Fatal(err)
				}

				return w, db, lib
			}

			w, db, _ := open(false)
			if _, err := w.Open(ext); err != nil {
				t.Fatal(err)
			}

			w.Edited("SELECT 'crash edits'", 0, 0)
			_ = w.Flush()
			_ = db.Close()

			w, db, _ = open(true)
			if w.Tab().File != "" || w.Tab().SQL != "SELECT 'crash edits'" {
				t.Fatalf("safe launch: tab %q %q", w.Tab().File, w.Tab().SQL)
			}

			want := "SELECT 'crash edits'"
			if edit != "" {
				w.Edited(edit, 0, 0)
				want = edit
			}

			_ = w.Flush()
			_ = db.Close()

			w, db, lib := open(false)
			defer db.Close()

			if tab := w.Tab(); tab.File != ext || tab.SQL != want || !w.Unsaved() {
				t.Errorf("next launch: tab %q %q, unsaved %v; want %s with %q", tab.File, tab.SQL, w.Unsaved(), ext, want)
			}

			_ = filepath.WalkDir(lib.Root, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if b, _ := os.ReadFile(p); strings.Contains(string(b), "edits") {
						t.Errorf("the edits were made into a query: %s", p)
					}
				}

				return nil
			})
		})
	}
}

// TestWorkspaceSaveThenEditRestoresWithoutWarning: after Save and more
// edits, a relaunch shows the edits on an unchanged file with no
// "changed on disk" warning, whatever trailing newlines the text had
// (the saved file gets one the editor text may lack).
func TestWorkspaceSaveThenEditRestoresWithoutWarning(t *testing.T) {
	for _, initial := range []string{"SELECT 1", "SELECT 1\n", "SELECT 1\n\n"} {
		t.Run(strconv.Quote(initial), func(t *testing.T) {
			dir := t.TempDir()
			ext := filepath.Join(t.TempDir(), "report.sql")

			if err := os.WriteFile(ext, []byte(initial), 0o644); err != nil {
				t.Fatal(err)
			}

			w, db := openLibraryWorkspace(t, dir)

			if _, err := w.Open(ext); err != nil {
				t.Fatal(err)
			}

			w.Edited("SELECT 'saved'", 0, 0)

			if err := w.Save(); err != nil {
				t.Fatal(err)
			}

			w.Edited("SELECT 'saved', 'then edited'", 0, 0)

			if err := w.Flush(); err != nil {
				t.Fatal(err)
			}

			_ = db.Close()

			w2, _ := openLibraryWorkspace(t, dir)
			if w2.ChangedOnDisk() || w2.RestoreErr() != nil || w2.Tab().SQL != "SELECT 'saved', 'then edited'" {
				t.Errorf("relaunch: changed %v, RestoreErr %v, text %q; want the edits, no warning",
					w2.ChangedOnDisk(), w2.RestoreErr(), w2.Tab().SQL)
			}
		})
	}
}

// TestSafeLaunchSaveAsKeepsTheNewFile: once a safe launch's unlinked
// text is saved under a new name, the tab row follows the new file, not
// the one the safe launch did not reopen: the next launch opens the
// saved-as file with its later edits and leaves the original alone.
func TestSafeLaunchSaveAsKeepsTheNewFile(t *testing.T) {
	dir := t.TempDir()
	ext := filepath.Join(t.TempDir(), "report.sql")

	if err := os.WriteFile(ext, []byte("SELECT 'disk'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	open := func(safe bool) (*Workspace, *store.DB) {
		t.Helper()

		db, err := store.Open(filepath.Join(dir, "bqui.db"))
		if err != nil {
			t.Fatal(err)
		}

		lib, err := store.OpenLibrary(filepath.Join(dir, "libraries"), store.DefaultLibrary)
		if err != nil {
			t.Fatal(err)
		}

		w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour, SkipOutsideFile: safe})
		if err != nil {
			t.Fatal(err)
		}

		return w, db
	}

	w, db := open(false)
	if _, err := w.Open(ext); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 'crash edits'", 0, 0)
	_ = w.Flush()
	_ = db.Close()

	w, db = open(true)
	other := filepath.Join(t.TempDir(), "saved-as.sql")

	if err := w.SaveAs(other, "", ""); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 'crash edits', 'more'", 0, 0)
	_ = w.Flush()
	_ = db.Close()

	w, db = open(false)
	defer db.Close()

	if tab := w.Tab(); tab.File != other || tab.SQL != "SELECT 'crash edits', 'more'" || !w.Unsaved() {
		t.Errorf("next launch: tab %q %q, unsaved %v; want %s with its later edits", tab.File, tab.SQL, w.Unsaved(), other)
	}

	if b, _ := os.ReadFile(ext); string(b) != "SELECT 'disk'\n" {
		t.Errorf("the original file changed: %q", b)
	}
}
