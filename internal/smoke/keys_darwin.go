//go:build darwin

package smoke

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

const nsShiftKey = 1 << 17

// layoutKeyCodes maps each character of the current keyboard layout to its
// key code (built on first use, on the main thread).
var layoutKeyCodes map[string]uint16

// keyCodeFor returns the key code that types ch (lowercased) on the current
// keyboard layout; Return and F12 are fixed.
func keyCodeFor(ch string) (uint16, bool) {
	switch ch {
	case "\r":
		return kVKReturn, true
	case keyF12:
		return kVKF12, true
	}

	if layoutKeyCodes == nil {
		layoutKeyCodes = map[string]uint16{}

		for code := range uint16(maxKeyCode) {
			ev := appkit.NewKeyEvent(appkit.EventKeyDown, 0, 0, "", code)

			c := objc.GoString(objc.Msg(ev, "charactersByApplyingModifiers:", uint64(0)))
			if _, seen := layoutKeyCodes[c]; c != "" && !seen {
				layoutKeyCodes[c] = code
			}
		}
	}

	code, ok := layoutKeyCodes[strings.ToLower(ch)]

	return code, ok
}

const (
	kVKReturn  = 36
	kVKF12     = 111
	maxKeyCode = 128
	// keyF12 is F12's characters; its events carry nsFunctionKey.
	keyF12        = "\uF70F"
	nsFunctionKey = 1 << 23
)

// sendKey sends a key press (down and up) to the main window through NSApp,
// the way the keyboard does. Call on the main thread.
//
// The event carries chars and the key code that types them on the current
// layout (the VM's is Dvorak). The two must agree: a key the page does not
// handle is resent by WebKit with the layout's character for the key code,
// so a US key code would reach the menus as another shortcut (⌘S as ⌘O,
// File ▸ Open…, which runs a modal panel). Real keystrokes always agree.
func sendKey(s *ui.Shell, chars string, flags uint64) { sendKeyTo(s, s.Window, chars, flags) }

// sendKeyTo is sendKey for another of the app's windows (a results
// window).
func sendKeyTo(s *ui.Shell, window objc.ID, chars string, flags uint64) {
	code, ok := keyCodeFor(chars)
	if !ok {
		fmt.Fprintf(os.Stderr, "smoke: no key types %q on this layout\n", chars)

		return
	}

	win := objc.Send[int64](window, "windowNumber")
	for _, typ := range []uint64{nsKeyDown, nsKeyUp} {
		ev := appkit.NewKeyEvent(typ, flags, win, chars, code)
		objc.Msg(s.NSApp, "sendEvent:", ev)
	}
}

// closeStrayModal ends a modal session, sheet or panel left open by a key
// that reached the wrong command, and names it ("" when none was open), so
// later phases run with an enabled main window. Open and save panels count
// even when not modal. Main thread.
func closeStrayModal(s *ui.Shell) string {
	var open []string

	if w := objc.Msg(s.NSApp, "modalWindow"); w != objc.Nil {
		open = append(open, "modal "+objc.GoString(objc.Msg(w, "className"))+" "+objc.GoString(objc.Msg(w, "title")))
		objc.Msg(s.NSApp, "abortModal")
		objc.Msg(w, "orderOut:", objc.Nil)
	}

	if sheet := objc.Msg(s.Window, "attachedSheet"); sheet != objc.Nil {
		open = append(open, "sheet "+objc.GoString(objc.Msg(sheet, "className")))
		objc.Msg(s.Window, "endSheet:", sheet)
		objc.Msg(sheet, "orderOut:", objc.Nil)
	}

	for _, w := range objc.ArrayItems(objc.Msg(s.NSApp, "windows")) {
		if w != s.Window && objc.Send[bool](w, "isVisible") && objc.Send[bool](w, "isKindOfClass:", objc.Cls("NSSavePanel")) {
			open = append(open, "panel "+objc.GoString(objc.Msg(w, "className"))+" "+objc.GoString(objc.Msg(w, "title")))
			objc.Msg(w, "orderOut:", objc.Nil)
		}
	}

	return strings.Join(open, "; ")
}

