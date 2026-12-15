//go:build darwin

package appkit

import (
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// Menu is a top-level menu of the main menu bar.
type Menu struct {
	Title string
	Items []MenuItem
	Role  MenuRole
}

// MenuRole marks menus AppKit manages specially.
type MenuRole int

// Menu roles.
const (
	MenuPlain MenuRole = iota
	MenuApp
	MenuWindows
	MenuHelp
)

// MenuItem describes one menu item. A zero MenuItem is a separator.
//
// When Run is set the item targets a Go callback; otherwise Action is sent
// through the responder chain (e.g. "copy:", "toggleSidebar:").
type MenuItem struct {
	Title string
	// ID names the bqui command the item runs (app.Commands); AppKit
	// ignores it.
	ID     string
	Action string
	Run    func()
	Key    string // key equivalent; "" for none
	Mods   uint64 // modifier mask; 0 means Command only (AppKit default)
	// NoModifiers makes the key equivalent take no modifier at all (a
	// bare function key), since Mods 0 means Command.
	NoModifiers bool
	Tag         int64
	Submenu     *Menu
	// Symbol names an SF Symbols image shown before the title ("" for
	// none). Leave it empty on items that list names (themes, projects).
	Symbol string
	// Mirror flips Symbol left to right (text.insert pointing at the editor).
	Mirror bool
	// Checked, if set, shows a check mark (refreshed after each Run).
	Checked func() bool
	// WorksWhenModal keeps a Run item enabled while a modal window runs.
	WorksWhenModal bool
	// Enabled, if set with Run, enables the item while it returns true.
	// AppKit calls it on every validation pass: read cached state only.
	// It is not combined with WorksWhenModal.
	Enabled func() bool
	// Retitle, if set with Run, gives the item's title: at build time
	// and on every validation pass, enabled or not (Show/Hide titles that
	// follow a pane). It must only read cached state.
	Retitle func() string
	// Disabled greys the item out in menus that do not auto-enable items
	// (SetPopUpMenu); Secondary draws its title in the secondary label
	// colour.
	Disabled, Secondary bool
	// ToolTip is shown over the item: why a disabled item is disabled,
	// say.
	ToolTip string
	// Hidden leaves the item out of its menu (a switched-off feature).
	// It keeps its identifier and key equivalent; pair it with an
	// Enabled that returns false so the key does nothing.
	Hidden bool
}

func (it MenuItem) separator() bool {
	return it.Title == "" && it.Action == "" && it.Run == nil && it.Submenu == nil
}

// MenuPathSep joins the titles of a menu path, "Copy ▸ Row as JSON": the
// way a user names an item inside a submenu.
const MenuPathSep = " ▸ "

// splitMenuPath splits a menu path into its titles; a plain title is a
// path of one.
func splitMenuPath(path string) []string {
	titles := strings.Split(path, strings.TrimSpace(MenuPathSep))
	for i, t := range titles {
		titles[i] = strings.TrimSpace(t)
	}

	return titles
}

// FindMenuItem finds the item at path in items, descending into
// submenus: "Copy Rows" is a top-level item, "Copy ▸ Row as JSON" one in
// the Copy submenu. Separators never match.
func FindMenuItem(items []MenuItem, path string) (MenuItem, bool) {
	titles := splitMenuPath(path)

	for depth, title := range titles {
		found := false

		for _, it := range items {
			if it.separator() || it.Title != title {
				continue
			}

			if depth == len(titles)-1 {
				return it, true
			}

			if it.Submenu != nil {
				items, found = it.Submenu.Items, true
			}

			break
		}

		if !found {
			break
		}
	}

	return MenuItem{}, false
}

// SetMainMenu builds and installs the main menu bar.
func SetMainMenu(app objc.ID, menus []Menu) {
	bar := newMenu("")

	for i := range menus {
		m := &menus[i]
		item := objc.New("NSMenuItem")
		sub := buildMenu(m)
		objc.Msg(item, "setSubmenu:", sub)
		objc.Msg(bar, "addItem:", item)

		switch m.Role {
		case MenuWindows:
			objc.Msg(app, "setWindowsMenu:", sub)
		case MenuHelp:
			objc.Msg(app, "setHelpMenu:", sub)
		case MenuPlain, MenuApp:
		}

		objc.Release(sub) // the item keeps it
		objc.Release(item)
	}

	// The app keeps the bar. Replacing it frees the old bar, but macOS 26
	// keeps some of its items (and, through Own, their targets and the
	// window their closures hold) for an unbounded time: their targets go
	// now.
	old := objc.Retain(objc.Msg(app, "mainMenu"))
	objc.Msg(app, "setMainMenu:", bar)
	objc.Release(bar)

	if old != objc.Nil {
		releaseTargets(old)
		objc.Release(old)
	}
}

// releaseTargets takes the Go targets (objc.NewTarget and command
// targets) off the items of menu and its submenus and lets them go
// (objc.Disown). Other targets, such as the windows AppKit lists in the
// Window menu, stay.
func releaseTargets(menu objc.ID) {
	for _, it := range objc.ArrayItems(objc.Msg(menu, "itemArray")) {
		if sub := objc.Msg(it, "submenu"); sub != objc.Nil {
			releaseTargets(sub)
		}

		t := objc.Msg(it, "target")
		if t == objc.Nil {
			continue
		}

		if _, cmd := commands.Get(t); !cmd && !objc.IsTarget(t) {
			continue
		}

		objc.Msg(it, "setTarget:", objc.Nil)
		objc.Disown(it, t)
	}
}

var popUpMenuHook func(items []MenuItem) bool

// SetPopUpMenuHook installs a test interceptor for PopUpMenu and PopUpMenuAt.
// When fn returns true, AppKit's modal NSMenu tracking loop is skipped; pass
// nil to restore native menu display.
func SetPopUpMenuHook(fn func(items []MenuItem) bool) {
	popUpMenuHook = fn
}

// PopUpMenuAt opens items as a native popup menu at pt in view's coordinate
// system, with full icon, separator, tooltip and validation support.
func PopUpMenuAt(view objc.ID, pt Point, items []MenuItem) {
	if view == objc.Nil || len(items) == 0 {
		return
	}

	if popUpMenuHook != nil && popUpMenuHook(items) {
		return
	}

	menu := buildMenu(&Menu{Items: items})
	defer objc.Release(menu)

	objc.Msg(menu, "popUpMenuPositioningItem:atLocation:inView:", objc.Nil, pt, view)
}

// PopUpMenu opens items as a native dropdown menu just below view (such as
// an IconButton), with full icon, separator, tooltip and validation support.
func PopUpMenu(view objc.ID, items []MenuItem) {
	if view == objc.Nil || len(items) == 0 {
		return
	}

	b := objc.Send[Rect](view, "bounds")
	pt := Point{X: 0, Y: 0}
	if objc.Send[bool](view, "isFlipped") {
		pt.Y = b.Size.Height + 2
	} else {
		pt.Y = -2
	}

	PopUpMenuAt(view, pt, items)
}

// newMenu returns a menu the caller owns.
func newMenu(title string) objc.ID {
	return objc.Msg(objc.Msg(objc.Cls("NSMenu"), "alloc"), "initWithTitle:", nsString(title))
}

// buildMenu returns a menu the caller owns.
func buildMenu(m *Menu) objc.ID {
	menu := newMenu(m.Title)

	for _, it := range m.Items {
		addItem(menu, it)
	}

	return menu
}

// addItem appends the item built from it to menu, which keeps it.
func addItem(menu objc.ID, it MenuItem) {
	if it.separator() {
		objc.Msg(menu, "addItem:", objc.Msg(objc.Cls("NSMenuItem"), "separatorItem"))

		return
	}

	mi := buildItem(it)
	objc.Msg(menu, "addItem:", mi)
	objc.Release(mi)
}

// buildItem returns a menu item the caller owns. The item owns its Go
// target, so the target and its closure go when the item does.
func buildItem(it MenuItem) objc.ID {
	action := objc.SEL(0)
	if it.Action != "" {
		action = objc.Sel(it.Action)
	}

	if it.Run != nil {
		action = objc.Sel(objc.ActionSelector)
	}

	title := it.Title
	if it.Retitle != nil && it.Run != nil {
		title = it.Retitle()
	}

	mi := objc.Msg(objc.Msg(objc.Cls("NSMenuItem"), "alloc"),
		"initWithTitle:action:keyEquivalent:",
		nsString(title), action, nsString(it.Key))

	if it.Run != nil {
		objc.Msg(mi, "setTarget:", objc.Own(mi, it.target()))
	}

	if img := it.image(); img != objc.Nil {
		objc.Msg(mi, "setImage:", img)
	}

	if it.Checked != nil {
		objc.Msg(mi, "setState:", menuState(it.Checked()))
	}

	switch {
	case it.NoModifiers:
		objc.Msg(mi, "setKeyEquivalentModifierMask:", uint64(0))
	case it.Mods != 0:
		objc.Msg(mi, "setKeyEquivalentModifierMask:", it.Mods)
	}

	if it.Tag != 0 {
		objc.Msg(mi, "setTag:", it.Tag)
	}

	if it.ID != "" {
		objc.Msg(mi, "setIdentifier:", nsString(it.ID)) // for objc.MenuItemGate
	}

	if it.Disabled {
		objc.Msg(mi, "setEnabled:", false)
	}

	if it.ToolTip != "" {
		objc.Msg(mi, "setToolTip:", nsString(it.ToolTip))
	}

	if it.Hidden {
		objc.Msg(mi, "setHidden:", true)
	}

	if it.Secondary {
		secondaryTitle(mi, title)
	}

	if it.Submenu != nil {
		sub := buildMenu(it.Submenu)
		objc.Msg(mi, "setSubmenu:", sub)
		objc.Release(sub)
	}

	return mi
}

// target returns a new Go target (owned by the caller) that runs the
// item's Run and refreshes its check mark.
func (it MenuItem) target() objc.ID {
	run, checked := it.Run, it.Checked
	fn := func(sender objc.ID) {
		run()

		if checked != nil {
			objc.Msg(sender, "setState:", menuState(checked()))
		}
	}

	switch {
	case it.Enabled != nil || it.Retitle != nil:
		return newCommandTarget(fn, it.Enabled, it.Retitle)
	case it.WorksWhenModal:
		return objc.NewModalTarget(fn)
	default:
		return objc.NewTarget(fn)
	}
}

// image returns the item's symbol image, or nil when it has none or the
// symbol is unknown on this macOS.
func (it MenuItem) image() objc.ID {
	switch {
	case it.Symbol == "":
		return objc.Nil
	case it.Mirror:
		// Cached: a redrawn image's draw target lives as long as the app,
		// and menus are rebuilt each time they open or the main window
		// changes.
		return iconImage(Icon{Symbol: it.Symbol, Mirrored: true}, it.Title)
	default:
		return SymbolImage(it.Symbol, it.Title)
	}
}

func menuState(on bool) int64 {
	if on {
		return 1 // NSControlStateValueOn
	}

	return 0
}
