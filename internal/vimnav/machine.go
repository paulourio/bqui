package vimnav

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FocusKind identifies the UI control family currently holding keyboard focus.
type FocusKind uint8

const (
	// FocusNone indicates no specific navigable pane holds focus.
	FocusNone FocusKind = iota
	// FocusTextInput indicates a single-line text or search input.
	FocusTextInput
	// FocusEditor indicates the SQL editor view with [ui.vim] editor = false.
	FocusEditor
	// FocusVimEditor indicates the SQL editor view with [ui.vim] editor = true,
	// where the editor's Vim engine owns Normal/Insert/Visual keys including Ctrl+W.
	FocusVimEditor
	// FocusGrid indicates a 2D cell-selectable results or preview grid.
	FocusGrid
	// FocusTable indicates a row-oriented table view.
	FocusTable
	// FocusOutline indicates a hierarchical tree/outline view.
	FocusOutline
	// FocusCanvas indicates a pannable/zoomable graph or chart canvas.
	FocusCanvas
)

// Mode represents the active Vimium navigation mode.
type Mode uint8

const (
	// ModeNormal is the default pane navigation mode.
	ModeNormal Mode = iota
	// ModeVisualGrid extends a 2D cell selection across a FocusGrid.
	ModeVisualGrid
	// ModeHints filters and activates visible hint targets.
	ModeHints
)

// Label returns the short uppercase mode badge text.
func (m Mode) Label() string {
	switch m {
	case ModeNormal:
		return "NORMAL"
	case ModeVisualGrid:
		return "VISUAL"
	case ModeHints:
		return "HINTS"
	default:
		return ""
	}
}

// PaneDir names a relative spatial or cyclic pane focus target.
type PaneDir uint8

const (
	// DirLeft moves focus to the pane to the left.
	DirLeft PaneDir = iota
	// DirDown moves focus to the pane below.
	DirDown
	// DirUp moves focus to the pane above.
	DirUp
	// DirRight moves focus to the pane to the right.
	DirRight
	// DirNext cycles focus to the next pane.
	DirNext
	// DirPrev cycles focus to the previous pane.
	DirPrev
)

// ActionKind classifies the UI action emitted by Step.
type ActionKind uint8

const (
	// ActionNone leaves the key unhandled so the platform handles it.
	ActionNone ActionKind = iota
	// ActionConsume absorbs the key without executing a UI command.
	ActionConsume
	// ActionBlurInput leaves a text input and restores pane focus.
	ActionBlurInput
	// ActionMove steps rows, columns, or canvas coordinates by DRow/DCol.
	ActionMove
	// ActionEdge jumps to a vertical or horizontal edge (gg/G/0/$).
	ActionEdge
	// ActionPage scrolls by half-pages (DRow > 0 down, DRow < 0 up).
	ActionPage
	// ActionExpand expands the selected outline node.
	ActionExpand
	// ActionCollapseOrParent collapses an expanded outline node or selects its parent.
	ActionCollapseOrParent
	// ActionToggleVisual enters (Extend=true) or exits (Extend=false) grid visual selection.
	ActionToggleVisual
	// ActionCopy copies the active cell range (WholeRow=false) or full row (WholeRow=true).
	ActionCopy
	// ActionFocusFilter focuses the active pane's filter/search field.
	ActionFocusFilter
	// ActionOpen opens or activates the selected item.
	ActionOpen
	// ActionInsertRef inserts a reference to the selected outline item.
	ActionInsertRef
	// ActionNewQuery prompts to create a new query in the selected folder.
	ActionNewQuery
	// ActionNewFolder prompts to create a new folder in the selected folder.
	ActionNewFolder
	// ActionRename prompts to rename the selected outline item.
	ActionRename
	// ActionDelete prompts to delete/trash the selected outline item.
	ActionDelete
	// ActionFocusPane moves focus to a neighboring pane in direction Dir.
	ActionFocusPane
	// ActionFocusEditor returns focus directly to the SQL editor pane.
	ActionFocusEditor
	// ActionSwitchTab switches tabs by relative TabDelta or 1-based TabIndex.
	ActionSwitchTab
	// ActionZoom adjusts canvas zoom by ZoomDelta (0 resets/fits).
	ActionZoom
	// ActionEnterHints asks the caller to collect visible targets and call EnterHints.
	ActionEnterHints
	// ActionUpdateHints updates the overlay with the narrowed HintTyped prefix.
	ActionUpdateHints
	// ActionActivateHint activates target HintIndex and leaves ModeHints.
	ActionActivateHint
	// ActionCancelHints dismisses the hint overlay and returns to ModeNormal.
	ActionCancelHints
)

