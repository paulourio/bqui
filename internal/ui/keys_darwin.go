//go:build darwin

package ui

import (
	"log/slog"
	"slices"
	"weak"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// keyState is the main window's keymap and the menu items its commands
// run (keyboard shortcuts, docs/keybindings.md).
type keyState struct {
	keymap   app.Keymap
	commands map[string]appkit.MenuItem // by command ID, from the last menu build
	missing  bool                       // a command without a menu item was logged
	// hint is the run-blocked hint runBlocked posted, retracted when Run
	// is enabled again (the keymap may change its text in between).
	hint string

	// One load at a time: activations during a load coalesce into one
	// more load (again). warnings are the last load's, reported once.
	loading, again bool
	loads          int
	warnings       []string
}

// boundMenus returns the main menu with each command item's key
// equivalent taken from the keymap. A built-in item (Copy, Find…) loses
// its key when a user binding without "when" takes it.
func (s *Shell) boundMenus() []appkit.Menu {
	menus := s.menus()
	s.keys.commands = make(map[string]appkit.MenuItem, len(app.Commands))

	for i := range menus {
		s.bindItems(menus[i].Items)
	}

	if !s.keys.missing {
		for _, c := range app.Commands {
			if _, ok := s.keys.commands[c.ID]; !ok {
				slog.Default().Warn("keybindings: command has no menu item", "command", c.ID)

				s.keys.missing = true
			}
		}
	}

	return menus
}

// bindItems sets the key equivalents of items and their submenus from the
// keymap and records the command items.
func (s *Shell) bindItems(items []appkit.MenuItem) {
	km := s.keys.keymap

	for i := range items {
		it := &items[i]

		if it.Submenu != nil {
			s.bindItems(it.Submenu.Items)
		}

		if it.ID == "" {
			if sc, ok := app.ShortcutFromMenu(it.Key, it.Mods); ok && km.TakesKey(sc) {
				it.Key, it.Mods = "", 0
			}

			continue
		}

		it.Key, it.Mods, it.NoModifiers = "", 0, false

		if sc, ok := km.MenuShortcut(it.ID); ok {
			it.Key = sc.MenuKey()
			it.Mods = sc.Mods.AppKitMask()
			it.NoModifiers = it.Mods == 0
		}

		s.routeResultsWindow(it)
		s.keys.commands[it.ID] = *it
	}
}

// routeResultsWindow makes a RoleResults item (zoom) act on and validate
// against a key results window. It wraps only the item's closures: the
// zoom items already validate, so no item gains a target. Editor-window
// commands are disabled there by one central check, commandAllowed.
func (s *Shell) routeResultsWindow(it *appkit.MenuItem) {
	if app.ResultsWindowRole(it.ID) != app.RoleResults || it.Run == nil || it.Enabled == nil {
		return
	}

	id, run, enabled := it.ID, it.Run, it.Enabled

	it.Run = func() {
		if w := s.keyResultsWindow(); w != nil {
			w.runCommand(id)

			return
		}

		run()
	}
	it.Enabled = func() bool {
		if w := s.keyResultsWindow(); w != nil {
			return w.commandEnabled(id)
		}

		return enabled()
	}
}

// commandAllowed is the central check of every bqui command's menu item
// (objc.MenuItemGate, by the item's identifier): while a results window
// is key, the commands that act on an editor window (app.RoleNone) are
// disabled. Other items, and every item while no results window is key,
// are left to their own validation.
func (a *App) commandAllowed(id string) bool {
	if id == "" || !app.GatedMenuID(id) || a.keyResultsWindow() == nil {
		return true
	}

	return app.ResultsWindowRole(id) != app.RoleNone
}

// menuGateDepth bounds the walk from a menu item up to the submenu item
// that names its command (Query ▸ Export Results ▸ CSV…).
const menuGateDepth = 3

// gatedID is the command ID that decides item: its own identifier, else
// its parent submenu item's (Export Results' formats have none). AppKit
// gives an item without one a default identifier (its action, such as
// "invoke:"), so only IDs the gate knows count.
func gatedID(item objc.ID) string {
	for range menuGateDepth {
		if item == objc.Nil {
			break
		}

		if id := objc.GoString(objc.Msg(item, "identifier")); app.GatedMenuID(id) {
			return id
		}

		item = objc.Msg(item, "parentItem")
	}

	return ""
}

// gateMenuItems routes every menu item's validation through
// commandAllowed (NewApp). The process has one NSApp, hence one gate:
// the App that set it last (tests build several). It holds the App
// weakly, so the gate keeps no App alive; once that App is gone every
// item is allowed.
func (a *App) gateMenuItems() {
	wa := weak.Make(a)

	objc.MenuItemGate = func(item objc.ID) bool {
		owner := wa.Value()

		return owner == nil || owner.commandAllowed(gatedID(item))
	}
}

// CommandEnabled reports whether command id's menu item is enabled now,
// as the menu validates it (smoke checks).
func (s *Shell) CommandEnabled(id string) bool {
	it, ok := s.keys.commands[id]

	return ok && s.commandAllowed(id) && (it.Enabled == nil || it.Enabled())
}

// handleKey runs the command a key equivalent is bound to in the main
// window, before the focused view (Monaco, a text field) or the menus see
// it. It returns false to let AppKit handle the key as usual: unbound
// keys, and editor commands, which Monaco runs itself. A disabled command
// still consumes its key and beeps, as a disabled menu item does; Run asks
// to stop the running query first. Key repeats are consumed and ignored.
func (s *Shell) handleKey(ev appkit.KeyEvent) bool {
	cands := app.KeyCandidates(ev.Chars, ev.Unshifted, app.ModsFromFlags(ev.Flags))
	if len(cands) == 0 || !cands[0].Dispatchable() {
		return false
	}

	cmd, editor, ok := s.keys.keymap.Lookup(cands, s.keyContext())
	if !ok || editor {
		return false
	}

	item, ok := s.keys.commands[cmd]
	if !ok || item.Run == nil {
		return false
	}

	if ev.Repeat {
		return true
	}

	switch {
	case item.Enabled == nil || item.Enabled():
		item.Run()

		if item.Checked != nil {
			s.RebuildMenus() // the menu shows the new check mark
		}
	case cmd == "bqui.run" || cmd == "bqui.runStatement":
		s.runBlocked()
	default:
		appkit.Beep()
	}

	return true
}

// keyContext reports what has focus in the main window, for "when"
// clauses.
func (s *Shell) keyContext() app.Context {
	fr, ctx := focusContext(s.Window)
	if fr == objc.Nil {
		return 0
	}

	if objc.Send[bool](fr, "isDescendantOf:", s.Editor.Web.View) {
		ctx = app.CtxEditor | app.CtxTextInput
	}

	switch fr {
	case s.Explorer.Outline.View:
		ctx |= app.CtxExplorer
	case s.Workbooks.Outline.View:
		ctx |= app.CtxWorkbooks
	case s.Results.Table.View:
		ctx |= app.CtxResults
	}

	return ctx
}

// focusContext is window's first responder (Nil unless a view) and the
// "when" context any window shares: a text field or a list.
func focusContext(window objc.ID) (objc.ID, app.Context) {
	fr := objc.Msg(window, "firstResponder")
	if fr == objc.Nil || !objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSView")) {
		return objc.Nil, 0
	}

	switch {
	case objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSText")):
		return fr, app.CtxTextInput
	case objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSTableView")):
		return fr, app.CtxList
	}

	return fr, 0
}

