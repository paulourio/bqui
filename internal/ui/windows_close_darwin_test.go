//go:build darwin

package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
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

	onMain(t, func() { s.App.PrepareQuit(func(bool) { close(quit) }) })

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

// Copy Contents of the open query waits for the editor's reports; when the
// window closes meanwhile, the copy is dropped. The control, with the
// window open, copies the query after the same wait.
func TestClosedWindowIgnoresCopyContentsTimer(t *testing.T) {
	for _, closeIt := range []bool{false, true} {
		s, _, qs := newLibraryShell(t, "SELECT 'copy_contents_marker'")

		onMain(t, func() {
			appkit.CopyToPasteboard("copy contents sentinel")
			s.CopyQueryContents(qs[0].Path)

			if closeIt {
				s.Close()
			}
		})

		time.Sleep(time.Duration(quitFlushTimeout*float64(time.Second)) + time.Second)

		var text string

		onMain(t, func() { text = appkit.PasteboardString() })

		copied := strings.Contains(text, "copy_contents_marker")

		switch {
		case closeIt && copied:
			t.Error("Copy Contents wrote to the pasteboard after its window closed")
		case !closeIt && !copied:
			t.Errorf("open window: pasteboard %q, want the query", text)
		}
	}
}

// Run Again waits for the editor's flush; when the window closes
// meanwhile, its timer does nothing (it used to touch the closed window's
// status bar). The TestRunAgain… tests cover the open window.
func TestClosedWindowIgnoresRunAgainTimer(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 'open query'")
	ref := bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_closed"}

	var before int

	onMain(t, func() {
		before = s.BlockedRuns()
		s.RunJobAgain(ref, "SELECT 'job sql elsewhere'")
		s.Close()
	})

	time.Sleep(time.Duration(runAgainFlushWait*float64(time.Second)) + 700*time.Millisecond)

	onMain(t, func() {
		if s.runAgain.cancel != nil || s.BlockedRuns() != before {
			t.Errorf("Run Again went on in a closed window: search %v, blocked runs %d → %d",
				s.runAgain.cancel != nil, before, s.BlockedRuns())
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

// outsideFile writes a query file outside the library and returns its
// path and text.
func outsideFile(t *testing.T) (path, text string) {
	t.Helper()

	path = filepath.Join(t.TempDir(), "report.sql")
	text = "SELECT 'on disk'\n"

	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}

	return path, text
}

// editOutside opens path in s (from a library query, so at once) and
// reports an edit of it, as the editor does.
func editOutside(t *testing.T, s *Shell, path, text string) {
	t.Helper()

	onMain(t, func() {
		s.OpenQuery(path)

		if s.Workspace.Tab().File != path {
			t.Errorf("open file = %q, want %s", s.Workspace.Tab().File, path)

			return
		}

		s.onEdited(Change{Doc: s.Workspace.DocKey(), Text: &text})
	})
}

// answerWith makes s's questions answer button, counting them in asked
// (main thread).
func answerWith(s *Shell, asked *int, button int) {
	s.confirm = func(string, string, ...string) int {
		*asked++

		return button
	}
}

func fileText(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

// Closing a window on unsaved edits to a file outside the library asks
// Save / Cancel / Don't Save, once for a double ⌘W: Cancel keeps the
// window, Don't Save closes it and leaves the file, Save writes it.
func TestOutsideFileCloseAsks(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	path, orig := outsideFile(t)

	newWindow := func() *Shell {
		var w *Shell

		onMain(t, func() { w = s.NewWindow() })

		if w == nil || !w.Editor.WaitReady(20*time.Second) {
			t.Fatal("no second window")
		}

		return w
	}

	w := newWindow()
	editOutside(t, w, path, "SELECT 'edited'")

	asked := 0

	onMain(t, func() {
		answerWith(w, &asked, appkit.AlertSecond) // Cancel
		objc.Msg(w.Window, "performClose:", objc.Nil)
		objc.Msg(w.Window, "performClose:", objc.Nil)
	})

	waitMain(t, "the question", func() bool { return asked > 0 })
	time.Sleep(500 * time.Millisecond) // a close or a second question would have come

	onMain(t, func() {
		if asked != 1 || w.Closed() || !objc.Send[bool](w.Window, "isVisible") || !w.Workspace.Unsaved() {
			t.Errorf("Cancel: asked %d, closed %v, unsaved %v; want one question and the window kept", asked, w.Closed(), w.Workspace.Unsaved())
		}

		answerWith(w, &asked, appkit.AlertThird) // Don't Save
		objc.Msg(w.Window, "performClose:", objc.Nil)
	})

	waitMain(t, "the close after Don't Save", w.Closed)

	if got := fileText(t, path); got != orig {
		t.Errorf("Don't Save wrote the file: %q", got)
	}

	w = newWindow()
	editOutside(t, w, path, "SELECT 'saved'")

	onMain(t, func() {
		answerWith(w, &asked, appkit.AlertFirst) // Save
		objc.Msg(w.Window, "performClose:", objc.Nil)
	})

	waitMain(t, "the close after Save", w.Closed)

	if got := fileText(t, path); !strings.Contains(got, "SELECT 'saved'") {
		t.Errorf("Save left the file %q", got)
	}
}

// Closing the last window on unsaved edits to a file outside the
// library asks first: Cancel keeps the window and the edits, Don't Save
// closes it, and the quit that follows asks nothing more.
func TestOutsideFileLastWindowAsks(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	path, orig := outsideFile(t)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	editOutside(t, s, path, "SELECT 'edited'")

	asked := 0

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertSecond) // Cancel

		if s.shouldClose() {
			t.Error("the last window closed before asking")
		}
	})

	waitMain(t, "the question", func() bool { return asked > 0 })

	onMain(t, func() {
		if !objc.Send[bool](s.Window, "isVisible") || !s.Workspace.Unsaved() || s.closePending {
			t.Errorf("Cancel: visible %v, unsaved %v, pending %v", objc.Send[bool](s.Window, "isVisible"), s.Workspace.Unsaved(), s.closePending)
		}

		answerWith(s, &asked, appkit.AlertThird) // Don't Save

		if s.shouldClose() {
			t.Error("the last window closed before asking")
		}
	})

	// The answer closes the window again (performClose:), which the
	// second pass lets through.
	waitMain(t, "the close after Don't Save", func() bool { return asked > 1 && !objc.Send[bool](s.Window, "isVisible") })

	onMain(t, func() {
		if s.fileAsked || s.Workspace.Unsaved() || s.Workspace.Tab().SQL != orig {
			t.Errorf("Don't Save: asked flag %v, unsaved %v, text %q; want the file's text, for the tab row the quit stores", s.fileAsked, s.Workspace.Unsaved(), s.Workspace.Tab().SQL)
		}
	})

	quit := make(chan bool, 1)

	onMain(t, func() { s.App.PrepareQuit(func(ok bool) { quit <- ok }) })

	select {
	case ok := <-quit:
		if !ok || asked != 2 {
			t.Errorf("quit = %v after %d questions; want it to go on, asking nothing more", ok, asked)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the quit never answered")
	}

	if got := fileText(t, path); got != orig {
		t.Errorf("the file changed: %q", got)
	}
}

// Quitting with unsaved edits to a file outside the library asks:
// Cancel stops the quit and leaves the file, Save writes it and quits.
// A library query's edits ask nothing (the control).
func TestOutsideFileQuitAsks(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	path, orig := outsideFile(t)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	quit := func() bool {
		t.Helper()

		done := make(chan bool, 1)

		onMain(t, func() { s.App.PrepareQuit(func(ok bool) { done <- ok }) })

		select {
		case ok := <-done:
			return ok
		case <-time.After(5 * time.Second):
			t.Fatal("the quit never answered")
		}

		return false
	}

	asked := 0

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertSecond)

		text := "SELECT 'library edit'"
		s.onEdited(Change{Doc: s.Workspace.DocKey(), Text: &text})
	})

	if !quit() || asked != 0 {
		t.Errorf("library query: asked %d; want the quit to go on unasked", asked)
	}

	editOutside(t, s, path, "SELECT 'edited'")

	if quit() || asked != 1 || fileText(t, path) != orig {
		t.Errorf("Cancel: asked %d, file %q; want the quit stopped", asked, fileText(t, path))
	}

	onMain(t, func() { answerWith(s, &asked, appkit.AlertFirst) })

	if !quit() || !strings.Contains(fileText(t, path), "SELECT 'edited'") {
		t.Errorf("Save: file %q; want it written and the quit to go on", fileText(t, path))
	}
}

