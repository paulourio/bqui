//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestOutlineMenuReleasesSubmenuTargets rebuilds a context menu whose
// items include a submenu (with a separator) several times: removing the
// old items frees their targets, submenu items included, so the live
// target count stays flat. Items that keep their alloc reference (the old
// buildItem) leak four targets per rebuild and fail.
func TestOutlineMenuReleasesSubmenuTargets(t *testing.T) {
	onMain(t, func() {
		runs := 0
		run := func() { runs++ }

		o := NewOutline(&stubOutlineSrc{items: []uint64{1}}, OutlineOptions{
			Columns: []Column{{ID: "key", Title: "Name", Width: 100}},
			Menu: func(uint64) []MenuItem {
				return []MenuItem{
					{Title: "Top", Run: run},
					{},
					{Title: "Sub", Submenu: &Menu{Items: []MenuItem{
						{Title: "One", Run: run},
						{},
						{Title: "Note"},
						{Title: "Two", Run: run},
						{Title: "Nested", Submenu: &Menu{Items: []MenuItem{{Title: "Three", Run: run}}}},
					}}},
				}
			},
		})

		menu := newMenu("")
		defer objc.Release(menu)

		before := objc.TargetCount()
		objc.WithPool(func() { o.rebuildMenu(menu) })
		base := objc.TargetCount()

		if got := base - before; got != 4 {
			t.Errorf("one menu made %d targets, want 4 (Top, One, Two, Three)", got)

			return // Fatal would end the main-thread goroutine
		}

		for range 5 {
			objc.WithPool(func() { o.rebuildMenu(menu) })
		}

		if got := objc.TargetCount(); got != base {
			t.Errorf("live targets went from %d to %d over 5 rebuilds", base, got)
		}

		// Running the nested item's target reaches its func.
		sub := objc.Msg(objc.Msg(menu, "itemAtIndex:", int64(2)), "submenu")
		nested := objc.Msg(objc.Msg(sub, "itemAtIndex:", int64(4)), "submenu")
		three := objc.Msg(nested, "itemAtIndex:", int64(0))
		objc.Msg(objc.Msg(three, "target"), objc.ActionSelector, three)

		if runs != 1 {
			t.Errorf("nested item ran %d times", runs)
		}
	})
}
