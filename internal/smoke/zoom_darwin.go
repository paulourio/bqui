//go:build darwin

package smoke

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// Virtual key codes (kVK_ANSI_*) of the zoom shortcuts.
const (
	virtualKeyEqual = 24
	virtualKeyMinus = 27
	virtualKey0     = 29
)

// inspectorPreviewTab is the inspector's Preview tab (Schema 0, Details
// 1), as the other flows select it.
const inspectorPreviewTab = 2

// zoomQuery fills the results grid (fake backend rows).
const zoomQuery = "SELECT order_id, customer, total FROM orders LIMIT 50"

// zoomSizes is the font size of each zoomable surface, and of History (a
// table that must not zoom). ResultsTitle and HistoryTitle are the size
// of a column title, ResultsHeader the results header row's height.
type zoomSizes struct {
	Editor, Results, JSON, Preview, History float64
	ResultsRow                              float64
	ResultsTitle, HistoryTitle              float64
	ResultsHeader                           float64
}

type zoomResult struct {
	Base zoomSizes
	// After each step: ⌘= on the grid, View ▸ Zoom In, ⌘⇧= (⌘+), ⌘-, ⌘0.
	KeyIn, MenuIn, KeyPlus, KeyOut, KeyReset zoomSizes
	SavedResults                             int // the layout's results level after two steps in
	// Focus and menu validation.
	PaneResults, PaneEditor, PaneHistory app.ZoomPane
	// Responder is the first responder's class after focusing the grid,
	// GridHidden whether the grid was hidden; EditorZoom the editor's level
	// after its View ▸ Zoom In (diagnostics).
	Responder                      string
	GridHidden                     bool
	EditorZoom                     int
	EnabledResults, EnabledHistory bool
	EnabledActualAtBase            bool
	// The editor: View ▸ Zoom In while it has focus, then ⌘-scroll.
	EditorMenu, EditorScroll float64
	EditorAfter              zoomSizes
	// ⌘-scroll over the preview (two notches in), a plain scroll (the
	// control), then back out.
	PreviewScroll, PreviewPlain zoomSizes
	PreviewBack                 int
	// Reset Layout after zooming the results and the preview.
	ResetZoom  app.Zoom
	ResetSizes zoomSizes
	// What the reset keeps: the inspected object and its tab, and the run
	// the results show, before and after; SavedInspected and SavedRun come
	// from the layout after it.
	InspectedBefore, InspectedAfter string
	SegBefore, SegAfter             int
	RunBefore, RunAfter             int
	SavedInspected                  string
	SavedRun                        bool
	// The sidebar's width dragged to 200 pt before the reset, and after it.
	SidebarDragged, SidebarReset float64
	// SwitchX is the Search field's left inset and FilterX the star button's
	// right inset in the sidebar head; the two match.
	SwitchX, FilterX float64
	// Collapse All: expanded containers before, and recorded and saved
	// after.
	ExpandedBefore, ExpandedAfter, SavedExpanded int
	Err                                          string
}

