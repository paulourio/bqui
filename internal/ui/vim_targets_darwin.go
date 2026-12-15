//go:build darwin

package ui

import (
	"math"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/vimnav"
)

const (
	canvasPanStep  = 48.0
	canvasZoomStep = 1.15
)

// --- Shared pane adapters ---------------------------------------------------

type resultsHandlers struct {
	ctx          vimnav.PaneContext
	onOpen       func(row int)
	onQuery      func(row int, newQuery bool) bool
	onPicker     func() bool
	onRefresh    func() bool
	onOpenWindow func() bool
}

func resultsPaneAdapter(id string, win objc.ID, p *ResultsPane) vimPane {
	return resultsPaneAdapterWith(id, win, p, resultsHandlers{ctx: vimnav.CtxResultsGrid})
}

func resultsPaneAdapterWith(id string, win objc.ID, p *ResultsPane, h resultsHandlers) vimPane {
	ctx := h.ctx
	if ctx == "" {
		ctx = vimnav.CtxResultsGrid
	}

	return vimPane{
		id:    id,
		ctx:   ctx,
		view:  p.View,
		table: p.Table,
		kind:  vimnav.FocusGrid,
		focus: func() bool {
			if p.FocusGrid(win) {
				return true
			}

			return objc.Send[bool](win, "makeFirstResponder:", p.Table.View)
		},
		isFocused: func(fr objc.ID) bool { return fr == p.Table.View },
		act:       func(act vimnav.Action) bool { return handleResultsAction(p, act, h) },
	}
}

func handleResultsAction(p *ResultsPane, act vimnav.Action, h resultsHandlers) bool {
	if p == nil || p.Table == nil {
		return false
	}

	t := p.Table

	switch act.Kind {
	case vimnav.ActionMove:
		return stepResultsGrid(t, act)
	case vimnav.ActionEdge:
		return handleResultsEdge(t, act)
	case vimnav.ActionPage:
		return pageResultsGrid(t, act)
	case vimnav.ActionToggleVisual:
		return toggleResultsVisual(t, act.Extend, act.WholeRow)
	case vimnav.ActionCopy:
		return copyResultsSelection(p, t, act)
	case vimnav.ActionOpen:
		return openResultsRow(p, t, h)
	case vimnav.ActionQuery:
		return queryResultsRow(t, act.NewQuery, h)
	case vimnav.ActionContextMenu:
		return t.PopUpContextMenu()
	case vimnav.ActionColumnMenu:
		return t.PopUpColumnHeaderMenu()
	case vimnav.ActionTablePicker:
		return h.onPicker != nil && h.onPicker()
	case vimnav.ActionFormatOrFit:
		p.AutoFit()

		return true
	case vimnav.ActionRefresh:
		return h.onRefresh != nil && h.onRefresh()
	case vimnav.ActionOpenWindow:
		return openResultsWindow(p, h)
	default:
		return false
	}
}

func stepResultsGrid(t *appkit.Table, act vimnav.Action) bool {
	if t.RowVisualActive() {
		return t.StepRowVisual(act.DRow)
	}

	return t.StepCell(act.DRow, act.DCol, act.Extend)
}

func pageResultsGrid(t *appkit.Table, act vimnav.Action) bool {
	if t.RowVisualActive() {
		return t.PageMoveRowVisual(act.DRow)
	}

	return t.PageMove(act.DRow, act.Extend)
}

func queryResultsRow(t *appkit.Table, newQuery bool, h resultsHandlers) bool {
	if h.onQuery == nil {
		return false
	}

	row, _ := t.ActiveCell()
	if row < 0 {
		return false
	}

	ok := h.onQuery(row, newQuery)
	t.CollapseRowVisual()

	return ok
}

func openResultsWindow(p *ResultsPane, h resultsHandlers) bool {
	if h.onOpenWindow != nil {
		return h.onOpenWindow()
	}

	if p.OpenWindow != nil && p.run != nil && app.CanOpenResultsWindow(p.snap) {
		p.OpenWindow()

		return true
	}

	return false
}

func handleResultsEdge(t *appkit.Table, act vimnav.Action) bool {
	if act.Horizontal {
		if t.RowVisualActive() {
			return false
		}

		return t.JumpColEdge(act.End, act.Extend)
	}

	if t.RowVisualActive() {
		if act.Count > 0 {
			return t.JumpRowVisual(act.Count - 1)
		}

		return t.JumpRowEdgeVisual(act.End)
	}

	if act.Count > 0 {
		return t.JumpRow(act.Count-1, act.Extend)
	}

	return t.JumpRowEdge(act.End, act.Extend)
}

func openResultsRow(p *ResultsPane, t *appkit.Table, h resultsHandlers) bool {
	row, colID := t.ActiveCell()
	if row < 0 {
		return false
	}

	if h.onOpen != nil {
		h.onOpen(row)
		t.CollapseRowVisual()

		return true
	}

	if colIdx, ok := columnIndex(colID); ok {
		p.InspectCell(row, colIdx)
	} else {
		p.inspectLine(row)
	}

	return true
}

func toggleResultsVisual(t *appkit.Table, extend, wholeRow bool) bool {
	if !extend {
		t.CollapseCellSelection()
		t.CollapseRowVisual()

		return true
	}

	if wholeRow {
		return t.StartRowVisual()
	}

	return t.EnsureActiveCell()
}

func copyResultsSelection(p *ResultsPane, t *appkit.Table, act vimnav.Action) bool {
	rows := t.Rows()
	if rows <= 0 {
		return false
	}

	switch act.CopyKind {
	case vimnav.CopyJSON:
		return copyResultsJSON(p, t, act, rows)
	case vimnav.CopySecondary:
		return copyResultsCellOrBlock(p, t)
	case vimnav.CopyPrimary:
	}

	if t.RowVisualActive() {
		row, _ := t.ActiveCell()
		if row < 0 {
			return false
		}

		p.copySelected(app.CopyTSV, row)
		t.CollapseRowVisual()

		return true
	}

	if !act.WholeRow {
		p.copySelected(app.CopyTSV, -1)
		t.CollapseCellSelection()

		return true
	}

	row, ok := t.FirstSelectedRow()
	if !ok {
		return false
	}

	last := min(row+max(act.Count, 1)-1, rows-1)

	return p.copyRowRange(app.CopyTSV, row, last)
}

func copyResultsCellOrBlock(p *ResultsPane, t *appkit.Table) bool {
	if t.RowVisualActive() {
		row, _ := t.ActiveCell()
		if row < 0 {
			return false
		}

		p.copySelected(app.CopyTSV, row)
		t.CollapseRowVisual()

		return true
	}

	if len(t.SelectedColumns()) > 1 || objc.Send[int64](t.View, "numberOfSelectedRows") > 1 {
		p.copySelected(app.CopyTSV, -1)
		t.CollapseCellSelection()

		return true
	}

	row, colID := t.ActiveCell()
	if row < 0 {
		return false
	}

	if colIdx, ok := columnIndex(colID); ok && colIdx < len(p.cols) {
		p.copyCell(row, colIdx)
		t.CollapseCellSelection()

		return true
	}

	return p.copyRowRange(app.CopyTSV, row, row)
}

func copyResultsJSON(p *ResultsPane, t *appkit.Table, act vimnav.Action, rows int) bool {
	if t.RowVisualActive() || objc.Send[int64](t.View, "numberOfSelectedRows") > 1 {
		row, _ := t.ActiveCell()
		if row < 0 {
			return false
		}

		p.copySelected(app.CopyNDJSON, row)
		t.CollapseCellSelection()
		t.CollapseRowVisual()

		return true
	}

	row, ok := t.FirstSelectedRow()
	if !ok {
		return false
	}

	if act.Count > 1 {
		return p.copyRowRange(app.CopyNDJSON, row, min(row+act.Count-1, rows-1))
	}

	p.copyRow(app.CopyRowJSON, row)

	return true
}

