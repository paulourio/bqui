package vimnav

import (
	"cmp"
	"slices"
	"strings"
)

const (
	// MaxWhichKeyItems caps the items returned for a single which-key overlay.
	MaxWhichKeyItems = 64
	// MaxKeymapEntries caps the total entries returned by AllVimKeymaps.
	MaxKeymapEntries = 256
	// MaxKeymapPickerRows caps the merged rows shown in the <leader>sk picker.
	MaxKeymapPickerRows = 512

	maxKeymapSearchTokens = 8
	maxKeymapQueryBytes   = 256
)

// PaneContext identifies the specific UI surface for contextual keymap display
// (which-key, ? local sheet, and <leader>sk Keymaps picker).
type PaneContext string

// Pane context labels displayed in which-key and the Keymaps picker.
const (
	CtxGlobal              PaneContext = "Global"
	CtxEditorNormal        PaneContext = "Editor · Normal"
	CtxEditorVisual        PaneContext = "Editor · Visual"
	CtxSidebarQueries      PaneContext = "Sidebar · Queries"
	CtxSidebarExplorer     PaneContext = "Sidebar · Explorer"
	CtxInspectorSchema     PaneContext = "Inspector · Schema"
	CtxInspectorDetails    PaneContext = "Inspector · Details"
	CtxInspectorPreview    PaneContext = "Inspector · Preview"
	CtxInspectorPartitions PaneContext = "Inspector · Partitions"
	CtxInspectorRow        PaneContext = "Inspector · Row"
	CtxResultsGrid         PaneContext = "Results · Grid"
	CtxTable               PaneContext = "Pane · Table"
	CtxOutline             PaneContext = "Pane · Outline"
	CtxCanvas              PaneContext = "Pane · Canvas"
)

// FocusForContext returns the underlying FocusKind of ctx for state-machine
// verification.
func FocusForContext(ctx PaneContext) FocusKind {
	switch ctx {
	case CtxEditorNormal, CtxEditorVisual:
		return FocusVimEditor
	case CtxSidebarQueries, CtxSidebarExplorer, CtxInspectorSchema, CtxInspectorDetails, CtxInspectorRow, CtxOutline:
		return FocusOutline
	case CtxInspectorPreview, CtxInspectorPartitions, CtxResultsGrid:
		return FocusGrid
	case CtxTable:
		return FocusTable
	case CtxCanvas:
		return FocusCanvas
	case CtxGlobal:
		return FocusOutline
	default:
		return FocusNone
	}
}

// KeyEntry is one canonical Vim keymap entry shared across which-key, ?,
// <leader>sk, and parity tests.
type KeyEntry struct {
	Keys         string      // canonical key sequence, using "<leader>" for leader
	Prefix       string      // pending prefix token ("" for single-step keys)
	NextKey      string      // final key after Prefix ("" when not a prefix child)
	Group        string      // functional group heading
	Context      PaneContext // where this entry applies
	Desc         string      // human-readable description
	Leader       LeaderCmd   // optional executable LeaderCmd
	EditorAction string      // optional Monaco action ID (for Editor entries)
	AppCommand   string      // optional bqui.* command ID
}

// DisplayKeys formats Keys replacing "<leader>" with leader's display glyph.
func (e KeyEntry) DisplayKeys(leader string) string {
	g := LeaderGlyph(leader)
	return strings.ReplaceAll(e.Keys, PrefixLeader, g)
}

// DisplayNext formats NextKey replacing "<leader>" with leader's display glyph.
func (e KeyEntry) DisplayNext(leader string) string {
	if e.NextKey == PrefixLeader {
		return LeaderGlyph(leader)
	}
	return e.NextKey
}

// WhichKeyItem is one continuation row inside a delayed prefix popup.
type WhichKeyItem struct {
	Key     string // single display key (e.g. "s", "k", "␣")
	Label   string // "+Search" for a subgroup, or action description
	IsGroup bool
}

var prefixGroups = []struct {
	parent  string
	nextKey string
	child   string
	label   string
	edOnly  bool
}{
	{PrefixLeader, "s", PrefixLeaderS, "+Search (Telescope)", false},
	{PrefixLeader, "c", PrefixLeaderC, "+Code / Format", false},
	{PrefixLeader, "p", PrefixLeaderP, "+Project / Tree", false},
	{PrefixLeader, "l", PrefixLeaderL, "+LSP / Diagnostics", false},
	{PrefixLeader, "h", PrefixLeaderH, "+Hop Motions", true},
	{PrefixG, "r", PrefixGR, "+LSP Refactor / Goto", true},
}

