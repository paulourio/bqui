//go:build darwin

package smoke

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// toggleSeen is what one system toolbar toggle showed: its button's size
// (a drawn title widens the 36 pt icon button) and its tooltip, with the
// state of the pane it toggles.
type toggleSeen struct {
	ID            string
	Width, Height float64
	ToolTip       string
	Collapsed     bool
}

// toggleFocus is what the toggles and the View menu showed with the first
// responder in one place.
type toggleFocus struct {
	Focus     string // where the flow put the first responder
	Responder string // the first responder's class when the flow read the toggles
	Toggles   []toggleSeen
	ViewMenu  map[string]string // the View menu's toggle titles by action
}

// Where toolbarTogglesFlow puts the first responder. focusCollapsed is the
// editor with the inspector collapsed.
const (
	focusExplorer  = "explorer"
	focusWindow    = "window"
	focusEditor    = "editor"
	focusCollapsed = "editor, inspector collapsed"
)

// toolbarTogglesResult captures the toolbar's sidebar and inspector
// toggles while the inspector shows a table, for each place the first
// responder can be.
type toolbarTogglesResult struct {
	Err         string
	WindowClass string // the main window's class, the first responder in the window state
	Seen        []toggleFocus
	Shot        string
	// Edit is what the Edit menu did with the window as first responder.
	Edit editMenuSeen
}

// editMenuSeen is what the Edit menu did with the window as first
// responder: whether its Find and Command Palette items were enabled
// after an update, and whether Redo ran (it is run only with nothing to
// redo, so it changes nothing).
type editMenuSeen struct {
	Responder string // the first responder's class during the update
	Enabled   map[string]bool
	Redo      string // "ran", or why it did not
}

// toolbarTogglesFlow shows a table in the inspector, then validates the
// toolbar and the View menu with the first responder in the explorer, on
// the window itself (focus left a view that went away: the state in which
// the inspector toggle drew "Button" over its icon) and in the editor,
// and last with the inspector collapsed (reopened afterwards). Each state
// puts the first responder in place again right before it validates and
// reads, so nothing that takes focus meanwhile changes what is tested.
func toolbarTogglesFlow(s *ui.Shell, dir string) toolbarTogglesResult {
	var r toolbarTogglesResult

	if r.Err = showTableInInspector(s, "bigquery-public-data", "samples", "shakespeare"); r.Err != "" {
		return r
	}

	focusOn := func(focus string) {
		switch focus {
		case focusExplorer:
			objc.Msg(s.Window, "makeFirstResponder:", s.Explorer.Outline.View)
		case focusWindow:
			objc.Msg(s.Window, "makeFirstResponder:", objc.Nil)
		default:
			s.Editor.Focus()
		}

		appkit.ValidateToolbar(s.Window)
	}

	onMain(func() { r.WindowClass = objc.GoString(objc.Msg(objc.Msg(s.Window, "class"), "description")) })

	for _, focus := range []string{focusExplorer, focusWindow, focusEditor, focusCollapsed} {
		onMain(func() {
			if focus == focusCollapsed {
				objc.Msg(s.Split, "toggleInspector:", objc.Nil)
			}

			focusOn(focus)
		})
		time.Sleep(settleDelay)

		onMain(func() {
			focusOn(focus)
			layoutWindow(s.Window)

			r.Seen = append(r.Seen, toggleFocus{
				Focus: focus, Responder: firstResponderClass(s),
				Toggles: toolbarToggles(s), ViewMenu: viewMenuToggleTitles(s),
			})

			if focus == focusWindow {
				r.Shot = "toolbar-toggles.png"
				if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
					r.Shot = "✕ " + err.Error()
				}

				objc.Msg(s.Window, "makeFirstResponder:", objc.Nil)
				r.Edit = editMenuWindowFocus(s)
			}
		})
	}

	onMain(func() { objc.Msg(s.Split, "toggleInspector:", objc.Nil) })
	time.Sleep(settleDelay)

	return r
}

// firstResponderClass is the class name of the main window's first
// responder ("" for none). Main thread.
func firstResponderClass(s *ui.Shell) string {
	fr := objc.Msg(s.Window, "firstResponder")
	if fr == objc.Nil {
		return ""
	}

	return objc.GoString(objc.Msg(objc.Msg(fr, "class"), "description"))
}