func tablePaneAdapter(id string, win objc.ID, t *appkit.Table, view, filter objc.ID, onOpen func(int), onCopy func()) vimPane {
	return vimPane{
		id:         id,
		view:       view,
		filterView: filter,
		kind:       vimnav.FocusTable,
		focus: func() bool {
			if t.Rows() > 0 {
				if _, ok := t.FirstSelectedRow(); !ok {
					t.JumpRow(0, false)
				}
			}

			return objc.Send[bool](win, "makeFirstResponder:", t.View)
		},
		isFocused: func(fr objc.ID) bool { return fr == t.View },
		act: func(act vimnav.Action) bool {
			return handleTableAction(win, t, filter, act, onOpen, onCopy)
		},
	}
}

func handleTableAction(win objc.ID, t *appkit.Table, filter objc.ID, act vimnav.Action, onOpen func(int), onCopy func()) bool {
	switch act.Kind {
	case vimnav.ActionMove:
		return t.StepCell(act.DRow, act.DCol, false)
	case vimnav.ActionEdge:
		if act.Horizontal {
			return t.JumpColEdge(act.End, false)
		}

		if act.Count > 0 {
			return t.JumpRow(act.Count-1, false)
		}

		return t.JumpRowEdge(act.End, false)
	case vimnav.ActionPage:
		return t.PageMove(act.DRow, false)
	case vimnav.ActionFocusFilter:
		if filter != objc.Nil && appkit.IsVisible(filter) {
			return objc.Send[bool](win, "makeFirstResponder:", filter)
		}
	case vimnav.ActionOpen:
		if onOpen != nil {
			if row, ok := t.FirstSelectedRow(); ok {
				onOpen(row)

				return true
			}
		}
	case vimnav.ActionCopy:
		if onCopy != nil && objc.Send[int64](t.View, "numberOfSelectedRows") > 0 {
			onCopy()

			return true
		}
	case vimnav.ActionContextMenu:
		return t.PopUpContextMenu()
	case vimnav.ActionColumnMenu:
		return t.PopUpColumnHeaderMenu()
	default:
	}

	return false
}

type outlineHandlers struct {
	ctx        vimnav.PaneContext
	ctxFn      func() vimnav.PaneContext
	open       func(uint64)
	insert     func(uint64)
	copy       func(uint64)
	copyKind   func(uint64, vimnav.CopyKind) bool
	query      func(uint64, bool) bool
	preview    func(uint64) bool
	format     func(uint64) bool
	refresh    func(uint64) bool
	openWindow func(uint64) bool
	back       func() bool
	tree       func(uint64, vimnav.ActionKind) bool
}

func outlinePaneAdapter(id string, win objc.ID, o *appkit.Outline, view, filter objc.ID, h outlineHandlers) vimPane {
	return vimPane{
		id:         id,
		ctx:        h.ctx,
		ctxFn:      h.ctxFn,
		view:       view,
		filterView: filter,
		kind:       vimnav.FocusOutline,
		focus: func() bool {
			if o.Selected() == 0 && o.Rows() > 0 {
				o.JumpRow(0)
			}

			return objc.Send[bool](win, "makeFirstResponder:", o.View)
		},
		isFocused: func(fr objc.ID) bool { return fr == o.View },
		act: func(act vimnav.Action) bool {
			return handleOutlineAction(win, o, filter, act, h)
		},
	}
}

func handleOutlineAction(win objc.ID, o *appkit.Outline, filter objc.ID, act vimnav.Action, h outlineHandlers) bool {
	switch act.Kind {
	case vimnav.ActionMove:
		return o.StepRow(act.DRow)
	case vimnav.ActionEdge:
		if act.Count > 0 {
			return o.JumpRow(act.Count - 1)
		}

		return o.JumpEdge(act.End)
	case vimnav.ActionPage:
		return o.PageMove(act.DRow)
	case vimnav.ActionSectionJump:
		return o.StepSection(act.DRow)
	case vimnav.ActionExpand:
		return o.ExpandSelected()
	case vimnav.ActionCollapseOrParent:
		return o.CollapseOrParent()
	case vimnav.ActionFocusFilter:
		if filter != objc.Nil && appkit.IsVisible(filter) {
			return objc.Send[bool](win, "makeFirstResponder:", filter)
		}
	case vimnav.ActionOpen:
		return runOutlineItemAction(o, h.open)
	case vimnav.ActionInsertRef:
		return runOutlineItemAction(o, h.insert)
	case vimnav.ActionCopy:
		if h.copyKind != nil {
			return h.copyKind(o.Selected(), act.CopyKind)
		}

		return runOutlineItemAction(o, h.copy)
	case vimnav.ActionContextMenu:
		return o.PopUpContextMenu()
	default:
		return handleOutlineDomainAction(o.Selected(), act, h)
	}

	return false
}

func handleOutlineDomainAction(sel uint64, act vimnav.Action, h outlineHandlers) bool {
	switch act.Kind {
	case vimnav.ActionQuery:
		return h.query != nil && h.query(sel, act.NewQuery)
	case vimnav.ActionPreview:
		return h.preview != nil && h.preview(sel)
	case vimnav.ActionFormatOrFit:
		return h.format != nil && h.format(sel)
	case vimnav.ActionRefresh:
		return h.refresh != nil && h.refresh(sel)
	case vimnav.ActionOpenWindow:
		return h.openWindow != nil && h.openWindow(sel)
	case vimnav.ActionBack:
		return h.back != nil && h.back()
	case vimnav.ActionNewQuery, vimnav.ActionNewFolder, vimnav.ActionRename, vimnav.ActionDelete:
		return h.tree != nil && h.tree(sel, act.Kind)
	default:
		return false
	}
}

func runOutlineItemAction(o *appkit.Outline, fn func(uint64)) bool {
	if fn == nil {
		return false
	}

	item := o.Selected()
	if item == 0 {
		return false
	}

	fn(item)

	return true
}

func canvasPaneAdapterWithMenu(id string, win, view, canvas, scroll objc.ID, allowWindowFocus bool, onZoomChange, onResetZoom func(), onMenu func() bool) vimPane {
	return vimPane{
		id:   id,
		ctx:  vimnav.CtxCanvas,
		view: view,
		kind: vimnav.FocusCanvas,
		focus: func() bool {
			return objc.Send[bool](win, "makeFirstResponder:", canvas)
		},
		isFocused: func(fr objc.ID) bool {
			if fr == canvas {
				return true
			}

			return allowWindowFocus && (fr == win || fr == objc.Nil)
		},
		act: func(act vimnav.Action) bool {
			if act.Kind == vimnav.ActionContextMenu && onMenu != nil {
				return onMenu()
			}

			return handleCanvasAction(scroll, act, onZoomChange, onResetZoom)
		},
	}
}

func handleCanvasAction(scroll objc.ID, act vimnav.Action, onZoomChange, onResetZoom func()) bool {
	switch act.Kind {
	case vimnav.ActionMove:
		if scroll == objc.Nil {
			return false
		}

		vis := objc.Send[appkit.Rect](scroll, "documentVisibleRect")
		dx := float64(act.DCol) * canvasPanStep
		dy := float64(act.DRow) * canvasPanStep
		appkit.ScrollDocumentTo(scroll, appkit.Point{X: vis.Origin.X + dx, Y: vis.Origin.Y + dy})

		return true
	case vimnav.ActionZoom:
		return zoomCanvas(scroll, act.ZoomDelta, onZoomChange, onResetZoom)
	default:
		return false
	}
}

