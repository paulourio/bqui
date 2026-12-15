//go:build darwin

package ui

import (
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/vimnav"
)

const (
	keyEscape      uint16 = 53
	keyReturn      uint16 = 36
	keyKeypadEnter uint16 = 76
	keyDelete      uint16 = 51
)

// vimHost adapts a native window (Shell, ResultsWindow, InspectorWindow, or
// lineageWindow) for vimController.
type vimHost interface {
	panes() []vimPane
	switchTab(delta, index int) bool
	collectTargets(limit int) []vimHintItem
	setStatus(mode, pending string)
	syncEditorStatus()
	runLeader(cmd vimnav.LeaderCmd)
	post(fn func())
}

// vimPane describes one focusable, navigable pane inside a window.
type vimPane struct {
	id         string
	label      string // short uppercase pane name shown in the status bar pill
	ctx        vimnav.PaneContext
	ctxFn      func() vimnav.PaneContext
	view       objc.ID // container view used for spatial layout bounds
	filterView objc.ID // optional search/filter field owned by this pane
	table      *appkit.Table
	kind       vimnav.FocusKind
	focus      func() bool
	isFocused  func(fr objc.ID) bool
	act        func(act vimnav.Action) bool
}

func (p *vimPane) paneContext() vimnav.PaneContext {
	if p == nil {
		return vimnav.CtxGlobal
	}

	if p.ctxFn != nil {
		if c := p.ctxFn(); c != "" {
			return c
		}
	}

	if p.ctx != "" {
		return p.ctx
	}

	switch p.kind {
	case vimnav.FocusVimEditor, vimnav.FocusEditor:
		return vimnav.CtxEditorNormal
	case vimnav.FocusGrid:
		return vimnav.CtxResultsGrid
	case vimnav.FocusTable:
		return vimnav.CtxTable
	case vimnav.FocusOutline:
		return vimnav.CtxOutline
	case vimnav.FocusCanvas:
		return vimnav.CtxCanvas
	default:
		return vimnav.CtxGlobal
	}
}

// vimController drives Vimium-style navigation, spatial pane switching, and
// hint overlays for a single AppKit window.
type vimController struct {
	win               objc.ID
	host              vimHost
	enabled           bool
	ownsResponderHook bool
	alphabet          string
	leader            string
	state             vimnav.State
	overlay           *hintOverlay
	whichKey          *whichKeyOverlay
	targets           []vimHintItem
	lastResponder     objc.ID
	visualTable       *appkit.Table
	resignObserver    objc.ID
}

func newVimController(win objc.ID, host vimHost) *vimController {
	vc := &vimController{
		win:      win,
		host:     host,
		alphabet: app.DefaultHintChars,
		leader:   " ",
		overlay:  newHintOverlay(win),
	}
	var post func(func())
	if host != nil {
		post = host.post
	}

	vc.whichKey = newWhichKeyOverlay(win, post, func() {
		if !vc.enabled && vc.win != objc.Nil {
			appkit.SetKeyDownFilter(vc.win, nil)
		}
	})

	return vc
}

func (vc *vimController) setLeader(leader string) {
	if vc != nil {
		vc.leader = vimnav.NormalizeLeader(leader)
	}
}

func newStandaloneVimController(win objc.ID, host vimHost) *vimController {
	vc := newVimController(win, host)
	vc.ownsResponderHook = true

	return vc
}

func (vc *vimController) setEnabled(on bool, alphabet string) {
	if vc == nil || vc.win == objc.Nil {
		return
	}

	if alphabet == "" {
		alphabet = app.DefaultHintChars
	}

	vc.alphabet = alphabet
	if vc.enabled == on {
		return
	}

	vc.enabled = on
	if !on {
		vc.state = vc.state.Reset()
		vc.targets = nil
		vc.lastResponder = objc.Nil
		vc.visualTable = nil
		vc.removeResignObserver()
		appkit.SetKeyDownFilter(vc.win, nil)
		if vc.ownsResponderHook {
			appkit.SetFirstResponderHook(vc.win, nil, nil)
		}

		vc.overlay.teardown()
		vc.whichKey.hide()
		vc.host.syncEditorStatus()

		return
	}

	if vc.whichKey != nil {
		vc.whichKey.standaloneFilter = false
	}
	vc.lastResponder = objc.Msg(vc.win, "firstResponder")
	appkit.SetKeyDownFilter(vc.win, vc.handleKeyDown)
	if vc.ownsResponderHook {
		appkit.SetFirstResponderHook(vc.win, nil, vc.onResponderChanged)
	}

	vc.installResignObserver()
	vc.syncStatus()
}