// Switching away from a file outside the library asks about its edits,
// after the editor's last keystrokes arrive: Cancel stays, Don't Save
// switches and leaves the file, and Save writes exactly what was on
// screen, typing still in the page's debounce included.
func TestOutsideFileSwitchAsks(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1")
	path, orig := outsideFile(t)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	editOutside(t, s, path, "SELECT 'edited'")

	asked := 0

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertSecond) // Cancel
		s.OpenLibraryQuery(qs[0].Path)
	})

	waitMain(t, "the question", func() bool { return asked > 0 })

	onMain(t, func() {
		if s.Workspace.Tab().File != path || !s.Workspace.Unsaved() {
			t.Errorf("Cancel: open %q, unsaved %v; want the edited file kept", s.Workspace.Tab().File, s.Workspace.Unsaved())
		}

		answerWith(s, &asked, appkit.AlertThird) // Don't Save
		s.OpenLibraryQuery(qs[0].Path)
	})

	waitMain(t, "the switch after Don't Save", func() bool { return s.Workspace.Tab().File == qs[0].Path })

	if got := fileText(t, path); got != orig {
		t.Errorf("Don't Save wrote the file: %q", got)
	}

	// Typing right before the switch, still in the page's debounce.
	onMain(t, func() {
		s.OpenQuery(path)
		s.Editor.AppendText("\nSELECT 'typed late'")
	})

	time.Sleep(50 * time.Millisecond) // well inside the page's debounce

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertFirst) // Save
		s.OpenLibraryQuery(qs[0].Path)
	})

	waitMain(t, "the switch after Save", func() bool { return s.Workspace.Tab().File == qs[0].Path })

	if got := fileText(t, path); !strings.Contains(got, "SELECT 'typed late'") {
		t.Errorf("Save wrote %q: want the late typing", got)
	}

	if asked != 3 {
		t.Errorf("asked %d times, want 3", asked)
	}
}