func zoomCanvas(scroll objc.ID, delta int, onZoomChange, onResetZoom func()) bool {
	if delta == 0 {
		if onResetZoom != nil {
			onResetZoom()

			return true
		}

		if scroll != objc.Nil {
			objc.Msg(scroll, "setMagnification:", 1.0)
			if onZoomChange != nil {
				onZoomChange()
			}

			return true
		}

		return false
	}

	if scroll == objc.Nil {
		return false
	}

	mag := objc.Send[float64](scroll, "magnification")
	minMag := objc.Send[float64](scroll, "minMagnification")
	maxMag := objc.Send[float64](scroll, "maxMagnification")
	if minMag <= 0 {
		minMag = 0.2
	}

	if maxMag < minMag {
		maxMag = 4.0
	}

	next := min(max(mag*math.Pow(canvasZoomStep, float64(delta)), minMag), maxMag)
	objc.Msg(scroll, "setMagnification:", next)

	if onZoomChange != nil {
		onZoomChange()
	}

	return true
}

func runPanesVimPane(id string, win objc.ID, rp *runPanes, tab int) (vimPane, bool) {
	if rp == nil {
		return vimPane{}, false
	}

	switch tab {
	case TabResults:
		vp, ok := visibleResultsVimPane(id, win, rp.Results)
		vp.label = "RESULTS"

		return vp, ok
	case TabJSON:
		vp, ok := visibleJSONVimPane(id, win, rp.JSON)
		vp.label = "JSON"

		return vp, ok
	case TabChart:
		if rp.Chart != nil && appkit.IsVisible(rp.Chart.Canvas) {
			ch := rp.Chart
			vp := canvasPaneAdapterWithMenu(id, win, ch.View, ch.Canvas, objc.Nil, false, nil, nil, func() bool {
				if ch.tb != nil && ch.tb.More != objc.Nil && appkit.IsVisible(ch.tb.More) {
					objc.Msg(ch.tb.More, "performClick:", objc.Nil)

					return true
				}

				return false
			})
			vp.label = "CHART"

			return vp, true
		}
	case TabPlan:
		vp, ok := visiblePlanVimPane(id, win, rp.Plan)
		vp.label = "PLAN"

		return vp, ok
	case TabGraph:
		if rp.Graph != nil && appkit.IsVisible(rp.Graph.Canvas) {
			g := rp.Graph
			vp := canvasPaneAdapterWithMenu(id, win, g.View, g.Canvas, g.Scroll, false, func() {
				g.fit()
				g.minimap.update()
			}, g.resetZoom, func() bool {
				items := g.Menu(appkit.Point{X: 16, Y: 16})
				if len(items) == 0 {
					return false
				}

				appkit.PopUpMenuAt(g.Canvas, appkit.Point{X: 24, Y: 24}, items)

				return true
			})
			vp.label = "GRAPH"

			return vp, true
		}
	case TabJob:
		if rp.Job != nil && appkit.IsVisible(rp.Job.Outline.View) {
			vp := outlinePaneAdapter(id, win, rp.Job.Outline, rp.Job.View, objc.Nil,
				detailsOutlineHandlers(rp.Job.src, rp.Job.Outline, rp.Job.fit, rp.Job.shell, nil, nil, nil))
			vp.label = "JOB"

			return vp, true
		}
	}

	return vimPane{}, false
}

func visibleResultsVimPane(id string, win objc.ID, p *ResultsPane) (vimPane, bool) {
	if p == nil || !appkit.IsVisible(p.Table.View) {
		return vimPane{}, false
	}

	return resultsPaneAdapter(id, win, p), true
}

func visibleJSONVimPane(id string, win objc.ID, p *JSONPane) (vimPane, bool) {
	if p == nil || !appkit.IsVisible(p.Table.View) {
		return vimPane{}, false
	}

	return tablePaneAdapter(id, win, p.Table, p.View, objc.Nil,
		func(row int) { p.inspect(row) },
		p.copyRows,
	), true
}

func visiblePlanVimPane(id string, win objc.ID, p *PlanPane) (vimPane, bool) {
	if p == nil || !appkit.IsVisible(p.Outline.View) {
		return vimPane{}, false
	}

	return outlinePaneAdapter(id, win, p.Outline, p.View, objc.Nil, outlineHandlers{
		open: p.selectItem,
		copy: func(item uint64) { copyStringIfNonEmpty(p.copyText(item)) },
	}), true
}

// --- Shell vimHost ----------------------------------------------------------

type shellVimHost struct {
	s *Shell
}

func (h shellVimHost) panes() []vimPane {
	s := h.s
	if s == nil || s.closed {
		return nil
	}

	var out []vimPane

	if sp, ok := s.sidebarVimPane(); ok {
		out = append(out, sp)
	}

	out = append(out, s.contentVimPanes()...)

	if !s.paneCollapsed(inspectorItem) && s.Inspector != nil {
		if ip, ok := inspectorVimPane(s.Window, s.Inspector); ok {
			out = append(out, ip)
		}
	}

	return out
}

func (s *Shell) sidebarVimPane() (vimPane, bool) {
	if s.paneCollapsed(sidebarItem) || s.unified == nil || !appkit.IsVisible(s.unified.Outline.View) {
		return vimPane{}, false
	}

	u := s.unified

	vp := outlinePaneAdapter("sidebar", s.Window, u.Outline, u.View, u.Filter, outlineHandlers{
		ctxFn: u.activePaneContext,
		open:  u.openVimRow,
		insert: func(uint64) {
			if s.insertEnabled() {
				s.InsertReference()
			}
		},
		copyKind:   u.vimCopy,
		query:      u.vimQuery,
		preview:    u.vimPreview,
		refresh:    u.vimRefresh,
		openWindow: u.vimOpenWindow,
		tree:       u.vimTreeAction,
	})
	vp.label = "SIDEBAR"

	return vp, true
}

func copyStringIfNonEmpty(txt string) {
	if txt != "" {
		appkit.CopyToPasteboard(txt)
	}
}

func (s *Shell) contentVimPanes() []vimPane {
	if s.ContentCollapsed() {
		return nil
	}

	var out []vimPane

	if s.Editor != nil && s.Editor.Web != nil && appkit.IsVisible(s.Editor.Web.View) {
		kind := vimnav.FocusEditor
		if s.vimCfg.Editor {
			kind = vimnav.FocusVimEditor
		}

		out = append(out, vimPane{
			id:        "editor",
			label:     "EDITOR",
			view:      s.Editor.Web.View,
			kind:      kind,
			focus:     func() bool { s.Editor.Focus(); return true },
			isFocused: s.Editor.isViewOrDescendant,
		})
	}

	if s.pick != nil && s.pick.list != nil && !s.pick.list.isFolded && appkit.IsVisible(s.pick.list.outline.View) {
		l := s.pick.list
		vp := outlinePaneAdapter("jobs", s.Window, l.outline, l.View, objc.Nil, outlineHandlers{open: l.doubleClicked})
		vp.label = "JOBS"
		out = append(out, vp)
	}

	if bp, ok := s.bottomVimPane(); ok {
		out = append(out, bp)
	}

	return out
}

func (s *Shell) bottomVimPane() (vimPane, bool) {
	tab := s.SelectedTab()
	if vp, ok := runPanesVimPane("bottom", s.Window, &s.runPanes, tab); ok {
		return vp, true
	}

	switch tab {
	case TabLineage:
		if s.lineage != nil && s.lineage.tab != nil && appkit.IsVisible(s.lineage.tab.Canvas) {
			lp := s.lineage.tab
			vp := canvasPaneAdapterWithMenu("bottom", s.Window, lp.View, lp.Canvas, lp.Scroll, false, func() {
				lp.fit()
				lp.minimap.update()
			}, lp.zoomToFit, func() bool {
				return popUpLineageMenu(lp)
			})
			vp.label = "LINEAGE"

			return vp, true
		}
	case TabDiags:
		if s.Diags != nil && appkit.IsVisible(s.Diags.Table.View) {
			vp := tablePaneAdapter("bottom", s.Window, s.Diags.Table, s.Diags.View, s.Diags.search,
				s.Diags.goToRow,
				func() { objc.Msg(s.Diags.Table.View, "copy:", objc.Nil) },
			)
			vp.label = "DIAGS"

			return vp, true
		}
	case TabHistory:
		return s.historyVimPane()
	}

	return vimPane{}, false
}