func (vc *vimController) close() {
	if vc == nil {
		return
	}

	vc.enabled = false
	vc.state = vc.state.Reset()
	vc.targets = nil
	vc.lastResponder = objc.Nil
	vc.visualTable = nil
	vc.removeResignObserver()

	if vc.win != objc.Nil {
		appkit.SetKeyDownFilter(vc.win, nil)
		if vc.ownsResponderHook {
			appkit.SetFirstResponderHook(vc.win, nil, nil)
		}
	}

	vc.overlay.teardown()
	vc.whichKey.teardown()
}

func (vc *vimController) installResignObserver() {
	if vc == nil || vc.win == objc.Nil || vc.resignObserver != objc.Nil {
		return
	}

	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	obs := objc.NewTarget(func(objc.ID) {
		if vc.state.Mode() == vimnav.ModeHints {
			vc.cancelHints()
		}
		if vc.whichKey != nil {
			vc.whichKey.hide()
		}
	})
	objc.Msg(center, "addObserver:selector:name:object:", obs, objc.Sel(objc.ActionSelector), objc.String("NSWindowDidResignKeyNotification"), vc.win)
	vc.resignObserver = obs
}

func (vc *vimController) removeResignObserver() {
	if vc == nil || vc.resignObserver == objc.Nil {
		return
	}

	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	objc.Msg(center, "removeObserver:", vc.resignObserver)
	objc.Release(vc.resignObserver)
	vc.resignObserver = objc.Nil
}

func (vc *vimController) collapseVisualTable() {
	if vc == nil || vc.visualTable == nil {
		return
	}

	vc.visualTable.CollapseCellSelection()
	vc.visualTable.CollapseRowVisual()
	vc.visualTable = nil
}

func (vc *vimController) activePaneContext() vimnav.PaneContext {
	if vc == nil {
		return ""
	}

	_, pane := vc.currentFocus()
	if pane == nil {
		return ""
	}

	return pane.paneContext()
}

func (vc *vimController) showLocalWhichKey(ctx vimnav.PaneContext) {
	if vc == nil || vc.whichKey == nil {
		return
	}

	if !vc.whichKey.showLocalSheet(ctx, vc.leader) {
		return
	}

	if !vc.enabled && vc.win != objc.Nil {
		vc.whichKey.standaloneFilter = true
		appkit.SetKeyDownFilter(vc.win, vc.handleStandaloneWhichKey)
	}
}

func (vc *vimController) handleStandaloneWhichKey(appkit.KeyEvent) bool {
	if vc == nil || vc.whichKey == nil || !vc.whichKey.sheetActive() {
		return false
	}

	vc.whichKey.hide()

	return true
}

func (vc *vimController) syncEditorPending(mode, pending string, editorVimOn bool) {
	if vc == nil || vc.whichKey == nil {
		return
	}

	if !editorVimOn {
		vc.whichKey.hide()

		return
	}

	kind := vc.currentFocusKind()
	if vc.enabled && kind != vimnav.FocusVimEditor && kind != vimnav.FocusEditor {
		return
	}

	ctx := vimnav.CtxEditorNormal
	if mode == "VISUAL" || mode == "V-LINE" || mode == "V-BLOCK" {
		ctx = vimnav.CtxEditorVisual
	}

	prefix := vimnav.EditorPendingPrefix(mode, pending, vc.leader)
	vc.whichKey.schedulePrefix(prefix, ctx, vc.leader)
}

func (vc *vimController) cycleTab(delta, index int) {
	if vc == nil || !vc.enabled {
		return
	}

	vc.collapseVisualTable()
	vc.host.switchTab(delta, index)
	vc.syncStatus()
}

func windowCanShowHints(win objc.ID) bool {
	if win == objc.Nil {
		return false
	}

	return objc.Send[bool](win, "isKeyWindow") && objc.Msg(win, "attachedSheet") == objc.Nil
}

