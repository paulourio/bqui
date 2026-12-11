//go:build darwin

package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// rowByKey finds the shown row with key among the unified sidebar's rows.
func rowByKey(u *UnifiedSidebar, key string) (uint64, bool) {
	for id, n := range u.nodes {
		if n.key == key {
			return id, true
		}
	}

	return 0, false
}

// TestUnifiedSidebarRows checks that one sidebar shows both sections, that a
// folder of queries is a row of it, and that its context menu is the Queries
// pane's menu, so the Queries actions stay reachable without the tab.
func TestUnifiedSidebarRows(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "reports", 2)

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.Refresh()

		u := s.unified
		for _, key := range []string{"section:queries", "section:explorer"} {
			id, ok := rowByKey(u, key)
			if !ok || !u.nodes[id].header {
				t.Errorf("unified sidebar has no %s section header", key)
			}
		}

		folder, ok := rowByKey(u, "dir:reports")
		if !ok {
			t.Fatal("unified sidebar has no row for the reports folder")
		}

		wid, ok := s.Workbooks.ID(filepath.Join(lib.Root, "reports"))
		if !ok {
			t.Fatal("the Queries pane has no outline item for the reports folder")
		}

		got := menuTitles(u.menu(folder))
		want := menuTitles(s.Workbooks.menu(wid))
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("folder menu = %q, want the Queries menu %q", got, want)
		}
	})
}

// TestUnifiedSidebarEscapeClearsFilter checks that Escape in the filter field
// clears the filter and that a filter with no text does not take the key.
func TestUnifiedSidebarEscapeClearsFilter(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "reports", 1)

	onMain(t, func() {
		u := s.unified
		if u.onSearchKey("close") {
			t.Error("Escape with no filter took the key")
		}

		u.SetFilter("reports")
		if u.query.Empty() {
			t.Fatal("the filter did not parse")
		}

		if !u.onSearchKey("close") {
			t.Fatal("Escape did not take the key from a filter")
		}

		if !u.query.Empty() {
			t.Error("Escape left the filter set")
		}
	})
}

// TestUnifiedSidebarSavesFolderExpansion checks that opening a folder in the
// unified sidebar is saved in the Queries pane, where the next launch reads it.
func TestUnifiedSidebarSavesFolderExpansion(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "reports", 1)

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.Refresh()

		folder, ok := rowByKey(s.unified, "dir:reports")
		if !ok {
			t.Fatal("unified sidebar has no row for the reports folder")
		}

		s.unified.onExpand(folder)
		if !slices.Contains(s.Workbooks.expanded, "reports") {
			t.Errorf("expanded folders = %q, want reports saved", s.Workbooks.expanded)
		}

		s.unified.onCollapse(folder)
		if slices.Contains(s.Workbooks.expanded, "reports") {
			t.Errorf("expanded folders = %q after collapse, want reports forgotten", s.Workbooks.expanded)
		}
	})
}

// TestUnifiedSidebarStarToggle checks the starred-only button turns the
// explorer's starred-only mode on and off.
func TestUnifiedSidebarStarToggle(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	onMain(t, func() {
		before := s.Explorer.Model.StarredOnly()
		s.unified.toggleStar()

		if got := s.Explorer.Model.StarredOnly(); got == before {
			t.Fatalf("starred-only is %v after the button, want it toggled", got)
		}

		s.unified.toggleStar()
		if got := s.Explorer.Model.StarredOnly(); got != before {
			t.Errorf("starred-only is %v after a second press, want %v", got, before)
		}
	})
}

// TestUnifiedSidebarSectionsAndKeyContext checks the three sections in the
// design's order, and that a folder row takes the Folders key context.
func TestUnifiedSidebarSectionsAndKeyContext(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "reports", 1)

	onMain(t, func() {
		s.Workbooks.rebuild()
		s.unified.Refresh()

		u := s.unified
		var titles []string
		for _, id := range u.roots {
			titles = append(titles, u.nodes[id].title)
		}

		if want := []string{"Folders", "Current Query", "Explorer"}; !slices.Equal(titles, want) {
			t.Errorf("sections = %q, want %q", titles, want)
		}

		for _, name := range []string{"queries", "current", "explorer"} {
			if !u.sectionOpen(name) {
				t.Errorf("section %s starts folded, want open", name)
			}
		}

		folder, ok := rowByKey(u, "dir:reports")
		if !ok {
			t.Fatal("unified sidebar has no row for the reports folder")
		}

		u.Outline.Select(folder)
		if got := u.keyContext(); got != app.CtxWorkbooks {
			t.Errorf("key context on a folder = %v, want workbooksFocus", got)
		}
	})
}