// zoomFlow zooms each pane by keys, the View menu and ⌘-scroll, and checks
// that only the pane it targets changes. It leaves every pane at Actual
// Size.
func zoomFlow(s *ui.Shell) zoomResult {
	var r zoomResult

	sizes := func() zoomSizes {
		var z zoomSizes

		onMain(func() {
			z = zoomSizes{
				Results: s.Results.Table.FontSize(), JSON: s.JSON.Table.FontSize(),
				Preview: s.Inspector.PreviewPane().Table.FontSize(), History: s.History.Table.FontSize(),
				ResultsRow:    objc.Send[float64](s.Results.Table.View, "rowHeight"),
				ResultsTitle:  lastTitleFont(s.Results.Table),
				HistoryTitle:  lastTitleFont(s.History.Table),
				ResultsHeader: s.Results.Table.HeaderHeight(),
			}
		})

		z.Editor = editorFontSize(s)

		return z
	}

	// The grid takes focus only while it shows rows.
	if run := waitRun(s, func() { s.RunSQL(zoomQuery) }); run == nil || run.Snapshot().State != app.RunDone {
		r.Err = "the zoom query did not finish"

		return r
	}

	r.Base = sizes()
	if r.Base.Editor <= 0 {
		r.Err = "editor font size probe failed"

		return r
	}

	onMain(func() {
		s.SelectTab(ui.TabResults)
		objc.Msg(s.Window, "makeFirstResponder:", s.Results.Table.View)
		r.PaneResults = s.ZoomPane()
		r.Responder = objc.GoString(objc.Msg(objc.Msg(objc.Msg(s.Window, "firstResponder"), "className"), "description"))
		r.GridHidden = objc.Send[bool](s.Results.Table.View, "isHiddenOrHasHiddenAncestor")

		for v := s.Results.Table.View; v != objc.Nil; v = objc.Msg(v, "superview") {
			if objc.Send[bool](v, "isHidden") {
				r.Responder += " hidden:" + objc.GoString(objc.Msg(objc.Msg(v, "className"), "description"))
			}
		}

		r.Responder += fmt.Sprintf(" rows=%d status=%q", s.Results.Table.Rows(), s.Results.StatusText())
		r.EnabledResults = viewMenuEnabled(s, "Zoom In")
		r.EnabledActualAtBase = viewMenuEnabled(s, "Actual Size")
		sendCmdKey(s, "=", virtualKeyEqual, 0)
	})
	r.KeyIn = sizes()

	onMain(func() { viewMenu(s, "Zoom In") })
	r.MenuIn = sizes()
	onMain(func() { r.SavedResults = s.Layout().UI().ResultsZoom })

	onMain(func() { sendCmdKey(s, "+", virtualKeyEqual, appkit.ModShift) })
	r.KeyPlus = sizes()

	onMain(func() { sendCmdKey(s, "-", virtualKeyMinus, 0) })
	r.KeyOut = sizes()

	onMain(func() { sendCmdKey(s, "0", virtualKey0, 0) })
	r.KeyReset = sizes()

	onMain(func() {
		s.SelectTab(ui.TabHistory)
		objc.Msg(s.Window, "makeFirstResponder:", s.History.Table.View)
		r.PaneHistory = s.ZoomPane()
		r.EnabledHistory = viewMenuEnabled(s, "Zoom In")
		s.SelectTab(ui.TabResults)
	})

	zoomEditor(s, &r)
	r.EditorAfter = sizes()

	// The preview's table takes ⌘-scroll even while the inspector shows
	// another tab: the scroll goes to the view under the pointer.
	preview := s.Inspector.PreviewPane().Table.View

	onMain(func() {
		if !appkit.SendScroll(preview, 2, false, appkit.ModCommand) {
			r.Err = "CoreGraphics cannot build scroll events"
		}
	})
	r.PreviewScroll = sizes()

	onMain(func() { appkit.SendScroll(preview, 3, false, 0) })
	r.PreviewPlain = sizes()

	onMain(func() {
		appkit.SendScroll(preview, -2, false, appkit.ModCommand)
		r.PreviewBack = s.Zoom().Preview
	})

	// Inspect a table first: the saved state keeps tables and views only,
	// so a job that an earlier flow left in the inspector (the order
	// depends on which flows run) would leave nothing to save.
	users := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}

	onMain(func() { s.Inspector.Show(users) })

	if !waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == "users" && s.Inspector.TableLoaded() }) {
		r.Err = "users did not load before Reset Layout"
	}

	// Reset Layout returns every pane to Actual Size and keeps the
	// inspected object, its tab and the results.
	runID := func() int {
		if snap, ok := s.Results.Snapshot(); ok {
			return snap.ID
		}

		return 0
	}

	onMain(func() {
		appkit.SendScroll(s.Results.Table.View, 1, false, appkit.ModCommand)
		appkit.SendScroll(preview, 1, false, appkit.ModCommand)
		// Preview, not Schema: the old reset sent the inspector to Schema.
		s.Inspector.SelectSegment(inspectorPreviewTab)
		r.InspectedBefore, r.SegBefore, r.RunBefore = s.Inspector.Current().FullID(), s.Inspector.Segment(), runID()
		objc.Msg(objc.Msg(s.Split, "splitView"), "setPosition:ofDividerAtIndex:", float64(200), int64(0))
		r.SidebarDragged, _, _ = s.SidebarWidth()
		s.ResetLayout()
		r.SidebarReset, _, _ = s.SidebarWidth()

		layoutWindow(s.Window)
		head, star := s.SidebarHead(), s.SidebarStar()
		side := objc.Msg(head, "superview")
		r.SwitchX = appkit.ViewFrameIn(head, side).Origin.X
		st := appkit.ViewFrameIn(star, side)
		r.FilterX = appkit.ViewBounds(side).Size.Width - (st.Origin.X + st.Size.Width)
		r.ResetZoom = s.Zoom()
		r.InspectedAfter, r.SegAfter, r.RunAfter = s.Inspector.Current().FullID(), s.Inspector.Segment(), runID()

		u := s.State.Window(s.WindowID()).UI()
		if k := u.Inspected; k != nil {
			r.SavedInspected = k.Name
		}

		r.SavedRun = u.Results != nil
	})
	r.ResetSizes = sizes()

	collapseAll(s, &r)

	return r
}

