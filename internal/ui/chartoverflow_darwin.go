//go:build darwin

package ui

import (
	"slices"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// setMenu fills picker i with items (selected: sel) and keeps them for
// "⋯".
func (t *chartToolbar) setMenu(i int, items []appkit.MenuItem, sel int) {
	t.items[i], t.sel[i] = items, sel
	appkit.SetPopUpMenu(t.pickers[i], items, sel)
}

// fillMore fills "⋯" with a submenu per overflowed picker, titled with
// its name and current value ("X: created_at"). The submenu holds the
// picker's own items: the chosen one checked, missing columns greyed
// "(missing)", unusable ones disabled. A disabled picker's submenu is
// disabled. Each entry carries its picker's tooltip, so a disabled Scale
// says why there as in the toolbar. O(items of the overflowed pickers).
func (t *chartToolbar) fillMore() {
	if len(t.over) == 0 {
		return
	}

	items := make([]appkit.MenuItem, 0, len(t.over)+1)
	items = append(items, appkit.MenuItem{Title: "⋯"}) // a pull-down's title

	for _, i := range t.over {
		value, sub := t.overflowItems(i)
		items = append(items, appkit.MenuItem{
			Title:    t.pickerLabel(i) + ": " + value,
			Disabled: !objc.Send[bool](t.pickers[i], "isEnabled"),
			ToolTip:  objc.GoString(objc.Msg(t.pickers[i], "toolTip")),
			Submenu:  &appkit.Menu{Title: t.pickerLabel(i), Items: sub},
		})
	}

	appkit.SetPopUpMenu(t.More, items, -1)
}

// overflowItems are picker i's current value and its items for a
// submenu: the Y pull-down's first item is its title, not an item.
func (t *chartToolbar) overflowItems(i int) (value string, items []appkit.MenuItem) {
	all := t.items[i]
	if len(all) == 0 {
		return "", nil
	}

	if i == pickY {
		return all[0].Title, all[1:]
	}

	items = slices.Clone(all)

	if s := t.sel[i]; s >= 0 && s < len(items) {
		value = items[s].Title
		items[s].Checked = func() bool { return true }
	}

	return value, items
}
