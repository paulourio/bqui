//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// A pop-up's items run their own Run through one shared target, so
// refilling it many times makes no targets; disabled, checked and
// secondary items show as such.
func TestPopUpMenu(t *testing.T) {
	onMain(t, func() {
		var ran []string

		items := func(n int) []MenuItem {
			out := make([]MenuItem, 0, n)
			for i := range n {
				title := string(rune('a' + i))
				out = append(out, MenuItem{Title: title, Run: func() { ran = append(ran, title) }})
			}

			out[1].Disabled = true
			out[2].Checked = func() bool { return true }
			out[3].Secondary = true

			return out
		}

		p := objc.Retain(MenuPopUp(false))
		defer objc.Release(p)

		SetPopUpMenu(p, items(5), 2)
		before := objc.TargetCount()

		for range 50 {
			SetPopUpMenu(p, items(5), 2)
		}

		if after := objc.TargetCount(); after != before {
			t.Errorf("targets %d → %d over 50 refills", before, after)

			return
		}

		if got := PopUpTitles(p); !slices.Equal(got, []string{"a", "b", "c", "d", "e"}) || PopUpIndex(p) != 2 {
			t.Errorf("titles %q, selected %d", got, PopUpIndex(p))

			return
		}

		if PopUpItemEnabled(p, 1) || !PopUpItemEnabled(p, 0) || !PopUpItemChecked(p, 2) || PopUpItemChecked(p, 0) {
			t.Error("enabled or checked states wrong")

			return
		}

		ChoosePopUpItem(p, 4)
		ChoosePopUpItem(p, 0)

		if !slices.Equal(ran, []string{"e", "a"}) {
			t.Errorf("ran %q, want [e a]", ran)

			return
		}
	})
}

// An item chosen from a menu that was replaced while it was open (a run
// update refilled the picker) runs its own Run, not the new menu's item
// at the same index.
func TestPopUpMenuReplacedWhileOpen(t *testing.T) {
	onMain(t, func() {
		var ran []string

		items := func(prefix string) []MenuItem {
			out := make([]MenuItem, 0, 3)
			for _, name := range []string{"a", "b", "c"} {
				out = append(out, MenuItem{Title: prefix + name, Run: func() { ran = append(ran, prefix+name) }})
			}

			return out
		}

		p := objc.Retain(MenuPopUp(false))
		defer objc.Release(p)

		SetPopUpMenu(p, items("old-"), 0)
		open := objc.Retain(objc.Msg(p, "menu")) // AppKit holds a menu it tracks
		defer objc.Release(open)

		SetPopUpMenu(p, items("new-"), 0)
		objc.Msg(open, "performActionForItemAtIndex:", int64(2))
		ChoosePopUpItem(p, 1)

		if !slices.Equal(ran, []string{"old-c", "new-b"}) {
			t.Errorf("ran %q, want [old-c new-b]", ran)
		}
	})
}

// A pull-down's items can open submenus whose items run their own Run
// through the button's one target, keep their check marks, secondary
// titles and disabled states, and make no targets when refilled.
func TestPopUpSubmenus(t *testing.T) {
	onMain(t, func() {
		var ran []string

		run := func(s string) func() { return func() { ran = append(ran, s) } }
		items := func() []MenuItem {
			return []MenuItem{
				{Title: "⋯"},
				{Title: "X: a", Submenu: &Menu{Items: []MenuItem{
					{Title: "a", Run: run("a"), Checked: func() bool { return true }},
					{Title: "✕ b (missing)", Run: run("b"), Secondary: true},
				}}},
				{Title: "Scale: Linear", Disabled: true, ToolTip: "not offered", Submenu: &Menu{Items: []MenuItem{{Title: "Log10", Run: run("log")}}}},
				{Title: "plain", Run: run("plain")},
			}
		}

		p := objc.Retain(MenuPopUp(true))
		defer objc.Release(p)

		SetPopUpMenu(p, items(), -1)
		before := objc.TargetCount()

		for range 50 {
			SetPopUpMenu(p, items(), -1)
		}

		if after := objc.TargetCount(); after != before {
			t.Errorf("targets %d → %d over 50 refills", before, after)

			return
		}

		sub := objc.Msg(objc.Msg(p, "itemAtIndex:", int64(1)), "submenu")
		if sub == objc.Nil || objc.Send[int64](sub, "numberOfItems") != 2 {
			t.Error("no submenu of two items")

			return
		}

		first, second := objc.Msg(sub, "itemAtIndex:", int64(0)), objc.Msg(sub, "itemAtIndex:", int64(1))
		tip := objc.GoString(objc.Msg(objc.Msg(p, "itemAtIndex:", int64(2)), "toolTip"))
		if objc.Send[int64](first, "state") != 1 || objc.Msg(second, "attributedTitle") == objc.Nil || PopUpItemEnabled(p, 2) || tip != "not offered" {
			t.Errorf("check mark, secondary title, disabled state or tooltip (%q) lost", tip)

			return
		}

		objc.Msg(sub, "performActionForItemAtIndex:", int64(1))
		ChoosePopUpItem(p, 3)

		if !slices.Equal(ran, []string{"b", "plain"}) {
			t.Errorf("ran %q, want [b plain]", ran)
		}
	})
}

// A pop-up menu the user holds open keeps its items' actions while the
// pop-up gets two new menus: clicking the open menu's item runs it.
func TestPopUpMenuOpenMenuRunsAfterTwoRefills(t *testing.T) {
	onMain(t, func() {
		var ran []string
		items := func(prefix string) []MenuItem {
			return []MenuItem{{Title: prefix + "a", Run: func() { ran = append(ran, prefix+"a") }}}
		}

		p := objc.Retain(MenuPopUp(false))
		defer objc.Release(p)

		SetPopUpMenu(p, items("v1-"), 0)
		open := objc.Retain(objc.Msg(p, "menu")) // AppKit retains the tracked menu while open
		defer objc.Release(open)

		SetPopUpMenu(p, items("v2-"), 0)
		SetPopUpMenu(p, items("v3-"), 0)

		objc.Msg(open, "performActionForItemAtIndex:", int64(0))
		if !slices.Equal(ran, []string{"v1-a"}) {
			t.Fatalf("clicked item on still-open menu dropped after 2 refills: ran=%v, want [v1-a]", ran)
		}
	})
}