func (s *Shell) historyVimPane() (vimPane, bool) {
	if s.History == nil {
		return vimPane{}, false
	}

	if !s.History.jobsScope() && s.History.Runs != nil && appkit.IsVisible(s.History.Runs.Table.View) {
		r := s.History.Runs
		vp := tablePaneAdapter("bottom", s.Window, r.Table, s.History.View, s.History.search,
			r.openResults,
			func() { objc.Msg(r.Table.View, "copy:", objc.Nil) },
		)
		vp.label = "HISTORY"

		return vp, true
	}

	if appkit.IsVisible(s.History.Table.View) {
		vp := tablePaneAdapter("bottom", s.Window, s.History.Table, s.History.View, s.History.search,
			s.History.openInEditor,
			func() { objc.Msg(s.History.Table.View, "copy:", objc.Nil) },
		)
		vp.label = "HISTORY"

		return vp, true
	}

	return vimPane{}, false
}

func popUpLineageMenu(lp *LineagePane) bool {
	if lp == nil || lp.Canvas == objc.Nil {
		return false
	}

	items := lp.Menu(appkit.Point{X: 8, Y: 8})
	if len(items) == 0 {
		return false
	}

	appkit.PopUpMenuAt(lp.Canvas, appkit.Point{X: 24, Y: 24}, items)

	return true
}

func inspectorVimPane(win objc.ID, p *InspectorPane) (vimPane, bool) {
	if p == nil {
		return vimPane{}, false
	}

	if vp, ok := rowInspectorVimPane("inspector", win, p.View, p.rows, p.editorShell(), func() bool {
		return p.LeaveRow(win)
	}); ok {
		vp.label = "INSPECTOR"

		return vp, true
	}

	switch p.Segment() {
	case segSchema:
		if p.schema != nil && appkit.IsVisible(p.schema.View) {
			vp := outlinePaneAdapter("inspector", win, p.schema, p.View, objc.Nil, schemaOutlineHandlers(p))
			vp.label = "INSPECTOR"

			return vp, true
		}
	case segDetails:
		if p.details != nil && appkit.IsVisible(p.details.View) {
			vp := outlinePaneAdapter("inspector", win, p.details, p.View, objc.Nil, detailsOutlineHandlers(
				p.detailsSrc, p.details, p.detailsFit, p.editorShell(),
				p.QueryObject,
				func() bool { p.Refresh(); return true },
				p.PopOutWindow,
			))
			vp.label = "INSPECTOR"

			return vp, true
		}
	case segPreview:
		return inspectorPreviewVimPane(win, p)
	case segPartitions:
		return inspectorPartitionsVimPane(win, p)
	}

	return vimPane{}, false
}

func inspectorPreviewVimPane(win objc.ID, p *InspectorPane) (vimPane, bool) {
	if p.preview != nil && appkit.IsVisible(p.preview.Table.View) {
		vp := resultsPaneAdapterWith("inspector", win, p.preview, resultsHandlers{
			ctx:          vimnav.CtxInspectorPreview,
			onQuery:      func(_ int, newQuery bool) bool { return p.QueryObject(newQuery) },
			onRefresh:    func() bool { p.Refresh(); return true },
			onOpenWindow: p.PopOutWindow,
		})
		vp.label = "INSPECTOR"

		return vp, true
	}

	if p.ViewPromptVisible() && appkit.IsVisible(p.previewHolder) {
		return vimPane{
			id:        "inspector",
			label:     "INSPECTOR",
			ctx:       vimnav.CtxInspectorPreview,
			view:      p.View,
			kind:      vimnav.FocusTable,
			focus:     func() bool { return objc.Send[bool](win, "makeFirstResponder:", p.previewHolder) },
			isFocused: func(fr objc.ID) bool { return isResponderInView(fr, p.previewHolder) },
			act: func(act vimnav.Action) bool {
				switch act.Kind {
				case vimnav.ActionOpen, vimnav.ActionRename, vimnav.ActionRefresh:
					p.LoadViewPreview()

					return true
				case vimnav.ActionQuery:
					return p.QueryObject(act.NewQuery)
				case vimnav.ActionOpenWindow:
					return p.PopOutWindow()
				default:
					return false
				}
			},
		}, true
	}

	return vimPane{}, false
}

func inspectorPartitionsVimPane(win objc.ID, p *InspectorPane) (vimPane, bool) {
	if p.parts == nil {
		return vimPane{}, false
	}

	if p.parts.pane != nil && appkit.IsVisible(p.parts.pane.Table.View) {
		vp := resultsPaneAdapterWith("inspector", win, p.parts.pane, resultsHandlers{
			ctx:    vimnav.CtxInspectorPartitions,
			onOpen: p.QueryPartitions,
			onQuery: func(row int, newQuery bool) bool {
				if newQuery {
					p.QueryPartitionsInNewQuery(row)
				} else {
					p.QueryPartitions(row)
				}

				return true
			},
			onPicker:     p.PopUpPartitionsPicker,
			onRefresh:    func() bool { p.RefreshPartitions(); return true },
			onOpenWindow: p.PopOutWindow,
		})
		vp.label = "INSPECTOR"

		return vp, true
	}

	if appkit.IsVisible(p.parts.holder) && !objc.Send[bool](p.parts.message, "isHidden") {
		return vimPane{
			id:        "inspector",
			label:     "INSPECTOR",
			ctx:       vimnav.CtxInspectorPartitions,
			view:      p.View,
			kind:      vimnav.FocusTable,
			focus:     func() bool { return objc.Send[bool](win, "makeFirstResponder:", p.parts.holder) },
			isFocused: func(fr objc.ID) bool { return isResponderInView(fr, p.parts.holder) },
			act: func(act vimnav.Action) bool {
				switch act.Kind {
				case vimnav.ActionRefresh:
					p.RefreshPartitions()

					return true
				case vimnav.ActionTablePicker:
					return p.PopUpPartitionsPicker()
				case vimnav.ActionOpenWindow:
					return p.PopOutWindow()
				default:
					return false
				}
			},
		}, true
	}

	return vimPane{}, false
}

func schemaOutlineHandlers(p *InspectorPane) outlineHandlers {
	return outlineHandlers{
		ctx:    vimnav.CtxInspectorSchema,
		open:   func(item uint64) { openSchemaField(p, item) },
		insert: func(item uint64) { insertSchemaField(p, item) },
		copyKind: func(item uint64, kind vimnav.CopyKind) bool {
			return copySchemaField(p, item, kind)
		},
		query:      func(_ uint64, newQuery bool) bool { return p.QueryObject(newQuery) },
		refresh:    func(uint64) bool { p.Refresh(); return true },
		openWindow: func(uint64) bool { return p.PopOutWindow() },
	}
}

func openSchemaField(p *InspectorPane, item uint64) {
	f, ok := p.schemaSrc.fields[item]
	if !ok {
		return
	}

	if f.Group {
		if p.schema.IsExpanded(item) {
			p.schema.Collapse(item, false)
		} else {
			p.schema.Expand(item, false)
		}

		return
	}

	if sh := p.editorShell(); sh != nil {
		sh.Editor.InsertText(p.schemaSrc.path(item))
		objc.Msg(sh.Window, "makeKeyAndOrderFront:", objc.Nil)
		sh.Editor.Focus()
	}
}