// showTableInInspector expands the table's project and dataset in the
// explorer (loading them), selects the table and waits until the
// inspector shows it. It returns what went wrong, or "".
func showTableInInspector(s *ui.Shell, project, dataset, table string) string {
	m, out := s.Explorer.Model, s.Explorer.Outline

	for _, ds := range []string{"", dataset} {
		var (
			id    uint64
			found bool
		)

		onMain(func() {
			if id, found = m.Find(project, ds, ""); found {
				m.Expand(id)
				out.Expand(id, false)
			}
		})

		if !found || !waitMain(loadTimeout, func() bool { return m.Loaded(id) }) {
			return fmt.Sprintf("%s.%s not loaded (found %v)", project, ds, found)
		}
	}

	var (
		id    uint64
		found bool
	)

	onMain(func() {
		if id, found = m.Find(project, dataset, table); found {
			out.Select(id)
		}
	})

	if !found {
		return table + " not in the explorer"
	}

	if !waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == table && s.Inspector.TableLoaded() }) {
		var name string

		onMain(func() { name = s.Inspector.Current().Name })

		return fmt.Sprintf("%s selected, the inspector shows %q", table, name)
	}

	return ""
}

// toolbarToggles reads the window's system sidebar and inspector toggles.
// Main thread.
func toolbarToggles(s *ui.Shell) []toggleSeen {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))

	var out []toggleSeen

	for _, it := range objc.ArrayItems(objc.Msg(objc.Msg(s.Window, "toolbar"), "items")) {
		id := objc.GoString(objc.Msg(it, "itemIdentifier"))
		if !strings.HasPrefix(id, "NSToolbarToggle") {
			continue
		}

		pane := objc.Nil
		if len(items) > 0 {
			pane = items[0]
			if strings.Contains(id, "Inspector") {
				pane = items[len(items)-1]
			}
		}

		b := appkit.ViewBounds(objc.Msg(it, "view"))
		out = append(out, toggleSeen{
			ID: id, Width: b.Size.Width, Height: b.Size.Height,
			ToolTip:   objc.GoString(objc.Msg(it, "toolTip")),
			Collapsed: pane != objc.Nil && objc.Send[bool](pane, "isCollapsed"),
		})
	}

	return out
}

// viewMenuToggleTitles updates the menu holding Show/Hide Inspector (only that
// menu: the Edit menu's validation is not part of this check) and returns
// its sidebar and inspector items' titles by action. Main thread.
func viewMenuToggleTitles(s *ui.Shell) map[string]string {
	actions := map[objc.SEL]string{
		objc.Sel("toggleSidebar:"):   "toggleSidebar:",
		objc.Sel("toggleInspector:"): "toggleInspector:",
	}
	bar := objc.Msg(s.NSApp, "mainMenu")

	for k := range objc.Send[int64](bar, "numberOfItems") {
		sub := objc.Msg(objc.Msg(bar, "itemAtIndex:", k), "submenu")
		if sub == objc.Nil {
			continue
		}

		items := objc.ArrayItems(objc.Msg(sub, "itemArray"))
		if !slices.ContainsFunc(items, func(mi objc.ID) bool {
			return objc.Send[objc.SEL](mi, "action") == objc.Sel("toggleInspector:")
		}) {
			continue
		}

		objc.Msg(sub, "update")

		titles := map[string]string{}

		for _, mi := range items {
			if name, ok := actions[objc.Send[objc.SEL](mi, "action")]; ok {
				titles[name] = objc.GoString(objc.Msg(mi, "title"))
			}
		}

		return titles
	}

	return nil
}

// editorItems are the Edit menu's items that validate through
// Shell.EditorFocused.
var editorItems = []string{"Find…", "Find and Replace…", "Find Next", "Find Previous", "Command Palette…"}

// editMenuWindowFocus updates the Edit menu (validating its items, as
// opening it or pressing one of their keys does) and runs Redo, which goes
// through Shell.EditorFocused too. With the window as first responder both
// once aborted the app: EditorFocused sent isDescendantOf: to the window.
// Main thread.
func editMenuWindowFocus(s *ui.Shell) editMenuSeen {
	seen := editMenuSeen{Responder: firstResponderClass(s), Enabled: map[string]bool{}}

	if mi := mainMenuItem(s, "Edit", editorItems[0]); mi != objc.Nil {
		objc.Msg(objc.Msg(mi, "menu"), "update")
	}

	for _, title := range editorItems {
		if mi := mainMenuItem(s, "Edit", title); mi != objc.Nil {
			seen.Enabled[title] = objc.Send[bool](mi, "isEnabled")
		}
	}

	redo := mainMenuItem(s, "Edit", "Redo")

	switch um := objc.Msg(s.Window, "undoManager"); {
	case redo == objc.Nil:
		seen.Redo = "no Redo item"
	case um != objc.Nil && objc.Send[bool](um, "canRedo"):
		seen.Redo = "not run: the window has something to redo"
	default:
		menu := objc.Msg(redo, "menu")
		objc.Msg(menu, "performActionForItemAtIndex:", objc.Send[int64](menu, "indexOfItem:", redo))
		seen.Redo = "ran"
	}

	return seen
}