func (vc *vimController) showHints() {
	if vc == nil || !vc.enabled {
		return
	}

	if vc.state.Mode() == vimnav.ModeHints {
		vc.cancelHints()

		return
	}

	vc.lastResponder = objc.Msg(vc.win, "firstResponder")
	vc.collapseVisualTable()

	targets := vc.host.collectTargets(vimnav.MaxHintTargets)
	if len(targets) == 0 {
		vc.state = vc.state.Reset()
		vc.overlay.hide()
		vc.syncStatus()

		return
	}

	if len(targets) > vimnav.MaxHintTargets {
		targets = targets[:vimnav.MaxHintTargets]
	}

	labels := vimnav.AssignHints(len(targets), vc.alphabet)
	for i := range targets {
		targets[i].label = labels[i]
	}

	vc.targets = targets
	vc.state = vc.state.EnterHints(labels)
	vc.overlay.show(targets)
	vc.syncStatus()
}

func (vc *vimController) cancelHints() {
	if vc == nil {
		return
	}

	vc.state = vc.state.Reset()
	vc.targets = nil
	vc.overlay.hide()
	vc.syncStatus()
}

func (vc *vimController) cancelHintsIfActive() {
	if vc != nil && vc.state.Mode() == vimnav.ModeHints {
		vc.cancelHints()
	}
}

func (vc *vimController) handleKeyDown(ev appkit.KeyEvent) bool {
	if vc == nil || !vc.enabled {
		return false
	}

	if vc.whichKey != nil && vc.whichKey.sheetActive() {
		vc.whichKey.hide()

		return true
	}

	focus, pane := vc.currentFocus()
	in := toVimKeyInput(ev)
	next, act := vimnav.StepWithLeader(vc.state, in, focus, vc.leader)

	if act.Kind == vimnav.ActionNone {
		return false
	}

	vc.state = next
	if vc.whichKey != nil && act.Kind != vimnav.ActionShowWhichKey {
		vc.whichKey.schedulePrefix(vc.state.Prefix(), pane.paneContext(), vc.leader)
	}

	switch act.Kind {
	case vimnav.ActionConsume:
		vc.syncStatus()

		return true
	case vimnav.ActionBlurInput:
		if pane != nil && pane.focus != nil {
			pane.focus()
		} else {
			objc.Msg(vc.win, "makeFirstResponder:", vc.win)
		}

		vc.syncStatus()

		return true
	case vimnav.ActionEnterHints:
		vc.showHints()

		return true
	case vimnav.ActionUpdateHints:
		vc.overlay.update(act.HintTyped)
		vc.syncStatus()

		return true
	case vimnav.ActionActivateHint:
		vc.activateHint(act.HintIndex)

		return true
	case vimnav.ActionCancelHints:
		vc.targets = nil
		vc.overlay.hide()
		vc.syncStatus()

		return true
	case vimnav.ActionFocusPane:
		vc.collapseVisualTable()
		vc.focusPane(act.Dir, act.Count)

		return true
	case vimnav.ActionFocusEditor:
		return vc.focusEditor()
	case vimnav.ActionSwitchTab:
		vc.cycleTab(act.TabDelta, act.TabIndex)

		return true
	case vimnav.ActionShowWhichKey:
		if vc.whichKey != nil {
			vc.whichKey.showLocalSheet(pane.paneContext(), vc.leader)
		}

		vc.syncStatus()

		return true
	case vimnav.ActionLeader:
		vc.collapseVisualTable()
		vc.syncStatus()
		vc.host.runLeader(act.Leader)

		return true
	default:
		return vc.dispatchPaneAction(pane, act)
	}
}

