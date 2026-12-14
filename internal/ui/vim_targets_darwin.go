//go:build darwin

package ui

import (
	"math"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/vimnav"
)

const (
	canvasPanStep  = 48.0
	canvasZoomStep = 1.15
)

// --- Shared pane adapters ---------------------------------------------------

func resultsPaneAdapter(id string, win objc.ID, p *ResultsPane) vimPane {
	return vimPane{
		id:    id,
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
		act:       func(act vimnav.Action) bool { return handleResultsAction(p, act) },
	}
}

func handleResultsAction(p *ResultsPane, act vimnav.Action) bool {
	if p == nil || p.Table == nil {
		return false
	}

	t := p.Table

	switch act.Kind {
	case vimnav.ActionMove:
		return t.StepCell(act.DRow, act.DCol, act.Extend)
	case vimnav.ActionEdge:
		if act.Horizontal {
			return t.JumpColEdge(act.End, act.Extend)
		}

		if act.Count > 0 {
			return t.JumpRow(act.Count-1, act.Extend)
		}

		return t.JumpRowEdge(act.End, act.Extend)
	case vimnav.ActionPage:
		return t.PageMove(act.DRow, act.Extend)
	case vimnav.ActionToggleVisual:
		return toggleResultsVisual(t, act.Extend)
	case vimnav.ActionCopy:
		return copyResultsSelection(p, t, act)
	case vimnav.ActionOpen:
		if row, ok := t.FirstSelectedRow(); ok {
			p.inspectLine(row)

			return true
		}
	default:
	}

	return false
}

func toggleResultsVisual(t *appkit.Table, extend bool) bool {
	if !extend {
		t.CollapseCellSelection()

		return true
	}

	if len(t.SelectedColumns()) > 0 {
		return true
	}

	if t.Rows() == 0 {
		return false
	}

	return t.StepCell(0, 1, false)
}

func copyResultsSelection(p *ResultsPane, t *appkit.Table, act vimnav.Action) bool {
	if !act.WholeRow {
		p.copySelected(app.CopyTSV, -1)
		t.CollapseCellSelection()

		return true
	}

	row, ok := t.FirstSelectedRow()
	if !ok {
		return false
	}

	rows := t.Rows()
	if rows <= 0 {
		return false
	}

	last := min(row+max(act.Count, 1)-1, rows-1)

	return p.copyRowRange(app.CopyTSV, row, last)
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
	default:
	}

	return false
}

type outlineHandlers struct {
	open   func(uint64)
	insert func(uint64)
	copy   func(uint64)
	tree   func(uint64, vimnav.ActionKind) bool
}

func outlinePaneAdapter(id string, win objc.ID, o *appkit.Outline, view, filter objc.ID, h outlineHandlers) vimPane {
	return vimPane{
		id:         id,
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
		return runOutlineItemAction(o, h.copy)
	case vimnav.ActionNewQuery, vimnav.ActionNewFolder, vimnav.ActionRename, vimnav.ActionDelete:
		if h.tree == nil {
			return false
		}

		return h.tree(o.Selected(), act.Kind)
	default:
	}

	return false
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

func canvasPaneAdapter(id string, win, view, canvas, scroll objc.ID, allowWindowFocus bool, onZoomChange, onResetZoom func()) vimPane {
	return vimPane{
		id:   id,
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
			vp := canvasPaneAdapter(id, win, rp.Chart.View, rp.Chart.Canvas, objc.Nil, false, nil, nil)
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
			vp := canvasPaneAdapter(id, win, g.View, g.Canvas, g.Scroll, false, func() {
				g.fit()
				g.minimap.update()
			}, g.resetZoom)
			vp.label = "GRAPH"

			return vp, true
		}
	case TabJob:
		if rp.Job != nil && appkit.IsVisible(rp.Job.Outline.View) {
			vp := outlinePaneAdapter(id, win, rp.Job.Outline, rp.Job.View, objc.Nil, outlineHandlers{})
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
		open: u.openVimRow,
		insert: func(uint64) {
			if s.insertEnabled() {
				s.InsertReference()
			}
		},
		copy: func(id uint64) { copyStringIfNonEmpty(u.copyText(id)) },
		tree: u.vimTreeAction,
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
			vp := canvasPaneAdapter("bottom", s.Window, lp.View, lp.Canvas, lp.Scroll, false, func() {
				lp.fit()
				lp.minimap.update()
			}, lp.zoomToFit)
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

func inspectorVimPane(win objc.ID, p *InspectorPane) (vimPane, bool) {
	if p == nil {
		return vimPane{}, false
	}

	if p.rows != nil && p.rows.values != nil && appkit.IsVisible(p.rows.values.View) {
		vp := outlinePaneAdapter("inspector", win, p.rows.values, p.View, objc.Nil, outlineHandlers{})
		vp.label = "INSPECTOR"

		return vp, true
	}

	switch p.Segment() {
	case segSchema:
		if p.schema != nil && appkit.IsVisible(p.schema.View) {
			vp := outlinePaneAdapter("inspector", win, p.schema, p.View, objc.Nil, outlineHandlers{})
			vp.label = "INSPECTOR"

			return vp, true
		}
	case segDetails:
		if p.details != nil && appkit.IsVisible(p.details.View) {
			vp := outlinePaneAdapter("inspector", win, p.details, p.View, objc.Nil, outlineHandlers{})
			vp.label = "INSPECTOR"

			return vp, true
		}
	case segPreview:
		if p.preview != nil && appkit.IsVisible(p.preview.Table.View) {
			vp := resultsPaneAdapter("inspector", win, p.preview)
			vp.label = "INSPECTOR"

			return vp, true
		}
	case segPartitions:
		if p.parts != nil && p.parts.pane != nil && appkit.IsVisible(p.parts.pane.Table.View) {
			vp := resultsPaneAdapter("inspector", win, p.parts.pane)
			vp.label = "INSPECTOR"

			return vp, true
		}
	}

	return vimPane{}, false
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

	if w.drawer != nil && w.drawer.open() && w.drawer.rows != nil && appkit.IsVisible(w.drawer.rows.values.View) {
		out = append(out, outlinePaneAdapter("drawer", w.Window, w.drawer.rows.values, w.drawer.view, objc.Nil, outlineHandlers{}))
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

	if w.drawer != nil && w.drawer.open() && w.drawer.rows != nil && appkit.IsVisible(w.drawer.rows.values.View) {
		out = append(out, outlinePaneAdapter("drawer", w.Window, w.drawer.rows.values, w.drawer.view, objc.Nil, outlineHandlers{}))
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
		canvasPaneAdapter("lineage", w.window, lp.View, lp.Canvas, lp.Scroll, true, func() {
			lp.fit()
			lp.minimap.update()
		}, lp.zoomToFit),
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