// mainMenuItem returns the main menu's item titled item in the menu titled
// menu (nil when missing). Main thread.
func mainMenuItem(s *ui.Shell, menu, item string) objc.ID {
	bar := objc.Msg(s.NSApp, "mainMenu")

	for k := range objc.Send[int64](bar, "numberOfItems") {
		sub := objc.Msg(objc.Msg(bar, "itemAtIndex:", k), "submenu")
		if sub != objc.Nil && objc.GoString(objc.Msg(sub, "title")) == menu {
			return objc.Msg(sub, "itemWithTitle:", objc.String(item))
		}
	}

	return objc.Nil
}

// menuKey describes a menu item's key equivalent as "⇧⌘t" ("" for none,
// "missing" without the item). Main thread.
func menuKey(s *ui.Shell, menu, item string) string {
	return itemKey(mainMenuItem(s, menu, item))
}

// itemKey describes a menu item's key equivalent as "⇧⌘t" ("" for none,
// "missing" for a nil item). Main thread.
func itemKey(mi objc.ID) string {
	if mi == objc.Nil {
		return "missing"
	}

	key := objc.GoString(objc.Msg(mi, "keyEquivalent"))
	if key == "" {
		return ""
	}

	mods := objc.Send[uint64](mi, "keyEquivalentModifierMask")

	var b strings.Builder

	for _, m := range []struct {
		flag uint64
		sym  string
	}{{1 << 18, "⌃"}, {1 << 19, "⌥"}, {nsShiftKey, "⇧"}, {nsCommandKey, "⌘"}} {
		if mods&m.flag != 0 {
			b.WriteString(m.sym)
		}
	}

	return b.String() + strings.NewReplacer("\r", "↩").Replace(key)
}

// performMenu runs a main menu item as a click would. Main thread.
func performMenu(s *ui.Shell, menu, item string) bool {
	mi := mainMenuItem(s, menu, item)
	if mi == objc.Nil {
		return false
	}

	sub := objc.Msg(mi, "menu")
	objc.Msg(sub, "performActionForItemAtIndex:", objc.Send[int64](sub, "indexOfItem:", mi))

	return true
}

// keysResult captures the app-wide shortcuts: the same keys work with the
// editor or a native view focused.
type keysResult struct {
	Menus map[string]string

	EditorNewQuery, ExplorerNewQuery, EditorNewWindow bool

	Blocked, SameRun bool
	StopStatus       string

	ReferenceSQL          string
	EditorInsert          bool
	ExplorerInsert        bool
	ExplorerCopy          string
	FieldCopy             string
	Reference             string
	MenuSaved, KeySaved   bool
	MenuSaveAt, KeySaveAt time.Duration
	Stray                 string // a modal, sheet or panel left open

	Err string
}

const (
	keyWait = 2 * time.Second
	// fakeRunWait is well within a fake run's 600 ms.
	fakeRunWait = 300 * time.Millisecond
)

// keyNewQuery presses a New Query key with focus set by focus and reports
// whether another document opened.
func keyNewQuery(s *ui.Shell, focus func(), chars string, flags uint64) bool {
	var before string

	onMain(focus)
	time.Sleep(settleDelay)
	onMain(func() {
		before = s.Workspace.DocKey()
		sendKey(s, chars, flags)
	})

	return waitMain(keyWait, func() bool { return s.Workspace.DocKey() != before })
}

// keyNewWindow presses ⇧⌘N with focus in the editor and reports whether a
// window opened; it closes that window again.
func keyNewWindow(s *ui.Shell) bool {
	var before int

	onMain(func() { s.Editor.Focus() })
	time.Sleep(settleDelay)
	onMain(func() {
		before = len(s.Windows())
		sendKey(s, "N", nsShiftKey|nsCommandKey)
	})

	if !waitMain(keyWait, func() bool { return len(s.Windows()) == before+1 }) {
		return false
	}

	var w *ui.Shell

	onMain(func() { w = s.Windows()[before] })

	return w.Editor.WaitReady(editorReadyTimeout) && closeWindow(w)
}