func (vc *vimController) dispatchPaneAction(pane *vimPane, act vimnav.Action) bool {
	switch act.Kind {
	case vimnav.ActionToggleVisual:
		vc.runPaneAct(pane, act)
		vc.syncVisualTable(pane)
		vc.syncStatus()

		return true
	case vimnav.ActionCopy:
		vc.runPaneAct(pane, act)
		vc.syncVisualTable(pane)
		vc.syncStatus()

		return true
	case vimnav.ActionContextMenu, vimnav.ActionColumnMenu, vimnav.ActionTablePicker:
		if pane != nil && pane.act != nil && vc.host != nil {
			pAct := pane.act
			vc.host.post(func() { pAct(act) })
		}

		vc.syncStatus()

		return true
	case vimnav.ActionMove, vimnav.ActionEdge, vimnav.ActionPage, vimnav.ActionSectionJump,
		vimnav.ActionExpand, vimnav.ActionCollapseOrParent,
		vimnav.ActionFocusFilter, vimnav.ActionOpen, vimnav.ActionGoToSource,
		vimnav.ActionInsertRef, vimnav.ActionQuery, vimnav.ActionPreview,
		vimnav.ActionFormatOrFit, vimnav.ActionRefresh, vimnav.ActionOpenWindow,
		vimnav.ActionBack, vimnav.ActionNewQuery, vimnav.ActionNewFolder,
		vimnav.ActionRename, vimnav.ActionDelete, vimnav.ActionZoom:
		vc.runPaneAct(pane, act)
		vc.syncVisualTable(pane)
		vc.syncStatus()

		return true
	default:
		return false
	}
}

func (vc *vimController) runPaneAct(pane *vimPane, act vimnav.Action) {
	if pane != nil && pane.act != nil {
		pane.act(act)
	}
}

func (vc *vimController) syncVisualTable(pane *vimPane) {
	if (vc.state.Mode() == vimnav.ModeVisualGrid || vc.state.Mode() == vimnav.ModeVisualLine) && pane != nil {
		vc.visualTable = pane.table
	} else {
		vc.visualTable = nil
	}
}

func (vc *vimController) activateHint(idx int) {
	targets := vc.targets
	vc.targets = nil
	vc.overlay.hide()
	vc.syncStatus()

	if idx >= 0 && idx < len(targets) && targets[idx].run != nil {
		targets[idx].run()
		vc.syncStatus()
	}
}

func (vc *vimController) currentFocusKind() vimnav.FocusKind {
	kind, _ := vc.currentFocus()

	return kind
}

func (vc *vimController) currentFocus() (vimnav.FocusKind, *vimPane) {
	if vc == nil || vc.win == objc.Nil {
		return vimnav.FocusNone, nil
	}

	fr := objc.Msg(vc.win, "firstResponder")
	panes := vc.host.panes()

	for i := range panes {
		p := &panes[i]
		if p.filterView != objc.Nil && isResponderInView(fr, p.filterView) {
			return vimnav.FocusTextInput, p
		}
	}

	for i := range panes {
		p := &panes[i]
		if p.isFocused != nil && p.isFocused(fr) {
			return p.kind, p
		}
	}

	if fr != objc.Nil && objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSText")) {
		return vimnav.FocusTextInput, nil
	}

	return vimnav.FocusNone, nil
}

func (vc *vimController) focusPane(dir vimnav.PaneDir, count int) {
	if vc == nil || !vc.enabled {
		return
	}

	panes := vc.host.panes()
	if len(panes) == 0 {
		return
	}

	curIdx := findFocusedPaneIdx(objc.Msg(vc.win, "firstResponder"), panes)
	rects := make([]vimnav.PaneRect, len(panes))
	for i, p := range panes {
		if r, ok := appkit.ViewRectInContent(vc.win, p.view); ok {
			rects[i] = vimnav.PaneRect{X: r.Origin.X, Y: r.Origin.Y, W: r.Size.Width, H: r.Size.Height}
		}
	}

	targetIdx := vimnav.NextPane(rects, curIdx, dir, max(count, 1))
	if targetIdx < 0 || targetIdx >= len(panes) {
		return
	}

	p := panes[targetIdx]
	if p.focus != nil {
		p.focus()
	}

	vc.state = vc.state.Reset()
	vc.syncStatus()
}

func (vc *vimController) focusEditor() bool {
	if vc == nil || !vc.enabled {
		return false
	}

	for _, p := range vc.host.panes() {
		if p.id != "editor" || p.focus == nil {
			continue
		}

		vc.collapseVisualTable()
		p.focus()
		vc.state = vc.state.Reset()
		vc.syncStatus()

		return true
	}

	return false
}