// Renaming or moving a folder saves its open queries first, but not a
// file that only Save writes: a query file in the folder that links to
// a file outside the library keeps its edits unwritten. The library
// query's edits are saved (control).
func TestOutsideFileFolderMoveLeavesIt(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1")
	target, orig := outsideFile(t)
	wb := filepath.Dir(qs[0].Path)
	link := filepath.Join(wb, "link.sql")

	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(20*time.Second) {
		t.Fatal("no second window")
	}

	onMain(t, func() {
		text := "SELECT 'library edit'"
		s.onEdited(Change{Doc: s.Workspace.DocKey(), Text: &text})
	})

	editOutside(t, w, link, "SELECT 'edited through the link'")

	onMain(t, func() { s.flushOpenUnderDir(wb) })

	if got := fileText(t, target); got != orig {
		t.Errorf("the folder move wrote the linked file: %q", got)
	}

	if got := fileText(t, qs[0].Path); !strings.Contains(got, "SELECT 'library edit'") {
		t.Errorf("the library query was not saved before the move: %q", got)
	}
}

// Don't Save leaves the edits in place until the switch succeeds: a
// switch that fails (the query went away) keeps the file's edits, still
// unsaved, as the editor shows them.
func TestOutsideFileDontSaveKeepsEditsWhenSwitchFails(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1", "SELECT 2")
	path, orig := outsideFile(t)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	editOutside(t, s, path, "SELECT 'edited'")

	if err := os.Remove(qs[1].Path); err != nil {
		t.Fatal(err)
	}

	asked := 0

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertThird) // Don't Save
		s.OpenLibraryQuery(qs[1].Path)
	})

	waitMain(t, "the question", func() bool { return asked > 0 })
	time.Sleep(200 * time.Millisecond)

	onMain(t, func() {
		if tab := s.Workspace.Tab(); tab.File != path || tab.SQL != "SELECT 'edited'" || !s.Workspace.Unsaved() {
			t.Errorf("after a failed switch: file %q, text %q, unsaved %v; want the edits kept", tab.File, tab.SQL, s.Workspace.Unsaved())
		}
	})

	if got := fileText(t, path); got != orig {
		t.Errorf("the file changed: %q", got)
	}
}