func keysFlow(s *ui.Shell) keysResult {
	r := keysResult{Menus: map[string]string{}}

	onMain(func() {
		for _, mi := range [][2]string{
			{"File", "New Query"},
			{"Edit", "Insert Reference"},
			{"Query", "Stop"},
			{"Query", "Run"},
			{"View", "Hide Editor and Results"},
		} {
			r.Menus[mi[0]+" ▸ "+mi[1]] = menuKey(s, mi[0], mi[1])
		}
	})

	editor := func() { s.Editor.Focus() }
	explorer := func() { s.SidebarOutline().Focus() }

	r.EditorNewQuery = keyNewQuery(s, editor, "n", nsCommandKey)
	r.ExplorerNewQuery = keyNewQuery(s, explorer, "n", nsCommandKey)
	r.EditorNewWindow = keyNewWindow(s)

	keysRun(s, &r)
	keysReference(s, &r)
	keysSave(s, &r)
	onMain(func() { r.Stray = closeStrayModal(s) })

	return r
}

// keysRun presses ⌘↩ in the editor during a run (blocked, as the Run
// command is), then ⌘. (Stop, not Monaco's Quick Fix). A fake run takes
// 600 ms, so both keys follow its start at once.
func keysRun(s *ui.Shell, r *keysResult) {
	var (
		run    *app.Run
		before int
	)

	onMain(func() { s.Editor.Focus() })
	time.Sleep(settleDelay)
	onMain(func() {
		before = s.BlockedRuns()
		s.RunSQL("SELECT order_id FROM orders LIMIT 10")
		run = s.Results.Current()
		sendKey(s, "\r", nsCommandKey)
	})

	// The keymap blocks at once; Monaco's own ⌘↩ (before it) blocked
	// after a round trip through the page.
	r.Blocked = waitMain(fakeRunWait, func() bool { return s.BlockedRuns() > before })
	onMain(func() {
		r.SameRun = s.Results.Current() == run
		sendKey(s, ".", nsCommandKey)
	})

	waitMain(keyWait, func() bool {
		select {
		case <-run.Done():
			return true
		default:
			return false
		}
	})
	onMain(func() {
		r.StopStatus = s.Status()
		s.Editor.Action("hideSuggestWidget")
	})
}

// keysReference presses ⌘I with the editor, then the explorer, focused on
// a selected table, then ⌘C in the explorer and in its filter field.
func keysReference(s *ui.Shell, r *keysResult) {
	var id uint64

	m, out := s.Explorer.Model, s.Explorer.Outline

	// Earlier flows leave Workbooks in the sidebar and may fold the tree.
	onMain(func() {
		s.SelectSidebar(ui.SidebarExplorer)
		s.Explorer.SetFilter("")

		for _, ds := range []string{"", "samples"} {
			if n, _ := m.Find("bigquery-public-data", ds, ""); n != 0 {
				m.Expand(n)
				out.Expand(n, false)
			}
		}
	})
	waitMain(loadTimeout, func() bool {
		id, _ = m.Find("bigquery-public-data", "samples", "shakespeare")
		if id == 0 {
			return false
		}

		// The unified sidebar shows the table; select it there, where the
		// user clicks.
		row, ok := s.SidebarRowForNode(id)

		return ok && s.SidebarOutline().Select(row)
	})

	if id == 0 {
		r.Err = "no shakespeare table"

		return
	}

	waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == "shakespeare" })
	onMain(func() {
		r.Reference = "`bigquery-public-data.samples.shakespeare`"
		s.Editor.SetTextAt("-- refs\n", 1, 0)
		s.Editor.Focus()
	})
	time.Sleep(settleDelay)
	onMain(func() { sendKey(s, "i", nsCommandKey) })

	count := func() int { return strings.Count(s.Workspace.Tab().SQL, r.Reference) }
	r.EditorInsert = waitMain(keyWait, func() bool { return count() == 1 })

	onMain(func() {
		s.Editor.Action("hideSuggestWidget")
		s.SidebarOutline().Focus()
	})
	time.Sleep(settleDelay)
	onMain(func() { sendKey(s, "i", nsCommandKey) })

	r.ExplorerInsert = waitMain(keyWait, func() bool { return count() == 2 })
	onMain(func() { r.ReferenceSQL = s.Workspace.Tab().SQL })

	onMain(func() {
		s.SidebarOutline().Focus()
		appkit.CopyToPasteboard("before")
		sendKey(s, "c", nsCommandKey)
		r.ExplorerCopy = appkit.PasteboardString()
	})

	// Control: a text field keeps copying its text.
	search := s.SidebarHead()

	onMain(func() {
		appkit.SetString(search, "shakes")
		objc.Msg(s.Window, "makeFirstResponder:", search)
		objc.Msg(search, "selectText:", objc.Nil)
		appkit.CopyToPasteboard("before")
		sendKey(s, "c", nsCommandKey)
		r.FieldCopy = appkit.PasteboardString()
		appkit.SetString(search, "")
		s.Explorer.SetFilter("")
	})
}