// collapseAll expands a project and one of its datasets, then folds the
// tree with the explorer's Collapse All.
func collapseAll(s *ui.Shell, r *zoomResult) {
	m := s.Explorer.Model

	for _, ds := range []string{"", "samples"} {
		var id uint64

		onMain(func() {
			id, _ = m.Find("bigquery-public-data", ds, "")
			m.Expand(id)
			s.Explorer.Outline.Expand(id, false)
		})
		waitMain(loadTimeout, func() bool { return m.Loaded(id) })
	}

	onMain(func() {
		r.ExpandedBefore = len(m.ExpandedKeys())
		s.Explorer.CollapseAll()
		r.ExpandedAfter, r.SavedExpanded = len(m.ExpandedKeys()), len(s.State.Window(s.WindowID()).UI().Expanded)
	})
}

// zoomEditor zooms the editor from the View menu while it has focus, then
// by ⌘-scroll over the page, and returns it to Actual Size.
func zoomEditor(s *ui.Shell, r *zoomResult) {
	onMain(func() {
		s.Editor.Focus()
	})
	time.Sleep(settleDelay)
	onMain(func() {
		r.PaneEditor = s.ZoomPane()
		viewMenu(s, "Zoom In")
		r.EditorZoom = s.Zoom().Editor
	})
	waitEditorFont(s, r.Base.Editor+1)
	r.EditorMenu = editorFontSize(s)

	// One mouse-wheel notch over the page: WebKit sends the page a wheel
	// event with metaKey, which the page reports to Go.
	onMain(func() { appkit.SendScroll(s.Editor.Web.View, 1, false, appkit.ModCommand) })
	waitEditorFont(s, r.Base.Editor+2)
	r.EditorScroll = editorFontSize(s)

	onMain(func() { viewMenu(s, "Actual Size") })
	waitEditorFont(s, r.Base.Editor)
}

func waitEditorFont(s *ui.Shell, want float64) {
	deadline := time.Now().Add(loadTimeout)
	for time.Now().Before(deadline) && editorFontSize(s) != want {
		time.Sleep(100 * time.Millisecond)
	}
}

// editorFontSize reads Monaco's live font size (0 if the probe fails).
// Call from a worker goroutine.
func editorFontSize(s *ui.Shell) float64 {
	raw, err := s.Editor.ProbeOptions(selfTestTimeout)
	if err != nil {
		return 0
	}

	var o struct {
		FontSize float64 `json:"fontSize"`
	}

	if json.Unmarshal(raw, &o) != nil {
		return 0
	}

	return o.FontSize
}

// sendCmdKey sends ⌘ plus a key (down and up) through NSApp, as the
// keyboard does. Call on the main thread.
func sendCmdKey(s *ui.Shell, chars string, keyCode uint16, mods uint64) {
	win := objc.Send[int64](s.Window, "windowNumber")
	for _, typ := range []uint64{nsKeyDown, nsKeyUp} {
		ev := appkit.NewKeyEvent(typ, uint64(nsCommandKey)|mods, win, chars, keyCode)
		objc.Msg(s.NSApp, "sendEvent:", ev)
	}
}

// viewMenuItem returns the View menu and the index of its item title (-1
// if missing).
func viewMenuItem(s *ui.Shell, title string) (objc.ID, int64) {
	bar := objc.Msg(s.NSApp, "mainMenu")

	for k := range objc.Send[int64](bar, "numberOfItems") {
		sub := objc.Msg(objc.Msg(bar, "itemAtIndex:", k), "submenu")
		if sub != objc.Nil && objc.GoString(objc.Msg(sub, "title")) == "View" {
			return sub, objc.Send[int64](sub, "indexOfItemWithTitle:", objc.String(title))
		}
	}

	return objc.Nil, -1
}