// KeyInput describes a normalized keyboard event fed into Step.
type KeyInput struct {
	Char      string
	Ctrl      bool
	Alt       bool
	Shift     bool
	Cmd       bool
	Escape    bool
	Backspace bool
	Enter     bool
}

// Action is the UI command produced by Step.
type Action struct {
	Kind       ActionKind
	DRow       int
	DCol       int
	Count      int
	End        bool
	Horizontal bool
	Extend     bool
	WholeRow   bool
	Dir        PaneDir
	TabDelta   int
	TabIndex   int
	HintIndex  int
	HintTyped  string
	ZoomDelta  int
}

const (
	pendingCtrlW = "⌃W"
	pendingG     = "g"
	pendingY     = "y"
	pendingD     = "d"
)

// State is the immutable value-type state of the pane navigation machine.
type State struct {
	mode       Mode
	count      int
	pending    string
	hintLabels []string
	hintTyped  string
}

// Mode returns the current navigation mode.
func (s State) Mode() Mode {
	return s.mode
}

// Pending returns the active numeric count and/or multi-key prefix, bounded to
// MaxPendingRunes.
func (s State) Pending() string {
	if s.mode == ModeHints {
		return ""
	}
	if s.count > 0 && s.pending != "" {
		return strconv.Itoa(s.count) + s.pending
	}
	if s.count > 0 {
		return strconv.Itoa(s.count)
	}
	return s.pending
}

// HintTyped returns the prefix typed so far in ModeHints.
func (s State) HintTyped() string {
	if s.mode != ModeHints {
		return ""
	}
	return s.hintTyped
}

// EnterHints returns a new State in ModeHints with a bounded, cloned copy of
// labels. If labels is empty, it returns a reset State in ModeNormal.
func (s State) EnterHints(labels []string) State {
	if len(labels) == 0 {
		return State{}
	}
	if len(labels) > MaxHintTargets {
		labels = labels[:MaxHintTargets]
	}
	return State{
		mode:       ModeHints,
		hintLabels: slices.Clone(labels),
	}
}

// Reset returns a clean State in ModeNormal with all pending buffers cleared.
func (s State) Reset() State {
	return State{}
}

// Step advances the navigation state machine for a single key event and focus.
func Step(st State, ev KeyInput, focus FocusKind) (State, Action) {
	if ev.Cmd || ev.Alt {
		return st, Action{Kind: ActionNone}
	}
	if st.mode == ModeHints {
		return stepHints(st, ev)
	}
	if focus == FocusVimEditor {
		return st, Action{Kind: ActionNone}
	}
	if focus == FocusTextInput {
		return stepTextInput(st, ev)
	}
	if st.pending == pendingCtrlW {
		return stepCtrlW(st, ev)
	}
	if ev.Ctrl && ctrlKey(ev) == "w" {
		return startPending(st, pendingCtrlW)
	}
	if focus == FocusEditor {
		return st, Action{Kind: ActionNone}
	}
	if ev.Escape {
		return stepEscape(st)
	}
	if st.pending != "" {
		return stepPending(st, ev, focus)
	}
	if ev.Ctrl {
		return stepCtrl(st, ev, focus)
	}
	return stepNormal(st, ev, focus)
}