// reloadKeybindings reads keybindings.json (next to the user's bqlang
// config) on a worker goroutine and applies it when the keymap changed.
// It runs at launch and on every activation, like the snippets.
func (s *Shell) reloadKeybindings() {
	if s.keys.loading {
		s.keys.again = true

		return
	}

	path := ""
	if s.opts.Config != nil {
		path = app.KeybindingsPath(s.opts.Config.UserConfigPath())
	}

	s.keys.loading = true
	tabs := app.Tabs{Lineage: s.lineageOn}

	go func() {
		km, warnings := app.LoadKeybindings(path, tabs)

		objc.Main(func() { // app-wide: the keymap is the App's
			s.keys.loading = false
			s.keys.loads++

			if !km.Equal(s.keys.keymap) {
				s.applyKeymap(km)
			}

			if !slices.Equal(warnings, s.keys.warnings) {
				s.keys.warnings = warnings

				for _, w := range warnings {
					slog.Default().Warn("keybindings", "warning", w)
				}

				if len(warnings) > 0 {
					s.warn(warnings[0])
				}
			}

			if s.keys.again {
				s.keys.again = false
				s.reloadKeybindings()
			}
		})
	}()
}

// KeybindingLoads counts finished keybindings.json loads (smoke checks).
func (s *Shell) KeybindingLoads() int { return s.keys.loads }

// applyKeymap makes km the main window's keymap and shows its shortcuts
// in the menus, tooltips and hints.
func (s *Shell) applyKeymap(km app.Keymap) {
	s.keys.keymap = km
	s.RebuildMenus()

	for _, t := range []struct{ id, title, cmd string }{
		{"run", "Run", "bqui.run"}, {"stop", "Stop", "bqui.stop"}, {"format", "Format SQL", "bqui.format"},
	} {
		appkit.SetToolbarToolTip(s.Window, t.id, s.shortcutTip(t.title, t.cmd))
	}

	s.Workbooks.setShortcutTips()

	sym := ""
	if sc, ok := km.MenuShortcut("bqui.run"); ok {
		sym = sc.Symbols()
	}

	s.Results.SetRunShortcut(sym)
	s.Editor.SetKeybindings(km.EditorRules())
}

// shortcutTip is a tooltip naming a command's shortcut, "Run (⌘↩)", or
// the bare title when the command has none.
func (s *Shell) shortcutTip(title, cmd string) string {
	if sc, ok := s.keys.keymap.MenuShortcut(cmd); ok {
		return title + " (" + sc.Symbols() + ")"
	}

	return title
}

// runBlockedHint explains an ignored run request.
func (s *Shell) runBlockedHint() string {
	if sc, ok := s.keys.keymap.MenuShortcut("bqui.stop"); ok {
		return "A query is running: Stop it first (" + sc.Symbols() + ")"
	}

	return "A query is running: Stop it first"
}

// Keymap returns the main window's keymap (smoke checks).
func (s *Shell) Keymap() app.Keymap { return s.keys.keymap }
