//go:build darwin

package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"
	"golang.org/x/sys/unix"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// lockState is what the page shows: its text and whether Monaco takes
// edits.
type lockState struct {
	ReadOnly bool   `json:"ro"`
	Text     string `json:"text"`
}

// lockProbe reads the page's lockState after running body (JavaScript
// with ed and m in scope, as ghostPage gives).
func lockProbe(t *testing.T, s *Shell, body string) lockState {
	t.Helper()

	raw := ghostPage(t, s)(body + `
  await new Promise(resolve => setTimeout(resolve, 100));
  return JSON.stringify({ro: !!ed.getOption(monaco.editor.EditorOption.readOnly), text: m.getValue()});`)

	var st lockState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatalf("page probe: %v (%s)", err, raw)
	}

	return st
}

// pageEdits are the edits a user makes on the page, each on its own:
// Format through Monaco's command (first, while the text parses),
// typing, Monaco's paste and a line command. The locked side also tries
// Fix All, which needs a lint marker to edit, so the writable control
// leaves it out.
var pageEdits = []struct{ name, js string }{
	{"format", `ed.trigger('keyboard', 'editor.action.formatDocument', {});`},
	{"type", `ed.trigger('keyboard', 'type', {text: 'x'});`},
	{"paste", `ed.trigger('keyboard', 'paste', {text: 'PASTED'});`},
	{"comment line", `ed.trigger('keyboard', 'editor.action.commentLine', {});`},
}

const fixAllEdit = `ed.trigger('keyboard', 'editor.action.codeAction', {kind: 'source.fixAll', apply: 'first'});`

// pageEditsChange runs each page edit and reports, by name, whether it
// changed the text.
func pageEditsChange(t *testing.T, s *Shell) map[string]bool {
	t.Helper()

	changed := map[string]bool{}
	prev := lockProbe(t, s, "").Text

	for _, e := range pageEdits {
		st := lockProbe(t, s, "ed.focus();\n  "+e.js+"\n  await new Promise(resolve => setTimeout(resolve, 300));")
		changed[e.name] = st.Text != prev
		prev = st.Text
	}

	return changed
}

// waitLock waits until the page's lock is want.
func waitLock(t *testing.T, s *Shell, want bool) lockState {
	t.Helper()

	var st lockState

	if !waitFor(5*time.Second, func() bool { st = lockProbe(t, s, ""); return st.ReadOnly == want }) {
		t.Fatalf("the page's lock stayed %v, want %v", st.ReadOnly, want)
	}

	return st
}

// openWait opens a library query and waits until the workspace shows it.
func openWait(t *testing.T, s *Shell, path string) {
	t.Helper()

	onMain(t, func() { s.OpenLibraryQuery(path) })

	if !waitFor(5*time.Second, func() bool { return s.Workspace.Tab().File == path }) {
		t.Fatalf("%s did not open", path)
	}

	if !s.Editor.WaitReady(10 * time.Second) {
		t.Fatal("editor not ready")
	}
}

// reportsIn waits for the editor's pending reports to reach Go.
func reportsIn(t *testing.T, s *Shell) {
	t.Helper()

	done := make(chan struct{})

	onMain(t, func() { s.afterEditorReports(func() { close(done) }) })

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("editor reports never arrived")
	}
}

// becomeKey posts the window's did-become-key notification, as coming
// back to the window does.
func becomeKey(t *testing.T, s *Shell) {
	t.Helper()

	onMain(t, func() {
		center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
		objc.Msg(center, "postNotificationName:object:", objc.String("NSWindowDidBecomeKeyNotification"), s.Window)
	})
}

func skipRoot(t *testing.T) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("root writes any file")
	}
}

func chmod(t *testing.T, path string, perm os.FileMode) {
	t.Helper()

	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
}