func insertSchemaField(p *InspectorPane, item uint64) {
	f, ok := p.schemaSrc.fields[item]
	if !ok || f.Group {
		return
	}

	if sh := p.editorShell(); sh != nil {
		sh.Editor.InsertText(p.schemaSrc.path(item))
	}
}

func copySchemaField(p *InspectorPane, item uint64, kind vimnav.CopyKind) bool {
	if kind == vimnav.CopyJSON {
		return p.copySchemaJSON(item)
	}

	f, ok := p.schemaSrc.fields[item]
	if !ok || f.Group {
		return false
	}

	if kind == vimnav.CopySecondary {
		appkit.CopyToPasteboard(p.schemaSrc.path(item))
	} else {
		appkit.CopyToPasteboard(f.Name)
	}

	return true
}

func detailsOutlineHandlers(src *detailsSource, o *appkit.Outline, fit *columnFit, sh *Shell, onQuery func(bool) bool, onRefresh, onOpenWin func() bool) outlineHandlers {
	return outlineHandlers{
		ctx: vimnav.CtxInspectorDetails,
		open: func(item uint64) {
			openDetailRow(src, o, item, sh)
		},
		copyKind: func(item uint64, kind vimnav.CopyKind) bool {
			return copyDetailRow(src, item, kind, sh)
		},
		preview: func(item uint64) bool {
			r, ok := src.rows[item]
			if !ok || r.Table == nil || sh == nil {
				return false
			}

			sh.Preview(sh.tableObject(*r.Table))

			return true
		},
		format: func(item uint64) bool {
			r, ok := src.rows[item]
			if !ok || r.Body == nil {
				return false
			}

			it := src.formatItem(item, r, src.sqlRows[item], sh, redrawDetails(o, fit))
			if it.Run == nil || (it.Enabled != nil && !it.Enabled()) {
				return false
			}

			it.Run()

			return true
		},
		query: func(_ uint64, newQuery bool) bool {
			return onQuery != nil && onQuery(newQuery)
		},
		refresh: func(uint64) bool {
			return onRefresh != nil && onRefresh()
		},
		openWindow: func(uint64) bool {
			return onOpenWin != nil && onOpenWin()
		},
	}
}

func openDetailRow(src *detailsSource, o *appkit.Outline, item uint64, sh *Shell) {
	r, ok := src.rows[item]
	if !ok {
		return
	}

	switch {
	case r.Body != nil && sh != nil:
		sh.OpenSQLInNewQuery(r.Body.Owner, src.wholeSQL(item))
		objc.Msg(sh.Window, "makeKeyAndOrderFront:", objc.Nil)
		sh.Editor.Focus()
	case r.Table != nil && sh != nil:
		sh.Inspect(sh.tableObject(*r.Table))
	case r.Step != nil:
		cycleDetailStepVar(src, o, r.Step)
	}
}

func cycleDetailStepVar(src *detailsSource, o *appkit.Outline, step *app.StepBody) {
	if step == nil {
		return
	}

	var vars []int
	for _, line := range step.Lines(false) {
		for _, seg := range line {
			if seg.Var != plan.NoVar && !slices.Contains(vars, seg.Var) {
				vars = append(vars, seg.Var)
			}
		}
	}

	if len(vars) == 0 {
		return
	}

	next := vars[0]
	for i, v := range vars {
		if v == src.selVar {
			if i+1 < len(vars) {
				next = vars[i+1]
			} else {
				next = plan.NoVar
			}

			break
		}
	}

	src.selVar = next
	o.RedrawVisible()
}

func copyDetailRow(src *detailsSource, item uint64, kind vimnav.CopyKind, sh *Shell) bool {
	r, ok := src.shownRow(item)
	if !ok {
		return false
	}

	if kind == vimnav.CopySecondary {
		appkit.CopyToPasteboard(r.Key + ": " + r.Value)

		return true
	}

	switch {
	case r.Body != nil:
		src.copySQL(item, sh)
	case r.Table != nil:
		appkit.CopyToPasteboard(r.Table.String())
	case r.Step != nil:
		appkit.CopyToPasteboard(app.FormatStepText(strings.TrimSuffix(r.Key, " ⓘ"), r.Value))
	default:
		appkit.CopyToPasteboard(r.Value)
	}

	return true
}

func rowInspectorVimPane(id string, win, view objc.ID, r *rowInspector, sh *Shell, onBack func() bool) (vimPane, bool) {
	if r == nil {
		return vimPane{}, false
	}

	if r.values != nil && appkit.IsVisible(r.values.View) {
		return outlinePaneAdapter(id, win, r.values, view, objc.Nil, outlineHandlers{
			ctx: vimnav.CtxInspectorRow,
			open: func(item uint64) {
				openRowInspectorItem(r, item, sh)
			},
			insert: func(item uint64) {
				if n, ok := r.valueSrc.nodes[item]; ok && r.o.InsertPath != nil {
					r.o.InsertPath(n.Path)
				}
			},
			copyKind: func(item uint64, kind vimnav.CopyKind) bool {
				return copyRowInspectorItem(r, item, kind)
			},
			back: onBack,
		}), true
	}

	if r.ShowsJSON() && r.rj.text != nil && appkit.IsVisible(r.rj.text.View) {
		return rowJSONTextVimPane(id, win, view, r, onBack), true
	}

	return vimPane{}, false
}

func openRowInspectorItem(r *rowInspector, item uint64, sh *Shell) {
	if r.valueSrc.Expandable(item) {
		if r.values.IsExpanded(item) {
			r.values.Collapse(item, false)
		} else {
			r.values.Expand(item, false)
		}

		return
	}

	if n, ok := r.valueSrc.nodes[item]; ok && r.o.InsertPath != nil {
		r.o.InsertPath(n.Path)
		if sh != nil {
			objc.Msg(sh.Window, "makeKeyAndOrderFront:", objc.Nil)
			sh.Editor.Focus()
		}
	}
}

func copyRowInspectorItem(r *rowInspector, item uint64, kind vimnav.CopyKind) bool {
	if kind == vimnav.CopyJSON {
		r.Copy()

		return true
	}

	n, ok := r.valueSrc.nodes[item]
	if !ok {
		return false
	}

	if kind == vimnav.CopySecondary {
		appkit.CopyToPasteboard(n.Path)
	} else {
		r.copyValue(n.Value())
	}

	return true
}

func rowJSONTextVimPane(id string, win, view objc.ID, r *rowInspector, onBack func() bool) vimPane {
	tv := r.rj.text

	return vimPane{
		id:        id,
		ctx:       vimnav.CtxInspectorRow,
		view:      view,
		kind:      vimnav.FocusTable,
		focus:     func() bool { return objc.Send[bool](win, "makeFirstResponder:", tv.View) },
		isFocused: func(fr objc.ID) bool { return isResponderInView(fr, tv.Scroll) },
		act: func(act vimnav.Action) bool {
			return handleTextScrollAction(tv.Scroll, tv.View, act, r.Copy, onBack)
		},
	}
}

