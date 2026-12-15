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
	// FocusGrid indicates a 2D cell-selectable results, preview, or partitions grid.
	FocusGrid
	// FocusTable indicates a row-oriented table or read-only text view.
	FocusTable
	// FocusOutline indicates a hierarchical tree/outline view.
	FocusOutline
	// FocusCanvas indicates a pannable/zoomable graph or chart canvas.
	FocusCanvas
)

// Mode represents the active Vim navigation mode.
type Mode uint8

const (
	// ModeNormal is the default pane navigation mode.
	ModeNormal Mode = iota
	// ModeVisualGrid extends a 2D cell selection across a FocusGrid.
	ModeVisualGrid
	// ModeVisualLine extends a whole-row selection across a FocusGrid.
	ModeVisualLine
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
	case ModeVisualLine:
		return "V-LINE"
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

// CopyKind classifies the granularity or representation of an ActionCopy.
type CopyKind uint8

const (
	// CopyPrimary copies the primary item representation (whole row TSV in grids,
	// primary value/reference/SQL in outlines and tables).
	CopyPrimary CopyKind = iota
	// CopySecondary copies the secondary representation (active cell value in
	// grids, full path/ID or Key: Value in outlines).
	CopySecondary
	// CopyJSON copies the item or selected rows as JSON / NDJSON / Schema JSON.
	CopyJSON
)

// LeaderCmd identifies a global <leader> command shared across Editor and panes.
type LeaderCmd string

// Leader command identifiers shared across Editor Vim and pane navigation.
const (
	LeaderNone          LeaderCmd = ""
	LeaderSearchAll     LeaderCmd = "search.all"
	LeaderSearchKeymaps LeaderCmd = "search.keymaps"
	LeaderSearchFiles   LeaderCmd = "search.files"
	LeaderSearchGrep    LeaderCmd = "search.grep"
	LeaderSearchWord    LeaderCmd = "search.word"
	LeaderSearchRecent  LeaderCmd = "search.recent"
	LeaderSearchResume  LeaderCmd = "search.resume"
	LeaderDiagnostics   LeaderCmd = "view.diagnostics"
	LeaderHelp          LeaderCmd = "view.help"
	LeaderFormat        LeaderCmd = "code.format"
	LeaderFocusQueries  LeaderCmd = "pane.queries"
	LeaderFocusExplorer LeaderCmd = "pane.explorer"
	LeaderHover         LeaderCmd = "lsp.hover"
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
	// ActionSectionJump jumps between section headers or stages ({ / }).
	ActionSectionJump
	// ActionExpand expands the selected outline node.
	ActionExpand
	// ActionCollapseOrParent collapses an expanded outline node or selects its parent.
	ActionCollapseOrParent
	// ActionToggleVisual enters (Extend=true) or exits (Extend=false) grid visual selection.
	ActionToggleVisual
	// ActionCopy copies according to CopyKind / WholeRow.
	ActionCopy
	// ActionFocusFilter focuses the active pane's filter/search field.
	ActionFocusFilter
	// ActionOpen opens or activates the selected item.
	ActionOpen
	// ActionGoToSource jumps to the SQL source of the selected item (gd).
	ActionGoToSource
	// ActionInsertRef inserts a reference/path/filter for the selected item.
	ActionInsertRef
	// ActionQuery queries the selected table or partition(s) in current or new query.
	ActionQuery
	// ActionPreview opens the selected object in Inspector Preview (p).
	ActionPreview
	// ActionContextMenu opens the native item context menu at the selection (m).
	ActionContextMenu
	// ActionColumnMenu opens the active column's header menu in a grid (c).
	ActionColumnMenu
	// ActionTablePicker opens a base-table picker in the active pane (t).
	ActionTablePicker
	// ActionFormatOrFit auto-fits columns in grids or toggles SQL formatting (=).
	ActionFormatOrFit
	// ActionRefresh refreshes the active pane or inspected object (R).
	ActionRefresh
	// ActionOpenWindow pops the active pane/object out into a new window (W).
	ActionOpenWindow
	// ActionBack returns from a transient drill-down (e.g. Row Inspector) (- / Backspace).
	ActionBack
	// ActionNewQuery prompts to create a new query in the selected folder (%).
	ActionNewQuery
	// ActionNewFolder prompts to create a new folder in the selected folder (A).
	ActionNewFolder
	// ActionRename prompts to rename the selected outline item (r).
	ActionRename
	// ActionDelete prompts to delete/trash the selected outline item (dd).
	ActionDelete
	// ActionFocusPane moves focus to a neighboring pane in direction Dir.
	ActionFocusPane
	// ActionFocusEditor returns focus directly to the SQL editor pane.
	ActionFocusEditor
	// ActionSwitchTab switches tabs by relative TabDelta or 1-based TabIndex.
	ActionSwitchTab
	// ActionZoom adjusts canvas zoom by ZoomDelta (0 resets/fits).
	ActionZoom
	// ActionShowWhichKey opens the instant local keymaps overlay (? / <leader>?).
	ActionShowWhichKey
	// ActionLeader runs a global <leader> command (LeaderCmd).
	ActionLeader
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
	Linewise   bool
	WholeRow   bool
	CopyKind   CopyKind
	NewQuery   bool
	Leader     LeaderCmd
	Dir        PaneDir
	TabDelta   int
	TabIndex   int
	HintIndex  int
	HintTyped  string
	ZoomDelta  int
}

// Canonical pending prefix tokens emitted by State.Prefix() and Editor Vim.
const (
	PrefixCtrlW   = "⌃W"
	PrefixG       = "g"
	PrefixGR      = "gr"
	PrefixY       = "y"
	PrefixD       = "d"
	PrefixLeader  = "<leader>"
	PrefixLeaderS = "<leader>s"
	PrefixLeaderC = "<leader>c"
	PrefixLeaderP = "<leader>p"
	PrefixLeaderL = "<leader>l"
	PrefixLeaderH = "<leader>h"
)

// NormalizeLeader returns a valid single-rune leader string, falling back to
// DefaultLeader (" ") when s is empty or multi-rune.
func NormalizeLeader(s string) string {
	if utf8.RuneCountInString(s) == 1 {
		return s
	}
	return DefaultLeader
}

// LeaderGlyph returns the compact display glyph for leader ("␣" for space).
func LeaderGlyph(leader string) string {
	l := NormalizeLeader(leader)
	if l == " " {
		return "␣"
	}
	return l
}

// FormatPending formats a canonical pending prefix token using leader's glyph.
func FormatPending(prefix, leader string) string {
	if prefix == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(prefix, PrefixLeader); ok {
		return LeaderGlyph(leader) + rest
	}
	return prefix
}

// State is the immutable value-type state of the pane navigation machine.
type State struct {
	mode       Mode
	count      int
	pending    string
	leader     string
	hintLabels []string
	hintTyped  string
}

// Mode returns the current navigation mode.
func (s State) Mode() Mode {
	return s.mode
}

// Prefix returns the canonical pending prefix token (e.g. "<leader>",
// "<leader>s", "g", "y", "d", "⌃W", or "").
func (s State) Prefix() string {
	if s.mode == ModeHints {
		return ""
	}
	return s.pending
}

// Pending returns the active numeric count and/or multi-key prefix formatted
// for status display, bounded to MaxPendingRunes.
func (s State) Pending() string {
	if s.mode == ModeHints {
		return ""
	}
	disp := FormatPending(s.pending, s.leader)
	if s.count > 0 && disp != "" {
		return strconv.Itoa(s.count) + disp
	}
	if s.count > 0 {
		return strconv.Itoa(s.count)
	}
	return disp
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

// Step advances the navigation state machine using DefaultLeader (" ").
func Step(st State, ev KeyInput, focus FocusKind) (State, Action) {
	return StepWithLeader(st, ev, focus, DefaultLeader)
}

// StepWithLeader advances the navigation state machine for a single key event,
// focus kind, and configured leader key.
func StepWithLeader(st State, ev KeyInput, focus FocusKind, leader string) (State, Action) {
	leader = NormalizeLeader(leader)
	st.leader = leader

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
	if st.pending == PrefixCtrlW {
		return stepCtrlW(st, ev)
	}
	if ev.Ctrl && ctrlKey(ev) == "w" {
		return startPending(st, PrefixCtrlW)
	}
	if focus == FocusEditor {
		return st, Action{Kind: ActionNone}
	}
	if ev.Escape {
		return stepEscape(st)
	}
	if st.pending != "" {
		return stepPending(st, ev, focus, leader)
	}
	if ev.Ctrl {
		return stepCtrl(st, ev, focus)
	}
	return stepNormal(st, ev, focus, leader)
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
	if st.mode == ModeVisualGrid || st.mode == ModeVisualLine {
		return st.Reset(), Action{Kind: ActionToggleVisual, Extend: false}
	}
	if st.pending != "" || st.count > 0 {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	return st, Action{Kind: ActionFocusEditor}
}

func stepPending(st State, ev KeyInput, focus FocusKind, leader string) (State, Action) {
	if ev.Ctrl {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	if strings.HasPrefix(st.pending, PrefixLeader) {
		return stepPendingLeader(st, ev, leader)
	}
	switch st.pending {
	case PrefixG:
		return stepPendingG(st, ev, focus)
	case PrefixY:
		return stepPendingY(st, ev, focus)
	case PrefixD:
		return stepPendingD(st, ev, focus)
	default:
		return clearPending(st), Action{Kind: ActionConsume}
	}
}

func stepPendingLeader(st State, ev KeyInput, leader string) (State, Action) {
	switch st.pending {
	case PrefixLeader:
		return stepLeaderRoot(st, ev, leader)
	case PrefixLeaderS:
		return stepLeaderSearch(st, ev)
	case PrefixLeaderC:
		if ev.Char == "f" {
			return st.Reset(), Action{Kind: ActionLeader, Leader: LeaderFormat}
		}
	case PrefixLeaderP:
		switch ev.Char {
		case "v", "o":
			return st.Reset(), Action{Kind: ActionLeader, Leader: LeaderFocusQueries}
		case "e":
			return st.Reset(), Action{Kind: ActionLeader, Leader: LeaderFocusExplorer}
		}
	case PrefixLeaderL:
		switch ev.Char {
		case "t", "T":
			return st.Reset(), Action{Kind: ActionLeader, Leader: LeaderDiagnostics}
		case "d":
			return st.Reset(), Action{Kind: ActionLeader, Leader: LeaderHover}
		}
	}
	return clearPending(st), Action{Kind: ActionConsume}
}

func stepLeaderRoot(st State, ev KeyInput, leader string) (State, Action) {
	if ev.Char == leader {
		return st.Reset(), Action{Kind: ActionLeader, Leader: LeaderSearchAll}
	}
	switch ev.Char {
	case "?":
		return st.Reset(), Action{Kind: ActionShowWhichKey}
	case "f":
		return st.Reset(), Action{Kind: ActionEnterHints}
	case "s":
		return startPending(st, PrefixLeaderS)
	case "c":
		return startPending(st, PrefixLeaderC)
	case "p":
		return startPending(st, PrefixLeaderP)
	case "l":
		return startPending(st, PrefixLeaderL)
	default:
		return clearPending(st), Action{Kind: ActionConsume}
	}
}

func stepLeaderSearch(st State, ev KeyInput) (State, Action) {
	var cmd LeaderCmd
	switch ev.Char {
	case "k":
		cmd = LeaderSearchKeymaps
	case "f":
		cmd = LeaderSearchFiles
	case "g":
		cmd = LeaderSearchGrep
	case "w":
		cmd = LeaderSearchWord
	case ".":
		cmd = LeaderSearchRecent
	case "r":
		cmd = LeaderSearchResume
	case "d":
		cmd = LeaderDiagnostics
	case "h":
		cmd = LeaderHelp
	default:
		return clearPending(st), Action{Kind: ActionConsume}
	}
	return st.Reset(), Action{Kind: ActionLeader, Leader: cmd}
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
			Linewise:   st.mode == ModeVisualLine,
		}
	case "d":
		if focus == FocusNone {
			return clearPending(st), Action{Kind: ActionConsume}
		}
		return st.Reset(), Action{Kind: ActionGoToSource}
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
	if focus == FocusNone {
		return clearPending(st), Action{Kind: ActionConsume}
	}
	switch ev.Char {
	case "y":
		return st.Reset(), Action{
			Kind:     ActionCopy,
			CopyKind: CopyPrimary,
			WholeRow: true,
			Count:    countOrOne(st.count),
		}
	case "j":
		return st.Reset(), Action{
			Kind:     ActionCopy,
			CopyKind: CopyJSON,
			WholeRow: false,
			Count:    countOrOne(st.count),
		}
	default:
		return clearPending(st), Action{Kind: ActionConsume}
	}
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
	lw := st.mode == ModeVisualLine
	switch k {
	case "d":
		return clearPending(st), Action{
			Kind:     ActionPage,
			DRow:     n,
			Count:    n,
			Extend:   ext,
			Linewise: lw,
		}
	case "u":
		return clearPending(st), Action{
			Kind:     ActionPage,
			DRow:     -n,
			Count:    n,
			Extend:   ext,
			Linewise: lw,
		}
	default:
		return unhandled(st)
	}
}

func stepNormal(st State, ev KeyInput, focus FocusKind, leader string) (State, Action) {
	if next, act, ok := stepDigit(st, ev); ok {
		return next, act
	}
	if ev.Char == leader {
		return startPending(st, PrefixLeader)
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
	case "?":
		return st.Reset(), Action{Kind: ActionShowWhichKey}, true
	case "g":
		next, act := startPending(st, PrefixG)
		return next, act, true
	case "v", "V":
		return stepVisualToggle(st, ev.Char == "V", focus)
	default:
		return State{}, Action{}, false
	}
}

func stepVisualToggle(st State, linewise bool, focus FocusKind) (State, Action, bool) {
	if focus != FocusGrid {
		return State{}, Action{}, false
	}
	target := ModeVisualGrid
	if linewise {
		target = ModeVisualLine
	}
	if st.mode == target {
		return st.Reset(), Action{Kind: ActionToggleVisual, Extend: false}, true
	}
	return State{mode: target, leader: st.leader}, Action{
		Kind:     ActionToggleVisual,
		Extend:   true,
		Linewise: linewise,
	}, true
}

func stepFocusAction(st State, ev KeyInput, focus FocusKind) (State, Action, bool) {
	if next, act, ok := stepSharedPaneAction(st, ev, focus); ok {
		return next, act, true
	}
	switch focus {
	case FocusOutline:
		return stepOutlineAction(st, ev)
	case FocusGrid:
		return stepGridAction(st, ev)
	case FocusTable:
		return stepTableAction(st, ev)
	case FocusCanvas:
		return stepCanvasAction(st, ev)
	case FocusNone, FocusTextInput, FocusEditor, FocusVimEditor:
	}
	return State{}, Action{}, false
}

func stepSharedPaneAction(st State, ev KeyInput, focus FocusKind) (State, Action, bool) {
	n := countOrOne(st.count)
	switch ev.Char {
	case "m":
		return st.Reset(), Action{Kind: ActionContextMenu}, true
	case "q":
		return st.Reset(), Action{Kind: ActionQuery, NewQuery: false}, true
	case "Q":
		return st.Reset(), Action{Kind: ActionQuery, NewQuery: true}, true
	case "R":
		return st.Reset(), Action{Kind: ActionRefresh}, true
	case "W":
		return st.Reset(), Action{Kind: ActionOpenWindow}, true
	case "{":
		return clearPending(st), Action{Kind: ActionSectionJump, DRow: -n, Count: n}, true
	case "}":
		return clearPending(st), Action{Kind: ActionSectionJump, DRow: n, Count: n}, true
	case "y":
		if (st.mode == ModeVisualGrid || st.mode == ModeVisualLine) && focus == FocusGrid {
			lw := st.mode == ModeVisualLine
			return st.Reset(), Action{
				Kind:     ActionCopy,
				CopyKind: CopyPrimary,
				WholeRow: lw,
				Count:    n,
			}, true
		}
		next, act := startPending(st, PrefixY)
		return next, act, true
	case "Y":
		return st.Reset(), Action{
			Kind:     ActionCopy,
			CopyKind: CopySecondary,
			WholeRow: false,
			Count:    n,
		}, true
	}
	return State{}, Action{}, false
}

func stepOutlineAction(st State, ev KeyInput) (State, Action, bool) {
	switch ev.Char {
	case "i":
		return st.Reset(), Action{Kind: ActionInsertRef}, true
	case "p":
		return st.Reset(), Action{Kind: ActionPreview}, true
	case "%":
		return st.Reset(), Action{Kind: ActionNewQuery}, true
	case "A":
		return st.Reset(), Action{Kind: ActionNewFolder}, true
	case "r":
		return st.Reset(), Action{Kind: ActionRename}, true
	case "=":
		return st.Reset(), Action{Kind: ActionFormatOrFit}, true
	case "-":
		return st.Reset(), Action{Kind: ActionBack}, true
	case "d":
		next, act := startPending(st, PrefixD)
		return next, act, true
	default:
		return State{}, Action{}, false
	}
}

func stepGridAction(st State, ev KeyInput) (State, Action, bool) {
	switch ev.Char {
	case "c":
		return st.Reset(), Action{Kind: ActionColumnMenu}, true
	case "t":
		return st.Reset(), Action{Kind: ActionTablePicker}, true
	case "=":
		return st.Reset(), Action{Kind: ActionFormatOrFit}, true
	case "-":
		return st.Reset(), Action{Kind: ActionBack}, true
	default:
		return State{}, Action{}, false
	}
}

func stepTableAction(st State, ev KeyInput) (State, Action, bool) {
	switch ev.Char {
	case "i":
		return st.Reset(), Action{Kind: ActionInsertRef}, true
	case "=":
		return st.Reset(), Action{Kind: ActionFormatOrFit}, true
	case "-":
		return st.Reset(), Action{Kind: ActionBack}, true
	default:
		return State{}, Action{}, false
	}
}

func stepCanvasAction(st State, ev KeyInput) (State, Action, bool) {
	switch ev.Char {
	case "p":
		return st.Reset(), Action{Kind: ActionPreview}, true
	case "+", "=", "-":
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
	case "0":
		return clearPending(st), Action{Kind: ActionZoom, ZoomDelta: 0}, true
	default:
		return State{}, Action{}, false
	}
}

func stepMotion(st State, ev KeyInput, focus FocusKind) (State, Action) {
	n := countOrOne(st.count)
	ext := isExtending(st, focus)
	lw := st.mode == ModeVisualLine
	switch ev.Char {
	case "j":
		return clearPending(st), Action{Kind: ActionMove, DRow: n, Count: n, Extend: ext, Linewise: lw}
	case "k":
		return clearPending(st), Action{Kind: ActionMove, DRow: -n, Count: n, Extend: ext, Linewise: lw}
	case "G":
		return clearPending(st), Action{
			Kind:       ActionEdge,
			Horizontal: false,
			End:        true,
			Count:      st.count,
			Extend:     ext,
			Linewise:   lw,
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
	if st.mode == ModeVisualLine {
		return unhandledNormal(st, ev)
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
	return (st.mode == ModeVisualGrid || st.mode == ModeVisualLine) && focus == FocusGrid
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
