//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestEnabledFollowsState checks that toolbar and menu items with an
// Enabled func follow it, and items without one stay enabled. Without the
// validate… methods on the command target, the disabled cases fail.
func TestEnabledFollowsState(t *testing.T) {
	onMain(t, func() {
		app := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
		saved := objc.Retain(objc.Msg(app, "mainMenu"))

		defer func() {
			objc.Msg(app, "setMainMenu:", saved)
			objc.Release(saved)
		}()

		on, runs := false, 0
		enabled := func() bool { return on }
		run := func() { runs++ }

		win := NewWindow("command-test", MakeRect(0, 0, 600, 200))
		defer objc.Msg(win, "close")

		SetToolbar(win, "BQUICommandTest", []*ToolbarItem{
			{ID: "gated", Kind: ToolbarButton, Label: "Gated", Symbol: "stop.fill", Run: run, Enabled: enabled},
			{ID: "plain", Kind: ToolbarButton, Label: "Plain", Symbol: "play.fill", Run: run},
		})
		objc.Msg(win, "orderFront:", objc.Nil)

		SetMainMenu(app, []Menu{
			{Title: "App", Role: MenuApp, Items: []MenuItem{{Title: "About"}}},
			{Title: "Cmds", Items: []MenuItem{
				{Title: "Gated", Run: run, Enabled: enabled},
				{Title: "Plain", Run: run},
			}},
		})

		check := func(want bool) {
			t.Helper()

			if got, found := ToolbarItemEnabled(win, "gated"); !found || got != want {
				t.Errorf("toolbar gated: enabled=%v found=%v, want %v", got, found, want)
			}

			if got, found := MenuItemEnabled(app, "Cmds", "Gated"); !found || got != want {
				t.Errorf("menu gated: enabled=%v found=%v, want %v", got, found, want)
			}

			if got, found := ToolbarItemEnabled(win, "plain"); !found || !got {
				t.Errorf("toolbar plain: enabled=%v found=%v, want enabled", got, found)
			}

			if got, found := MenuItemEnabled(app, "Cmds", "Plain"); !found || !got {
				t.Errorf("menu plain: enabled=%v found=%v, want enabled", got, found)
			}
		}

		check(false)

		on = true
		ValidateToolbar(win)
		check(true)

		on = false
		check(false)

		if _, found := ToolbarItemEnabled(win, "missing"); found {
			t.Error("ToolbarItemEnabled found a missing item")
		}

		if _, found := MenuItemEnabled(app, "Cmds", "Missing"); found {
			t.Error("MenuItemEnabled found a missing item")
		}

		seg := NewSegmented([]string{"A", "B"}, func(int) {})
		seg.SetEnabled(1, false)

		if !seg.Enabled(0) || seg.Enabled(1) {
			t.Errorf("segments enabled = %v %v, want true false", seg.Enabled(0), seg.Enabled(1))
		}
	})
}

// TestMenuItemsWithoutImage checks that the smoke audit reports exactly
// the items with no image, ignoring separators.
func TestMenuItemsWithoutImage(t *testing.T) {
	onMain(t, func() {
		app := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
		saved := objc.Retain(objc.Msg(app, "mainMenu"))

		defer func() {
			objc.Msg(app, "setMainMenu:", saved)
			objc.Release(saved)
		}()

		SetMainMenu(app, []Menu{
			{Title: "App", Role: MenuApp, Items: []MenuItem{{Title: "About", Symbol: "info.circle", Run: func() {}}}},
			{Title: "Cmds", Items: []MenuItem{
				{Title: "With", Symbol: "play.fill", Run: func() {}},
				{},
				{Title: "Without", Run: func() {}},
			}},
		})

		got := MenuItemsWithoutImage(app)
		if len(got) != 1 || got[0] != "Cmds › Without" {
			t.Errorf("MenuItemsWithoutImage = %q, want [Cmds › Without]", got)
		}
	})
}

// TestRetitleOnValidation checks that an item with Retitle takes its
// title at build time and again on each validation, enabled or not, and
// keeps its target and enabled state.
func TestRetitleOnValidation(t *testing.T) {
	onMain(t, func() {
		app := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
		saved := objc.Retain(objc.Msg(app, "mainMenu"))

		defer func() {
			objc.Msg(app, "setMainMenu:", saved)
			objc.Release(saved)
		}()

		shown, on := true, true
		title := func() string {
			if shown {
				return "Hide Pane"
			}

			return "Show Pane"
		}

		SetMainMenu(app, []Menu{
			{Title: "App", Role: MenuApp, Items: []MenuItem{{Title: "About"}}},
			{Title: "View", Items: []MenuItem{
				{Title: "Panes", Submenu: &Menu{Title: "Panes", Items: []MenuItem{
					{Title: "Toggle Pane", ID: "test.toggle", Run: func() {}, Retitle: title},
					{Title: "Gated Pane", ID: "test.gated", Run: func() {}, Retitle: title, Enabled: func() bool { return on }},
				}}},
			}},
		})

		check := func(id, want string, enabled bool) {
			t.Helper()

			st, found := MenuItemByID(app, id)
			if !found || st.Title != want || st.Enabled != enabled {
				t.Errorf("%s: %+v found %v, want %q enabled %v", id, st, found, want, enabled)
			}
		}

		check("test.toggle", "Hide Pane", true)
		check("test.gated", "Hide Pane", true)

		shown, on = false, false
		check("test.toggle", "Show Pane", true)
		check("test.gated", "Show Pane", false) // a disabled item is retitled too

		shown = true
		check("test.toggle", "Hide Pane", true)

		if _, found := MenuItemByID(app, "test.missing"); found {
			t.Error("MenuItemByID found a missing item")
		}
	})
}