// TestReadOnlyLockEditor: a read-only query opens locked. No page or app
// path changes its text, the edit commands are off, the note offers Save
// As…, and reading, finding, moving and running still work. The writable
// query is the control: the same probes edit it.
func TestReadOnlyLockEditor(t *testing.T) {
	skipRoot(t)

	s, _, qs := newLibraryShell(t, "select   'a'\n", "SELECT 'b'\nFROM t\n")
	ro := qs[1].Path

	chmod(t, ro, 0o444)
	t.Cleanup(func() { _ = os.Chmod(ro, 0o644) })

	before, err := os.ReadFile(ro)
	if err != nil {
		t.Fatal(err)
	}

	info0, _ := os.Stat(ro)

	openWait(t, s, ro)
	start := waitLock(t, s, true)

	for name, changed := range pageEditsChange(t, s) {
		if changed {
			t.Errorf("%s changed a locked query", name)
		}
	}

	if st := lockProbe(t, s, "ed.focus();\n  "+fixAllEdit); st.Text != start.Text || !st.ReadOnly {
		t.Errorf("page edits changed a locked query: %q, want %q", st.Text, start.Text)
	}

	doc := s.Workspace.DocKey()
	applied := make(chan editor.EditsApplied, 1)
	cand := editor.Candidate{
		Range: lsp.Range{End: lsp.Position{Character: 6}}, Text: "SELECT",
		Edits: []editor.TextEdit{{Range: lsp.Range{End: lsp.Position{Character: 6}}, Text: "select"}},
	}

	onMain(t, func() {
		s.Editor.InsertText("inserted")
		s.Editor.AppendText("SELECT 'appended'")
		s.Editor.InsertReference("p.d.t", true)
		s.Editor.ReplaceText(doc, "SELECT 'restored'")
		s.Editor.ApplyEdits(doc, []editor.Candidate{cand}, func(r editor.EditsApplied) { applied <- r })
		s.Editor.ComposeTables([]composeTable{{Ref: "p.d.t", Label: "t"}})
		s.Compose()
		s.Editor.Format()
		s.Editor.FixAll()
		s.editCommand("undo")
	})

	select {
	case r := <-applied:
		if r.OK || r.Reason != "the editor is read-only" {
			t.Errorf("ApplyEdits = %+v, want refused as read-only", r)
		}
	case <-time.After(5 * time.Second):
		t.Error("ApplyEdits never answered")
	}

	if st := lockProbe(t, s, ""); st.Text != start.Text || !st.ReadOnly {
		t.Errorf("app edits changed a locked query: %q, want %q", st.Text, start.Text)
	}

	reportsIn(t, s)

	if tab := s.Workspace.Tab(); strings.TrimRight(tab.SQL, "\n") != strings.TrimRight(start.Text, "\n") || s.Workspace.Unsaved() {
		t.Errorf("workspace text %q (unsaved %v), want the file's", tab.SQL, s.Workspace.Unsaved())
	}

	after, _ := os.ReadFile(ro)
	info1, _ := os.Stat(ro)

	if string(after) != string(before) || !info1.ModTime().Equal(info0.ModTime()) {
		t.Errorf("the file changed: %q (mtime %v → %v)", after, info0.ModTime(), info1.ModTime())
	}

	var (
		msg                     string
		noteShown               bool
		rows                    []string
		cmds                    map[string]bool
		queryHere, queryNew     bool
		composeHere, composeNew bool
	)

	onMain(t, func() {
		msg = s.Message().Text
		noteShown, rows = s.LockNote.Visible(), s.LockNote.LinkRows()
		cmds = map[string]bool{}

		for _, id := range []string{"bqui.format", "bqui.fixAll", "bqui.compose", "bqui.insertReference"} {
			cmds[id] = s.CommandEnabled(id)
		}

		items := s.objectMenu(app.ObjectInfo{Kind: app.KindTable, Project: "p", Dataset: "d", Name: "t"}, objectMenuOptions{})
		queryHere, queryNew = enabled(menuItem(t, items, "Query in Current Query")), enabled(menuItem(t, items, "Query in New Query"))
		composeHere, composeNew = enabled(menuItem(t, items, "Compose in Current Query")), enabled(menuItem(t, items, "Compose in New Query")) == s.composeEnabled()
	})

	if !strings.Contains(msg, "read-only") {
		t.Errorf("status = %q, want the read-only note", msg)
	}

	if !noteShown || len(rows) != 1 || !strings.HasPrefix(rows[0], "Save As…") {
		t.Errorf("note shown %v, rows %q; want Save As…", noteShown, rows)
	}

	for id, on := range cmds {
		if on {
			t.Errorf("%s is enabled on a locked query", id)
		}
	}

	if queryHere || !queryNew || composeHere || !composeNew {
		t.Errorf("table menu: current query %v/%v, new query %v/%v; want only the new-query items",
			queryHere, composeHere, queryNew, composeNew)
	}

	// Still working: find, moving the cursor, running.
	found := ghostPage(t, s)(`
  ed.getAction('actions.find').run();
  await new Promise(resolve => setTimeout(resolve, 200));
  const c = ed.getContribution('editor.contrib.findController');
  return String(!!(c && c.getState().isRevealed));`)
	if found != "true" {
		t.Errorf("Find on a locked query: %s", found)
	}

	onMain(t, func() { s.Editor.GoTo(2, 1) })

	if line := ghostPage(t, s)(`await new Promise(r => setTimeout(r, 100)); return String(ed.getPosition().lineNumber);`); line != "2" {
		t.Errorf("GoTo on a locked query: line %s", line)
	}

	var prev *app.Run

	onMain(t, func() {
		prev = s.Results.Current()
		s.Editor.RequestRun(false)
	})

	if !waitFor(5*time.Second, func() bool {
		var cur *app.Run

		onMain(t, func() { cur = s.Results.Current() })

		return cur != nil && cur != prev
	}) {
		t.Error("Run on a locked query did not start")
	}

	// The control: the writable query takes the same edits.
	openWait(t, s, qs[0].Path)
	waitLock(t, s, false)

	for name, changed := range pageEditsChange(t, s) {
		if !changed {
			t.Errorf("control: %s did not change a writable query", name)
		}
	}

	onMain(t, func() { s.Editor.AppendText("SELECT 'appended'") })

	if st := lockProbe(t, s, ""); !strings.Contains(st.Text, "appended") {
		t.Errorf("AppendText did not change a writable query: %q", st.Text)
	}
}