// paneWord is the Show/Hide word a toggle's tooltip and menu item use for
// a pane, from whether the pane is collapsed.
func paneWord(collapsed bool, id string) string {
	pane := "Sidebar"
	if strings.Contains(id, "Inspector") {
		pane = "Inspector"
	}

	if collapsed {
		return "Show " + pane
	}

	return "Hide " + pane
}

// toggleVerdict is one smoke check's outcome over several observations.
type toggleVerdict struct {
	ok     bool
	detail []string
}

func (v *toggleVerdict) add(ok bool, format string, args ...any) {
	v.ok = v.ok && ok
	v.detail = append(v.detail, fmt.Sprintf(format, args...))
}

// judge adds what the toggles and the View menu showed in f to the size,
// tooltip and menu verdicts. windowClass is the main window's class: the
// window state counts only if the window was first responder, and the
// collapsed state only if the inspector was collapsed.
func (f toggleFocus) judge(windowClass string, size, tip, menu *toggleVerdict) {
	switch f.Focus {
	case focusWindow:
		size.add(f.Responder == windowClass, "%s: first responder %s, want %s", f.Focus, f.Responder, windowClass)
	case focusCollapsed:
		collapsed := slices.ContainsFunc(f.Toggles, func(t toggleSeen) bool { return strings.Contains(t.ID, "Inspector") && t.Collapsed })
		menu.add(collapsed, "%s: inspector collapsed %v", f.Focus, collapsed)
	}

	if len(f.Toggles) != 2 {
		size.add(false, "%s: %d toggles, want 2", f.Focus, len(f.Toggles))
	}

	collapsed := map[string]bool{}

	for _, t := range f.Toggles {
		name := strings.TrimSuffix(strings.TrimPrefix(t.ID, "NSToolbarToggle"), "Item")
		collapsed[name] = t.Collapsed

		size.add(t.Height > 0 && t.Width <= toggleMaxAspect*t.Height, "%s/%s %gx%g", f.Focus, name, t.Width, t.Height)
		tip.add(t.ToolTip == paneWord(t.Collapsed, t.ID), "%s/%s %q", f.Focus, name, t.ToolTip)
	}

	for _, pane := range []string{"Sidebar", "Inspector"} {
		title, ok := f.ViewMenu["toggle"+pane+":"]
		menu.add(ok && title == paneWord(collapsed[pane], pane), "%s/%s %q", f.Focus, pane, title)
	}
}

// toggleMaxAspect bounds an icon-only toggle's width by its height. The
// toggles are 36×36 on macOS 27; on macOS 26 the sidebar toggle beside
// the window buttons is 34×28 and the inspector's glass button 40×36. A
// title drawn on the button ("Hide Inspector") makes it about 2.5 times
// wider than tall.
const toggleMaxAspect = 1.5

func toolbarTogglesChecks(rep *Report, r toolbarTogglesResult) {
	ok := r.Err == "" && len(r.Seen) == 4
	size, tip, menu := toggleVerdict{ok: ok}, toggleVerdict{ok: ok}, toggleVerdict{ok: ok}

	responders := make([]string, 0, len(r.Seen))
	for _, f := range r.Seen {
		f.judge(r.WindowClass, &size, &tip, &menu)
		responders = append(responders, f.Focus+"="+f.Responder)
	}

	shot := !strings.HasPrefix(r.Shot, "✕")

	rep.check("toolbar-toggles-no-title", size.ok && shot, "icon-only buttons (width ≤ 1.5 × height): %s; responders %s; %s %s",
		strings.Join(size.detail, ", "), strings.Join(responders, ", "), r.Shot, r.Err)
	rep.check("toolbar-toggles-tooltip", tip.ok, "Show/Hide tooltips following the panes: %s %s", strings.Join(tip.detail, ", "), r.Err)
	rep.check("view-menu-toggle-titles", menu.ok, "View menu Show/Hide titles: %s %s", strings.Join(menu.detail, ", "), r.Err)

	edit := r.Err == "" && r.Edit.Responder == r.WindowClass && r.Edit.Redo == "ran" && len(r.Edit.Enabled) == len(editorItems)
	for _, on := range r.Edit.Enabled {
		edit = edit && !on
	}

	rep.check("edit-menu-window-focus", edit,
		"first responder %s (want %s), the app still runs; Redo %s; enabled %v (want all %d off) %s",
		r.Edit.Responder, r.WindowClass, r.Edit.Redo, r.Edit.Enabled, len(editorItems), r.Err)

	if r.Err == "" && shot {
		rep.Screenshots = append(rep.Screenshots, r.Shot)
	}
}
