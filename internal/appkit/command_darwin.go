//go:build darwin

package appkit

import (
	"fmt"
	"path"
	"runtime"
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// command is a Go action with a validation callback and, for a menu
// item, an optional title callback. site is where it was made (leak
// checks: CommandSites).
type command struct {
	run     func(sender objc.ID)
	enabled func() bool
	title   func() string
	site    string
}

// commandSite is the first caller outside this package: the menu or
// toolbar a command was made for.
func commandSite() string {
	var pcs [16]uintptr

	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs[:])])

	for {
		f, more := frames.Next()
		if !strings.Contains(f.Function, "/internal/appkit.") {
			return fmt.Sprintf("%s:%d", path.Base(f.File), f.Line)
		}

		if !more {
			return "appkit"
		}
	}
}

// MenuCommands counts the items of menu and its submenus whose target is
// a command target (leak checks: how many one main menu holds).
func MenuCommands(menu objc.ID) int {
	if menu == objc.Nil {
		return 0
	}

	n := 0

	for _, it := range objc.ArrayItems(objc.Msg(menu, "itemArray")) {
		if _, ok := commands.Get(objc.Msg(it, "target")); ok {
			n++
		}

		n += MenuCommands(objc.Msg(it, "submenu"))
	}

	return n
}

// CommandSites counts the live command targets by where they were made
// (leak checks: which menus or toolbars outlive their windows).
func CommandSites() map[string]int {
	out := map[string]int{}
	for _, c := range commands.Values() {
		out[c.site]++
	}

	return out
}

var (
	commands     objc.Registry[command]
	commandClass = objc.LazyClass("BQUICommandTarget", "NSObject", nil, func() []objc.Method {
		validate := func(self objc.ID, _ objc.SEL, _ objc.ID) bool {
			c, ok := commands.Get(self)

			return !ok || c.enabled == nil || c.enabled()
		}
		validateMenu := func(self objc.ID, sel objc.SEL, item objc.ID) bool {
			on := (objc.MenuItemGate == nil || objc.MenuItemGate(item)) && validate(self, sel, item)

			// A disabled item follows its state too (Show/Hide titles).
			if c, ok := commands.Get(self); ok && c.title != nil {
				if t := c.title(); t != objc.GoString(objc.Msg(item, "title")) {
					objc.Msg(item, "setTitle:", objc.String(t))
				}
			}

			return on
		}

		return []objc.Method{
			{Sel: objc.ActionSelector, Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) {
				if c, ok := commands.Get(self); ok && (c.enabled == nil || c.enabled()) {
					c.run(sender)
				}
			}},
			// Menus validate through validateMenuItem: (the toolbar's
			// overflow menu too), toolbar items through
			// validateToolbarItem:, and both fall back to
			// validateUserInterfaceItem:.
			{Sel: "validateMenuItem:", Fn: validateMenu},
			{Sel: "validateToolbarItem:", Fn: validate},
			{Sel: "validateUserInterfaceItem:", Fn: validate},
		}
	})
)

// newCommandTarget returns a target (owned by the caller, like
// objc.NewTarget) that runs run on ActionSelector and answers AppKit's
// item validation with enabled (nil: always enabled). A menu item's
// validation also sets its title to title() when title is set. Both run
// on every validation pass (each event), so they must only read cached
// state.
func newCommandTarget(run func(sender objc.ID), enabled func() bool, title func() string) objc.ID {
	t := objc.Msg(objc.Msg(commandClass(), "alloc"), "init")
	commands.Bind(t, command{run: run, enabled: enabled, title: title, site: commandSite()})

	return t
}

// ValidateToolbar revalidates window's visible toolbar items now, for state
// changes that arrive without a user event (a run ending).
func ValidateToolbar(window objc.ID) {
	if tb := objc.Msg(window, "toolbar"); tb != objc.Nil {
		objc.Msg(tb, "validateVisibleItems")
	}
}

// ToolbarItemEnabled validates the toolbar item id of window and reports
// whether it is enabled (smoke checks and tests).
func ToolbarItemEnabled(window objc.ID, id string) (enabled, found bool) {
	tb := objc.Msg(window, "toolbar")
	if tb == objc.Nil {
		return false, false
	}

	items := objc.Msg(tb, "items")
	for i := range objc.Send[uint64](items, "count") {
		it := objc.Msg(items, "objectAtIndex:", i)
		if objc.GoString(objc.Msg(it, "itemIdentifier")) != id {
			continue
		}

		objc.Msg(it, "validate")

		return objc.Send[bool](it, "isEnabled"), true
	}

	return false, false
}

