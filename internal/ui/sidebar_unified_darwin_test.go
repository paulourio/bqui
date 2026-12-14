//go:build darwin

package ui

import (
	"path/filepath"
	"strconv"
	"testing"

	"fmt"
	"slices"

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

// SelectedWorkbook follows the unified sidebar's selection, and a layout
// reset folds the folders the user expanded there.
func TestUnifiedSidebarSelectionDrivesWorkbookCommands(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	fillWorkbook(t, lib, "reports", 1)

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.Refresh()

		folderID, ok := rowByKey(s.unified, "dir:reports")
		if !ok {
			t.Error("missing dir:reports in unified sidebar")

			return
		}
		s.unified.Outline.Select(folderID)
		s.unified.onExpand(folderID)

		if got := s.Workbooks.SelectedWorkbook(); got != "reports" {
			t.Errorf("expected SelectedWorkbook() == %q from unified selection, got %q", "reports", got)
		}

		s.resetInterface(true)
		if s.unified.open[folderID] || s.unified.Outline.IsExpanded(folderID) {
			t.Error("expected dir:reports collapsed and cleared from s.unified.open after resetInterface(true)")
		}
		if s.unified.open[s.unified.idOf(sectionPrefix+"queries")] {
			t.Error("expected section:queries cleared from s.unified.open after resetInterface(true)")
		}
	})
}

// A new window loads its workbooks even when it starts on the Explorer,
// so the unified sidebar's folders show and expand, and the other windows
// see its new query.
func TestNewWindowLoadsWorkbookFolders(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	var w2 *Shell
	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Error("NewWindow returned nil")

			return
		}
		defer w2.Close()

		secID, ok := rowByKey(w2.unified, "section:queries")
		if !ok {
			t.Error("missing section:queries header")

			return
		}
		if kids := w2.unified.nodes[secID].kids; len(kids) == 0 {
			t.Error("expected NewWindow Folders section to be populated, got 0 kids")
		}
		if !w2.Workbooks.read {
			t.Error("expected NewWindow Workbooks to be read")
		}
	})
}

// The unified sidebar shows a query note as a secondary row that does
// nothing when picked.
func TestUnifiedSidebarShowsQueryNotesAsPlainRows(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		s.Workbooks.tree.RootTruncated = true
		s.Workbooks.tree.FolderLimit = 500
		s.unified.Refresh()

		noteKey := "note:" + s.Workbooks.tree.Root + "\x00note"
		noteID, ok := rowByKey(s.unified, noteKey)
		if !ok {
			t.Errorf("missing QueryNote row %q in unified sidebar", noteKey)

			return
		}

		cell := (unifiedSource{s.unified}).Cell(noteID)
		if !cell.Secondary || cell.Title == "" || cell.ToolTip == "" || cell.Symbol != "" {
			t.Errorf("unexpected QueryNote cell: %+v", cell)
		}

		n := s.unified.nodes[noteID]
		if wid, ok := s.unified.queriesID(n); ok || wid != 0 {
			t.Errorf("expected queriesID false for note node, got (%d, %v)", wid, ok)
		}
		if m := s.unified.menu(noteID); m != nil {
			t.Errorf("expected nil context menu for note node, got %d items", len(m))
		}
	})
}

// The unified sidebar marks starred datasets with star.fill, and Add
// Project and Toggle Star reach the other open windows.
func TestUnifiedSidebarStarsAndBroadcastsToSiblings(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	var w2 *Shell
	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Error("NewWindow returned nil")

			return
		}

		w1.AddProject("proj-sibling-sync")
		if _, ok := w2.Explorer.Model.Find("proj-sibling-sync", "", ""); !ok {
			t.Error("expected AddProject to pin proj-sibling-sync in sibling window w2")
		}

		w1.RevealObject(app.FakeProject + ".analytics.users")
		w2.RevealObject(app.FakeProject + ".analytics.users")
	})
	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})
	if w2 == nil {
		return
	}

	waitMain(t, "analytics dataset loaded in both windows", func() bool {
		_, ok1 := w1.Explorer.Model.Find(app.FakeProject, "analytics", "")
		_, ok2 := w2.Explorer.Model.Find(app.FakeProject, "analytics", "")

		return ok1 && ok2
	})

	onMain(t, func() {
		ds := app.ObjectInfo{Kind: app.KindDataset, Project: app.FakeProject, Dataset: "analytics"}
		w1.Explorer.ToggleStar(ds)

		w1.unified.Refresh()
		w2.unified.Refresh()

		ds1, _ := w1.Explorer.Model.Find(app.FakeProject, "analytics", "")
		ds2, _ := w2.Explorer.Model.Find(app.FakeProject, "analytics", "")
		if !w2.Explorer.Model.IsStarred(ds2) {
			t.Error("expected ToggleStar to propagate starred dataset to sibling window w2")
		}

		r1, ok1 := rowByKey(w1.unified, "node:"+strconv.FormatUint(ds1, 10))
		r2, ok2 := rowByKey(w2.unified, "node:"+strconv.FormatUint(ds2, 10))
		if !ok1 || !ok2 {
			t.Errorf("missing dataset row in unified sidebar: ok1=%v ok2=%v", ok1, ok2)

			return
		}

		if sym := (unifiedSource{w1.unified}).Cell(r1).Symbol; sym != "star.fill" {
			t.Errorf("w1 dataset symbol = %q, want star.fill", sym)
		}
		if sym := (unifiedSource{w2.unified}).Cell(r2).Symbol; sym != "star.fill" {
			t.Errorf("w2 dataset symbol = %q, want star.fill", sym)
		}
	})
}
