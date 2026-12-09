//go:build darwin

package smoke

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// activeResult captures how the Workbooks tree shows the query open in the
// editor: with the tree's native selection, which returns to it.
type activeResult struct {
	Open           string // path of the open query
	Selected       string // selected query after a reload
	FolderSelected bool   // the folder stayed selected while focused, through ⌘S
	// ScrolledFrom and ScrolledTo are the tree's visible rect before and
	// after typing, with the tree scrolled away from the open query.
	ScrolledFrom, ScrolledTo appkit.Rect
	Scrollable               bool   // the tree is taller than its view
	Returned                 string // selected query after focus left the tree
	CellFill                 bool   // the open row's cell draws its own background
	// PersistentRow: after focus left the tree, the open row is selected
	// and drawn by the persistent-selection row view, not the native one
	// that fades without focus. ExplorerPersistent: the explorer uses it.
	PersistentRow, ExplorerPersistent bool
	Other                             string // another query of the workbook
	SelectedOther                     string // selected query after opening it
	Collapsed                         uint64 // selection with the open query's workbook folded
	Expanded                          string // selected query after unfolding it again
	Shot, Err                         string
	// Selection and focus right after ⌘S and a moment later (diagnostics).
	FolderID, SavedSel, LaterSel uint64
	SavedFocus, LaterFocus       bool
}

// activeScrollTables is how many tables the open query reads during the
// flow.
const activeScrollTables = 40

func activeFlow(s *ui.Shell, dir string) activeResult {
	var r activeResult

	// The flow works in the unified sidebar, where the user sees the tree.
	selected := s.SidebarSelectedPath

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	r.Open = q.Path
	folder := filepath.Dir(q.Path)

	// Enough Referenced Tables rows to make the tree taller than its view,
	// for workbooks-scroll-kept.
	var tables strings.Builder
	for i := range activeScrollTables {
		fmt.Fprintf(&tables, "SELECT x FROM `smoke-proj.scroll.t_%02d`;\n", i)
	}

	// The cursor leaves the appended (selected) text, which typing below
	// would replace.
	onMain(func() {
		s.Editor.AppendText(tables.String())
		s.Editor.GoTo(1, 1)
	})
	waitMain(loadTimeout, func() bool { return len(s.Workbooks.TableGroup("reference")) >= activeScrollTables })

	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.Workbooks.Reload()
		r.Selected = selected()
		r.CellFill = openCellFilled(s, q.Path)
	})
	// Reload asks for the open query's tables again, and their arrival may
	// reload a table group (which reselects the open query too): let it
	// land first.
	time.Sleep(settleDelay)
	onMain(func() {
		// Select the folder while the tree has focus, as a click would.
		if id, ok := s.SidebarRowForPath(folder); ok {
			s.SidebarOutline().Focus()
			s.SidebarOutline().Select(id)
		}

		// ⌘S updates the title, which must not take the user's selection
		// back while the tree has focus. (Typing moves focus to the
		// editor; workbooks-scroll-kept covers its edit reports.)
		s.SaveQuery()
		r.SavedSel, r.SavedFocus = s.SidebarOutline().Selected(), s.SidebarOutline().Focused()
	})
	time.Sleep(settleDelay)
	onMain(func() {
		// Still the folder: nothing reselects while the tree has focus.
		id, _ := s.SidebarRowForPath(folder)
		r.FolderID, r.LaterSel, r.LaterFocus = id, s.SidebarOutline().Selected(), s.SidebarOutline().Focused()
		r.FolderSelected = id != 0 && r.LaterSel == id
	})
	// Focus leaves the tree for the window itself: nothing else (editor
	// reports, reloads) has a reason to reselect the open query.
	onMain(func() { objc.Msg(s.Window, "makeFirstResponder:", objc.Nil) })
	time.Sleep(settleDelay)
	onMain(func() {
		r.Returned = selected()
		if id, ok := s.SidebarRowForPath(q.Path); ok {
			r.PersistentRow = persistentRow(s.SidebarOutline().View, id)
			row := objc.Send[int64](s.SidebarOutline().View, "rowForItem:", objc.Number(id))
			objc.Msg(s.SidebarOutline().View, "scrollRowToVisible:", row)
			objc.Msg(s.SidebarOutline().View, "displayIfNeeded")
			// The open row with focus elsewhere, for a look at the fill.
			_ = appkit.WriteWindowPNG(s.Window, filepath.Join(dir, "workbooks-blur.png"))
		}
		r.ExplorerPersistent = usesPersistentRows(s.SidebarOutline().View)

		// Scroll the tree to its last row, away from the open query, and
		// type: the edit reports must not scroll it back.
		ov := s.SidebarOutline().View
		objc.Msg(ov, "scrollRowToVisible:", objc.Send[int64](ov, "numberOfRows")-1)
		r.ScrolledFrom = objc.Send[appkit.Rect](ov, "visibleRect")
		r.Scrollable = r.ScrolledFrom.Origin.Y > 0
		s.Editor.InsertText("-- typed with the tree scrolled away\n")
	})
	time.Sleep(settleDelay)
	onMain(func() {
		r.ScrolledTo = objc.Send[appkit.Rect](s.SidebarOutline().View, "visibleRect")

		r.Shot = "workbooks-active.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		// Open another query of the workbook: the selection follows.
		for _, name := range s.Workbooks.Queries(q.Workbook) {
			if p := filepath.Join(folder, name+".sql"); p != q.Path {
				r.Other = p
				s.OpenLibraryQuery(p)

				break
			}
		}

		r.SelectedOther = selected()

		if r.Other != "" {
			s.OpenLibraryQuery(q.Path)
		}

		// Folding the workbook hides the open query: nothing selected.
		if id, ok := s.SidebarRowForPath(folder); ok {
			s.SidebarOutline().Collapse(id, false)
		}
	})
	time.Sleep(settleDelay)
	onMain(func() {
		r.Collapsed = s.SidebarOutline().Selected()

		if id, ok := s.SidebarRowForPath(folder); ok {
			s.SidebarOutline().Expand(id, false)
		}
	})
	waitMain(loadTimeout, func() bool { return selected() == r.Open })
	onMain(func() { r.Expanded = selected() })

	return r
}