// viewMenu runs a View menu item as a click would: opening the menu
// validates its items first.
func viewMenu(s *ui.Shell, title string) {
	if sub, i := viewMenuItem(s, title); i >= 0 {
		objc.Msg(sub, "update")
		objc.Msg(sub, "performActionForItemAtIndex:", i)
	}
}

// viewMenuEnabled validates the View menu and reports whether item title
// is enabled.
func viewMenuEnabled(s *ui.Shell, title string) bool {
	sub, i := viewMenuItem(s, title)
	if i < 0 {
		return false
	}

	objc.Msg(sub, "update")

	return objc.Send[bool](objc.Msg(sub, "itemAtIndex:", i), "isEnabled")
}

// lastTitleFont is the size of t's last column title (the first can be
// the results' Row gutter); 0 without columns.
func lastTitleFont(t *appkit.Table) float64 {
	ids := t.ColumnIDs()
	if len(ids) == 0 {
		return 0
	}

	return t.TitleFont(ids[len(ids)-1])
}

func zoomChecks(rep *Report, r zoomResult) {
	b := r.Base
	unchanged := func(z zoomSizes, keep ...string) string {
		var diff strings.Builder

		for _, f := range keep {
			var got, want float64

			switch f {
			case "editor":
				got, want = z.Editor, b.Editor
			case "results":
				got, want = z.Results, b.Results
			case "json":
				got, want = z.JSON, b.JSON
			case "preview":
				got, want = z.Preview, b.Preview
			case "history":
				got, want = z.History, b.History
			}

			if got != want {
				fmt.Fprintf(&diff, " %s %v→%v", f, want, got)
			}
		}

		return diff.String()
	}

	rep.check("zoom-base", r.Err == "" && b.Results == b.JSON && b.Results == b.Preview && b.Results == b.History && b.Editor > 0,
		"base sizes %+v %s", b, r.Err)
	rep.check("zoom-focus", r.PaneResults == app.ZoomResults && r.PaneEditor == app.ZoomEditor && r.PaneHistory == app.ZoomNone,
		"focused pane: results grid %d (responder %s, grid hidden %v), editor %d, History %d",
		r.PaneResults, r.Responder, r.GridHidden, r.PaneEditor, r.PaneHistory)
	rep.check("zoom-menu-enabled", r.EnabledResults && !r.EnabledHistory && !r.EnabledActualAtBase,
		"Zoom In enabled on the grid %v, on History %v; Actual Size at Actual Size %v",
		r.EnabledResults, r.EnabledHistory, r.EnabledActualAtBase)

	d := unchanged(r.KeyIn, "editor", "preview", "history")
	rep.check("zoom-key-in", r.KeyIn.Results == b.Results+1 && r.KeyIn.JSON == b.Results+1 && d == "",
		"⌘= on the grid: results %v, JSON %v (want %v);%s", r.KeyIn.Results, r.KeyIn.JSON, b.Results+1, d)

	d = unchanged(r.MenuIn, "editor", "preview", "history")
	rep.check("zoom-menu-in", r.MenuIn.Results == b.Results+2 && r.MenuIn.ResultsRow > b.ResultsRow && r.SavedResults == 2 && d == "",
		"View ▸ Zoom In: results %v (want %v), row %v (was %v), saved level %d;%s",
		r.MenuIn.Results, b.Results+2, r.MenuIn.ResultsRow, b.ResultsRow, r.SavedResults, d)
	// Column titles zoom with the cells; History's stay; ⌘0 restores both
	// the titles and the header row.
	wantTitle := b.ResultsTitle * (b.Results + 2) / b.Results
	rep.check("zoom-titles", b.ResultsTitle > 0 && math.Abs(r.MenuIn.ResultsTitle-wantTitle) < 0.01 &&
		r.MenuIn.HistoryTitle == b.HistoryTitle && r.KeyReset.ResultsTitle == b.ResultsTitle &&
		r.KeyReset.ResultsHeader == b.ResultsHeader,
		"results title %v → %v (want %v) → %v after ⌘0; History title %v → %v; header row %v → %v",
		b.ResultsTitle, r.MenuIn.ResultsTitle, wantTitle, r.KeyReset.ResultsTitle,
		b.HistoryTitle, r.MenuIn.HistoryTitle, b.ResultsHeader, r.KeyReset.ResultsHeader)
	rep.check("zoom-key-plus", r.KeyPlus.Results == b.Results+3, "⌘⇧=: results %v, want %v", r.KeyPlus.Results, b.Results+3)
	rep.check("zoom-key-out", r.KeyOut.Results == b.Results+2, "⌘-: results %v, want %v", r.KeyOut.Results, b.Results+2)

	d = unchanged(r.KeyReset, "editor", "results", "json", "preview", "history")
	rep.check("zoom-key-reset", d == "" && r.KeyReset.ResultsRow == b.ResultsRow, "⌘0:%s row %v (want %v)",
		d, r.KeyReset.ResultsRow, b.ResultsRow)

	d = unchanged(r.EditorAfter, "editor", "results", "preview", "history")
	rep.check("zoom-editor", r.EditorMenu == b.Editor+1 && r.EditorScroll == b.Editor+2 && d == "",
		"editor: Zoom In %v (want %v, level %d), ⌘-scroll %v (want %v), back to Actual Size;%s",
		r.EditorMenu, b.Editor+1, r.EditorZoom, r.EditorScroll, b.Editor+2, d)

	d = unchanged(r.PreviewScroll, "editor", "results", "history")
	rep.check("zoom-preview-scroll", r.Err == "" && r.PreviewScroll.Preview == b.Preview+2 && d == "",
		"two ⌘-scroll notches over the preview: %v (want %v);%s %s", r.PreviewScroll.Preview, b.Preview+2, d, r.Err)
	rep.check("zoom-plain-scroll", r.PreviewPlain.Preview == r.PreviewScroll.Preview && r.PreviewBack == 0,
		"a plain scroll left the preview at %v (want %v); two notches out: level %d",
		r.PreviewPlain.Preview, r.PreviewScroll.Preview, r.PreviewBack)

	d = unchanged(r.ResetSizes, "editor", "results", "json", "preview", "history")
	rep.check("zoom-reset-layout", r.ResetZoom == (app.Zoom{}) && d == "",
		"after Reset Layout: levels %+v;%s", r.ResetZoom, d)

	resetChecks(rep, r)
}

