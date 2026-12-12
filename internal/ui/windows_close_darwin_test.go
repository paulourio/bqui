//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Closing a window whose query cannot be saved keeps the window, with the
// error, instead of dropping the edits with its tab.
func TestCloseKeepsWindowWhenSaveFails(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(20*time.Second) {
		t.Fatal("no second window")
	}

	var path string

	onMain(t, func() {
		path = w.Workspace.Tab().File
		text := "SELECT 'edited'"
		w.onEdited(Change{Doc: w.Workspace.DocKey(), Text: &text})
	})

	// The query file becomes a folder: it cannot be written.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	// A second ⌘W while the first waits for the save must not skip it.
	onMain(t, func() {
		objc.Msg(w.Window, "performClose:", objc.Nil)
		objc.Msg(w.Window, "performClose:", objc.Nil)
	})

	waitMain(t, "the save error", func() bool { return w.Message().Level == app.StatusError })
	time.Sleep(500 * time.Millisecond) // a close would have happened by now

	onMain(t, func() {
		if w.Closed() || !objc.Send[bool](w.Window, "isVisible") {
			t.Fatal("the window closed with its edits unsaved")
		}

		if m := w.Message(); !strings.HasPrefix(m.Text, "Could not save ") || !w.Results.Banner.Visible() {
			t.Errorf("bar %+v, banner %v: want the save error", m, w.Results.Banner.Visible())
		}

		if w.Workspace.Tab().SQL != "SELECT 'edited'" {
			t.Errorf("the edits went: %q", w.Workspace.Tab().SQL)
		}
	})

	// Once the file can be written, the window closes.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() { objc.Msg(w.Window, "performClose:", objc.Nil) })
	waitMain(t, "the close", w.Closed)
}

// Text typed in the last window right before it closes, still in the
// page's debounce, reaches the query file: the closed window keeps its
// editor for the quit, which collects every window's last reports
// (PrepareQuit) and then saves (Flush), as applicationWillTerminate: does.
func TestLastWindowKeepsLateTyping(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	var path string

	onMain(t, func() {
		path = s.Workspace.Tab().File
		s.Editor.AppendText("\nSELECT 'typed late'")
	})

	time.Sleep(50 * time.Millisecond) // well inside the page's debounce

	onMain(t, func() {
		if !s.shouldClose() {
			t.Fatal("the last window refused to close")
		}

		// willClose leaves the last window as it is for the quit; the
		// close itself only orders it out.
		s.willClose()
		objc.Msg(s.Window, "orderOut:", objc.Nil)
	})

	quit := make(chan struct{})

	onMain(t, func() { s.App.PrepareQuit(func() { close(quit) }) })

	select {
	case <-quit:
	case <-time.After(5 * time.Second):
		t.Fatal("the quit never collected the editor's reports")
	}

	onMain(t, func() {
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}
	})

	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "SELECT 'typed late'") {
		t.Errorf("saved file %q, %v: want the late typing", b, err)
	}
}

// Closing the last window saves its query before it asks about unsaved
// Settings edits: a failed save keeps the window and asks nothing, and
// once the save works, Cancel on the Settings prompt still keeps it.
func TestLastWindowSavesBeforeSettings(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	var (
		path   string
		asked  int
		answer = alertSecond + 1 // Cancel
	)

	onMain(t, func() {
		s.ShowPreferences()

		p := s.prefs
		if err := p.ensureWeb(); err != nil {
			t.Fatal(err)
		}

		p.confirm = func(string, string, ...string) int { asked++; return answer }
		p.dirty = true

		path = s.Workspace.Tab().File
		text := "SELECT 'edited'"
		s.onEdited(Change{Doc: s.Workspace.DocKey(), Text: &text})
	})

	// The query file becomes a folder: it cannot be written.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		if s.shouldClose() {
			t.Fatal("the last window closed with its query unsaved")
		}

		if asked != 0 {
			t.Errorf("asked about Settings %d times over a failed save", asked)
		}

		if m := s.Message(); m.Level != app.StatusError || !strings.HasPrefix(m.Text, "Could not save ") {
			t.Errorf("bar %+v: want the save error", m)
		}
	})

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		if s.shouldClose() {
			t.Error("the last window closed over unsaved Settings edits after Cancel")
		}

		if asked != 1 || s.Workspace.Unsaved() {
			t.Errorf("asked %d times, query unsaved %v; want 1 and the query saved", asked, s.Workspace.Unsaved())
		}

		answer = alertSecond // Discard

		if !s.shouldClose() || asked != 2 {
			t.Errorf("Discard: close refused or asked %d times", asked)
		}

		objc.Msg(s.prefs.window, "close")
	})

	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "SELECT 'edited'") {
		t.Errorf("saved file %q, %v: want the edits", b, err)
	}
}

// Closing the last editor window (the close button, ⌘W) closes its
// Compose questions window too: a window left open would keep the app,
// and the closed window's editor, bqls and timers, running.
func TestLastWindowClosesComposeWindow(t *testing.T) {
	s := newReleaseShell(t)
	t.Cleanup(func() { onMain(t, s.Close) })

	var cw objc.ID

	onMain(t, func() {
		if n := len(s.Windows()); n != 1 {
			t.Fatalf("%d editor windows: want the last one", n)
		}

		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.onComposeWindow(compose.Message{Op: "questions", ID: 1})

		st := s.ComposeWindow()
		if !st.Open || !objc.Send[bool](st.Window, "isVisible") {
			t.Fatalf("Compose window %+v: want it open and visible", st)
		}

		cw = st.Window
	})

	onMain(t, func() { objc.Msg(s.Window, "performClose:", objc.Nil) })

	onMain(t, func() {
		if objc.Send[bool](s.Window, "isVisible") {
			t.Error("the last editor window is still visible")
		}

		if st := s.ComposeWindow(); st.Open {
			t.Errorf("Compose window %+v: want it closed with the last editor window", st)
		}

		// The window itself may be freed: look for it among the app's
		// windows instead of messaging it.
		wins := objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "windows")
		for i := range objc.Send[uint64](wins, "count") {
			if w := objc.Msg(wins, "objectAtIndex:", i); w == cw && objc.Send[bool](w, "isVisible") {
				t.Error("the Compose window is still on screen: the app would not quit")
			}
		}
	})
}

// A window whose saved query is over the size limit at launch opens on
// an empty buffer and says it could not reopen the file, in the status
// bar and the results banner.
func TestRestoreNamesUnreadableQuery(t *testing.T) {
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	q, err := lib.CreateNamedQuery(wb.Name, "report", "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	if err = db.SaveTab(t.Context(), store.Tab{ID: app.DefaultTabID, File: q.Path, SQL: "SELECT 'stale'"}); err != nil {
		t.Fatal(err)
	}

	if err = os.Truncate(q.Path, store.MaxQueryBytes+1); err != nil {
		t.Fatal(err)
	}

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}

	onMain(t, func() {
		s, err := NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}

		if m := s.Message(); m.Level != app.StatusError || !strings.HasPrefix(m.Text, "Could not reopen") || !s.Results.Banner.Visible() {
			t.Errorf("bar %+v, banner %v: want the reopen error", m, s.Results.Banner.Visible())
		}

		if tab := s.Workspace.Tab(); tab.File != "" || tab.SQL != "" {
			t.Errorf("tab %q, %d bytes: want an empty unlinked buffer", tab.File, len(tab.SQL))
		}
	})
}