// keysSave types into the open query and saves at once, through File ▸
// Save and then ⌘S: the file must hold the typed text right away, before
// the autosave would have written it.
func keysSave(s *ui.Shell, r *keysResult) {
	save := func(marker string, press func()) (bool, time.Duration) {
		q, ok := s.Workspace.CurrentQuery()
		if !ok {
			r.Err = "no open library query"

			return false, 0
		}

		var start time.Time

		onMain(func() {
			s.Bar.Clear() // the first save's "Saved" must not satisfy the second
			s.Editor.Focus()
			s.Editor.InsertText(marker)
			start = time.Now()
			press()
		})

		waitMain(keyWait, func() bool { return strings.HasPrefix(s.Message().Text, "Saved") })

		at := time.Since(start)

		_, body, err := store.ReadQuery(q.Path)
		if err != nil {
			r.Err = err.Error()
		}

		return strings.Contains(body, marker), at
	}

	r.MenuSaved, r.MenuSaveAt = save(" -- saved by menu", func() { performMenu(s, "File", "Save") })
	r.KeySaved, r.KeySaveAt = save(" -- saved by key", func() { sendKey(s, "s", nsCommandKey) })
}

func keysChecks(rep *Report, r keysResult) {
	want := map[string]string{
		"File ▸ New Query": "⌘n", "Edit ▸ Insert Reference": "⌘i", "Query ▸ Stop": "⌘.", "Query ▸ Run": "⌘↩",
		"View ▸ Hide Editor and Results": "⌃⌘e",
	}
	menus := true

	for k, v := range want {
		menus = menus && r.Menus[k] == v
	}

	rep.check("keys-menu-defaults", menus, "menus %v", r.Menus)
	rep.check("keys-editor-new-query", r.EditorNewQuery, "⌘N in the editor opened a query: %v", r.EditorNewQuery)
	rep.check("keys-explorer-new-query", r.ExplorerNewQuery, "⌘N in the explorer opened a query: %v", r.ExplorerNewQuery)
	rep.check("keys-editor-new-window", r.EditorNewWindow, "⇧⌘N in the editor opened a window (closed again): %v", r.EditorNewWindow)
	rep.check("keys-editor-run-blocked", r.Blocked && r.SameRun, "⌘↩ during a run: blocked %v, same run %v", r.Blocked, r.SameRun)
	rep.check("keys-editor-stop", strings.HasPrefix(r.StopStatus, "Cancelled"), "status after ⌘. %q", r.StopStatus)
	rep.check("keys-editor-insert-reference", r.EditorInsert, "⌘I in the editor inserted %s: %v (%q)", r.Reference, r.EditorInsert, r.ReferenceSQL)
	rep.check("keys-explorer-insert-reference", r.ExplorerInsert, "⌘I in the explorer inserted %s: %v", r.Reference, r.ExplorerInsert)
	rep.check("keys-explorer-copy", r.Reference != "" && r.ExplorerCopy == r.Reference, "⌘C in the explorer copied %q, want %q", r.ExplorerCopy, r.Reference)
	rep.check("keys-field-copy", r.FieldCopy == "shakes", "⌘C in the filter field copied %q", r.FieldCopy)
	rep.check("save-flushes-editor", r.MenuSaved && r.Err == "", "File ▸ Save wrote the typed text: %v after %v %s", r.MenuSaved, r.MenuSaveAt, r.Err)
	rep.check("keys-no-modal", r.Stray == "", "left open after the key presses: %q", r.Stray)
	rep.check("keys-editor-save", r.KeySaved && r.Err == "", "⌘S wrote the typed text: %v after %v %s", r.KeySaved, r.KeySaveAt, r.Err)
}