// TestReadOnlyLockFollowsPermission: the lock follows the file's
// permission when the window becomes key. Edits made before it turned
// read-only stay editable until Discard Edits; a read-only folder locks;
// ⌘S on a locked file writes nothing.
func TestReadOnlyLockFollowsPermission(t *testing.T) {
	skipRoot(t)

	s, _, qs := newLibraryShell(t, "SELECT 'a'\n", "SELECT 'b'\n", "SELECT 'c'\n")
	b := qs[1].Path

	chmod(t, b, 0o444)
	t.Cleanup(func() { _ = os.Chmod(b, 0o644) })

	openWait(t, s, b)
	waitLock(t, s, true)

	// Made writable: unlocks in place.
	chmod(t, b, 0o644)
	becomeKey(t, s)
	waitLock(t, s, false)

	var shown bool

	onMain(t, func() { shown = s.LockNote.Visible() })

	if shown {
		t.Error("the note still shows on a writable file")
	}

	lockProbe(t, s, `ed.trigger('keyboard', 'type', {text: 'x'});`)
	reportsIn(t, s)

	if !s.Workspace.Dirty() {
		t.Fatal("typing did not edit the unlocked file")
	}

	// Made read-only with edits: stays editable, the note offers both.
	chmod(t, b, 0o444)
	becomeKey(t, s)

	var rows []string

	if !waitFor(5*time.Second, func() bool {
		onMain(t, func() { rows = s.LockNote.LinkRows() })

		return len(rows) == 2
	}) {
		t.Fatalf("note rows %q, want Save As… and Discard Edits", rows)
	}

	if !strings.HasPrefix(rows[0], "Save As…") || !strings.HasPrefix(rows[1], "Discard Edits") {
		t.Errorf("note rows %q", rows)
	}

	if st := lockProbe(t, s, ""); st.ReadOnly {
		t.Error("a read-only file with edits locked")
	}

	var title string

	onMain(t, func() { title = s.Workspace.DocTitle().Title })

	if !strings.HasSuffix(title, " — Edited") {
		t.Errorf("title %q, want the edited marker", title)
	}

	// Discard Edits: the file's text, locked.
	var asked string

	onMain(t, func() {
		s.confirm = func(message, _ string, _ ...string) int { asked = message; return appkit.AlertFirst }
		objc.Msg(s.LockNote.LinkButton(1), "performClick:", objc.Nil)
	})

	st := waitLock(t, s, true)
	_, disk, _ := store.ReadQuery(b)

	if strings.TrimRight(st.Text, "\n") != strings.TrimRight(disk, "\n") || !strings.HasPrefix(asked, "Discard your edits") {
		t.Errorf("after Discard Edits: %q (asked %q), want the file's text %q", st.Text, asked, disk)
	}

	// ⌘S on the locked file writes nothing.
	before, _ := os.ReadFile(b)

	onMain(t, func() { s.SaveNow() })

	var msg string

	if !waitFor(5*time.Second, func() bool {
		onMain(t, func() { msg = s.Message().Text })

		return strings.HasPrefix(msg, "Nothing to save")
	}) {
		t.Errorf("⌘S status %q, want Nothing to save", msg)
	}

	if after, _ := os.ReadFile(b); string(after) != string(before) {
		t.Errorf("⌘S changed the locked file: %q", after)
	}

	// Reverse: a clean writable query locks in place.
	c := qs[2].Path
	openWait(t, s, c)
	waitLock(t, s, false)
	chmod(t, c, 0o444)
	t.Cleanup(func() { _ = os.Chmod(c, 0o644) })
	becomeKey(t, s)
	waitLock(t, s, true)
	diagsFixFollowsLock(t, s)

	// A read-only folder locks a writable file, and the note says why.
	a := qs[0].Path
	chmod(t, c, 0o644)
	openWait(t, s, a)
	waitLock(t, s, false)

	wb := filepath.Dir(a)
	chmod(t, wb, 0o555)
	t.Cleanup(func() { _ = os.Chmod(wb, 0o755) })
	becomeKey(t, s)
	waitLock(t, s, true)

	var hint string

	onMain(t, func() { _, _, hint = s.LockNote.Text() })

	if !strings.Contains(hint, "folder") {
		t.Errorf("hint %q, want the folder named", hint)
	}
}

