//go:build darwin

package appkit

import (
	"slices"

	"github.com/paulourio/bqui/internal/objc"
)

// popUp is a MenuPopUp's Go state: the one target its items share and,
// for its current menu and the one before it (each with its submenus),
// the Run of each item by index (the item's tag, numbered across the
// menu and its submenus). An item chosen from a menu that was replaced
// while it was open runs its own Run, not the new menu's at that index.
type popUp struct {
	target     objc.ID
	cur, prev  []objc.ID // a menu and its submenus (not retained: only compared)
	runs, prRs []func()
}

// runsOf is the Runs of menu (nil for a menu older than the previous).
func (st *popUp) runsOf(menu objc.ID) []func() {
	switch {
	case slices.Contains(st.cur, menu):
		return st.runs
	case slices.Contains(st.prev, menu):
		return st.prRs
	}

	return nil
}

var popUps objc.Registry[*popUp]

// popUpFontSize is a MenuPopUp's text size at the default interface size.
const popUpFontSize = 11.0

// MenuPopUp creates a small pop-up button (pullsDown false) or pull-down
// button (pullsDown true) whose items SetPopUpMenu fills. A pull-down
// shows its first item as its title. All its items share one target, so
// refilling it makes no new targets.
func MenuPopUp(pullsDown bool) objc.ID {
	p := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSPopUpButton"), "alloc"),
		"initWithFrame:pullsDown:", MakeRect(0, 0, 0, 0), pullsDown), "autorelease") // see NewView
	objc.Msg(p, "setControlSize:", uint64(1)) // NSControlSizeSmall
	objc.Msg(p, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", UISize(popUpFontSize)))
	objc.Msg(p, "setAutoenablesItems:", false)
	UseAutoLayout(p)

	st := &popUp{}
	st.target = objc.TargetFor(p, func(item objc.ID) {
		runs := st.runsOf(objc.Msg(item, "menu"))
		if i := int(objc.Send[int64](item, "tag")); i >= 0 && i < len(runs) && runs[i] != nil {
			runs[i]()
		}
	})
	popUps.Bind(p, st)

	return p
}

// SetPopUpMenu replaces a MenuPopUp's items and selects selected (-1:
// none; ignored by a pull-down). An item runs its Run when chosen; items
// with Disabled are greyed out, items with Secondary are drawn in the
// secondary label colour, Checked shows a check mark, ToolTip a tooltip. An item with a
// Submenu opens it (one level: its own items' submenus are ignored);
// the submenu's items share the button's target too. Separators are not
// supported.
func SetPopUpMenu(p objc.ID, items []MenuItem, selected int) {
	st, ok := popUps.Get(p)
	if !ok {
		return
	}

	menu := newMenu("")
	objc.Msg(menu, "setAutoenablesItems:", false)

	st.prev, st.prRs = st.cur, st.runs
	st.cur, st.runs = []objc.ID{menu}, make([]func(), 0, len(items))

	for _, it := range items {
		mi := st.item(it)

		if it.Submenu != nil {
			sub := newMenu(it.Submenu.Title)
			objc.Msg(sub, "setAutoenablesItems:", false)
			st.cur = append(st.cur, sub)

			for _, si := range it.Submenu.Items {
				si.Submenu = nil
				smi := st.item(si)
				objc.Msg(sub, "addItem:", smi)
				objc.Release(smi)
			}

			objc.Msg(mi, "setSubmenu:", sub)
			objc.Release(sub) // the item keeps it
		}

		objc.Msg(menu, "addItem:", mi)
		objc.Release(mi)
	}

	objc.Msg(p, "setMenu:", menu)
	objc.Release(menu) // the button keeps it

	if selected >= 0 && !objc.Send[bool](p, "pullsDown") {
		SelectPopUp(p, selected)
	}
}

// item makes it's NSMenuItem (+1), its Run tagged by its index in
// st.runs.
func (st *popUp) item(it MenuItem) objc.ID {
	mi := objc.Msg(objc.Msg(objc.Cls("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:",
		objc.String(it.Title), objc.Sel(objc.ActionSelector), objc.String(""))

	if it.Submenu == nil {
		objc.Msg(mi, "setTarget:", st.target)
		objc.Msg(mi, "setTag:", int64(len(st.runs)))
		st.runs = append(st.runs, it.Run)
	} else {
		objc.Msg(mi, "setAction:", objc.SEL(0)) // a submenu's item opens it
	}

	objc.Msg(mi, "setEnabled:", !it.Disabled)

	if it.Checked != nil {
		objc.Msg(mi, "setState:", menuState(it.Checked()))
	}

	if it.Secondary {
		secondaryTitle(mi, it.Title)
	}

	if it.ToolTip != "" {
		objc.Msg(mi, "setToolTip:", objc.String(it.ToolTip))
	}

	return mi
}

// PopUpTitles lists a pop-up's item titles (smoke checks).
func PopUpTitles(p objc.ID) []string {
	n := objc.Send[int64](p, "numberOfItems")
	out := make([]string, 0, n)

	for i := range n {
		out = append(out, objc.GoString(objc.Msg(objc.Msg(p, "itemAtIndex:", i), "title")))
	}

	return out
}

// PopUpItemEnabled reports whether item i of a pop-up is enabled (smoke
// checks).
func PopUpItemEnabled(p objc.ID, i int) bool {
	return objc.Send[bool](objc.Msg(p, "itemAtIndex:", int64(i)), "isEnabled")
}

// PopUpItemChecked reports whether item i of a pop-up has a check mark
// (smoke checks).
func PopUpItemChecked(p objc.ID, i int) bool {
	return objc.Send[int64](objc.Msg(p, "itemAtIndex:", int64(i)), "state") == 1
}

// ChoosePopUpItem chooses item i as a click would: its action goes to the
// shared target (smoke checks).
func ChoosePopUpItem(p objc.ID, i int) {
	objc.Msg(objc.Msg(p, "menu"), "performActionForItemAtIndex:", int64(i))
}

// secondaryTitle sets mi's title in the secondary label colour.
func secondaryTitle(mi objc.ID, title string) {
	_, colorKey := attributeKeys()
	attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", SystemColor("secondaryLabelColor"), colorKey)
	s := objc.Msg(objc.Msg(objc.Cls("NSAttributedString"), "alloc"), "initWithString:attributes:", objc.String(title), attrs)
	objc.Msg(mi, "setAttributedTitle:", s)
	objc.Release(s)
}
