//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// savedWindow is one window of a first session: its ID and library ("":
// the default library). A window on the default library opens a query of
// its own.
type savedWindow struct {
	id, folder string
}

// restoreFixture is a database holding a first session's windows, and the
// default library they were saved with.
type restoreFixture struct {
	db      *store.DB
	libsDir string
	defLib  *store.Library
	// files are each default-library window's open query.
	files map[string]string
}

// saveSession saves wins, oldest first, as a first session would: the
// newest window comes first in State.LaunchWindows.
func saveSession(t *testing.T, wins ...savedWindow) restoreFixture {
	t.Helper()

	tmp := t.TempDir()
	f := restoreFixture{libsDir: filepath.Join(tmp, "libraries"), files: map[string]string{}}

	var err error
	// The second session's App closes defLib when it opens first.
	if f.defLib, err = store.OpenLibrary(f.libsDir, store.DefaultLibrary); err != nil {
		t.Fatal(err)
	}

	wb, err := f.defLib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if f.db, err = store.Open(filepath.Join(tmp, "bqui.db")); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = f.db.Close() })

	st, err := app.OpenState(app.StateOptions{DB: f.db})
	if err != nil {
		t.Fatal(err)
	}

	for _, w := range wins {
		lib := f.defLib
		if w.folder != "" {
			if lib, err = store.OpenFolder(w.folder); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(lib.Close)
		}

		ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: f.db, Library: lib, QueriesDir: lib.Root, TabID: w.id})
		if err != nil {
			t.Fatal(err)
		}

		if w.folder == "" {
			q, err := f.defLib.CreateQuery(wb.Name, "SELECT '"+w.id+"';\n")
			if err != nil {
				t.Fatal(err)
			}

			if _, err := ws.Open(q.Path); err != nil {
				t.Fatal(err)
			}

			f.files[w.id] = q.Path
		}

		st.Window(w.id).SetLibrary(w.folder)
		st.Window(w.id).UpdateUI(func(*store.UIState) {})

		if err := ws.Flush(); err != nil {
			t.Fatal(err)
		}
	}

	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}

	st.Close()

	return f
}

// folder makes a folder of queries under t's temp dir.
func folder(t *testing.T, name string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "other.sql"), []byte("SELECT 'folder';\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	return dir
}

// relaunch opens a second session as cmd/bqui does: the first saved
// window's library first (the default library when its folder is gone),
// then the others. set, when not nil, changes the options.
func (f restoreFixture) relaunch(t *testing.T, set func(*Options)) (*Shell, *app.State) {
	t.Helper()

	st, err := app.OpenState(app.StateOptions{DB: f.db})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(st.Close) // after the windows close, before the database

	first := st.LaunchWindows()[0]

	lib := f.defLib // the App closes it with its last window
	if first.Library != "" {
		if opened, oerr := store.OpenFolder(first.Library); oerr == nil {
			lib = opened
			t.Cleanup(f.defLib.Close) // not handed to the App
		}
	}

	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: f.db, Library: lib, QueriesDir: lib.Root, TabID: first.ID})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}
	opts := Options{
		Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: ws, State: st,
		SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"}, RestoreWindows: true,
		DefaultLibrary: func() *store.Library {
			lib, lerr := store.OpenLibrary(f.libsDir, store.DefaultLibrary)
			if lerr != nil {
				return nil
			}

			return lib
		},
	}

	if set != nil {
		set(&opts)
	}

	var s *Shell

	onMain(t, func() {
		if s, err = NewShell(opts); err != nil {
			t.Fatal(err)
		}
	})

	t.Cleanup(func() {
		onMain(t, func() {
			for _, w := range s.Windows() {
				w.Close()
			}
		})
	})

	return s, st
}

// window returns s's window with id (nil: not open).
func window(s *Shell, id string) *Shell {
	for _, w := range s.Windows() {
		if w.id == id {
			return w
		}
	}

	return nil
}

// warned reports whether w's status line warned about dir.
func warned(w *Shell, dir string) bool {
	for _, m := range w.LastMessages() {
		if m.Level == app.StatusWarning && strings.Contains(m.Text, "Could not open folder "+dir) {
			return true
		}
	}

	return false
}

// A window saved on the default library reopens there with its query,
// even when the window opened first is on a folder; that one stays on
// its folder (control).
func TestRestoreWindowsKeepsDefaultLibrary(t *testing.T) {
	repo := folder(t, "repo")
	f := saveSession(t, savedWindow{id: store.FirstWindow}, savedWindow{id: "win-2", folder: repo})
	s, st := f.relaunch(t, nil)

	onMain(t, func() {
		w := window(s, store.FirstWindow)
		if w == nil {
			t.Fatal("the default-library window did not reopen")
		}

		if root := w.Workspace.Library().Root; root != f.defLib.Root {
			t.Errorf("default-library window on %q, want %q", root, f.defLib.Root)
		}

		if file := w.Workspace.Tab().File; file != f.files[store.FirstWindow] {
			t.Errorf("default-library window shows %q, want its query %q", file, f.files[store.FirstWindow])
		}

		if saved := st.Window(store.FirstWindow).Library(); saved != "" {
			t.Errorf("default-library window saved on %q, want \"\"", saved)
		}

		if w2 := window(s, "win-2"); w2 == nil || store.CanonicalPath(w2.Workspace.Library().Root) != store.CanonicalPath(repo) {
			t.Error("the folder window did not reopen on its folder")
		}
	})
}

