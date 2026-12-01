//go:build darwin

package appkit

import (
	"github.com/paulourio/bqui/internal/objc"
)

// command is a Go action with a validation callback.
type command struct {
	run     func(sender objc.ID)
	enabled func() bool
}

var (
	commands     objc.Registry[command]
	commandClass = objc.LazyClass("BQUICommandTarget", "NSObject", nil, func() []objc.Method {
		validate := func(self objc.ID, _ objc.SEL, _ objc.ID) bool {
			c, ok := commands.Get(self)

			return !ok || c.enabled == nil || c.enabled()
		}
		validateMenu := func(self objc.ID, sel objc.SEL, item objc.ID) bool {
			if objc.MenuItemGate != nil && !objc.MenuItemGate(item) {
				return false
			}

			return validate(self, sel, item)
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
// objc.NewTarget) that runs run on ActionSelector and
// answers AppKit's item validation with enabled. enabled runs on every
// validation pass (each event), so it must only read cached state.
func newCommandTarget(run func(sender objc.ID), enabled func() bool) objc.ID {
	t := objc.Msg(objc.Msg(commandClass(), "alloc"), "init")
	commands.Bind(t, command{run: run, enabled: enabled})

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