// canonicalEntries is the single source of truth for all Vim bindings in bqui
// (global <leader>, pane navigation, per-pane domain verbs, and SQL editor Vim).
var canonicalEntries = []KeyEntry{
	// --- Global <leader> chords (Editor + Panes) ---
	{Keys: "<leader><leader>", Prefix: PrefixLeader, NextKey: PrefixLeader, Group: "Search", Context: CtxGlobal, Desc: "Telescope: Search everywhere", Leader: LeaderSearchAll, AppCommand: "bqui.searchEverywhere"},
	{Keys: "<leader>?", Prefix: PrefixLeader, NextKey: "?", Group: "Menus & Views", Context: CtxGlobal, Desc: "Show buffer / pane local keymaps (which-key)"},
	{Keys: "<leader>f", Prefix: PrefixLeader, NextKey: "f", Group: "Navigation", Context: CtxGlobal, Desc: "Show Vimium hint badges", AppCommand: "bqui.vimHints"},
	{Keys: "<leader>sk", Prefix: PrefixLeaderS, NextKey: "k", Group: "Search", Context: CtxGlobal, Desc: "Search Keymaps", Leader: LeaderSearchKeymaps},
	{Keys: "<leader>sf", Prefix: PrefixLeaderS, NextKey: "f", Group: "Search", Context: CtxGlobal, Desc: "Search Files (Saved Queries)", Leader: LeaderSearchFiles},
	{Keys: "<leader>sg", Prefix: PrefixLeaderS, NextKey: "g", Group: "Search", Context: CtxGlobal, Desc: "Search by Grep in SQL", Leader: LeaderSearchGrep},
	{Keys: "<leader>sw", Prefix: PrefixLeaderS, NextKey: "w", Group: "Search", Context: CtxGlobal, Desc: "Search current Word in SQL", Leader: LeaderSearchWord},
	{Keys: "<leader>s.", Prefix: PrefixLeaderS, NextKey: ".", Group: "Search", Context: CtxGlobal, Desc: "Search Recent Queries & Jobs", Leader: LeaderSearchRecent},
	{Keys: "<leader>sr", Prefix: PrefixLeaderS, NextKey: "r", Group: "Search", Context: CtxGlobal, Desc: "Search Resume (reopen Telescope)", Leader: LeaderSearchResume},
	{Keys: "<leader>sd", Prefix: PrefixLeaderS, NextKey: "d", Group: "Search", Context: CtxGlobal, Desc: "Show Diagnostics tab", Leader: LeaderDiagnostics, AppCommand: "bqui.showDiagnostics"},
	{Keys: "<leader>sh", Prefix: PrefixLeaderS, NextKey: "h", Group: "Search", Context: CtxGlobal, Desc: "Open Vim Mode Help", Leader: LeaderHelp, AppCommand: "bqui.helpVim"},
	{Keys: "<leader>cf", Prefix: PrefixLeaderC, NextKey: "f", Group: "Code", Context: CtxGlobal, Desc: "Format SQL query", Leader: LeaderFormat, AppCommand: "bqui.format"},
	{Keys: "<leader>pv", Prefix: PrefixLeaderP, NextKey: "v", Group: "Navigation", Context: CtxGlobal, Desc: "Focus Queries file tree", Leader: LeaderFocusQueries, AppCommand: "bqui.showWorkbooks"},
	{Keys: "<leader>po", Prefix: PrefixLeaderP, NextKey: "o", Group: "Navigation", Context: CtxGlobal, Desc: "Focus Queries file tree", Leader: LeaderFocusQueries, AppCommand: "bqui.showWorkbooks"},
	{Keys: "<leader>pe", Prefix: PrefixLeaderP, NextKey: "e", Group: "Navigation", Context: CtxGlobal, Desc: "Focus Catalog Explorer tree", Leader: LeaderFocusExplorer, AppCommand: "bqui.showExplorer"},
	{Keys: "<leader>lt", Prefix: PrefixLeaderL, NextKey: "t", Group: "LSP", Context: CtxGlobal, Desc: "Show Diagnostics tab", Leader: LeaderDiagnostics, AppCommand: "bqui.showDiagnostics"},
	{Keys: "<leader>lT", Prefix: PrefixLeaderL, NextKey: "T", Group: "LSP", Context: CtxGlobal, Desc: "Show Diagnostics tab", Leader: LeaderDiagnostics, AppCommand: "bqui.showDiagnostics"},
	{Keys: "<leader>ld", Prefix: PrefixLeaderL, NextKey: "d", Group: "LSP", Context: CtxGlobal, Desc: "Show symbol Hover documentation", Leader: LeaderHover},

	// --- Global Window / Tab / Pane chords ---
	{Keys: "⌃H", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane left"},
	{Keys: "⌃J", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane down"},
	{Keys: "⌃K", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane up"},
	{Keys: "⌃L", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane right"},
	{Keys: "⌃W h", Prefix: PrefixCtrlW, NextKey: "h", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane left"},
	{Keys: "⌃W j", Prefix: PrefixCtrlW, NextKey: "j", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane down"},
	{Keys: "⌃W k", Prefix: PrefixCtrlW, NextKey: "k", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane up"},
	{Keys: "⌃W l", Prefix: PrefixCtrlW, NextKey: "l", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Focus pane right"},
	{Keys: "⌃W w", Prefix: PrefixCtrlW, NextKey: "w", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Cycle next pane"},
	{Keys: "⌃W p", Prefix: PrefixCtrlW, NextKey: "p", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Cycle previous pane"},
	{Keys: "gt", Prefix: PrefixG, NextKey: "t", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Next tab (or [count]gt tab N)"},
	{Keys: "gT", Prefix: PrefixG, NextKey: "T", Group: "Window & Tabs", Context: CtxGlobal, Desc: "Previous tab"},

	// --- SQL Editor Normal / Visual bindings ---
	{Keys: "<leader>y", Prefix: PrefixLeader, NextKey: "y", Group: "Clipboard", Context: CtxEditorNormal, Desc: "Yank motion/selection to system clipboard"},
	{Keys: "<leader>Y", Prefix: PrefixLeader, NextKey: "Y", Group: "Clipboard", Context: CtxEditorNormal, Desc: "Yank line(s) to system clipboard"},
	{Keys: "<leader>p", Prefix: PrefixLeader, NextKey: "p", Group: "Clipboard", Context: CtxEditorNormal, Desc: "Paste after from system clipboard"},
	{Keys: "<leader>P", Prefix: PrefixLeader, NextKey: "P", Group: "Clipboard", Context: CtxEditorNormal, Desc: "Paste before from system clipboard"},
	{Keys: "<leader>D", Prefix: PrefixLeader, NextKey: "D", Group: "Clipboard", Context: CtxEditorNormal, Desc: "Delete without yanking (black-hole register)"},
	{Keys: "<leader>hh", Prefix: PrefixLeaderH, NextKey: "h", Group: "Hop", Context: CtxEditorNormal, Desc: "Hop to any word in viewport"},
	{Keys: "<leader>hw", Prefix: PrefixLeaderH, NextKey: "w", Group: "Hop", Context: CtxEditorNormal, Desc: "Hop to word in viewport"},
	{Keys: "<leader>hl", Prefix: PrefixLeaderH, NextKey: "l", Group: "Hop", Context: CtxEditorNormal, Desc: "Hop to line in viewport"},
	{Keys: "<leader>hf", Prefix: PrefixLeaderH, NextKey: "f", Group: "Hop", Context: CtxEditorNormal, Desc: "Hop to char forward on line"},
	{Keys: "<leader>hF", Prefix: PrefixLeaderH, NextKey: "F", Group: "Hop", Context: CtxEditorNormal, Desc: "Hop to char backward on line"},
	{Keys: "<leader>ha", Prefix: PrefixLeaderH, NextKey: "a", Group: "Hop", Context: CtxEditorNormal, Desc: "Hop to char anywhere in viewport"},
	{Keys: "K", Group: "LSP", Context: CtxEditorNormal, Desc: "Show / focus Hover documentation", EditorAction: "editor.action.showHover"},
	{Keys: "gd", Prefix: PrefixG, NextKey: "d", Group: "LSP", Context: CtxEditorNormal, Desc: "Go to Definition", EditorAction: "editor.action.revealDefinition"},
	{Keys: "grd", Prefix: PrefixGR, NextKey: "d", Group: "LSP", Context: CtxEditorNormal, Desc: "Go to Definition", EditorAction: "editor.action.revealDefinition"},
	{Keys: "gra", Prefix: PrefixGR, NextKey: "a", Group: "LSP", Context: CtxEditorNormal, Desc: "Code Action / Quick Fix", EditorAction: "editor.action.quickFix"},
	{Keys: "grn", Prefix: PrefixGR, NextKey: "n", Group: "LSP", Context: CtxEditorNormal, Desc: "Rename Symbol (CTE / alias)", EditorAction: "editor.action.rename"},
	{Keys: "grr", Prefix: PrefixGR, NextKey: "r", Group: "LSP", Context: CtxEditorNormal, Desc: "Go to References", EditorAction: "editor.action.goToReferences"},
	{Keys: "gO", Prefix: PrefixG, NextKey: "O", Group: "LSP", Context: CtxEditorNormal, Desc: "Document Symbols", EditorAction: "editor.action.quickOutline"},
	{Keys: "gcc", Prefix: PrefixG, NextKey: "c", Group: "Code", Context: CtxEditorNormal, Desc: "Toggle SQL line comment", EditorAction: "editor.action.commentLine"},
	{Keys: "_", Group: "Navigation", Context: CtxEditorNormal, Desc: "First non-blank character on line"},
	{Keys: "⌃V", Group: "Yank & Visual", Context: CtxEditorNormal, Desc: "Enter rectangular Visual Block mode (V-BLOCK)"},
	{Keys: "I / A", Group: "Yank & Visual", Context: CtxEditorVisual, Desc: "Insert before / append after selection or V-BLOCK"},
	{Keys: "c / d / r", Group: "Yank & Visual", Context: CtxEditorVisual, Desc: "Change, delete, or replace selection or V-BLOCK"},
	{Keys: "o / O", Group: "Yank & Visual", Context: CtxEditorVisual, Desc: "Swap visual anchor and cursor (or V-BLOCK horizontal corners)"},

	// --- Sidebar · Queries ---
	{Keys: "j / k", Group: "Navigation", Context: CtxSidebarQueries, Desc: "Move down / up"},
	{Keys: "h / l", Group: "Navigation", Context: CtxSidebarQueries, Desc: "Collapse folder / expand folder"},
	{Keys: "{ / }", Group: "Navigation", Context: CtxSidebarQueries, Desc: "Previous / next sidebar section"},
	{Keys: "gg / G", Prefix: PrefixG, NextKey: "g", Group: "Navigation", Context: CtxSidebarQueries, Desc: "First / last row"},
	{Keys: "Enter / o", Group: "Actions", Context: CtxSidebarQueries, Desc: "Open query in editor (or toggle folder)"},
	{Keys: "%", Group: "Actions", Context: CtxSidebarQueries, Desc: "New Query in folder"},
	{Keys: "A", Group: "Actions", Context: CtxSidebarQueries, Desc: "New Folder"},
	{Keys: "r", Group: "Actions", Context: CtxSidebarQueries, Desc: "Rename query or folder"},
	{Keys: "dd", Prefix: PrefixD, NextKey: "d", Group: "Actions", Context: CtxSidebarQueries, Desc: "Move query or folder to Trash (confirms)"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxSidebarQueries, Desc: "Copy file path"},
	{Keys: "R", Group: "Actions", Context: CtxSidebarQueries, Desc: "Refresh folders"},
	{Keys: "m", Group: "Menus & Views", Context: CtxSidebarQueries, Desc: "Open context menu (Duplicate, Move, Snapshots…)"},
	{Keys: "/", Group: "Search", Context: CtxSidebarQueries, Desc: "Focus sidebar filter"},
	{Keys: "e / Esc", Group: "Window & Tabs", Context: CtxSidebarQueries, Desc: "Return focus to SQL editor"},
	{Keys: "?", Group: "Menus & Views", Context: CtxSidebarQueries, Desc: "Show pane keymaps"},

	// --- Sidebar · Explorer & Current Query ---
	{Keys: "j / k", Group: "Navigation", Context: CtxSidebarExplorer, Desc: "Move down / up"},
	{Keys: "h / l", Group: "Navigation", Context: CtxSidebarExplorer, Desc: "Collapse / expand project or dataset"},
	{Keys: "{ / }", Group: "Navigation", Context: CtxSidebarExplorer, Desc: "Previous / next sidebar section"},
	{Keys: "Enter / o", Group: "Actions", Context: CtxSidebarExplorer, Desc: "Inspect object (or toggle container)"},
	{Keys: "i", Group: "Query & Insert", Context: CtxSidebarExplorer, Desc: "Insert SQL reference in editor"},
	{Keys: "q", Group: "Query & Insert", Context: CtxSidebarExplorer, Desc: "Query object in current query"},
	{Keys: "Q", Group: "Query & Insert", Context: CtxSidebarExplorer, Desc: "Query object in new query"},
	{Keys: "p", Group: "Menus & Views", Context: CtxSidebarExplorer, Desc: "Preview rows in Inspector"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxSidebarExplorer, Desc: "Copy SQL reference"},
	{Keys: "Y", Group: "Yank & Visual", Context: CtxSidebarExplorer, Desc: "Copy full object ID"},
	{Keys: "R", Group: "Actions", Context: CtxSidebarExplorer, Desc: "Refresh object / listing"},
	{Keys: "W", Group: "Window & Tabs", Context: CtxSidebarExplorer, Desc: "Open object in new Inspector window"},
	{Keys: "m", Group: "Menus & Views", Context: CtxSidebarExplorer, Desc: "Open context menu (Star, Billing, Export…)"},
	{Keys: "/", Group: "Search", Context: CtxSidebarExplorer, Desc: "Focus sidebar filter"},
	{Keys: "?", Group: "Menus & Views", Context: CtxSidebarExplorer, Desc: "Show pane keymaps"},

	// --- Inspector · Partitions ---
	{Keys: "j / k / h / l", Group: "Navigation", Context: CtxInspectorPartitions, Desc: "Move cell selection"},
	{Keys: "Enter / q", Group: "Query & Insert", Context: CtxInspectorPartitions, Desc: "Query selected partition(s) in current query"},
	{Keys: "Q", Group: "Query & Insert", Context: CtxInspectorPartitions, Desc: "Query selected partition(s) in new query"},
	{Keys: "V", Group: "Yank & Visual", Context: CtxInspectorPartitions, Desc: "Visual row selection (select multiple partitions)"},
	{Keys: "v", Group: "Yank & Visual", Context: CtxInspectorPartitions, Desc: "Visual cell selection"},
	{Keys: "t", Group: "Menus & Views", Context: CtxInspectorPartitions, Desc: "Pick base table (for multi-table views)"},
	{Keys: "R", Group: "Actions", Context: CtxInspectorPartitions, Desc: "Refresh partitions listing"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxInspectorPartitions, Desc: "Copy row(s) as TSV"},
	{Keys: "Y", Group: "Yank & Visual", Context: CtxInspectorPartitions, Desc: "Copy active cell value"},
	{Keys: "yj", Prefix: PrefixY, NextKey: "j", Group: "Yank & Visual", Context: CtxInspectorPartitions, Desc: "Copy row(s) as JSON / NDJSON"},
	{Keys: "c", Group: "Menus & Views", Context: CtxInspectorPartitions, Desc: "Open column menu (Sort, Format, Align…)"},
	{Keys: "m", Group: "Menus & Views", Context: CtxInspectorPartitions, Desc: "Open row context menu"},
	{Keys: "=", Group: "Menus & Views", Context: CtxInspectorPartitions, Desc: "Auto-fit column widths"},
	{Keys: "W", Group: "Window & Tabs", Context: CtxInspectorPartitions, Desc: "Open Inspector in new window"},
	{Keys: "e / Esc", Group: "Window & Tabs", Context: CtxInspectorPartitions, Desc: "Return focus to SQL editor"},
	{Keys: "?", Group: "Menus & Views", Context: CtxInspectorPartitions, Desc: "Show pane keymaps"},

	// --- Inspector · Schema ---
	{Keys: "j / k", Group: "Navigation", Context: CtxInspectorSchema, Desc: "Move down / up fields"},
	{Keys: "h / l", Group: "Navigation", Context: CtxInspectorSchema, Desc: "Collapse / expand RECORD field"},
	{Keys: "Enter / o", Group: "Query & Insert", Context: CtxInspectorSchema, Desc: "Insert field path and focus editor"},
	{Keys: "i", Group: "Query & Insert", Context: CtxInspectorSchema, Desc: "Insert field path (keep Schema focus)"},
	{Keys: "q / Q", Group: "Query & Insert", Context: CtxInspectorSchema, Desc: "Query table in current / new query"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxInspectorSchema, Desc: "Copy field name"},
	{Keys: "Y", Group: "Yank & Visual", Context: CtxInspectorSchema, Desc: "Copy dotted field path"},
	{Keys: "yj", Prefix: PrefixY, NextKey: "j", Group: "Yank & Visual", Context: CtxInspectorSchema, Desc: "Copy Schema JSON"},
	{Keys: "R", Group: "Actions", Context: CtxInspectorSchema, Desc: "Refresh object metadata"},
	{Keys: "W", Group: "Window & Tabs", Context: CtxInspectorSchema, Desc: "Open Inspector in new window"},
	{Keys: "m", Group: "Menus & Views", Context: CtxInspectorSchema, Desc: "Open field context menu"},
	{Keys: "?", Group: "Menus & Views", Context: CtxInspectorSchema, Desc: "Show pane keymaps"},

	// --- Inspector · Details & Job Info ---
	{Keys: "j / k", Group: "Navigation", Context: CtxInspectorDetails, Desc: "Move down / up properties"},
	{Keys: "{ / }", Group: "Navigation", Context: CtxInspectorDetails, Desc: "Previous / next detail section"},
	{Keys: "Enter / o", Group: "Actions", Context: CtxInspectorDetails, Desc: "Open SQL in New Query / inspect referenced table"},
	{Keys: "=", Group: "Actions", Context: CtxInspectorDetails, Desc: "Toggle Format SQL / Show as Written"},
	{Keys: "p", Group: "Menus & Views", Context: CtxInspectorDetails, Desc: "Preview referenced table"},
	{Keys: "q / Q", Group: "Query & Insert", Context: CtxInspectorDetails, Desc: "Query inspected table in current / new query"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxInspectorDetails, Desc: "Copy value / whole SQL / step"},
	{Keys: "Y", Group: "Yank & Visual", Context: CtxInspectorDetails, Desc: "Copy Property: Value"},
	{Keys: "R", Group: "Actions", Context: CtxInspectorDetails, Desc: "Refresh metadata / job"},
	{Keys: "W", Group: "Window & Tabs", Context: CtxInspectorDetails, Desc: "Open Inspector in new window"},
	{Keys: "m", Group: "Menus & Views", Context: CtxInspectorDetails, Desc: "Open row context menu"},
	{Keys: "?", Group: "Menus & Views", Context: CtxInspectorDetails, Desc: "Show pane keymaps"},

	// --- Inspector · Preview ---
	{Keys: "j / k / h / l", Group: "Navigation", Context: CtxInspectorPreview, Desc: "Move cell selection"},
	{Keys: "Enter / o", Group: "Actions", Context: CtxInspectorPreview, Desc: "Run View Preview (when prompted) or inspect row"},
	{Keys: "v / V", Group: "Yank & Visual", Context: CtxInspectorPreview, Desc: "Visual cell / Visual row selection"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxInspectorPreview, Desc: "Copy row(s) as TSV"},
	{Keys: "Y", Group: "Yank & Visual", Context: CtxInspectorPreview, Desc: "Copy active cell value"},
	{Keys: "yj", Prefix: PrefixY, NextKey: "j", Group: "Yank & Visual", Context: CtxInspectorPreview, Desc: "Copy row(s) as JSON / NDJSON"},
	{Keys: "c", Group: "Menus & Views", Context: CtxInspectorPreview, Desc: "Open column menu (Sort, Format, Align…)"},
	{Keys: "m", Group: "Menus & Views", Context: CtxInspectorPreview, Desc: "Open row context menu"},
	{Keys: "=", Group: "Menus & Views", Context: CtxInspectorPreview, Desc: "Auto-fit column widths"},
	{Keys: "R", Group: "Actions", Context: CtxInspectorPreview, Desc: "Refresh object & preview"},
	{Keys: "W", Group: "Window & Tabs", Context: CtxInspectorPreview, Desc: "Open Inspector in new window"},
	{Keys: "?", Group: "Menus & Views", Context: CtxInspectorPreview, Desc: "Show pane keymaps"},

	// --- Inspector · Row (Values Tree & JSON) ---
	{Keys: "j / k", Group: "Navigation", Context: CtxInspectorRow, Desc: "Move / scroll row fields or JSON"},
	{Keys: "h / l", Group: "Navigation", Context: CtxInspectorRow, Desc: "Collapse / expand nested field"},
	{Keys: "i", Group: "Query & Insert", Context: CtxInspectorRow, Desc: "Insert field path in editor"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxInspectorRow, Desc: "Copy field value (or full row JSON)"},
	{Keys: "Y", Group: "Yank & Visual", Context: CtxInspectorRow, Desc: "Copy field path"},
	{Keys: "-", Group: "Navigation", Context: CtxInspectorRow, Desc: "Close Row Inspector back to table/job"},
	{Keys: "m", Group: "Menus & Views", Context: CtxInspectorRow, Desc: "Open field context menu"},
	{Keys: "?", Group: "Menus & Views", Context: CtxInspectorRow, Desc: "Show pane keymaps"},

	// --- Results · Grid ---
	{Keys: "j / k / h / l", Group: "Navigation", Context: CtxResultsGrid, Desc: "Move cell selection (0/$ row edges, gg/G top/bottom)"},
	{Keys: "⌃D / ⌃U", Group: "Navigation", Context: CtxResultsGrid, Desc: "Half-page down / up"},
	{Keys: "Enter / o", Group: "Actions", Context: CtxResultsGrid, Desc: "Inspect row in Row Inspector"},
	{Keys: "v / V", Group: "Yank & Visual", Context: CtxResultsGrid, Desc: "Visual cell / Visual row selection"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxResultsGrid, Desc: "Copy row(s) as TSV"},
	{Keys: "Y", Group: "Yank & Visual", Context: CtxResultsGrid, Desc: "Copy active cell value"},
	{Keys: "yj", Prefix: PrefixY, NextKey: "j", Group: "Yank & Visual", Context: CtxResultsGrid, Desc: "Copy row(s) as JSON / NDJSON"},
	{Keys: "c", Group: "Menus & Views", Context: CtxResultsGrid, Desc: "Open column menu (Sort, Derive, Format, Align, Color…)"},
	{Keys: "m", Group: "Menus & Views", Context: CtxResultsGrid, Desc: "Open row context menu (Copy, Excel, Export…)"},
	{Keys: "=", Group: "Menus & Views", Context: CtxResultsGrid, Desc: "Auto-fit column widths"},
	{Keys: "W", Group: "Window & Tabs", Context: CtxResultsGrid, Desc: "Open Results in new window"},
	{Keys: "e / Esc", Group: "Window & Tabs", Context: CtxResultsGrid, Desc: "Return focus to SQL editor"},
	{Keys: "?", Group: "Menus & Views", Context: CtxResultsGrid, Desc: "Show pane keymaps"},

	// --- Generic Table / Outline / Canvas fallbacks ---
	{Keys: "j / k", Group: "Navigation", Context: CtxTable, Desc: "Move down / up rows (gg/G top/bottom, ⌃D/⌃U page)"},
	{Keys: "Enter / o", Group: "Actions", Context: CtxTable, Desc: "Open / activate selected row"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxTable, Desc: "Copy selected row"},
	{Keys: "m", Group: "Menus & Views", Context: CtxTable, Desc: "Open row context menu"},
	{Keys: "/", Group: "Search", Context: CtxTable, Desc: "Focus pane filter"},
	{Keys: "?", Group: "Menus & Views", Context: CtxTable, Desc: "Show pane keymaps"},

	{Keys: "j / k / h / l", Group: "Navigation", Context: CtxOutline, Desc: "Move rows and collapse / expand nodes"},
	{Keys: "Enter / o", Group: "Actions", Context: CtxOutline, Desc: "Open / select item"},
	{Keys: "yy", Prefix: PrefixY, NextKey: "y", Group: "Yank & Visual", Context: CtxOutline, Desc: "Copy item"},
	{Keys: "m", Group: "Menus & Views", Context: CtxOutline, Desc: "Open item context menu"},
	{Keys: "?", Group: "Menus & Views", Context: CtxOutline, Desc: "Show pane keymaps"},

	{Keys: "h / j / k / l", Group: "Navigation", Context: CtxCanvas, Desc: "Pan canvas"},
	{Keys: "+ / - / 0", Group: "Menus & Views", Context: CtxCanvas, Desc: "Zoom in / out / fit"},
	{Keys: "f", Group: "Navigation", Context: CtxCanvas, Desc: "Hint visible nodes & controls"},
	{Keys: "m", Group: "Menus & Views", Context: CtxCanvas, Desc: "Open canvas context menu"},
	{Keys: "?", Group: "Menus & Views", Context: CtxCanvas, Desc: "Show pane keymaps"},
}

// WhichKeyItems returns the continuations available after prefix in ctx.
// When prefix is empty, it returns nil.
func WhichKeyItems(prefix string, ctx PaneContext, leader string) []WhichKeyItem {
	if prefix == "" {
		return nil
	}
	isEditor := ctx == CtxEditorNormal || ctx == CtxEditorVisual
	seen := make(map[string]bool, 16)
	out := whichKeyGroupItems(prefix, isEditor, seen)
	out = appendWhichKeyEntries(out, prefix, ctx, leader, seen)
	return appendWhichKeyExtras(out, prefix, isEditor, seen)
}

func whichKeyGroupItems(prefix string, isEditor bool, seen map[string]bool) []WhichKeyItem {
	var out []WhichKeyItem
	for _, pg := range prefixGroups {
		if pg.parent != prefix || (pg.edOnly && !isEditor) {
			continue
		}
		seen[pg.nextKey] = true
		out = append(out, WhichKeyItem{Key: pg.nextKey, Label: pg.label, IsGroup: true})
	}
	return out
}

func appendWhichKeyEntries(out []WhichKeyItem, prefix string, ctx PaneContext, leader string, seen map[string]bool) []WhichKeyItem {
	for _, e := range canonicalEntries {
		if e.Prefix != prefix || e.NextKey == "" || (e.Context != CtxGlobal && e.Context != ctx) {
			continue
		}
		disp := e.DisplayNext(leader)
		if seen[disp] {
			continue
		}
		seen[disp] = true
		out = append(out, WhichKeyItem{Key: disp, Label: e.Desc})
		if len(out) >= MaxWhichKeyItems {
			break
		}
	}
	return out
}

func appendWhichKeyExtras(out []WhichKeyItem, prefix string, isEditor bool, seen map[string]bool) []WhichKeyItem {
	if prefix != PrefixG {
		return out
	}
	add := func(k, lbl string) {
		if !seen[k] && len(out) < MaxWhichKeyItems {
			out = append(out, WhichKeyItem{Key: k, Label: lbl})
		}
	}
	if isEditor {
		add("g", "First line")
		return out
	}
	add("g", "Jump to first row")
	add("d", "Go to SQL source")
	return out
}

// LocalKeymaps returns the local bindings for ctx followed by key global
// bindings, bounded to MaxWhichKeyItems.
func LocalKeymaps(ctx PaneContext, _ string) []KeyEntry {
	out := make([]KeyEntry, 0, MaxWhichKeyItems)
	for _, e := range canonicalEntries {
		if e.Context != ctx {
			continue
		}
		out = append(out, e)
		if len(out) >= MaxWhichKeyItems {
			return out
		}
	}
	for _, e := range canonicalEntries {
		if e.Context != CtxGlobal {
			continue
		}
		if e.Keys == "<leader>sk" || e.Keys == "<leader>?" || e.Keys == "gt" || e.Keys == "⌃H" {
			out = append(out, e)
		}
		if len(out) >= MaxWhichKeyItems {
			break
		}
	}
	return out
}

// AllVimKeymaps returns all active canonical Vim keymaps for the <leader>sk
// Keymaps picker according to whether Vim editor and Vim navigation are enabled.
func AllVimKeymaps(vimEditor, vimNav bool) []KeyEntry {
	if !vimEditor && !vimNav {
		return nil
	}
	out := make([]KeyEntry, 0, min(len(canonicalEntries), MaxKeymapEntries))
	for _, e := range canonicalEntries {
		isEd := e.Context == CtxEditorNormal || e.Context == CtxEditorVisual
		if isEd && !vimEditor {
			continue
		}
		if !isEd && e.Context != CtxGlobal && !vimNav {
			continue
		}
		out = append(out, e)
		if len(out) >= MaxKeymapEntries {
			break
		}
	}
	return out
}

// EditorPendingPrefix maps an editor Vim mode/pending status string back to a
// canonical pending Prefix* token for delayed which-key popups, or "" when no
// multi-choice prefix is waiting (including <leader>p paste disambiguation).
func EditorPendingPrefix(mode, pending, leader string) string {
	if mode == "WINDOW" || strings.HasSuffix(pending, "⌃W (hjklw)") {
		return PrefixCtrlW
	}
	if pending == "" || mode == "INSERT" || mode == "REPLACE" || mode == "HOP" {
		return ""
	}
	s := stripRegisterAndCounts(pending)
	g := LeaderGlyph(leader)
	if sub, ok := strings.CutPrefix(s, g); ok {
		switch sub {
		case "":
			return PrefixLeader
		case "s":
			return PrefixLeaderS
		case "c":
			return PrefixLeaderC
		case "l":
			return PrefixLeaderL
		case "h":
			return PrefixLeaderH
		default:
			return ""
		}
	}
	switch s {
	case PrefixG:
		return PrefixG
	case PrefixGR:
		return PrefixGR
	default:
		return ""
	}
}

func stripRegisterAndCounts(s string) string {
	if len(s) >= 2 && s[0] == '"' {
		s = s[2:]
	}
	for len(s) > 0 && s[0] >= '0' && s[0] <= '9' {
		s = s[1:]
	}
	return s
}

// PrefixTitle formats a human-readable header title for a pending prefix popup.
func PrefixTitle(prefix, leader string) string {
	g := LeaderGlyph(leader)
	switch prefix {
	case PrefixLeader:
		return "Prefix: " + g + "  (Leader)"
	case PrefixLeaderS:
		return "Prefix: " + g + "s  (+Search)"
	case PrefixLeaderC:
		return "Prefix: " + g + "c  (+Code)"
	case PrefixLeaderP:
		return "Prefix: " + g + "p  (+Project / Tree)"
	case PrefixLeaderL:
		return "Prefix: " + g + "l  (+LSP / Diagnostics)"
	case PrefixLeaderH:
		return "Prefix: " + g + "h  (+Hop)"
	case PrefixGR:
		return "Prefix: gr  (+LSP)"
	case PrefixG:
		return "Prefix: g"
	case PrefixCtrlW:
		return "Prefix: ⌃W  (+Window)"
	case PrefixY:
		return "Prefix: y  (+Yank)"
	case PrefixD:
		return "Prefix: d  (+Delete)"
	default:
		return "Prefix: " + prefix
	}
}

// KeymapItem is one searchable row in the <leader>sk Keymaps picker, merging
// canonical Vim bindings and live bqui.* menu shortcuts.
type KeymapItem struct {
	Keys         string
	Desc         string
	Context      PaneContext
	Group        string
	CommandID    string
	Leader       LeaderCmd
	AppCommand   string
	EditorAction string
}

// SearchKeymaps filters and ranks items for query, prioritizing bindings from
// prior when query is empty or scores tie, bounded to MaxKeymapPickerRows.
func SearchKeymaps(items []KeymapItem, query string, prior PaneContext, leader string) []KeymapItem {
	if len(items) == 0 {
		return nil
	}
	if len(query) > maxKeymapQueryBytes {
		query = query[:maxKeymapQueryBytes]
	}
	tokens := normalizeKeymapQueryTokens(query, leader)

	type scored struct {
		item  KeymapItem
		score int
		rank  int
		idx   int
	}
	matched := make([]scored, 0, min(len(items), MaxKeymapPickerRows))
	for i, it := range items {
		sc, ok := scoreKeymapTokens(it, tokens)
		if !ok {
			continue
		}
		matched = append(matched, scored{
			item:  it,
			score: sc,
			rank:  keymapContextRank(it.Context, prior),
			idx:   i,
		})
	}
	slices.SortFunc(matched, func(a, b scored) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.rank, b.rank); c != 0 {
			return c
		}
		return cmp.Compare(a.idx, b.idx)
	})
	if len(matched) > MaxKeymapPickerRows {
		matched = matched[:MaxKeymapPickerRows]
	}
	out := make([]KeymapItem, len(matched))
	for i, m := range matched {
		out[i] = m.item
	}
	return out
}

func normalizeKeymapQueryTokens(query, leader string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	g := strings.ToLower(LeaderGlyph(leader))
	q = strings.ReplaceAll(q, "<leader>", g)
	fields := strings.Fields(q)
	if len(fields) > maxKeymapSearchTokens {
		fields = fields[:maxKeymapSearchTokens]
	}
	for i, f := range fields {
		if f == "leader" || f == "space" {
			fields[i] = g
		}
	}
	return fields
}

func scoreKeymapTokens(it KeymapItem, tokens []string) (int, bool) {
	if len(tokens) == 0 {
		return 0, true
	}
	keysLow := strings.ToLower(it.Keys)
	keysCompact := strings.ReplaceAll(keysLow, " ", "")
	descLow := strings.ToLower(it.Desc)
	ctxLow := strings.ToLower(string(it.Context))
	grpLow := strings.ToLower(it.Group)
	cmdLow := strings.ToLower(it.CommandID)

	total := 0
	for _, tok := range tokens {
		s := scoreSingleToken(tok, keysLow, keysCompact, descLow, ctxLow, grpLow, cmdLow)
		if s == 0 {
			return 0, false
		}
		total += s
	}
	return total, true
}

func scoreSingleToken(tok, keysLow, keysCompact, descLow, ctxLow, grpLow, cmdLow string) int {
	switch {
	case keysLow == tok || keysCompact == tok:
		return 100
	case strings.HasPrefix(keysLow, tok) || strings.HasPrefix(keysCompact, tok):
		return 80
	case strings.Contains(keysLow, tok):
		return 65
	case strings.Contains(descLow, tok):
		return 50
	case strings.Contains(cmdLow, tok):
		return 40
	case strings.Contains(ctxLow, tok) || strings.Contains(grpLow, tok):
		return 30
	case isSubsequenceASCII(tok, keysCompact) || isSubsequenceASCII(tok, descLow):
		return 15
	default:
		return 0
	}
}

func isSubsequenceASCII(needle, hay string) bool {
	if len(needle) < 2 || len(needle) > len(hay) {
		return false
	}
	ni := 0
	for hi := 0; hi < len(hay) && ni < len(needle); hi++ {
		if hay[hi] == needle[ni] {
			ni++
		}
	}
	return ni == len(needle)
}

func keymapContextRank(ctx, prior PaneContext) int {
	switch {
	case prior != "" && ctx == prior:
		return 0
	case ctx == CtxGlobal:
		return 1
	case ctx == CtxEditorNormal || ctx == CtxEditorVisual:
		return 2
	case ctx == "Shortcut":
		return 3
	default:
		return 4
	}
}