func handleTextScrollAction(scroll, docView objc.ID, act vimnav.Action, onCopy func(), onBack func() bool) bool {
	if scroll == objc.Nil {
		return false
	}

	vis := objc.Send[appkit.Rect](scroll, "documentVisibleRect")
	doc := objc.Send[appkit.Rect](docView, "bounds")

	switch act.Kind {
	case vimnav.ActionMove:
		dx := float64(act.DCol) * 24.0
		dy := float64(act.DRow) * 18.0
		appkit.ScrollDocumentTo(scroll, appkit.Point{
			X: max(0, min(vis.Origin.X+dx, max(0, doc.Size.Width-vis.Size.Width))),
			Y: max(0, min(vis.Origin.Y+dy, max(0, doc.Size.Height-vis.Size.Height))),
		})

		return true
	case vimnav.ActionPage:
		step := max(vis.Size.Height/2, 36.0)
		dy := float64(act.DRow) * step
		appkit.ScrollDocumentTo(scroll, appkit.Point{
			X: vis.Origin.X,
			Y: max(0, min(vis.Origin.Y+dy, max(0, doc.Size.Height-vis.Size.Height))),
		})

		return true
	case vimnav.ActionEdge:
		appkit.ScrollDocumentTo(scroll, textEdgePoint(vis, doc, act.Horizontal, act.End))

		return true
	case vimnav.ActionCopy:
		if onCopy != nil {
			onCopy()

			return true
		}
	case vimnav.ActionBack:
		return onBack != nil && onBack()
	default:
	}

	return false
}

func textEdgePoint(vis, doc appkit.Rect, horizontal, end bool) appkit.Point {
	pt := vis.Origin
	if horizontal {
		if end {
			pt.X = max(0, doc.Size.Width-vis.Size.Width)
		} else {
			pt.X = 0
		}

		return pt
	}

	if end {
		pt.Y = max(0, doc.Size.Height-vis.Size.Height)
	} else {
		pt.Y = 0
	}

	return pt
}

func (s *Shell) switchBottomTabKeepingFocus(tabID int, refocus bool) {
	s.ShowBottomTab(tabID)
	if refocus {
		if bp, ok := s.bottomVimPane(); ok && bp.focus != nil {
			bp.focus()
		}
	}
}

func (h shellVimHost) switchTab(delta, index int) bool {
	s := h.s
	if s == nil || s.closed {
		return false
	}

	fr := objc.Msg(s.Window, "firstResponder")
	if !s.paneCollapsed(inspectorItem) && s.Inspector != nil && isResponderInView(fr, s.Inspector.View) {
		if !switchInspectorTab(s.Inspector, delta, index) {
			return false
		}

		if ip, ok := inspectorVimPane(s.Window, s.Inspector); ok && ip.focus != nil {
			ip.focus()
		}

		return true
	}

	if len(s.tabOrder) == 0 {
		return false
	}

	var enabled []int

	for _, id := range s.tabOrder {
		if s.tabEnabled(id) {
			enabled = append(enabled, id)
		}
	}

	refocus := s.vim.currentFocusKind() == vimnav.FocusNone || (s.tabDeck != nil && isResponderInView(fr, s.tabDeck.parent))

	return pickTab(enabled, s.SelectedTab(), delta, index, func(tabID int) {
		s.switchBottomTabKeepingFocus(tabID, refocus)
	})
}

func switchInspectorTab(p *InspectorPane, delta, index int) bool {
	if p == nil || p.seg == nil || !appkit.IsVisible(p.seg.View) {
		return false
	}

	var enabled []int

	for i := range p.seg.Len() {
		if p.seg.Enabled(i) {
			enabled = append(enabled, i)
		}
	}

	return pickTab(enabled, p.Segment(), delta, index, p.SelectSegment)
}

func pickTab(enabled []int, current, delta, index int, selectFn func(int)) bool {
	if len(enabled) == 0 {
		return false
	}

	if index > 0 {
		selectFn(enabled[min(index-1, len(enabled)-1)])

		return true
	}

	cur := 0

	for i, id := range enabled {
		if id == current {
			cur = i

			break
		}
	}

	next := ((cur+delta)%len(enabled) + len(enabled)) % len(enabled)
	selectFn(enabled[next])

	return true
}

func (h shellVimHost) setStatus(mode, pending string) {
	if h.s != nil && h.s.Bar != nil {
		h.s.Bar.SetVimStatus(mode, pending)
	}
}

func (h shellVimHost) syncEditorStatus() {
	if h.s != nil && h.s.Bar != nil {
		h.s.Bar.SetVimStatus(h.s.editorVimMode, h.s.editorVimPending)
	}
}

func (h shellVimHost) runLeader(cmd vimnav.LeaderCmd) {
	if h.s != nil {
		h.s.runVimLeader(cmd, "")
	}
}

func (h shellVimHost) post(fn func()) {
	if h.s != nil {
		h.s.main(fn)
	}
}

func (h shellVimHost) collectTargets(limit int) []vimHintItem {
	s := h.s
	if s == nil || s.closed || limit <= 0 {
		return nil
	}

	c := newTargetCollector(s.Window, s.vim, limit)
	c.addShellControls(s)
	c.addShellViewportTargets(s)

	return c.items
}

func (c *targetCollector) addShellControls(s *Shell) {
	c.addShellToolbarTargets(s)

	if !s.ContentCollapsed() {
		c.addEditorTarget(s)
		c.addShellBottomControls(s)
	}

	if !s.paneCollapsed(sidebarItem) && s.unified != nil {
		s.unified.addVimTargets(c, false)
	}

	if !s.paneCollapsed(inspectorItem) && s.Inspector != nil {
		s.Inspector.addVimControlTargets(c)
	}

	c.addShellStatusBarControls(s)
}

func (c *targetCollector) addEditorTarget(s *Shell) {
	if c.full() || s == nil || s.Editor == nil || s.Editor.Web == nil || !appkit.IsVisible(s.Editor.Web.View) {
		return
	}

	if s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
		return
	}

	if r, ok := appkit.ViewRectInContent(c.win, s.Editor.Web.View); ok {
		c.add(r, func() { s.Editor.Focus() })
	}
}

func (c *targetCollector) addShellBottomControls(s *Shell) {
	c.addSegmented(s.tabs, func(seg int) bool {
		return s.tabEnabled(tabAt(s.tabOrder, seg))
	}, func(seg int) {
		s.switchBottomTabKeepingFocus(tabAt(s.tabOrder, seg), true)
	})
	c.addButton(s.tabMore)
	s.addVimHeaderTargets(c, s.SelectedTab())
	c.addJobListFoldButton(s.pick)

	switch s.SelectedTab() {
	case TabDiags:
		if s.Diags != nil {
			c.addButton(s.Diags.fixBtn)
			c.addButton(s.Diags.copyBtn)
			c.addResponder(s.Diags.search)
		}
	case TabHistory:
		if s.History != nil {
			c.addSegmented(s.History.scope, func(i int) bool { return s.History.scope.Enabled(i) }, func(i int) {
				s.History.SetScope(i)
				if hp, ok := s.historyVimPane(); ok && hp.focus != nil {
					hp.focus()
				}
			})
			c.addButton(s.History.refresh)
			c.addResponder(s.History.search)
		}
	case TabLineage:
		if s.lineage != nil && s.lineage.tab != nil {
			c.addButton(s.lineage.tab.Copy)
			c.addButton(s.lineage.tab.Window)
		}
	}
}

func (c *targetCollector) addShellStatusBarControls(s *Shell) {
	if s.Bar == nil {
		return
	}

	c.addButton(s.Bar.runButton)
	c.addButton(s.Bar.billing)

	if s.usageBar != nil {
		c.addButton(s.usageBar.button)
	}

	if s.composeBar != nil {
		c.addButton(s.composeBar.popup)
	}

	if s.healthBar != nil {
		c.addButton(s.healthBar.button)
	}
}

func (c *targetCollector) addShellViewportTargets(s *Shell) {
	if !s.paneCollapsed(sidebarItem) && s.unified != nil {
		s.unified.addVimTargets(c, true)
	}

	if !s.ContentCollapsed() {
		if s.pick != nil && s.pick.list != nil && !s.pick.list.isFolded {
			c.addOutlineTargets(s.pick.list.outline)
		}

		s.addVimViewportTargets(c, s.SelectedTab())
		c.addShellExtraViewportTargets(s)
	}

	if !s.paneCollapsed(inspectorItem) && s.Inspector != nil {
		s.Inspector.addVimViewportTargets(c)
	}
}

