//go:build darwin

package smoke

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// undoResult captures undo in the editor: Monaco's own stack under the
// app's traffic, Edit ▸ Undo and Redo, native undo in a text field,
// reopening the open query, and ⌘Z as a key event.
type undoResult struct {
	Stack struct {
		Before string `json:"before"`
		Edited string `json:"edited"`
		Undo1  string `json:"undo1"`
		Undo2  string `json:"undo2"`
	}
	StackErr string

	MenuFocused          bool
	MenuUndo, MenuRedo   string
	FieldTyped, FieldNow string
	Reopened             string
	SettingsKey          bool   // the Settings window was key
	SettingsWas          string // its field before, after typing, after ⌘Z
	SettingsTyped        string
	SettingsNow          string
	SettingsSQL          string // the query after ⌘Z in Settings (unchanged)
	PromptTyped          string // the prompt's field after typing, then after ⌘Z
	PromptNow            string
	PromptSQL            string
	KeyUndo              string
	KeyPage              int // ⌘Z presses the page saw
	KeyErr               string
	Err                  string
}

// Edit ▸ Undo and Redo run Monaco's history while the editor has focus.
const (
	undoBase  = "SELECT 1"
	undoTyped = " AS a"
)

// editMenu runs an item of the Edit menu as a click would.
func editMenu(s *ui.Shell, title string) {
	bar := objc.Msg(s.NSApp, "mainMenu")

	for k := range objc.Send[int64](bar, "numberOfItems") {
		sub := objc.Msg(objc.Msg(bar, "itemAtIndex:", k), "submenu")
		if sub == objc.Nil || objc.GoString(objc.Msg(sub, "title")) != "Edit" {
			continue
		}

		if i := objc.Send[int64](sub, "indexOfItemWithTitle:", objc.String(title)); i >= 0 {
			objc.Msg(sub, "performActionForItemAtIndex:", i)
		}

		return
	}
}

// typeInEditor sets base, then types typed at its end as the user would
// (an undoable edit), and waits for the workspace to hold the result.
func typeInEditor(s *ui.Shell, base, typed string) bool {
	onMain(func() { s.Editor.SetTextAt(base, 0, len(base)) })
	time.Sleep(settleDelay)
	onMain(func() {
		s.Editor.Focus()
		s.Editor.InsertText(typed)
	})

	return waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == base+typed })
}

// waitTabSQL waits until the workspace holds want (the caller reads what
// it holds after).
func waitTabSQL(s *ui.Shell, want string) {
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == want })
}

func undoFlow(s *ui.Shell) undoResult {
	var r undoResult

	raw, err := s.Editor.ProbeUndo(selfTestTimeout)
	if err == nil {
		err = json.Unmarshal(raw, &r.Stack)
	}

	if err != nil {
		r.StackErr = err.Error()
	}

	if !typeInEditor(s, undoBase, undoTyped) {
		r.Err = "typed text never reached the workspace"

		return r
	}

	onMain(func() {
		r.MenuFocused = s.EditorFocused()
		editMenu(s, "Undo")
	})
	waitTabSQL(s, undoBase)
	onMain(func() {
		r.MenuUndo = s.Workspace.Tab().SQL
		editMenu(s, "Redo")
	})
	waitTabSQL(s, undoBase+undoTyped)
	onMain(func() { r.MenuRedo = s.Workspace.Tab().SQL })

	undoNative(s, &r)
	undoReopen(s, &r)
	undoKey(s, &r)
	undoSettings(s, &r)
	undoPrompt(s, &r)

	// Leave clean text for the flows that follow.
	onMain(func() {
		s.Editor.SetTextAt(sqlErrorsGood, 0, 0)
		s.Workspace.Edited(sqlErrorsGood, 0, 0)
	})

	return r
}