// openCellFilled reports whether the open query's cell paints a layer
// background (the old accent mark) instead of the native selection.
func openCellFilled(s *ui.Shell, path string) bool {
	id, ok := s.SidebarRowForPath(path)
	if !ok {
		return false
	}

	ov := s.SidebarOutline().View
	row := objc.Send[int64](ov, "rowForItem:", objc.Number(id))
	cell := objc.Msg(ov, "viewAtColumn:row:makeIfNecessary:", int64(0), row, true)

	if cell == objc.Nil {
		return false
	}

	layer := objc.Msg(cell, "layer")

	return layer != objc.Nil && objc.Msg(layer, "backgroundColor") != objc.Nil
}

// persistentRow reports whether item's row in outline view ov is selected
// and drawn by appkit's persistent-selection row view.
func persistentRow(ov objc.ID, item uint64) bool {
	row := objc.Send[int64](ov, "rowForItem:", objc.Number(item))
	if row < 0 {
		return false
	}

	rv := objc.Msg(ov, "rowViewAtRow:makeIfNecessary:", row, true)

	return rv != objc.Nil && objc.Send[bool](rv, "isSelected") && isPersistentRowView(rv)
}

// usesPersistentRows reports whether outline view ov's first row is drawn
// by the persistent-selection row view (false for an empty outline).
func usesPersistentRows(ov objc.ID) bool {
	if objc.Send[int64](ov, "numberOfRows") == 0 {
		return false
	}

	return isPersistentRowView(objc.Msg(ov, "rowViewAtRow:makeIfNecessary:", int64(0), true))
}

func isPersistentRowView(rv objc.ID) bool {
	return rv != objc.Nil && objc.Send[bool](rv, "isKindOfClass:", objc.Cls("BQUISelectionRowView"))
}

func activeChecks(rep *Report, r activeResult) {
	rep.check("workbooks-selection-persists", r.PersistentRow,
		"open row selected with the persistent fill after blur: %v", r.PersistentRow)
	rep.check("explorer-selection-persists", r.ExplorerPersistent,
		"explorer rows use the persistent fill: %v", r.ExplorerPersistent)
	rep.check("workbooks-open-selected", r.Err == "" && r.Selected == r.Open,
		"selected %q after reload (open %q) %s", r.Selected, r.Open, r.Err)
	// A rebuild may leave the document a fraction of a point shorter, which
	// the clip view's clamp shows as a sub-point shift; a jump back to the
	// open query moves many rows.
	kept := math.Abs(r.ScrolledFrom.Origin.Y-r.ScrolledTo.Origin.Y) <= 1 && r.ScrolledFrom.Size == r.ScrolledTo.Size
	rep.check("workbooks-scroll-kept", r.Scrollable && kept,
		"scrollable %v; visible rect %+v before typing, %+v after", r.Scrollable, r.ScrolledFrom, r.ScrolledTo)
	rep.check("workbooks-selection-returns", r.FolderSelected && r.Returned == r.Open && !strings.HasPrefix(r.Shot, "✕"),
		"folder %d selected %v (after ⌘S: row %d, focused %v; later: row %d, focused %v), selected after blur %q (open %q), %s",
		r.FolderID, r.FolderSelected, r.SavedSel, r.SavedFocus, r.LaterSel, r.LaterFocus, r.Returned, r.Open, r.Shot)
	rep.check("workbooks-native-selection", r.Err == "" && !r.CellFill, "open row draws its own fill: %v", r.CellFill)
	rep.check("workbooks-selection-follows", r.Other != "" && r.SelectedOther == r.Other,
		"opened %q, selected %q", r.Other, r.SelectedOther)
	rep.check("workbooks-collapse-hides", r.Collapsed == 0 && r.Expanded == r.Open,
		"selection %d with the workbook folded, %q unfolded", r.Collapsed, r.Expanded)
}