// diagsFixFollowsLock checks that the Diags pane's Fix All button agrees
// with the menu's Fix All once the lock changed in place: off while the
// file is locked.
func diagsFixFollowsLock(t *testing.T, s *Shell) {
	t.Helper()

	var button, menu, locked bool

	onMain(t, func() {
		button = objc.Send[bool](s.Diags.fixBtn, "isEnabled")
		menu = s.fixAllEnabled()
		locked = s.lockShown.Locked
	})

	if button != menu || locked && button {
		t.Errorf("Diags Fix All enabled %v, menu %v, locked %v: want them equal, off while locked", button, menu, locked)
	}
}

// TestReadOnlyLockRename: renaming a locked file in the sidebar keeps it
// locked, and the note and Monaco's message name the new file.
func TestReadOnlyLockRename(t *testing.T) {
	skipRoot(t)

	s, _, qs := newLibraryShell(t, "SELECT 'a'\n", "SELECT 'b'\n")
	b := qs[1]

	chmod(t, b.Path, 0o444)

	openWait(t, s, b.Path)
	waitLock(t, s, true)

	onMain(t, func() { s.MoveQuery(b, b.Workbook, "renamedq") })

	var title string

	if !waitFor(5*time.Second, func() bool {
		onMain(t, func() { title, _, _ = s.LockNote.Text() })

		return strings.HasPrefix(title, "renamedq")
	}) {
		t.Fatalf("note title %q, want the new name", title)
	}

	t.Cleanup(func() { _ = os.Chmod(s.Workspace.Tab().File, 0o644) })

	msg := ghostPage(t, s)(`
  await new Promise(resolve => setTimeout(resolve, 100));
  const o = ed.getOption(monaco.editor.EditorOption.readOnlyMessage);
  return (ed.getOption(monaco.editor.EditorOption.readOnly) ? 'locked ' : 'open ') + (o && o.value || '');`)
	if !strings.HasPrefix(msg, "locked renamedq") {
		t.Errorf("Monaco: %q, want locked with the new name", msg)
	}
}