// resetChecks reports what the interface reset keeps and Collapse All.
func resetChecks(rep *Report, r zoomResult) {
	rep.check("reset-keeps-inspector", r.InspectedBefore != "" && r.InspectedAfter == r.InspectedBefore &&
		r.SegBefore == inspectorPreviewTab && r.SegAfter == r.SegBefore && r.SavedInspected != "" && strings.HasSuffix(r.InspectedBefore, r.SavedInspected),
		"inspector %q tab %d → %q tab %d, saved %q", r.InspectedBefore, r.SegBefore, r.InspectedAfter, r.SegAfter, r.SavedInspected)
	rep.check("reset-keeps-results", r.RunBefore != 0 && r.RunAfter == r.RunBefore && r.SavedRun,
		"results run %d → %d, saved reference kept %v", r.RunBefore, r.RunAfter, r.SavedRun)
	// 240 pt: the default at the default interface size, which the
	// smoke's 1280 pt window leaves uncut.
	rep.check("reset-sidebar-width", math.Abs(r.SidebarDragged-200) <= 1 && math.Abs(r.SidebarReset-240) <= 1,
		"sidebar dragged to %.1f pt, %.1f pt after the reset (want 240)", r.SidebarDragged, r.SidebarReset)
	rep.check("sidebar-switch-inset", r.FilterX > 0 && math.Abs(r.SwitchX-r.FilterX) <= 1,
		"search field starts %.1f pt from the left, the star ends %.1f pt from the right", r.SwitchX, r.FilterX)
	rep.check("explorer-collapse-all", r.ExpandedBefore >= 2 && r.ExpandedAfter == 0 && r.SavedExpanded == 0,
		"expanded %d before Collapse All, %d after, %d saved", r.ExpandedBefore, r.ExpandedAfter, r.SavedExpanded)
}
