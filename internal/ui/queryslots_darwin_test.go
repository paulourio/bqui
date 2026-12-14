//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// openQueryMenuKey returns the key equivalent and modifier mask of Query ▸
// Open Query ▸ item. Main thread.
func openQueryMenuKey(t *testing.T, s *Shell, item string) (string, uint64) {
	t.Helper()

	bar := objc.Msg(s.NSApp, "mainMenu")

	for k := range objc.Send[int64](bar, "numberOfItems") {
		query := objc.Msg(objc.Msg(bar, "itemAtIndex:", k), "submenu")
		if query == objc.Nil || objc.GoString(objc.Msg(query, "title")) != "Query" {
			continue
		}

		open := objc.Msg(query, "itemWithTitle:", objc.String("Open Query"))
		if open == objc.Nil || objc.Msg(open, "submenu") == objc.Nil {
			break
		}

		mi := objc.Msg(objc.Msg(open, "submenu"), "itemWithTitle:", objc.String(item))
		if mi == objc.Nil {
			break
		}

		return objc.GoString(objc.Msg(mi, "keyEquivalent")), objc.Send[uint64](mi, "keyEquivalentModifierMask")
	}

	t.Fatalf("no menu item Query ▸ Open Query ▸ %s", item)

	return "", 0
}

// TestQuerySlotKeys presses ⌘1 … ⌘9 through the window's keymap and checks
// which query opens and where the focus ends: the slots count the open
// query's workbook in library order, whatever the Workbooks tree shows,
// filters or has selected, and a hit moves the focus to the editor.
func TestQuerySlotKeys(t *testing.T) {
	t.Setenv(bqconfig.UserConfigEnv, "") // the defaults, whatever keybindings.json the host has

	s, lib, qs := newLibraryShell(t, "SELECT 1", "SELECT 2", "SELECT 3", "SELECT 4")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	editor := func() { s.Editor.Focus() }
	explorer := func() { s.Explorer.Outline.Focus() }
	tree := func() { s.Workbooks.Outline.Focus() }

	// press sends ⌘key with focus set by focus, and returns whether the
	// keymap consumed it, the query open afterwards and whether the
	// editor has the focus then.
	press := func(focus func(), key string) (bool, string, bool) {
		var consumed, inEditor bool

		onMain(t, func() {
			focus()
			consumed = s.handleKey(appkit.KeyEvent{Chars: key, Flags: appkit.ModCommand})
			inEditor = s.keyContext()&app.CtxEditor != 0
		})

		return consumed, openQuery(t, s), inEditor
	}

	// name shows a query path as workbook/file.
	name := func(path string) string {
		return filepath.Join(filepath.Base(filepath.Dir(path)), filepath.Base(path))
	}

	// expect presses ⌘key and checks the open query and whether the focus
	// ends in the editor: a slot with a query moves it there, an empty
	// slot (a disabled command) leaves it where it was.
	expect := func(what string, focus func(), key, want string, wantEditor bool) {
		t.Helper()

		ok, got, inEditor := press(focus, key)
		if !ok || got != want || inEditor != wantEditor {
			t.Errorf("%s: consumed %v, open %s, editor focused %v; want %s, editor focused %v",
				what, ok, name(got), inEditor, name(want), wantEditor)
		}
	}

	// enabled checks that exactly the first n slots are enabled.
	enabled := func(n int) {
		t.Helper()

		onMain(t, func() {
			for k := 1; k <= app.QuerySlots; k++ {
				item, ok := s.commandItem(app.QuerySlotCommand(k))
				if got := ok && item.Enabled != nil && item.Enabled(); got != (k <= n) {
					t.Errorf("Open Query %d enabled = %v (item %v), want %v", k, got, ok, k <= n)
				}
			}
		})
	}

	onMain(t, func() {
		for n := 1; n <= app.QuerySlots; n++ {
			key, mods := openQueryMenuKey(t, s, "Open Query "+strconv.Itoa(n))
			if key != strconv.Itoa(n) || mods != appkit.ModCommand {
				t.Errorf("Open Query %d = %q %#x, want ⌘%d", n, key, mods, n)
			}
		}

		// The Workbooks tree is built only while its tab shows.
		s.SelectSidebar(SidebarExplorer)
	})

	// The new workspace adds a query of its own to wb, after qs.
	all, _, err := lib.Queries("wb")
	if err != nil || len(all) < len(qs) || len(all) >= app.QuerySlots {
		t.Fatalf("wb holds %d queries (%v), want %d to %d", len(all), err, len(qs), app.QuerySlots-1)
	}

	enabled(len(all))

	expect("⌘2 in the editor, Explorer shown", editor, "2", qs[1].Path, true)
	expect("⌘3 in the explorer", explorer, "3", qs[2].Path, true)
	expect("⌘4 in the explorer", explorer, "4", qs[3].Path, true)
	expect("⌘1 in the editor, Explorer shown", editor, "1", qs[0].Path, true)

	// Control: the slot after the last query is consumed (it beeps) but
	// opens nothing and leaves the focus in the explorer.
	empty := strconv.Itoa(len(all) + 1)
	expect("⌘"+empty+" past the last query", explorer, empty, qs[0].Path, false)

	// A filter in the tree hides rows but leaves the slots alone.
	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.SetFilter(qs[3].Name)
	})
	expect("⌘2 in the tree under a filter", tree, "2", qs[1].Path, true)
	expect("⌘1 in the tree under a filter", tree, "1", qs[0].Path, true)
	onMain(t, func() { s.Workbooks.SetFilter("") })

	// A keybindings.json entry moves a slot; the menu shows the new key.
	onMain(t, func() {
		s.applyKeymap(userKeymap(t, `[{"key": "cmd+j", "command": "bqui.openQuery3"}]`))

		if key, mods := openQueryMenuKey(t, s, "Open Query 3"); key != "j" || mods != appkit.ModCommand {
			t.Errorf("rebound Open Query 3 = %q %#x, want ⌘J", key, mods)
		}
	})
	expect("⌘J bound to slot 3", tree, "j", qs[2].Path, true)
	onMain(t, func() { s.applyKeymap(app.DefaultKeymap(app.Tabs{Lineage: true})) })

	// The slots follow the open query's workbook, not the tree selection:
	// with a one-query workbook open and wb's row selected, ⌘2 opens
	// nothing and keeps the focus in the tree, and ⌘1 keeps the open
	// query but still moves the focus. The tree is not reloaded, so it
	// does not list the new workbook.
	other, err := lib.CreateWorkbook("other", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	solo, err := lib.CreateQuery(other.Name, "SELECT 'solo'")
	if err != nil {
		t.Fatal(err)
	}

	onMain(t, func() { s.OpenLibraryQuery(solo.Path) })

	wbRow := func() {
		tree()

		id, ok := s.Workbooks.ID(filepath.Dir(qs[0].Path))
		if !ok || !s.Workbooks.Outline.Select(id) || s.Workbooks.SelectedWorkbook() != "wb" {
			t.Errorf("could not select workbook wb (row %v, selected %q)", ok, s.Workbooks.SelectedWorkbook())
		}
	}

	expect("⌘2 in a one-query workbook", wbRow, "2", solo.Path, false)
	expect("⌘1 in a one-query workbook", wbRow, "1", solo.Path, true)
	enabled(1)

	// A query written to the folder counts at once, before any reload.
	second, err := lib.CreateQuery(other.Name, "SELECT 'second'")
	if err != nil {
		t.Fatal(err)
	}

	enabled(2)
	expect("⌘2 after a query was added on disk", tree, "2", second.Path, true)

	// keepModTime runs fn, then puts the workbook folder's time back: a
	// change the folder time does not show (a coarse clock).
	keepModTime := func(fn func()) {
		t.Helper()

		info, err := os.Stat(other.Path)
		if err != nil {
			t.Fatal(err)
		}

		fn()

		if err := os.Chtimes(other.Path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}

	write := func(name string) string {
		t.Helper()

		path := filepath.Join(other.Path, name+".sql")
		if err := os.WriteFile(path, []byte("SELECT 3\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	// A file another program writes moves the folder time: the next
	// validation reads the folder again.
	write("third")

	later := time.Now().Add(3 * time.Second)

	if err := os.Chtimes(other.Path, later, later); err != nil {
		t.Fatal(err)
	}

	enabled(3)

	// One the folder time misses is not read by menu validation (the
	// listing is cached) until bqui comes back to the front.
	var fourth string

	keepModTime(func() { fourth = write("fourth") })
	enabled(3)
	onMain(t, s.DidBecomeActive)
	enabled(4)

	// Move to Trash does not go through the Library; the slot goes anyway,
	// whatever the folder time says.
	keepModTime(func() {
		onMain(t, func() { s.TrashQuery(store.Query{Name: "fourth", Path: fourth, Workbook: other.Name}) })
	})
	enabled(3)

	// A Workbooks tree read (here a save's rebuild) shows what is on disk,
	// and the slots follow it, so both number the same queries.
	keepModTime(func() { write("fifth") })
	enabled(3)
	onMain(t, s.Workbooks.rebuild)
	enabled(4)
}

// A window with a parked query running is not reused for another folder,
// and switching its library in place drops the parked runs of the old
// library.
func TestSwitchLibraryInPlaceDropsParkedRuns(t *testing.T) {
	fake := &app.FakeBackend{Latency: 5 * time.Second}
	tmp := t.TempDir()
	lib1, err := store.OpenLibrary(filepath.Join(tmp, "lib1"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}
	wb1, err := lib1.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	q1, err := lib1.CreateQuery(wb1.Name, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	lib2, err := store.OpenLibrary(filepath.Join(tmp, "lib2"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib1, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	var (
		s       *Shell
		openErr error
	)
	onMain(t, func() {
		s, openErr = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: ws,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if openErr != nil {
			return
		}
		defer s.Close()
		s.OpenLibraryQuery(q1.Path)
		s.RunSQL("SELECT 1")
		// Park q1's active run onto an empty clean scratch tab.
		s.Workspace.New()
		s.showDocument()
		if s.canReuseForFolder() {
			t.Error("expected canReuseForFolder() == false with parked running query")
		}
		if err := s.switchLibraryInPlace(lib2); err != nil {
			t.Errorf("switchLibraryInPlace: %v", err)

			return
		}
		if len(s.ParkedRuns()) != 0 {
			t.Errorf("expected 0 parked runs after switchLibraryInPlace, got %d", len(s.ParkedRuns()))
		}
		if s.workspace().Library() != lib2 {
			t.Error("expected s.workspace() to reflect lib2 after switchLibraryInPlace")
		}
	})
	if openErr != nil {
		t.Fatal(openErr)
	}
}

// A window is busy while a running query is parked on another document.
func TestBusyCountsParkedRunningQuery(t *testing.T) {
	fake := &app.FakeBackend{Latency: 5 * time.Second}
	tmp := t.TempDir()
	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}
	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	q1, err := lib.CreateQuery(wb.Name, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	q2, err := lib.CreateQuery(wb.Name, "SELECT 2")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	var (
		s       *Shell
		openErr error
	)
	onMain(t, func() {
		s, openErr = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: ws,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if openErr != nil {
			return
		}
		defer s.Close()
		s.OpenLibraryQuery(q1.Path)
		s.RunSQL("SELECT 1")
		if !s.busy() {
			t.Error("expected busy() == true before switching queries")
		}
		// Switch to q2, parking q1's active run.
		s.OpenLibraryQuery(q2.Path)
		if s.runningQueries() != 1 || !s.busy() {
			t.Errorf("expected runningQueries()=1 and busy()=true with parked running query, got running=%d busy=%v",
				s.runningQueries(), s.busy())
		}
	})
	if openErr != nil {
		t.Fatal(openErr)
	}
}