// TestReadOnlyLockTelescopeInsert: Telescope's ⌘I on a locked file says
// why it inserts nothing and leaves Telescope open. The control, a
// writable file, does not show the note.
func TestReadOnlyLockTelescopeInsert(t *testing.T) {
	skipRoot(t)

	s, _, qs := newLibraryShell(t, "SELECT 'a'\n", "SELECT 'b'\n")
	b := qs[1].Path

	chmod(t, b, 0o444)
	t.Cleanup(func() { _ = os.Chmod(b, 0o644) })

	insert := func() (msg string, open bool) {
		onMain(t, func() {
			s.status("")
			s.openPicker()
			s.searchWin.insertReference()
			msg, open = s.Message().Text, s.searchWin != nil
		})

		return msg, open
	}

	openWait(t, s, b)
	waitLock(t, s, true)

	if msg, open := insert(); msg != filepath.Base(b)+" is read-only: Save As… makes an editable copy." || !open {
		t.Errorf("locked: status %q, Telescope open %v; want the read-only note, Telescope open", msg, open)
	}

	openWait(t, s, qs[0].Path)
	waitLock(t, s, false)

	if msg, _ := insert(); strings.Contains(msg, "read-only") {
		t.Errorf("writable: status %q, want no read-only note", msg)
	}
}

// TestReadOnlyLockDiscardAfterSwitch: a document opened while Discard
// Edits asks keeps its edits; the discard applies only to the document
// it was asked for.
func TestReadOnlyLockDiscardAfterSwitch(t *testing.T) {
	skipRoot(t)

	s, _, qs := newLibraryShell(t, "SELECT 'a'\n", "SELECT 'b'\n")
	b := qs[1].Path

	openWait(t, s, b)
	lockProbe(t, s, `ed.trigger('keyboard', 'type', {text: 'x'});`)
	reportsIn(t, s)
	chmod(t, b, 0o444)
	t.Cleanup(func() { _ = os.Chmod(b, 0o644) })
	becomeKey(t, s)

	if !waitFor(5*time.Second, func() bool { a := s.Workspace.Access(); return a.ReadOnly && !a.Locked }) {
		t.Fatal("the edited file did not turn read-only")
	}

	asked := make(chan struct{})

	onMain(t, func() {
		s.confirm = func(string, string, ...string) int {
			// Another document opens while the question shows.
			if _, err := s.Workspace.Switch(qs[0].Path); err != nil {
				t.Error(err)
			}

			s.Workspace.Edited("SELECT 'typed elsewhere'", 0, 0)
			close(asked)

			return appkit.AlertFirst
		}
		s.discardReadOnlyEdits()
	})

	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("Discard Edits never asked")
	}

	time.Sleep(200 * time.Millisecond)

	var text string

	onMain(t, func() { text = s.Workspace.Tab().SQL })

	if text != "SELECT 'typed elsewhere'" {
		t.Errorf("the other document's text = %q: the discard reverted it", text)
	}
}