func stepHints(st State, ev KeyInput) (State, Action) {
	if ev.Escape {
		return st.Reset(), Action{Kind: ActionCancelHints}
	}
	if ev.Backspace {
		next := st
		next.hintTyped = trimLastRune(st.hintTyped)
		return next, Action{Kind: ActionUpdateHints, HintTyped: next.hintTyped}
	}
	if ev.Ctrl {
		return st, Action{Kind: ActionNone}
	}
	if ev.Enter {
		return st.Reset(), Action{Kind: ActionCancelHints}
	}
	if !isPrintable(ev.Char) {
		return st, Action{Kind: ActionNone}
	}

	nextTyped := st.hintTyped + strings.ToLower(ev.Char)
	if utf8.RuneCountInString(nextTyped) > MaxPendingRunes {
		return st.Reset(), Action{Kind: ActionCancelHints}
	}

	exact, matches := FilterHints(st.hintLabels, nextTyped)
	if exact >= 0 {
		return st.Reset(), Action{
			Kind:      ActionActivateHint,
			HintIndex: exact,
			HintTyped: nextTyped,
		}
	}
	if len(matches) > 0 {
		next := st
		next.hintTyped = nextTyped
		return next, Action{Kind: ActionUpdateHints, HintTyped: nextTyped}
	}
	return st.Reset(), Action{Kind: ActionCancelHints}
}

func stepTextInput(st State, ev KeyInput) (State, Action) {
	if ev.Escape {
		return st.Reset(), Action{Kind: ActionBlurInput}
	}
	return st, Action{Kind: ActionNone}
}