// MenuItemEnabled updates the main menu's menu titled menu and reports
// whether its item titled item is enabled (smoke checks and tests).
func MenuItemEnabled(app objc.ID, menu, item string) (enabled, found bool) {
	bar := objc.Msg(app, "mainMenu")
	if bar == objc.Nil {
		return false, false
	}

	// The bar's items are untitled; their submenus carry the titles.
	sub := objc.Nil

	items := objc.Msg(bar, "itemArray")
	for i := range objc.Send[uint64](items, "count") {
		m := objc.Msg(objc.Msg(items, "objectAtIndex:", i), "submenu")
		if m != objc.Nil && objc.GoString(objc.Msg(m, "title")) == menu {
			sub = m

			break
		}
	}

	if sub == objc.Nil {
		return false, false
	}

	objc.Msg(sub, "update")

	mi := objc.Msg(sub, "itemWithTitle:", objc.String(item))
	if mi == objc.Nil {
		return false, false
	}

	return objc.Send[bool](mi, "isEnabled"), true
}

// MenuItemsWithoutImage lists the main menu's items, one level below each
// menu title, that show no image, as "Menu › Item" (smoke checks). It
// skips separators, hidden items and the window list AppKit keeps in the
// Window menu.
func MenuItemsWithoutImage(app objc.ID) []string {
	bar := objc.Msg(app, "mainMenu")
	if bar == objc.Nil {
		return []string{"no main menu"}
	}

	windowItem := objc.ID(objc.Sel("makeKeyAndOrderFront:"))

	var out []string

	for _, top := range objc.ArrayItems(objc.Msg(bar, "itemArray")) {
		sub := objc.Msg(top, "submenu")
		if sub == objc.Nil {
			continue
		}

		title := objc.GoString(objc.Msg(sub, "title"))

		for _, mi := range objc.ArrayItems(objc.Msg(sub, "itemArray")) {
			if objc.Send[bool](mi, "isSeparatorItem") || objc.Send[bool](mi, "isHidden") ||
				objc.Msg(mi, "action") == windowItem {
				continue
			}

			if objc.Msg(mi, "image") == objc.Nil {
				out = append(out, title+" › "+objc.GoString(objc.Msg(mi, "title")))
			}
		}
	}

	return out
}

// menuIDDepth bounds the walk of MenuItemByID: a top menu, a submenu
// (View ▸ Bottom Pane) and one more level.
const menuIDDepth = 3

// MenuItemState is what MenuItemByID reports about a menu item.
type MenuItemState struct {
	Title, Key string
	Mods       uint64
	Enabled    bool
}

// MenuItemByID validates the main menu's item whose identifier is id, in
// any menu down to menuIDDepth levels, and returns its title, key
// equivalent, modifier mask and enabled state. Items whose titles follow
// state (Show/Hide) are looked up this way (smoke checks and tests).
func MenuItemByID(app objc.ID, id string) (MenuItemState, bool) {
	bar := objc.Msg(app, "mainMenu")
	if bar == objc.Nil {
		return MenuItemState{}, false
	}

	return menuItemByID(bar, id, 0)
}

func menuItemByID(menu objc.ID, id string, depth int) (MenuItemState, bool) {
	if depth > menuIDDepth {
		return MenuItemState{}, false
	}

	objc.Msg(menu, "update")

	for _, mi := range objc.ArrayItems(objc.Msg(menu, "itemArray")) {
		if objc.GoString(objc.Msg(mi, "identifier")) == id {
			return MenuItemState{
				Title:   objc.GoString(objc.Msg(mi, "title")),
				Key:     objc.GoString(objc.Msg(mi, "keyEquivalent")),
				Mods:    objc.Send[uint64](mi, "keyEquivalentModifierMask"),
				Enabled: objc.Send[bool](mi, "isEnabled"),
			}, true
		}

		if sub := objc.Msg(mi, "submenu"); sub != objc.Nil {
			if st, ok := menuItemByID(sub, id, depth+1); ok {
				return st, true
			}
		}
	}

	return MenuItemState{}, false
}