// TestUnifiedSidebarStarredOnlyFilters checks that the star button hides the
// explorer rows that are not starred, and brings them back when turned off.
func TestUnifiedSidebarStarredOnlyFilters(t *testing.T) {
	s := newReleaseShell(t)
	f := openExplorerFixture(t, s)

	key := func(id uint64) string { return "node:" + strconv.FormatUint(id, 10) }

	onMain(t, func() {
		info, _ := s.Explorer.Model.Info(f.samples)
		s.Explorer.ToggleStar(info)
		s.unified.toggleStar()
		s.unified.Refresh()

		if _, ok := rowByKey(s.unified, key(f.samples)); !ok {
			t.Error("starred-only hides the starred samples dataset")
		}

		if _, ok := rowByKey(s.unified, key(f.ga)); ok {
			t.Error("starred-only still shows the unstarred google_analytics_sample dataset")
		}

		s.unified.toggleStar()
		s.unified.Refresh()

		if _, ok := rowByKey(s.unified, key(f.ga)); !ok {
			t.Error("google_analytics_sample did not come back with starred-only off")
		}
	})
}

// rootStyleFaults lists the sidebar rows whose row view is in the wrong
// style: a section head that is not a group row (AppKit's grey header text),
// or any other row that is. It reads the row views the outline has, without
// making any; with drawn set, a section head without one is a fault too.
func rootStyleFaults(u *UnifiedSidebar, when string, drawn bool) []string {
	ov := u.Outline.View

	var out []string

	for row := range u.Outline.Rows() {
		n := u.nodes[objc.Uint64(objc.Msg(ov, "itemAtRow:", row))]

		rv := objc.Msg(ov, "rowViewAtRow:makeIfNecessary:", row, false)
		if rv == objc.Nil {
			if drawn && n.header {
				out = append(out, fmt.Sprintf("%s: %q has no row view", when, n.title))
			}

			continue
		}

		if group := objc.Send[bool](rv, "isGroupRowStyle"); group != n.header {
			out = append(out, fmt.Sprintf("%s: %q group style %v, want %v", when, n.title, group, n.header))
		}
	}

	return out
}

// TestUnifiedSidebarRootRowsKeepGroupStyle checks that the section heads
// (Folders, Current Query, Explorer) keep the group-row style through every
// action that changes the outline, in light and dark mode, and that no other
// row takes it. It reads the row views in the turn of the action, once the
// window has drawn them, and on the next turn. Rebuilds used to make the head
// rows while expanding the sections, when the outline answered that no row
// was a group, so the window drew them as plain rows until a later pass.
func TestUnifiedSidebarRootRowsKeepGroupStyle(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "reports", 1)
	f := openExplorerFixture(t, s)

	u := s.unified
	// row runs on the main thread: a missing row is an error, and the click
	// on item 0 does nothing.
	row := func(key string) uint64 {
		id, ok := rowByKey(u, key)
		if !ok {
			t.Errorf("the sidebar has no row %s", key)
		}

		return id
	}

	var explorer uint64

	onMain(t, func() { explorer = u.idOf(sectionPrefix + "explorer") })

	demo := "node:" + strconv.FormatUint(f.demo, 10)
	actions := []struct {
		name string
		run  func()
		pick string // the row the action selects, if any
	}{
		{"star on", u.toggleStar, ""},
		{"star off", u.toggleStar, ""},
		{"search set", func() { u.SetFilter("reports") }, ""},
		{"search cleared", func() { u.SetFilter("") }, ""},
		// A click focuses the outline and selects; appkit.ClickItem cannot
		// click these rows (they drag). Without the focus, any rebuild in
		// the turns that follow (a catalog load landing late) would select
		// the open query again over a Folders row, as selectOpen does when
		// the user is not working in the sidebar.
		{"click a project", func() { u.Outline.Focus(); u.Outline.Select(row(demo)) }, demo},
		{"click a folder", func() { u.Outline.Focus(); u.Outline.Select(row("dir:reports")) }, "dir:reports"},
		{"collapse a section", func() { u.Outline.Collapse(explorer, false) }, ""},
		{"expand a section", func() { u.Outline.Expand(explorer, false) }, ""},
		{"refresh", u.Refresh, ""},
	}

	for _, look := range []string{"NSAppearanceNameAqua", "NSAppearanceNameDarkAqua"} {
		onMain(t, func() {
			objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(look)))
			s.SelectSidebar(SidebarWorkbooks)
			s.Workbooks.rebuild()
			u.Refresh()
		})
		pumpMain(t)

		for _, a := range actions {
			var faults []string

			// check reads the rows before and after the window draws them.
			check := func(when string) {
				faults = append(faults, rootStyleFaults(u, when, false)...)

				objc.Msg(s.Window, "displayIfNeeded")
				faults = append(faults, rootStyleFaults(u, when+", drawn", true)...)
			}

			onMain(t, func() {
				a.run()
				check("same turn")
			})
			// Selections, loads and refreshes land on later turns.
			onMain(t, func() { check("next turn") })
			onMain(t, func() {
				check("turn after")

				if a.pick != "" && u.nodes[u.Outline.Selected()].key != a.pick {
					faults = append(faults, fmt.Sprintf("selected %q, want %s", u.nodes[u.Outline.Selected()].key, a.pick))
				}
			})

			for _, fault := range faults {
				t.Errorf("%s, after %s: %s", look, a.name, fault)
			}
		}
	}
}