func (c *targetCollector) addShellExtraViewportTargets(s *Shell) {
	switch s.SelectedTab() {
	case TabDiags:
		if s.Diags != nil {
			c.addTableTargets(s.Diags.Table, false)
		}
	case TabHistory:
		if s.History == nil {
			return
		}

		if s.History.jobsScope() {
			c.addTableTargets(s.History.Table, false)
		} else if s.History.Runs != nil {
			c.addTableTargets(s.History.Runs.Table, false)
		}
	case TabLineage:
		if s.lineage != nil && s.lineage.tab != nil {
			c.addLineageTargets(s.lineage.tab)
		}
	}
}

func (c *targetCollector) addJobListFoldButton(pick *jobPick) {
	if pick == nil || pick.list == nil {
		return
	}

	if pick.list.isFolded {
		c.addButton(pick.list.unfoldBtn)
	} else {
		c.addButton(pick.list.foldBtn)
	}
}

// --- ResultsWindow vimHost --------------------------------------------------

type resultsVimHost struct {
	w *ResultsWindow
}

func (h resultsVimHost) panes() []vimPane {
	w := h.w
	if w == nil || w.closed {
		return nil
	}

	var out []vimPane

	if w.pick != nil && w.pick.list != nil && !w.pick.list.isFolded && appkit.IsVisible(w.pick.list.outline.View) {
		l := w.pick.list
		out = append(out, outlinePaneAdapter("jobs", w.Window, l.outline, l.View, objc.Nil, outlineHandlers{open: l.doubleClicked}))
	}

	if vp, ok := runPanesVimPane("main", w.Window, &w.panes, w.tabs.Selected()); ok {
		out = append(out, vp)
	}

	if w.drawer != nil && w.drawer.open() {
		var sh *Shell
		if w.app != nil {
			sh = w.app.Main()
		}
		if dp, ok := rowInspectorVimPane("drawer", w.Window, w.drawer.view, w.drawer.rows, sh, func() bool {
			w.drawer.collapse()
			if vp, ok := runPanesVimPane("main", w.Window, &w.panes, w.tabs.Selected()); ok && vp.focus != nil {
				vp.focus()
			}

			return true
		}); ok {
			out = append(out, dp)
		}
	}

	return out
}

func (w *ResultsWindow) selectTabKeepingFocus(tab int, refocus bool) {
	w.SelectTab(tab)
	if refocus {
		if vp, ok := runPanesVimPane("main", w.Window, &w.panes, w.tabs.Selected()); ok && vp.focus != nil {
			vp.focus()
		}
	}
}

func (h resultsVimHost) switchTab(delta, index int) bool {
	w := h.w
	if w == nil || w.closed {
		return false
	}

	var enabled []int

	for i := range resultsTabCount {
		if w.tabEnabled(i) {
			enabled = append(enabled, i)
		}
	}

	fr := objc.Msg(w.Window, "firstResponder")
	refocus := w.vim.currentFocusKind() == vimnav.FocusNone || (w.deck != nil && isResponderInView(fr, w.deck.parent))

	return pickTab(enabled, w.tabs.Selected(), delta, index, func(tab int) {
		w.selectTabKeepingFocus(tab, refocus)
	})
}

func (h resultsVimHost) collectTargets(limit int) []vimHintItem {
	w := h.w
	if w == nil || w.closed || limit <= 0 {
		return nil
	}

	c := newTargetCollector(w.Window, w.vim, limit)
	c.addButton(w.copyBtn)
	c.addSegmented(w.tabs, w.tabEnabled, func(tab int) {
		w.selectTabKeepingFocus(tab, true)
	})
	w.panes.addVimHeaderTargets(c, w.tabs.Selected())
	c.addJobListFoldButton(w.pick)
	w.drawer.addVimTargets(c, false)

	if w.pick != nil && w.pick.list != nil && !w.pick.list.isFolded {
		c.addOutlineTargets(w.pick.list.outline)
	}

	w.panes.addVimViewportTargets(c, w.tabs.Selected())
	w.drawer.addVimTargets(c, true)

	return c.items
}

func (h resultsVimHost) setStatus(string, string) {}
func (h resultsVimHost) syncEditorStatus()        {}
func (h resultsVimHost) runLeader(cmd vimnav.LeaderCmd) {
	if h.w != nil && h.w.app != nil {
		if sh := h.w.app.Main(); sh != nil {
			sh.runVimLeader(cmd, "")
		}
	}
}

func (h resultsVimHost) post(fn func()) {
	if h.w != nil {
		h.w.main(fn)
	}
}

// --- InspectorWindow vimHost ------------------------------------------------

type inspectorVimHost struct {
	w *InspectorWindow
}

func (h inspectorVimHost) panes() []vimPane {
	w := h.w
	if w == nil || w.closed {
		return nil
	}

	var out []vimPane

	if ip, ok := inspectorVimPane(w.Window, w.pane); ok {
		out = append(out, ip)
	}

	if w.drawer != nil && w.drawer.open() {
		var sh *Shell
		if w.app != nil {
			sh = w.app.Main()
		}
		if dp, ok := rowInspectorVimPane("drawer", w.Window, w.drawer.view, w.drawer.rows, sh, func() bool {
			w.drawer.collapse()
			if ip, ok := inspectorVimPane(w.Window, w.pane); ok && ip.focus != nil {
				ip.focus()
			}

			return true
		}); ok {
			out = append(out, dp)
		}
	}

	return out
}

func (h inspectorVimHost) switchTab(delta, index int) bool {
	w := h.w
	if w == nil || w.closed {
		return false
	}

	fr := objc.Msg(w.Window, "firstResponder")
	refocus := w.vim.currentFocusKind() == vimnav.FocusNone || (w.pane != nil && isResponderInView(fr, w.pane.View))
	if !switchInspectorTab(w.pane, delta, index) {
		return false
	}

	if refocus {
		if ip, ok := inspectorVimPane(w.Window, w.pane); ok && ip.focus != nil {
			ip.focus()
		}
	}

	return true
}

func (h inspectorVimHost) collectTargets(limit int) []vimHintItem {
	w := h.w
	if w == nil || w.closed || limit <= 0 {
		return nil
	}

	c := newTargetCollector(w.Window, w.vim, limit)
	w.pane.addVimControlTargets(c)
	w.drawer.addVimTargets(c, false)
	w.pane.addVimViewportTargets(c)
	w.drawer.addVimTargets(c, true)

	return c.items
}

func (h inspectorVimHost) setStatus(string, string) {}
func (h inspectorVimHost) syncEditorStatus()        {}
func (h inspectorVimHost) runLeader(cmd vimnav.LeaderCmd) {
	if h.w != nil && h.w.app != nil {
		if sh := h.w.app.Main(); sh != nil {
			sh.runVimLeader(cmd, "")
		}
	}
}

func (h inspectorVimHost) post(fn func()) {
	if h.w != nil {
		h.w.main(fn)
	}
}

// --- lineageWindow vimHost --------------------------------------------------

type lineageVimHost struct {
	w *lineageWindow
}

func (h lineageVimHost) panes() []vimPane {
	w := h.w
	if w == nil || w.window == objc.Nil || w.pane == nil {
		return nil
	}

	lp := w.pane

	return []vimPane{
		canvasPaneAdapterWithMenu("lineage", w.window, lp.View, lp.Canvas, lp.Scroll, true, func() {
			lp.fit()
			lp.minimap.update()
		}, lp.zoomToFit, func() bool {
			return popUpLineageMenu(lp)
		}),
	}
}

func (h lineageVimHost) switchTab(int, int) bool { return false }