// Don't Save on the last window's close, then Cancel on the Settings
// question that follows, keeps the window with its edits, still unsaved.
func TestOutsideFileDontSaveThenSettingsCancelKeepsEdits(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	path, _ := outsideFile(t)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	editOutside(t, s, path, "SELECT 'edited'")

	asked, settingsAsked := 0, 0

	onMain(t, func() {
		s.ShowPreferences()

		p := s.prefs
		if err := p.ensureWeb(); err != nil {
			t.Error(err)

			return
		}

		p.confirm = func(string, string, ...string) int { settingsAsked++; return alertSecond + 1 } // Cancel
		p.dirty = true

		answerWith(s, &asked, appkit.AlertThird) // Don't Save

		if s.shouldClose() {
			t.Error("the last window closed before asking")
		}
	})

	waitMain(t, "the Settings question", func() bool { return settingsAsked > 0 })

	onMain(t, func() {
		if !objc.Send[bool](s.Window, "isVisible") || s.Workspace.Tab().SQL != "SELECT 'edited'" || !s.Workspace.Unsaved() {
			t.Errorf("Settings Cancel: visible %v, text %q, unsaved %v; want the window and its edits kept",
				objc.Send[bool](s.Window, "isVisible"), s.Workspace.Tab().SQL, s.Workspace.Unsaved())
		}

		s.prefs.dirty = false
		objc.Msg(s.prefs.window, "close")
	})
}

// A window that closes while its switch question is up (a nested modal
// loop) does not then switch.
func TestOutsideFileSwitchStopsOnClosedWindow(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1")
	path, _ := outsideFile(t)

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(20*time.Second) {
		t.Fatal("no second window")
	}

	editOutside(t, w, path, "SELECT 'edited'")

	asked := 0

	onMain(t, func() {
		w.confirm = func(string, string, ...string) int {
			asked++
			w.Close()

			return appkit.AlertThird // Don't Save
		}
		w.OpenLibraryQuery(qs[0].Path)
	})

	waitMain(t, "the question", func() bool { return asked > 0 })
	time.Sleep(200 * time.Millisecond)

	onMain(t, func() {
		if f := w.Workspace.Tab().File; f != path {
			t.Errorf("the closed window switched to %q", f)
		}
	})
}

// A Don't Save holds only for the text it was given: after the window
// stays (the switch failed), editing to other text and back asks again
// at the quit instead of dropping the edits unasked. The same text,
// unchanged, asks nothing more (control).
func TestOutsideFileDeclinedEditsAskAgainAfterChange(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1", "SELECT 2")
	path, _ := outsideFile(t)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	editOutside(t, s, path, "SELECT 'x'")

	if err := os.Remove(qs[1].Path); err != nil {
		t.Fatal(err)
	}

	asked := 0

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertThird) // Don't Save
		s.OpenLibraryQuery(qs[1].Path)           // fails: the window stays on the file
	})

	waitMain(t, "the question", func() bool { return asked > 0 })

	quit := func() bool {
		t.Helper()

		done := make(chan bool, 1)

		onMain(t, func() { s.App.PrepareQuit(func(ok bool) { done <- ok }) })

		select {
		case ok := <-done:
			return ok
		case <-time.After(5 * time.Second):
			t.Fatal("the quit never answered")
		}

		return false
	}

	onMain(t, func() { answerWith(s, &asked, appkit.AlertSecond) }) // Cancel from now on

	if !quit() || asked != 1 {
		t.Errorf("unchanged declined edits: asked %d, want the quit to go on unasked", asked)
	}

	onMain(t, func() {
		for _, text := range []string{"SELECT 'y'", "SELECT 'x'"} {
			s.onEdited(Change{Doc: s.Workspace.DocKey(), Text: &text})
		}
	})

	if quit() || asked != 2 {
		t.Errorf("edited to other text and back: asked %d; want the quit to ask again (and Cancel to stop it)", asked)
	}
}

