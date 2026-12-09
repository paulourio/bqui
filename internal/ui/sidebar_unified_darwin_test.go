//go:build darwin

package ui

import (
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
