//go:build darwin

package smoke

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// windowsSyncResult captures what one window's changes do in another
// window on the same library and the same app settings.
type windowsSyncResult struct {
	// A renames the query B shows, then B's workbook, then back.
	QueryRenamed     bool // B's tab follows the file
	QueryTitle       string
	QueryInTree      bool // B's tree lists the new name
	WorkbookTitle    string
	WorkbookInTree   bool
	WorkbookFollowed bool // B's title and tree show the new workbook name
	WorkbookBack     bool
	// B's window: titled by the query, the workbook below.
	WindowTitle, WindowSubtitle string
	// Both windows' Window menu entries, and whether each names its
	// query and workbook (AppKit's "title (subtitle)").
	MenuItems []string
	MenuNamed bool

	BillingBoth bool // both editors' bqls got A's billing change
	DatasetBoth bool // and its preferences
	RefreshBoth bool // a refresh in A reached B's bqls
	SharedStore bool // two windows opened in a row share one catalog store
	StoresOpen  int
	Err         string
}

const smokeRenamed = "smoke-window-renamed"

// windowsSyncFlow runs with s and w open on the same library.
func windowsSyncFlow(s, w *ui.Shell) windowsSyncResult {
	var r windowsSyncResult

	var (
		qB   store.Query
		okB  bool
		book store.Workbook
	)

	onMain(func() {
		r.MenuNamed = true

		for _, sh := range []*ui.Shell{s, w} {
			q, _ := sh.Workspace.CurrentQuery()
			item := windowsMenuTitle(sh.Window)
			r.MenuItems = append(r.MenuItems, item)
			r.MenuNamed = r.MenuNamed && q.Name != "" && strings.HasPrefix(item, q.Name) && strings.Contains(item, q.Workbook)
		}

		qB, okB = w.Workspace.CurrentQuery()
		if !okB {
			return
		}

		wbs, _ := s.Workspace.Library().Workbooks()
		for _, wb := range wbs {
			if wb.Name == qB.Workbook {
				book = wb
			}
		}

		s.MoveQuery(qB, qB.Workbook, smokeRenamed)
	})

	if !okB || book.Name == "" {
		r.Err = "the second window has no library query"

		return r
	}

	r.QueryRenamed = waitMain(loadTimeout, func() bool {
		_, r.QueryTitle = w.Workspace.Heading()
		r.QueryInTree = slices.Contains(w.Workbooks.Queries(qB.Workbook), smokeRenamed)
		r.WindowTitle = objc.GoString(objc.Msg(w.Window, "title"))

		return r.QueryTitle == smokeRenamed && r.QueryInTree && r.WindowTitle == smokeRenamed
	})

	renamed := book.Name + "-moved"

	onMain(func() { s.RenameWorkbookTo(book, renamed) })

	r.WorkbookFollowed = waitMain(loadTimeout, func() bool {
		r.WorkbookTitle, _ = w.Workspace.Heading()
		r.WorkbookInTree = slices.Contains(w.Workbooks.Workbooks(), renamed)
		r.WindowSubtitle = objc.GoString(objc.Msg(w.Window, "subtitle"))

		return r.WorkbookTitle == renamed && r.WorkbookInTree && r.WindowSubtitle == renamed
	})

	// Back, so the later checks find the workbook where they left it.
	onMain(func() {
		wbs, _ := s.Workspace.Library().Workbooks()
		for _, wb := range wbs {
			if wb.Name == renamed {
				s.RenameWorkbookTo(wb, book.Name)
			}
		}
	})

	r.WorkbookBack = waitMain(loadTimeout, func() bool {
		group, _ := w.Workspace.Heading()

		return group == book.Name && slices.Contains(w.Workbooks.Workbooks(), book.Name)
	})

	windowsConfigFlow(s, w, &r)

	return r
}

// windowsConfigFlow changes the billing project, the preferences and the
// metadata from s, and checks w's bqls follows; it restores them.
func windowsConfigFlow(s, w *ui.Shell, r *windowsSyncResult) {
	const project, dataset = "bqui-smoke-billing", "bqui-smoke-billing.smoke_windows"

	onMain(func() {
		before := s.BillingProject()
		prefs := s.Preferences().Text()

		s.SetBillingProject(project)
		r.BillingBoth = s.Editor.Configured().DefaultProject == project && w.Editor.Configured().DefaultProject == project

		if before != "" {
			s.SetBillingProject(before)
		}

		s.UnpinProject(project)

		changed := prefs
		changed.DefaultDataset = dataset
		if err := s.ApplyPreferences(changed); err != nil {
			r.Err = err.Error()
		}

		r.DatasetBoth = s.Editor.Configured().DefaultDataset == dataset && w.Editor.Configured().DefaultDataset == dataset
		_ = s.ApplyPreferences(prefs)
	})

	var before uint64

	onMain(func() {
		before, _ = w.LastRefresh()
		s.RefreshAllMetadata()
	})

	r.RefreshBoth = waitMain(loadTimeout, func() bool {
		done, _ := w.LastRefresh()

		return done > before
	})

	// Two windows opened one after the other share their catalog store.
	if w3 := openWindow(s); w3 != nil {
		var w4 *ui.Shell
		if w4 = openWindow(s); w4 != nil {
			onMain(func() {
				r.SharedStore = w3.Editor.Bridge.SharedStore() != nil &&
					w3.Editor.Bridge.SharedStore() == w4.Editor.Bridge.SharedStore()
				r.StoresOpen = s.CatalogStores()
			})
			closeWindow(w4)
		}

		closeWindow(w3)
	}
}

func windowsSyncChecks(rep *Report, r windowsSyncResult) {
	rep.check("windows-rename-query", r.QueryRenamed,
		"A renamed B's query: B's title %q, window title %q, B's tree lists it %v (%s)", r.QueryTitle, r.WindowTitle, r.QueryInTree, r.Err)
	rep.check("windows-rename-workbook", r.WorkbookFollowed && r.WorkbookBack,
		"A renamed B's workbook: B's title group %q, window subtitle %q, B's tree lists it %v, renamed back %v",
		r.WorkbookTitle, r.WindowSubtitle, r.WorkbookInTree, r.WorkbookBack)
	rep.check("window-menu-distinct", len(r.MenuItems) == 2 && r.MenuItems[0] != r.MenuItems[1] && r.MenuNamed,
		"Window menu entries %q, each naming its query and workbook %v", r.MenuItems, r.MenuNamed)
	rep.check("windows-billing-both", r.BillingBoth, "a billing change reached both windows' bqls: %v", r.BillingBoth)
	rep.check("windows-prefs-both", r.DatasetBoth, "a preferences change reached both windows' bqls: %v (%s)", r.DatasetBoth, r.Err)
	rep.check("windows-refresh-both", r.RefreshBoth, "Refresh All Metadata reached the other window's bqls: %v", r.RefreshBoth)
	rep.check("windows-shared-store", r.SharedStore && r.StoresOpen <= 2,
		"two new windows share one catalog store %v; %d shared stores open", r.SharedStore, r.StoresOpen)
}

// windowsMenuTitle is window's entry in the app's Window menu ("" when it
// has none).
func windowsMenuTitle(window objc.ID) string {
	menu := objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "windowsMenu")

	for _, it := range objc.ArrayItems(objc.Msg(menu, "itemArray")) {
		if objc.Msg(it, "target") == window {
			return objc.GoString(objc.Msg(it, "title"))
		}
	}

	return ""
}