// A window whose tab row links to a file outside the library reopens
// that file, linked and saved only with ⌘S, with the row's cached text
// as unsaved edits: the title says " — Edited" and no query is made.
func TestRestoreReopensOutsideFile(t *testing.T) {
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if _, err = lib.CreateNamedQuery(wb.Name, "a", "SELECT 1"); err != nil {
		t.Fatal(err)
	}

	path, orig := outsideFile(t)

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	if err = db.SaveTab(t.Context(), store.Tab{ID: app.DefaultTabID, File: path, SQL: "SELECT 'cached edit'", FileDirty: true, FileHash: textSHA(orig)}); err != nil {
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
			t.Error(err)

			return
		}

		if tab, d := s.Workspace.Tab(), s.Workspace.DocTitle(); tab.File != path || tab.SQL != "SELECT 'cached edit'" || d.Title != "report — Edited" {
			t.Errorf("tab %q %q, title %q: want %s with its cached edits, edited", tab.File, tab.SQL, d.Title, path)
		}
	})

	if names := dirNamesOf(t, filepath.Join(lib.Root, wb.Name)); len(names) != 1 {
		t.Errorf("workbook = %v: want no query made", names)
	}

	if got := fileText(t, path); got != orig {
		t.Errorf("the file changed: %q", got)
	}
}

// Don't Save at the quit leaves the tab with the file's own text, so
// the tab row the quit stores does not bring the declined edits back.
// Cancel keeps them (control).
func TestOutsideFileQuitDontSaveStoresFileText(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	path, orig := outsideFile(t)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	editOutside(t, s, path, "SELECT 'declined'")

	quit := func(button int) bool {
		t.Helper()

		asked := 0
		done := make(chan bool, 1)

		onMain(t, func() {
			answerWith(s, &asked, button)
			s.App.PrepareQuit(func(ok bool) { done <- ok })
		})

		select {
		case ok := <-done:
			return ok
		case <-time.After(5 * time.Second):
			t.Fatal("the quit never answered")
		}

		return false
	}

	if quit(appkit.AlertSecond) { // Cancel
		t.Error("Cancel let the quit go on")
	}

	onMain(t, func() {
		if s.Workspace.Tab().SQL != "SELECT 'declined'" {
			t.Errorf("Cancel dropped the edits: %q", s.Workspace.Tab().SQL)
		}
	})

	if !quit(appkit.AlertThird) { // Don't Save
		t.Error("Don't Save stopped the quit")
	}

	onMain(t, func() {
		if tab := s.Workspace.Tab(); tab.SQL != orig || s.Workspace.Unsaved() {
			t.Errorf("after Don't Save at the quit: text %q, unsaved %v; want the file's text", tab.SQL, s.Workspace.Unsaved())
		}
	})
}

func dirNamesOf(t *testing.T, dir string) []string {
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

// textSHA is the hex SHA-256 of text without trailing newlines, as tab
// rows record a file's text.
func textSHA(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimRight(text, "\n")))

	return hex.EncodeToString(sum[:])
}

// A file reopened with unsaved edits that changed on disk since they
// began says so at launch, and Save asks before replacing the newer
// file: Cancel keeps it, Save Anyway writes the edits.
func TestRestoreChangedOnDiskAsksBeforeSave(t *testing.T) {
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if _, err = lib.CreateNamedQuery(wb.Name, "a", "SELECT 1"); err != nil {
		t.Fatal(err)
	}

	path, orig := outsideFile(t)

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	row := store.Tab{ID: app.DefaultTabID, File: path, SQL: "SELECT 'my edit'", FileDirty: true, FileHash: textSHA("SELECT 'older'\n")}
	if err = db.SaveTab(t.Context(), row); err != nil {
		t.Fatal(err)
	}

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		var serr error

		s, serr = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if serr != nil {
			t.Error(serr)
		}
	})

	if s == nil {
		t.Fatal("no shell")
	}

	asked := 0

	onMain(t, func() {
		if m := s.Message(); m.Level != app.StatusWarning || !strings.Contains(m.Text, "changed on disk") {
			t.Errorf("bar %+v: want the changed-on-disk warning", m)
		}

		answerWith(s, &asked, appkit.AlertSecond) // Cancel

		if s.SaveQuery() || asked != 1 {
			t.Errorf("Cancel: saved, or asked %d times", asked)
		}
	})

	if got := fileText(t, path); got != orig {
		t.Errorf("Cancel wrote the file: %q", got)
	}

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertFirst) // Save Anyway

		if !s.SaveQuery() || s.Workspace.ChangedOnDisk() {
			t.Errorf("Save Anyway: not saved, or still marked changed")
		}
	})

	if got := fileText(t, path); !strings.Contains(got, "SELECT 'my edit'") {
		t.Errorf("Save Anyway left the file %q", got)
	}
}