// undoNative types into the explorer's filter field and undoes from the
// Edit menu: native text fields keep their own undo.
func undoNative(s *ui.Shell, r *undoResult) {
	field := s.Explorer.SearchField()

	// Typing and Undo run in separate passes of the event loop: the undo
	// manager closes its group for the typing at the end of a pass.
	onMain(func() {
		objc.Msg(s.Window, "makeFirstResponder:", field)
		objc.Msg(objc.Msg(s.Window, "firstResponder"), "insertText:", objc.String("zzq"))
		r.FieldTyped = objc.GoString(objc.Msg(field, "stringValue"))
	})
	time.Sleep(settleDelay)
	onMain(func() { editMenu(s, "Undo") })
	time.Sleep(settleDelay)
	onMain(func() {
		r.FieldNow = objc.GoString(objc.Msg(field, "stringValue"))

		objc.Msg(field, "setStringValue:", objc.String(""))
		s.Explorer.SetFilter("")
	})
}

// undoReopen types, opens the open query again (Workbooks ▸ Open) and
// undoes: the reopen must not wipe the undo stack.
func undoReopen(s *ui.Shell, r *undoResult) {
	q, ok := s.Workspace.CurrentQuery()
	if !ok || !typeInEditor(s, "SELECT 2", " AS b") {
		r.Reopened = "✕ no open query, or typing failed"

		return
	}

	onMain(func() { s.OpenLibraryQuery(q.Path) })
	time.Sleep(settleDelay)
	onMain(func() {
		s.Editor.Focus()
		editMenu(s, "Undo")
	})
	waitTabSQL(s, "SELECT 2")
	onMain(func() { r.Reopened = s.Workspace.Tab().SQL })
}

// Key event constants (NSEventTypeKeyDown/Up, NSEventModifierFlagCommand,
// kVK_ANSI_Z).
const (
	nsKeyDown       = 10
	nsKeyUp         = 11
	nsCommandKey    = 1 << 20
	virtualKeyZ     = 6
	keyProbeTimeout = 5 * time.Second
)

// sendCmdZ sends ⌘Z (down and up) through NSApp for window, the way the
// keyboard does: key equivalents go to the key window, then the main menu.
// Call on the main thread.
func sendCmdZ(s *ui.Shell, window objc.ID) {
	win := objc.Send[int64](window, "windowNumber")
	for _, typ := range []uint64{nsKeyDown, nsKeyUp} {
		ev := objc.Msg(objc.Cls("NSEvent"),
			"keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:",
			typ, objc.Point{}, uint64(nsCommandKey), float64(0), win, objc.Nil, objc.String("z"), objc.String("z"), false, uint16(virtualKeyZ))
		objc.Msg(s.NSApp, "sendEvent:", ev)
	}
}

// undoKey makes two undoable edits, then sends ⌘Z as a key event: exactly
// one of them is undone (the page and the Edit menu must not both act).
func undoKey(s *ui.Shell, r *undoResult) {
	if !typeInEditor(s, "SELECT 3", " AS c") {
		r.KeyErr = "typing failed"

		return
	}

	onMain(func() { s.Editor.InsertText(" x") })

	if !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == "SELECT 3 AS c x" }) {
		r.KeyErr = "second edit never reached the workspace"

		return
	}

	before := keyPresses(s)

	onMain(func() { sendCmdZ(s, s.Window) })
	waitTabSQL(s, "SELECT 3 AS c")
	time.Sleep(settleDelay) // a second undo would be reported meanwhile
	onMain(func() { r.KeyUndo = s.Workspace.Tab().SQL })
	r.KeyPage = keyPresses(s) - before
}

// undoSettings types into the Settings window's location field and
// presses ⌘Z while that window is key: the field reverts and the query in
// the main window (with an undoable edit, editor focused) is unchanged.
func undoSettings(s *ui.Shell, r *undoResult) {
	const typed = "SELECT 4 AS d"

	if !typeInEditor(s, "SELECT 4", " AS d") {
		r.SettingsSQL = "✕ typing failed"

		return
	}

	var field, win objc.ID

	onMain(func() {
		s.ShowPreferences()
		win, field = s.PreferencesWindow(), s.PreferencesField(0)
		objc.Msg(win, "makeKeyAndOrderFront:", objc.Nil)
		r.SettingsWas = objc.GoString(objc.Msg(field, "stringValue"))
		objc.Msg(win, "makeFirstResponder:", field)
		objc.Msg(objc.Msg(win, "firstResponder"), "insertText:", objc.String("zzq"))
		r.SettingsTyped = objc.GoString(objc.Msg(field, "stringValue"))
		r.SettingsKey = objc.Msg(s.NSApp, "keyWindow") == win
	})
	time.Sleep(settleDelay)
	onMain(func() { sendCmdZ(s, win) })
	time.Sleep(settleDelay)
	time.Sleep(settleDelay) // a Monaco undo would be reported by now
	onMain(func() {
		r.SettingsNow = objc.GoString(objc.Msg(field, "stringValue"))
		r.SettingsSQL = s.Workspace.Tab().SQL

		objc.Msg(field, "setStringValue:", objc.String(r.SettingsWas))
		objc.Msg(win, "orderOut:", objc.Nil)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.Focus()
	})

	if r.SettingsSQL != typed {
		r.SettingsSQL += " (want " + typed + ")"
	}
}