func stepCtrlW(st State, ev KeyInput) (State, Action) {
	if ev.Escape {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	dir, ok := paneDirForKey(ev)
	if !ok {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	return st.Reset(), Action{
		Kind:  ActionFocusPane,
		Dir:   dir,
		Count: countOrOne(st.count),
	}
}

func paneDirForKey(ev KeyInput) (PaneDir, bool) {
	if !ev.Ctrl && ev.Char == "W" {
		return ParsePaneDir("W")
	}
	return ParsePaneDir(ctrlKey(ev))
}

func stepEscape(st State) (State, Action) {
	if st.mode == ModeVisualGrid {
		return st.Reset(), Action{Kind: ActionToggleVisual, Extend: false}
	}
	if st.pending != "" || st.count > 0 {
		return st.Reset(), Action{Kind: ActionConsume}
	}
	return st, Action{Kind: ActionFocusEditor}
}

func stepPending(st State, ev KeyInput, focus FocusKind) (State, Action) {
	if ev.Ctrl {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	switch st.pending {
	case pendingG:
		return stepPendingG(st, ev, focus)
	case pendingY:
		return stepPendingY(st, ev, focus)
	case pendingD:
		return stepPendingD(st, ev, focus)
	default:
		return clearPending(st), Action{Kind: ActionConsume}
	}
}

func stepPendingG(st State, ev KeyInput, focus FocusKind) (State, Action) {
	switch ev.Char {
	case "g":
		if focus == FocusNone {
			return clearPending(st), Action{Kind: ActionConsume}
		}
		return clearPending(st), Action{
			Kind:       ActionEdge,
			Horizontal: false,
			End:        false,
			Count:      st.count,
			Extend:     isExtending(st, focus),
		}
	case "t":
		if st.count > 0 {
			return st.Reset(), Action{
				Kind:     ActionSwitchTab,
				TabIndex: st.count,
				Count:    st.count,
			}
		}
		return st.Reset(), Action{
			Kind:     ActionSwitchTab,
			TabDelta: 1,
			Count:    1,
		}
	case "T":
		n := countOrOne(st.count)
		return st.Reset(), Action{
			Kind:     ActionSwitchTab,
			TabDelta: -n,
			Count:    n,
		}
	default:
		return clearPending(st), Action{Kind: ActionConsume}
	}
}

func stepPendingY(st State, ev KeyInput, focus FocusKind) (State, Action) {
	if ev.Char == "y" && focus != FocusNone {
		return st.Reset(), Action{
			Kind:     ActionCopy,
			WholeRow: true,
			Count:    countOrOne(st.count),
		}
	}
	return clearPending(st), Action{Kind: ActionConsume}
}

func stepPendingD(st State, ev KeyInput, focus FocusKind) (State, Action) {
	if ev.Char == "d" && focus == FocusOutline {
		return st.Reset(), Action{Kind: ActionDelete}
	}
	return clearPending(st), Action{Kind: ActionConsume}
}

func stepCtrl(st State, ev KeyInput, focus FocusKind) (State, Action) {
	n := countOrOne(st.count)
	k := ctrlKey(ev)
	switch k {
	case "h", "j", "k", "l":
		dir, _ := ParsePaneDir(k)
		return st.Reset(), Action{
			Kind:  ActionFocusPane,
			Dir:   dir,
			Count: n,
		}
	}
	if focus == FocusNone {
		return unhandled(st)
	}
	ext := isExtending(st, focus)
	switch k {
	case "d":
		return clearPending(st), Action{
			Kind:   ActionPage,
			DRow:   n,
			Count:  n,
			Extend: ext,
		}
	case "u":
		return clearPending(st), Action{
			Kind:   ActionPage,
			DRow:   -n,
			Count:  n,
			Extend: ext,
		}
	default:
		return unhandled(st)
	}
}

func stepNormal(st State, ev KeyInput, focus FocusKind) (State, Action) {
	if next, act, ok := stepDigit(st, ev); ok {
		return next, act
	}
	if next, act, ok := stepGlobalCommand(st, ev, focus); ok {
		return next, act
	}
	if focus == FocusNone {
		return unhandled(st)
	}
	if ev.Enter || ev.Char == "o" {
		return st.Reset(), Action{Kind: ActionOpen}
	}
	if next, act, ok := stepFocusAction(st, ev, focus); ok {
		return next, act
	}
	return stepMotion(st, ev, focus)
}

func stepDigit(st State, ev KeyInput) (State, Action, bool) {
	if len(ev.Char) != 1 {
		return State{}, Action{}, false
	}
	ch := ev.Char[0]
	if ch < '0' || ch > '9' {
		return State{}, Action{}, false
	}
	if ch == '0' && st.count == 0 {
		return State{}, Action{}, false
	}
	nextCount := min(st.count*10+int(ch-'0'), MaxCount)
	next := st
	next.count = nextCount
	return next, Action{Kind: ActionConsume}, true
}

func stepGlobalCommand(st State, ev KeyInput, focus FocusKind) (State, Action, bool) {
	switch ev.Char {
	case "e":
		return st.Reset(), Action{Kind: ActionFocusEditor}, true
	case "f":
		return st.Reset(), Action{Kind: ActionEnterHints}, true
	case "/":
		return st.Reset(), Action{Kind: ActionFocusFilter}, true
	case "g":
		next, act := startPending(st, pendingG)
		return next, act, true
	case "v":
		if focus != FocusGrid {
			return State{}, Action{}, false
		}
		if st.mode == ModeVisualGrid {
			return st.Reset(), Action{Kind: ActionToggleVisual, Extend: false}, true
		}
		return State{mode: ModeVisualGrid}, Action{Kind: ActionToggleVisual, Extend: true}, true
	default:
		return State{}, Action{}, false
	}
}

func stepFocusAction(st State, ev KeyInput, focus FocusKind) (State, Action, bool) {
	if focus == FocusOutline {
		if next, act, ok := stepOutlineAction(st, ev); ok {
			return next, act, true
		}
	}
	switch ev.Char {
	case "y":
		if st.mode == ModeVisualGrid && focus == FocusGrid {
			return st.Reset(), Action{
				Kind:     ActionCopy,
				WholeRow: false,
				Count:    countOrOne(st.count),
			}, true
		}
		next, act := startPending(st, pendingY)
		return next, act, true
	case "Y":
		return st.Reset(), Action{
			Kind:     ActionCopy,
			WholeRow: false,
			Count:    countOrOne(st.count),
		}, true
	case "+", "=", "-":
		if focus == FocusCanvas {
			n := countOrOne(st.count)
			delta := n
			if ev.Char == "-" {
				delta = -n
			}
			return clearPending(st), Action{
				Kind:      ActionZoom,
				ZoomDelta: delta,
				Count:     n,
			}, true
		}
	case "0":
		if focus == FocusCanvas {
			return clearPending(st), Action{Kind: ActionZoom, ZoomDelta: 0}, true
		}
	}
	return State{}, Action{}, false
}

func stepOutlineAction(st State, ev KeyInput) (State, Action, bool) {
	switch ev.Char {
	case "i":
		return st.Reset(), Action{Kind: ActionInsertRef}, true
	case "%":
		return st.Reset(), Action{Kind: ActionNewQuery}, true
	case "A":
		return st.Reset(), Action{Kind: ActionNewFolder}, true
	case "r":
		return st.Reset(), Action{Kind: ActionRename}, true
	case "d":
		next, act := startPending(st, pendingD)
		return next, act, true
	default:
		return State{}, Action{}, false
	}
}

func stepMotion(st State, ev KeyInput, focus FocusKind) (State, Action) {
	n := countOrOne(st.count)
	ext := isExtending(st, focus)
	switch ev.Char {
	case "j":
		return clearPending(st), Action{Kind: ActionMove, DRow: n, Count: n, Extend: ext}
	case "k":
		return clearPending(st), Action{Kind: ActionMove, DRow: -n, Count: n, Extend: ext}
	case "G":
		return clearPending(st), Action{
			Kind:       ActionEdge,
			Horizontal: false,
			End:        true,
			Count:      st.count,
			Extend:     ext,
		}
	case "h", "l", "w", "b", "0", "$":
		return stepHorizontal(st, ev, focus, n, ext)
	default:
		return unhandledNormal(st, ev)
	}
}

func stepHorizontal(st State, ev KeyInput, focus FocusKind, n int, ext bool) (State, Action) {
	ch := ev.Char
	if focus == FocusOutline {
		switch ch {
		case "l":
			return clearPending(st), Action{Kind: ActionExpand}
		case "h":
			return clearPending(st), Action{Kind: ActionCollapseOrParent}
		default:
			return unhandledNormal(st, ev)
		}
	}
	switch ch {
	case "h", "b":
		return clearPending(st), Action{Kind: ActionMove, DCol: -n, Count: n, Extend: ext}
	case "l", "w":
		return clearPending(st), Action{Kind: ActionMove, DCol: n, Count: n, Extend: ext}
	case "0":
		if focus == FocusGrid || focus == FocusTable {
			return clearPending(st), Action{Kind: ActionEdge, Horizontal: true, End: false, Extend: ext}
		}
	case "$":
		if focus == FocusGrid || focus == FocusTable {
			return clearPending(st), Action{Kind: ActionEdge, Horizontal: true, End: true, Extend: ext}
		}
	}
	return unhandledNormal(st, ev)
}

func startPending(st State, prefix string) (State, Action) {
	next := st
	next.pending = prefix
	if utf8.RuneCountInString(next.Pending()) > MaxPendingRunes {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	return next, Action{Kind: ActionConsume}
}

func clearPending(st State) State {
	next := st
	next.count = 0
	next.pending = ""
	return next
}

func unhandled(st State) (State, Action) {
	if st.count > 0 || st.pending != "" {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	return st, Action{Kind: ActionNone}
}

func unhandledNormal(st State, ev KeyInput) (State, Action) {
	if st.count > 0 || st.pending != "" || isPrintable(ev.Char) {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	return st, Action{Kind: ActionNone}
}

func countOrOne(n int) int {
	if n <= 0 {
		return 1
	}
	return n
}

func isExtending(st State, focus FocusKind) bool {
	return st.mode == ModeVisualGrid && focus == FocusGrid
}

func ctrlKey(ev KeyInput) string {
	if len(ev.Char) == 1 && ev.Ctrl && ev.Char[0] >= 1 && ev.Char[0] <= 26 {
		return string('a' + ev.Char[0] - 1)
	}
	return strings.ToLower(ev.Char)
}

func isPrintable(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func trimLastRune(s string) string {
	if s == "" {
		return ""
	}
	_, size := utf8.DecodeLastRuneInString(s)
	return s[:len(s)-size]
}