// Edited text with no file (restored after a safe launch, a folder's
// first buffer) is asked about before a sidebar switch replaces it:
// Cancel keeps it, Discard switches.
func TestUnlinkedTextAsksBeforeSwitch(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1", "SELECT 2")

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	asked := 0

	onMain(t, func() {
		s.Workspace.New()
		s.showDocument()

		text := "SELECT 'recovered'"
		s.onEdited(Change{Doc: s.Workspace.DocKey(), Text: &text})

		answerWith(s, &asked, appkit.AlertSecond) // Cancel
		s.OpenLibraryQuery(qs[1].Path)
	})

	waitMain(t, "the question", func() bool { return asked > 0 })

	onMain(t, func() {
		if tab := s.Workspace.Tab(); tab.File != "" || tab.SQL != "SELECT 'recovered'" {
			t.Errorf("Cancel: tab %q %q; want the unlinked text kept", tab.File, tab.SQL)
		}

		answerWith(s, &asked, appkit.AlertThird) // Discard
		s.OpenLibraryQuery(qs[1].Path)
	})

	waitMain(t, "the switch after Discard", func() bool { return s.Workspace.Tab().File == qs[1].Path })
}

// In a window without a library, switching away from an edited file
// collects the editor's last keystrokes before asking, so Save writes
// what was on screen.
func TestNoLibrarySwitchCollectsLateTyping(t *testing.T) {
	s, a, b := newPanesShell(t, &app.FakeBackend{})

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	openOnMain(t, s, a)

	asked := 0

	onMain(t, func() { s.Editor.AppendText("\nSELECT 'edit'") })
	waitMain(t, "the first edit's report", s.Workspace.Dirty)
	onMain(t, func() { s.Editor.AppendText("\nSELECT 'typed late'") })

	time.Sleep(50 * time.Millisecond) // well inside the page's debounce

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertFirst) // Save
		s.OpenQuery(b)
	})

	waitMain(t, "the switch after Save", func() bool { return s.Workspace.Tab().File == b })

	if got := fileText(t, a); !strings.Contains(got, "SELECT 'typed late'") || asked != 1 {
		t.Errorf("saved %q after %d questions: want the late typing", got, asked)
	}
}

// Closing the last two editor windows at once still routes the survivor
// through lastWindowClose: dirty Settings TOML asks, and Cancel keeps the
// last window open.
func TestClosingLastTwoWindowsTogetherKeepsLastWindowClose(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")

	var w2 *Shell
	onMain(t, func() { w2 = w1.NewWindow() })
	if w2 == nil {
		t.Fatal("failed to open second window")
	}
	defer onMain(t, func() {
		if w1.prefs != nil {
			w1.prefs.dirty = false
			if w1.prefs.window != objc.Nil {
				objc.Msg(w1.prefs.window, "close")
			}
		}
		if !w1.Closed() {
			w1.Close()
		}
		if !w2.Closed() {
			w2.Close()
		}
	})

	var (
		asked   int
		prepErr error
	)
	onMain(t, func() {
		w1.ShowPreferences()
		p := w1.prefs
		if err := p.ensureWeb(); err != nil {
			prepErr = err

			return
		}
		p.confirm = func(string, string, ...string) int {
			asked++
			return alertSecond + 1 // Cancel
		}
		p.dirty = true

		// User presses ⌘W on both windows while afterEditorReports is in flight.
		_ = w1.shouldClose()
		_ = w2.shouldClose()
	})
	if prepErr != nil {
		t.Fatal(prepErr)
	}

	waitMain(t, "one window closed and survivor prompted", func() bool {
		return (w1.Closed() != w2.Closed()) && asked == 1
	})

	onMain(t, func() {
		if asked != 1 {
			t.Errorf("expected dirty Settings prompt once, got %d", asked)
		}
		if len(w1.Windows()) != 1 {
			t.Errorf("expected 1 surviving editor window, got %d", len(w1.Windows()))
		}
		if w1.Closed() == w2.Closed() {
			t.Errorf("expected exactly one window closed and survivor open, got w1.Closed=%v w2.Closed=%v",
				w1.Closed(), w2.Closed())
		}
		if !objc.Send[bool](w1.prefs.window, "isVisible") {
			t.Error("expected Settings window to remain visible after Cancel")
		}
	})
}