// undoPrompt runs a real prompt (the rename dialog's NSAlert), types into
// its field and presses ⌘Z: the field reverts while the alert is modal,
// and the query in the main window is unchanged.
func undoPrompt(s *ui.Shell, r *undoResult) {
	if !typeInEditor(s, "SELECT 5", " AS e") {
		r.PromptSQL = "✕ typing failed"

		return
	}

	onMain(func() {
		appkit.PromptSteps("abc",
			func(window, field objc.ID) {
				objc.Msg(objc.Msg(window, "firstResponder"), "insertText:", objc.String("zzq"))
				r.PromptTyped = objc.GoString(objc.Msg(field, "stringValue"))
			},
			func(window, _ objc.ID) { sendCmdZ(s, window) },
			func(_, field objc.ID) { r.PromptNow = objc.GoString(objc.Msg(field, "stringValue")) },
		)
	})
	time.Sleep(settleDelay)
	onMain(func() { r.PromptSQL = s.Workspace.Tab().SQL })
}

func keyPresses(s *ui.Shell) int {
	var k struct {
		CmdZ int `json:"cmdZ"`
	}

	if raw, err := s.Editor.ProbeKeys(keyProbeTimeout); err == nil {
		_ = json.Unmarshal(raw, &k)
	}

	return k.CmdZ
}

func undoChecks(rep *Report, r undoResult) {
	st := r.Stack
	rep.check("editor-undo-stack", r.StackErr == "" && st.Edited == st.Before+"ABC" && st.Undo1 == st.Before+"AB" && st.Undo2 == st.Before+"A",
		"before %q edited %q, undo %q then %q %s", st.Before, st.Edited, st.Undo1, st.Undo2, r.StackErr)
	rep.check("edit-menu-undo", r.Err == "" && r.MenuFocused && r.MenuUndo == undoBase && r.MenuRedo == undoBase+undoTyped,
		"editor focused %v; after Undo %q, after Redo %q %s", r.MenuFocused, r.MenuUndo, r.MenuRedo, r.Err)
	rep.check("edit-menu-undo-native", r.FieldTyped == "zzq" && r.FieldNow == "",
		"filter field %q, after Undo %q", r.FieldTyped, r.FieldNow)
	rep.check("editor-reopen-keeps-undo", r.Reopened == "SELECT 2", "after reopening and Undo: %q", r.Reopened)
	rep.check("editor-key-undo", r.KeyErr == "" && r.KeyUndo == "SELECT 3 AS c",
		"after ⌘Z on two edits: %q, want exactly one undone (the page saw %d ⌘Z) %s", r.KeyUndo, r.KeyPage, r.KeyErr)
	rep.check("edit-undo-settings", r.SettingsKey && strings.Contains(r.SettingsTyped, "zzq") && r.SettingsNow == r.SettingsWas && r.SettingsSQL == "SELECT 4 AS d",
		"Settings key %v; field %q → %q, after ⌘Z %q; query %q", r.SettingsKey, r.SettingsWas, r.SettingsTyped, r.SettingsNow, r.SettingsSQL)
	rep.check("edit-undo-prompt", r.PromptTyped == "zzq" && r.PromptNow == "abc" && r.PromptSQL == "SELECT 5 AS e",
		"prompt field %q, after ⌘Z %q; query %q", r.PromptTyped, r.PromptNow, r.PromptSQL)
}