// A window whose folder is gone opens the default library, says so, and
// keeps the folder in its saved layout; a window whose folder exists
// opens it (control).
func TestRestoreWindowsMissingFolderKeepsSavedEntry(t *testing.T) {
	gone, kept := folder(t, "gone"), folder(t, "kept")
	f := saveSession(t,
		savedWindow{id: store.FirstWindow, folder: gone},
		savedWindow{id: "win-3", folder: kept},
		savedWindow{id: "win-2"})

	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	s, st := f.relaunch(t, nil)

	onMain(t, func() {
		w := window(s, store.FirstWindow)
		if w == nil {
			t.Fatal("the window of the missing folder did not reopen")
		}

		if root := w.Workspace.Library().Root; root != f.defLib.Root {
			t.Errorf("missing-folder window on %q, want the default library", root)
		}

		if saved := st.Window(store.FirstWindow).Library(); saved != gone {
			t.Errorf("missing-folder window saved on %q, want %q", saved, gone)
		}

		if !warned(w, gone) {
			t.Errorf("no warning naming %q: %+v", gone, w.LastMessages())
		}

		w3 := window(s, "win-3")
		if w3 == nil || store.CanonicalPath(w3.Workspace.Library().Root) != store.CanonicalPath(kept) {
			t.Fatal("the window of the existing folder did not reopen there")
		}

		if warned(w3, kept) {
			t.Error("the existing folder's window warned")
		}
	})
}

// Without a default library, a window saved on it is not restored, and
// its saved entry stays for the next launch.
func TestRestoreWindowsWithoutDefaultLibrarySkips(t *testing.T) {
	repo := folder(t, "repo")
	f := saveSession(t, savedWindow{id: store.FirstWindow}, savedWindow{id: "win-2", folder: repo})
	s, st := f.relaunch(t, func(o *Options) { o.DefaultLibrary = nil })

	onMain(t, func() {
		if window(s, store.FirstWindow) != nil {
			t.Error("a default-library window opened without the default library")
		}

		if window(s, "win-2") == nil {
			t.Error("the folder window did not reopen")
		}
	})

	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}

	again, err := app.OpenState(app.StateOptions{DB: f.db})
	if err != nil {
		t.Fatal(err)
	}

	defer again.Close()

	found := false

	for _, lw := range again.LaunchWindows() {
		found = found || lw.ID == store.FirstWindow
	}

	if !found {
		t.Errorf("the skipped window's entry is gone: %+v", again.LaunchWindows())
	}
}

// The first window, whose saved folder was gone at launch, warns and keeps
// the folder in its saved layout; without one it does not warn (control).
func TestFirstWindowMissingFolderWarns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")

	for _, missing := range []string{"", dir} {
		s, _, _ := newLibraryShellWith(t, func(o *Options) { o.MissingLibrary = missing }, "SELECT 1")

		onMain(t, func() {
			got := warned(s, dir)

			switch {
			case missing != "" && !got:
				t.Errorf("no warning naming %q: %+v", dir, s.LastMessages())
			case missing == "" && got:
				t.Error("warned without a missing folder")
			}

			if saved := s.State.Window(s.id).Library(); saved != missing {
				t.Errorf("first window saved on %q, want %q", saved, missing)
			}

			if want := missingLibraryText(dir, true); missing != "" && !hasMessage(s, want) {
				t.Errorf("want %q: %+v", want, s.LastMessages())
			}
		})
	}
}

// When the default library could not open either, the first window has
// no library and its warning says so.
func TestFirstWindowMissingFolderWithoutLibraryWarns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	fake := &app.FakeBackend{}

	onMain(t, func() {
		s, err := NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
			MissingLibrary: dir,
		})
		if err != nil {
			t.Error(err)

			return
		}

		defer s.Close()

		if s.Workspace.Library() != nil {
			t.Errorf("window on %q, want no library", s.Workspace.Library().Root)

			return
		}

		if want := missingLibraryText(dir, false); !hasMessage(s, want) {
			t.Errorf("want %q: %+v", want, s.LastMessages())
		}

		if hasMessage(s, missingLibraryText(dir, true)) {
			t.Error("the warning says the window shows the default library")
		}
	})
}

// hasMessage reports whether w's status line showed text as a warning.
func hasMessage(w *Shell, text string) bool {
	for _, m := range w.LastMessages() {
		if m.Level == app.StatusWarning && m.Text == text {
			return true
		}
	}

	return false
}
