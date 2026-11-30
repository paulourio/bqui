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