func (h lineageVimHost) collectTargets(limit int) []vimHintItem {
	w := h.w
	if w == nil || w.window == objc.Nil || w.pane == nil || limit <= 0 {
		return nil
	}

	c := newTargetCollector(w.window, w.vim, limit)
	c.addButton(w.pane.Copy)
	c.addLineageTargets(w.pane)

	return c.items
}

func (h lineageVimHost) setStatus(string, string) {}
func (h lineageVimHost) syncEditorStatus()        {}
func (h lineageVimHost) runLeader(cmd vimnav.LeaderCmd) {
	if h.w != nil && h.w.ctl != nil && h.w.ctl.s != nil {
		h.w.ctl.s.runVimLeader(cmd, "")
	}
}

func (h lineageVimHost) post(fn func()) {
	w := h.w
	if w != nil && w.ctl != nil && w.ctl.s != nil {
		w.ctl.s.main(func() {
			if w.window != objc.Nil {
				fn()
			}
		})
	}
}

// --- Target Collector -------------------------------------------------------

type targetCollector struct {
	win   objc.ID
	vc    *vimController
	limit int
	items []vimHintItem
}

func newTargetCollector(win objc.ID, vc *vimController, limit int) *targetCollector {
	return &targetCollector{win: win, vc: vc, limit: limit}
}

func (c *targetCollector) full() bool {
	return len(c.items) >= c.limit
}

func (c *targetCollector) add(rect appkit.Rect, run func()) {
	if c.full() {
		return
	}

	c.items = append(c.items, vimHintItem{rect: rect, run: run})
}

func (c *targetCollector) addWindowRect(rect appkit.Rect, run func()) {
	if c.full() {
		return
	}

	c.items = append(c.items, vimHintItem{rect: rect, inWindow: true, run: run})
}

func (c *targetCollector) addShellToolbarTargets(s *Shell) {
	if c.full() || c.win == objc.Nil {
		return
	}

	tb := objc.Msg(c.win, "toolbar")
	if tb == objc.Nil || !objc.Send[bool](tb, "isVisible") {
		return
	}

	for _, it := range objc.ArrayItems(objc.Msg(tb, "visibleItems")) {
		if c.full() {
			return
		}

		act := objc.Send[objc.SEL](it, "action")
		if act == 0 {
			continue
		}

		objc.Msg(it, "validate")
		if !objc.Send[bool](it, "isEnabled") {
			continue
		}

		v := objc.Msg(it, "view")
		if v == objc.Nil {
			continue
		}

		r, ok := appkit.ViewRectInWindow(c.win, v)
		if !ok {
			continue
		}

		item := it
		action := act
		itemID := objc.GoString(objc.Msg(it, "itemIdentifier"))
		c.addWindowRect(r, func() {
			activateShellToolbarItem(s, item, action, itemID)
		})
	}
}

func activateShellToolbarItem(s *Shell, item objc.ID, action objc.SEL, itemID string) {
	wasSidebarCollapsed := s != nil && itemID == "NSToolbarToggleSidebarItem" && s.paneCollapsed(sidebarItem)
	wasInspectorCollapsed := s != nil && itemID == "NSToolbarToggleInspectorItem" && s.paneCollapsed(inspectorItem)

	target := objc.Msg(item, "target")
	nsApp := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
	objc.Send[bool](nsApp, "sendAction:to:from:", action, target, item)

	if s == nil {
		return
	}

	if wasSidebarCollapsed && !s.paneCollapsed(sidebarItem) {
		if sp, ok := s.sidebarVimPane(); ok && sp.focus != nil {
			sp.focus()
		}

		return
	}

	if wasInspectorCollapsed && !s.paneCollapsed(inspectorItem) {
		if ip, ok := inspectorVimPane(s.Window, s.Inspector); ok && ip.focus != nil {
			ip.focus()
		}
	}
}

func (c *targetCollector) addButton(btn objc.ID) {
	if c.full() || btn == objc.Nil {
		return
	}

	if objc.RespondsTo(btn, "isEnabled") && !objc.Send[bool](btn, "isEnabled") {
		return
	}

	r, ok := appkit.ViewRectInContent(c.win, btn)
	if !ok {
		return
	}

	c.add(r, func() {
		objc.Msg(btn, "performClick:", objc.Nil)
	})
}

func (c *targetCollector) addResponder(view objc.ID) {
	if c.full() || view == objc.Nil {
		return
	}

	r, ok := appkit.ViewRectInContent(c.win, view)
	if !ok {
		return
	}

	c.add(r, func() {
		objc.Msg(c.win, "makeFirstResponder:", view)
	})
}

func (c *targetCollector) addSegmented(seg *appkit.Segmented, enabled func(int) bool, onSelect func(int)) {
	if c.full() || seg == nil {
		return
	}

	for i, r := range seg.VisibleSegmentRects(c.win) {
		if c.full() {
			return
		}

		if r.Size.Width <= 0 || r.Size.Height <= 0 {
			continue
		}

		if enabled != nil && !enabled(i) {
			continue
		}

		idx := i
		c.add(r, func() {
			if onSelect != nil {
				onSelect(idx)
			}
		})
	}
}

func (c *targetCollector) addOutlineTargets(o *appkit.Outline) {
	if c.full() || o == nil {
		return
	}

	rects := o.VisibleItemRects(c.win, c.limit-len(c.items))
	for _, tr := range rects {
		if c.full() {
			return
		}

		item := tr.Item
		c.add(tr.Rect, func() {
			o.Select(item)
			o.Focus()
		})
	}
}

func (c *targetCollector) addTableTargets(t *appkit.Table, includeHeaders bool) {
	if c.full() || t == nil {
		return
	}

	if includeHeaders {
		for _, hr := range t.VisibleHeaderRects(c.win, c.limit-len(c.items)) {
			if c.full() {
				return
			}

			col := hr.Col
			c.add(hr.Rect, func() { t.ClickHeader(col) })
		}
	}

	for _, rr := range t.VisibleRowRects(c.win, c.limit-len(c.items)) {
		if c.full() {
			return
		}

		row := rr.Row
		c.add(rr.Rect, func() {
			t.SelectRows(row, row)
			objc.Msg(c.win, "makeFirstResponder:", t.View)
		})
	}
}

func (c *targetCollector) addChartToolbarTargets(tb *chartToolbar) {
	if tb == nil {
		return
	}

	c.addButton(tb.Copy)
	c.addButton(tb.More)

	for _, pk := range tb.pickers {
		c.addButton(pk)
	}
}

func (c *targetCollector) addGraphTargets(g *GraphPane) {
	if c.full() || g == nil || g.Canvas == objc.Nil {
		return
	}

	for _, layer := range g.layout.Layers {
		for _, id := range layer {
			if c.full() {
				return
			}

			nd := g.layout.Nodes[id]
			if nd == nil || nd.Table >= 0 {
				continue
			}

			local := appkit.MakeRect(nd.X, nd.Y, nd.W, nd.H)
			if r, ok := appkit.ViewSubrectInContent(c.win, g.Canvas, local); ok {
				center := appkit.Point{X: nd.X + nd.W/2, Y: nd.Y + nd.H/2}
				c.add(r, func() { g.MouseDown(center) })
			}
		}
	}
}

func (c *targetCollector) addLineageTargets(p *LineagePane) {
	if c.full() || p == nil || p.Canvas == objc.Nil || p.lay == nil || p.scene == nil {
		return
	}

	for _, rect := range p.lay.Rects {
		if c.full() {
			return
		}

		if rect.W <= 0 || rect.H <= 0 {
			continue
		}

		local := appkit.MakeRect(rect.X, rect.Y, rect.W, rect.H)
		if r, ok := appkit.ViewSubrectInContent(c.win, p.Canvas, local); ok {
			pt := dag.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
			c.add(r, func() { p.Click(pt, 1) })
		}
	}
}