// TestReadOnlyLockSaveAs: Save As makes an editable copy of a locked
// file; Save on a read-only file with edits saves a copy (the save panel
// answered by savePanel), and the read-only file stays as it was.
func TestReadOnlyLockSaveAs(t *testing.T) {
	skipRoot(t)

	s, _, qs := newLibraryShell(t, "SELECT 'a'\n", "SELECT 'b'\n")
	b := qs[1].Path
	dir := t.TempDir()

	chmod(t, b, 0o444)
	t.Cleanup(func() { _ = os.Chmod(b, 0o644) })

	before, _ := os.ReadFile(b)

	openWait(t, s, b)
	waitLock(t, s, true)

	copyPath := filepath.Join(dir, "copy.sql")

	var saved, shown bool

	onMain(t, func() { saved = s.SaveQueryTo(copyPath) })
	waitLock(t, s, false)
	onMain(t, func() { shown = s.LockNote.Visible() })

	if !saved || shown || s.Workspace.Tab().File != copyPath {
		t.Fatalf("Save As: saved %v, note %v, file %q", saved, shown, s.Workspace.Tab().File)
	}

	lockProbe(t, s, `ed.setPosition({lineNumber: 1, column: 1}); ed.trigger('keyboard', 'type', {text: '-- copy\n'});`)
	reportsIn(t, s)
	onMain(t, func() { s.SaveQuery() })

	if got, _ := os.ReadFile(copyPath); !strings.Contains(string(got), "-- copy") {
		t.Errorf("copy.sql = %q, want the typing saved", got)
	}

	// A read-only file with edits: Save goes to a copy.
	openWait(t, s, b)
	waitLock(t, s, true)
	chmod(t, b, 0o644)
	becomeKey(t, s)
	waitLock(t, s, false)
	lockProbe(t, s, `ed.setPosition({lineNumber: 1, column: 1}); ed.trigger('keyboard', 'type', {text: '-- kept\n'});`)
	reportsIn(t, s)
	chmod(t, b, 0o444)
	becomeKey(t, s)

	if !waitFor(5*time.Second, func() bool { return s.Workspace.Access().ReadOnly }) {
		t.Fatal("the re-check did not find the file read-only")
	}

	kept := filepath.Join(dir, "kept.sql")

	onMain(t, func() {
		s.savePanel = func(string, string, string) (string, bool) { return kept, true }
		s.SaveQuery()
	})

	if got, _ := os.ReadFile(kept); !strings.Contains(string(got), "-- kept") {
		t.Errorf("kept.sql = %q, want the edits", got)
	}

	if after, _ := os.ReadFile(b); string(after) != string(before) {
		t.Errorf("the read-only file changed: %q", after)
	}

	waitLock(t, s, false)
}

// TestReadOnlyLockRestoredEdits: a window restored with unsaved edits to
// a file that turned read-only shows them editable, with Discard Edits
// offered. The control, the same file restored clean, opens locked.
func TestReadOnlyLockRestoredEdits(t *testing.T) {
	skipRoot(t)

	for _, edited := range []bool{true, false} {
		tmp := t.TempDir()

		lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
		if err != nil {
			t.Fatal(err)
		}

		db, err := store.Open(filepath.Join(tmp, "bqui.db"))
		if err != nil {
			t.Fatal(err)
		}

		w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
		if err != nil {
			t.Fatal(err)
		}

		path := w.Tab().File
		if edited {
			w.Edited("SELECT 'kept'", 0, 0)
		}

		chmod(t, path, 0o444)
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

		if err = w.Flush(); err != nil {
			t.Fatal(err)
		}

		w, err = app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = db.Close() })

		fake := &app.FakeBackend{}

		var s *Shell

		onMain(t, func() {
			var serr error

			s, serr = NewShell(Options{
				Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w,
				SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
			})
			if serr != nil {
				t.Fatal(serr)
			}
		})

		if !s.Editor.WaitReady(10 * time.Second) {
			t.Fatal("editor not ready")
		}

		st := waitLock(t, s, !edited)

		var rows []string

		onMain(t, func() { rows = s.LockNote.LinkRows() })

		if edited && (!strings.Contains(st.Text, "SELECT 'kept'") || len(rows) != 2 || !strings.HasPrefix(rows[1], "Discard Edits")) {
			t.Errorf("restored edits: text %q, rows %q; want the edits and Discard Edits", st.Text, rows)
		}

		if !edited && len(rows) != 1 {
			t.Errorf("restored clean: rows %q, want Save As… only", rows)
		}
	}
}

// TestReadOnlyLockFinderLocked: a file locked in Finder (the user
// immutable flag) is read-only to bqui and opens locked.
func TestReadOnlyLockFinderLocked(t *testing.T) {
	skipRoot(t)

	s, _, qs := newLibraryShell(t, "SELECT 'a'\n", "SELECT 'b'\n")
	b := qs[1].Path

	if err := unix.Chflags(b, unix.UF_IMMUTABLE); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = unix.Chflags(b, 0) })

	if store.WriteDenied(b) == nil {
		t.Fatal("WriteDenied is nil for a file locked in Finder")
	}

	openWait(t, s, b)
	waitLock(t, s, true)
}
