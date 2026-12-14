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

// keyState is the shared keymap and reload state (keyboard shortcuts,
// docs/keybindings.md). Each Shell builds its own commands map so secondary
// windows never alias a.menuShell.
type keyState struct {
	keymap  app.Keymap
	missing bool // a command without a menu item was logged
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
	s.commands = make(map[string]appkit.MenuItem, len(app.Commands))

	for i := range menus {
		s.bindItems(menus[i].Items)
	}

	if !s.keys.missing {
		for _, c := range app.Commands {
			if _, ok := s.commands[c.ID]; !ok {
				slog.Default().Warn("keybindings: command has no menu item", "command", c.ID)

				s.keys.missing = true
			}
		}
	}

	return menus
}

// commandItem returns s's own menu item for command id, building s's
// command table on demand so key handling and CommandEnabled never alias
// another window's menuShell closures.
func (s *Shell) commandItem(id string) (appkit.MenuItem, bool) {
	if s.commands == nil {
		s.boundMenus()
	}

	it, ok := s.commands[id]

	return it, ok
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

		s.routeSecondaryWindow(it)
		s.commands[it.ID] = *it
	}
}

type secondaryCommandWindow interface {
	runCommand(id string)
	commandEnabled(id string) bool
}

// secondaryTarget returns the key lineage, results or inspector window if
// command id acts on it, or nil to let the editor window handle id. The
// lineage window takes only the zoom commands and bqui.vimHints; the others
// act on its editor window (App.Main).
func (s *Shell) secondaryTarget(id string) secondaryCommandWindow {
	if isZoomCommand(id) || id == "bqui.vimHints" {
		if w := s.keyLineageWindow(); w != nil {
			return w
		}
	}

	if app.ResultsWindowRole(id) == app.RoleResults {
		if w := s.keyResultsWindow(); w != nil {
			return w
		}
	}

	if app.InspectorWindowRole(id) == app.RoleInspector {
		if w := s.keyInspectorWindow(); w != nil {
			return w
		}
	}

	return nil
}

// routeSecondaryWindow makes commands that act on a key results window
// (RoleResults) or key inspector window (RoleInspector) run and validate
// against that window. Editor-window commands are disabled there by one
// central check, commandAllowed.
func (s *Shell) routeSecondaryWindow(it *appkit.MenuItem) {
	if (app.ResultsWindowRole(it.ID) != app.RoleResults && app.InspectorWindowRole(it.ID) != app.RoleInspector) ||
		it.Run == nil || it.Enabled == nil {
		return
	}

	id, run, enabled := it.ID, it.Run, it.Enabled

	it.Run = func() {
		if w := s.secondaryTarget(id); w != nil {
			w.runCommand(id)

			return
		}

		run()
	}
	it.Enabled = func() bool {
		if w := s.secondaryTarget(id); w != nil {
			return w.commandEnabled(id)
		}

		return enabled()
	}
}

// commandAllowed is the central check of every bqui command's menu item
// (objc.MenuItemGate, by the item's identifier): while a results or
// inspector window is key, the commands that act on an editor window
// (app.RoleNone) are disabled. Other items, and every item while an
// editor window is key, are left to their own validation.
func (a *App) commandAllowed(id string) bool {
	if id == "" || !app.GatedMenuID(id) {
		return true
	}

	if a.keyResultsWindow() != nil {
		return app.ResultsWindowRole(id) != app.RoleNone
	}

	if a.keyInspectorWindow() != nil {
		return app.InspectorWindowRole(id) != app.RoleNone
	}

	return true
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
	it, ok := s.commandItem(id)

	return ok && s.commandAllowed(id) && (it.Enabled == nil || it.Enabled())
}

// RunCommand runs command id's menu item as its key would, if it is
// enabled, and reports whether it ran (smoke checks).
func (s *Shell) RunCommand(id string) bool {
	it, ok := s.commandItem(id)
	if !ok || it.Run == nil || !s.CommandEnabled(id) {
		return false
	}

	it.Run()

	return true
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

	item, ok := s.commandItem(cmd)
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

	if s.unified != nil && fr == s.unified.Outline.View {
		ctx |= s.unified.keyContext()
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
// config) on a worker goroutine and applies it across every open window when
// the keymap changed. It runs at launch and on every activation, like the
// snippets.
func (a *App) reloadKeybindings() {
	if a.keys.loading {
		a.keys.again = true

		return
	}

	path := ""
	if a.opts.Config != nil {
		path = app.KeybindingsPath(a.opts.Config.UserConfigPath())
	}

	a.keys.loading = true
	tabs := app.Tabs{Lineage: a.lineageOn, VimNav: a.vimCfg.Navigation}

	go func() {
		km, warnings := app.LoadKeybindings(path, tabs)

		objc.Main(func() { // app-wide: the keymap is the App's
			a.finishKeybindingsReload(km, warnings)
		})
	}()
}

func (a *App) finishKeybindingsReload(km app.Keymap, warnings []string) {
	a.keys.loading = false
	a.keys.loads++

	if len(a.windows) == 0 {
		return
	}

	if !km.Equal(a.keys.keymap) {
		a.applyKeymap(km)
	}

	if !slices.Equal(warnings, a.keys.warnings) {
		a.keys.warnings = warnings

		for _, w := range warnings {
			slog.Default().Warn("keybindings", "warning", w)
		}

		if len(warnings) > 0 {
			if m := a.Main(); m != nil && !m.closed {
				m.warn(warnings[0])
			}
		}
	}

	if a.keys.again {
		a.keys.again = false
		a.reloadKeybindings()
	}
}

// KeybindingLoads counts finished keybindings.json loads (smoke checks).
func (s *Shell) KeybindingLoads() int { return s.keys.loads }

// applyKeymap makes km the app's keymap and updates shortcuts in the menus,
// tooltips, hints, and editors across every open window.
func (a *App) applyKeymap(km app.Keymap) {
	a.keys.keymap = km

	for _, w := range a.windows {
		w.commands = nil
	}

	a.RebuildMenus()

	sym := ""
	if sc, ok := km.MenuShortcut("bqui.run"); ok {
		sym = sc.Symbols()
	}

	for _, w := range a.windows {
		if w.closed {
			continue
		}

		for _, t := range []struct{ id, title, cmd string }{
			{"run", "Run", "bqui.run"}, {"stop", "Stop", "bqui.stop"}, {"format", "Format SQL", "bqui.format"},
		} {
			appkit.SetToolbarToolTip(w.Window, t.id, w.shortcutTip(t.title, t.cmd))
		}

		w.Workbooks.setShortcutTips()
		w.Results.SetRunShortcut(sym)
		w.Editor.SetKeybindings(km.EditorRules())
	}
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