// Closing a window unbinds the unified sidebar's search keys, and the
// inspector's Close resets its preview and releases its scale shades.
func TestShellCloseUnbindsSidebarSearchAndInspectorShades(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	unbound := false
	onMain(t, func() {
		orig := s.unified.unbind
		s.unified.unbind = func() {
			unbound = true
			if orig != nil {
				orig()
			}
		}

		s.Inspector.preview.scales.shades[0] = objc.Retain(appkit.RGB(1, 0, 0, 1))
		s.Inspector.parts.pane.scales.shades[0] = objc.Retain(appkit.RGB(0, 1, 0, 1))

		s.Close()

		if !unbound {
			t.Error("expected Shell.Close() to call s.unified.Close()")
		}
		if s.Inspector.preview.scales.shades[0] != objc.Nil {
			t.Error("expected InspectorPane.Close() to release preview shades")
		}
		if s.Inspector.parts.pane.scales.shades[0] != objc.Nil {
			t.Error("expected InspectorPane.Close() to release partitions shades")
		}
	})
}

// An unlinked query has no file to autosave. Cancel must keep it intact,
// while an explicit discard must clear the recovery text on quit.
func TestUnlinkedQueryQuitAsks(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	onMain(t, func() {
		s.Workspace.New()
		s.Workspace.Edited("SELECT 2", 0, 0)

		asked := 0
		answerWith(s, &asked, appkit.AlertSecond)
		if s.confirmQuit() || asked != 1 || s.Workspace.Tab().SQL != "SELECT 2" {
			t.Fatalf("Cancel lost unlinked edits or skipped the prompt, asked %d", asked)
		}
		answerWith(s, &asked, appkit.AlertThird)
		if !s.confirmQuit() || asked != 2 || s.Workspace.Tab().SQL != "" {
			t.Fatalf("Discard did not clear unlinked edits, asked %d", asked)
		}
	})
}

// When a library query hits an in-session disk conflict or exceeds MaxQueryBytes
// on quit, confirmQuit prompts Save / Cancel / Don't Save instead of trapping
// the user with no Discard escape hatch.
func TestLibraryConflictAndOversizedQueryQuitAsks(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	onMain(t, func() {
		qPath := s.Workspace.Tab().File
		s.Workspace.Edited("SELECT 'mine'", 0, 0)
		if err := os.WriteFile(qPath, []byte("SELECT 'external'\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		asked := 0
		answerWith(s, &asked, appkit.AlertSecond) // Cancel
		if s.confirmQuit() || asked != 1 || s.Workspace.Tab().SQL != "SELECT 'mine'" {
			t.Fatalf("Cancel on conflicted quit: asked=%d sql=%q", asked, s.Workspace.Tab().SQL)
		}

		answerWith(s, &asked, appkit.AlertThird) // Don't Save
		if !s.confirmQuit() || asked != 2 || s.Workspace.Unsaved() {
			t.Fatalf("Don't Save on conflicted quit did not proceed: asked=%d unsaved=%v", asked, s.Workspace.Unsaved())
		}

		// Oversized 16 MiB buffer without trailing newline fails writeQuery with ErrTooLarge
		// and offers Cancel / Don't Save on quit.
		atCap := "SELECT '" + strings.Repeat("x", store.MaxQueryBytes-len("SELECT ''")) + "'"
		s.Workspace.Edited(atCap, 0, 0)
		asked = 0
		answerWith(s, &asked, appkit.AlertSecond) // Cancel
		if s.confirmQuit() || asked != 1 || len(s.Workspace.Tab().SQL) != store.MaxQueryBytes {
			t.Fatalf("Cancel on oversized quit: asked=%d len=%d", asked, len(s.Workspace.Tab().SQL))
		}

		answerWith(s, &asked, appkit.AlertThird) // Don't Save
		if !s.confirmQuit() || asked != 2 || s.Workspace.Unsaved() {
			t.Fatalf("Don't Save on oversized quit did not proceed: asked=%d unsaved=%v", asked, s.Workspace.Unsaved())
		}
	})
}