func findFocusedPaneIdx(fr objc.ID, panes []vimPane) int {
	for i := range panes {
		p := &panes[i]
		if isResponderInView(fr, p.filterView) || (p.isFocused != nil && p.isFocused(fr)) {
			return i
		}
	}

	return -1
}

func (vc *vimController) onResponderChanged() {
	if vc == nil || !vc.enabled || vc.win == objc.Nil {
		return
	}

	fr := objc.Msg(vc.win, "firstResponder")
	if fr == vc.lastResponder {
		vc.syncStatus()

		return
	}

	vc.lastResponder = fr

	if vc.state.Mode() == vimnav.ModeHints {
		vc.cancelHints()
	}

	if vc.visualTable != nil && fr != vc.visualTable.View {
		vc.collapseVisualTable()
	}

	if vc.state.Mode() != vimnav.ModeNormal || vc.state.Pending() != "" {
		vc.state = vc.state.Reset()
	}

	if vc.whichKey != nil {
		vc.whichKey.hide()
	}

	vc.syncStatus()
}

func (vc *vimController) syncStatus() {
	if vc == nil || !vc.enabled {
		return
	}

	if vc.state.Mode() == vimnav.ModeHints {
		vc.host.setStatus(vimnav.ModeHints.Label(), vc.state.HintTyped())

		return
	}

	if pending := vc.state.Pending(); strings.HasSuffix(pending, "⌃W") {
		vc.host.setStatus("WINDOW", pending+" (hjklw)")

		return
	}

	kind, pane := vc.currentFocus()
	if kind == vimnav.FocusVimEditor || kind == vimnav.FocusEditor {
		vc.host.syncEditorStatus()

		return
	}

	if kind == vimnav.FocusNone || kind == vimnav.FocusTextInput {
		vc.host.setStatus("", "")

		return
	}

	mode := "NAV"
	switch vc.state.Mode() {
	case vimnav.ModeVisualGrid:
		mode = vimnav.ModeVisualGrid.Label()
	case vimnav.ModeVisualLine:
		mode = vimnav.ModeVisualLine.Label()
	case vimnav.ModeNormal, vimnav.ModeHints:
	}

	if pane != nil && pane.label != "" {
		mode += " · " + pane.label
	}

	vc.host.setStatus(mode, vimnav.FormatPending(vc.state.Pending(), vc.leader))
}

func toVimKeyInput(ev appkit.KeyEvent) vimnav.KeyInput {
	in := vimnav.KeyInput{
		Char:  ev.Chars,
		Ctrl:  ev.Flags&appkit.ModControl != 0,
		Alt:   ev.Flags&appkit.ModOption != 0,
		Shift: ev.Flags&appkit.ModShift != 0,
		Cmd:   ev.Flags&appkit.ModCommand != 0,
	}

	if ev.KeyCode == keyEscape || ev.Chars == "\x1b" {
		in.Escape = true
		in.Char = ""

		return in
	}

	if ev.KeyCode == keyDelete || (!in.Ctrl && (ev.Chars == "\x7f" || ev.Chars == "\b")) {
		in.Backspace = true
		in.Char = ""

		return in
	}

	if ev.KeyCode == keyReturn || ev.KeyCode == keyKeypadEnter || (!in.Ctrl && (ev.Chars == "\r" || ev.Chars == "\n")) {
		in.Enter = true
		in.Char = ""

		return in
	}

	// Normalize Ctrl+letter control codes back to ASCII letters.
	if in.Ctrl && len(ev.Chars) == 1 && ev.Chars[0] >= 1 && ev.Chars[0] <= 26 {
		in.Char = string('a' + ev.Chars[0] - 1)
	}

	// Some synthesized Shift events pass unshifted chars with ModShift.
	if in.Shift && !in.Ctrl && !in.Cmd && !in.Alt && len(in.Char) == 1 && in.Char[0] >= 'a' && in.Char[0] <= 'z' {
		in.Char = strings.ToUpper(in.Char)
	}

	return in
}

func isResponderInView(fr, view objc.ID) bool {
	if fr == objc.Nil || view == objc.Nil {
		return false
	}

	if fr == view {
		return true
	}

	if objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSView")) && objc.Send[bool](fr, "isDescendantOf:", view) {
		return true
	}

	return objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSText")) && objc.Msg(fr, "delegate") == view
}
