package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
)

// Bounds on keybindings.json (see CLAUDE.md, bounded resources).
const (
	// MaxKeybindingsFileBytes is the largest keybindings.json read.
	MaxKeybindingsFileBytes = 1 << 20
	// MaxKeybindings is how many entries are used; the rest are ignored.
	MaxKeybindings = 1000
	// MaxKeybindingWarnings is how many warnings are reported one by one.
	MaxKeybindingWarnings = 20

	maxKeyBytes     = 64
	maxCommandBytes = 128
	maxWhenBytes    = 256
)

// KeybindingsFile is the name of the shortcuts file in the user folder.
const KeybindingsFile = "keybindings.json"

// Command is a bqui command that keyboard shortcuts can run.
type Command struct {
	ID, Title string
}

// Commands are the bqui commands, in menu order. Each one is a menu item.
var Commands = []Command{
	{"bqui.settings", "Settings…"},
	{"bqui.openUserConfig", "Open bqlang Settings File"},
	{"bqui.openKeybindings", "Open Keyboard Shortcuts File"},
	{"bqui.newWindow", "New Window"},
	{"bqui.resetLayout", "Reset Interface to Defaults…"},
	{"bqui.newQuery", "New Query"},
	{"bqui.newWorkbook", "New Folder…"},
	{"bqui.open", "Open…"},
	{"bqui.openFolder", "Open Folder…"},
	{"bqui.save", "Save"},
	{"bqui.saveAs", "Save As…"},
	{"bqui.openQuery1", "Open Query 1"},
	{"bqui.openQuery2", "Open Query 2"},
	{"bqui.openQuery3", "Open Query 3"},
	{"bqui.openQuery4", "Open Query 4"},
	{"bqui.openQuery5", "Open Query 5"},
	{"bqui.openQuery6", "Open Query 6"},
	{"bqui.openQuery7", "Open Query 7"},
	{"bqui.openQuery8", "Open Query 8"},
	{"bqui.openQuery9", "Open Query 9"},
	{"bqui.insertReference", "Insert Reference"},
	{"bqui.copyReference", "Copy SQL Reference"},
	{"bqui.toggleContent", "Show/Hide Editor and Results"},
	{"bqui.showExplorer", "Explorer"},
	{"bqui.showWorkbooks", "Folders"},
	{"bqui.showResults", "Results"},
	{"bqui.showJSON", "JSON"},
	{"bqui.showChart", "Chart"},
	{"bqui.showLineage", "Lineage"},
	{"bqui.showDiagnostics", "Diagnostics"},
	{"bqui.showExecutionDetails", "Execution Details"},
	{"bqui.showExecutionGraph", "Execution Graph"},
	{"bqui.showJobInfo", "Job Info"},
	{"bqui.showHistory", "History"},
	{"bqui.inspectorSchema", "Schema"},
	{"bqui.inspectorDetails", "Details"},
	{"bqui.inspectorPreview", "Preview"},
	{"bqui.inspectorPartitions", "Partitions"},
	{"bqui.inspectorOpenWindow", "Open in New Window"},
	{"bqui.zoomIn", "Zoom In"},
	{"bqui.zoomOut", "Zoom Out"},
	{"bqui.actualSize", "Actual Size"},
	{"bqui.vimHints", "Vim Hints"},
	{"bqui.refreshAllMetadata", "Refresh All Table Metadata"},
	{"bqui.searchEverywhere", "Telescope…"},
	{"bqui.reindexCatalog", "Re-index the Catalog"},
	{"bqui.run", "Run"},
	{"bqui.runStatement", "Run Statement at Cursor"},
	{"bqui.stop", "Stop"},
	{"bqui.compose", "Compose…"},
	{"bqui.askGhostText", "Ask for AI Completion"},
	{"bqui.format", "Format"},
	{"bqui.fixAll", "Fix All Lint Problems"},
	{"bqui.goToDefinition", "Go to Definition"},
	{"bqui.showHover", "Show Hover"},
	{"bqui.toggleSession", "BigQuery Session Mode"},
	{"bqui.endSession", "End Session"},
	{"bqui.help", "bqui Help"},
	{"bqui.helpKeyboardShortcuts", "Keyboard Shortcuts"},
	{"bqui.helpVim", "Vim Mode"},
	{"bqui.helpSettings", "Settings Reference"},
}

// Tabs says which optional UI features that a setting switches exist. The
// ⌃⌘ digits number the bottom tabs by position, and Vim Hints claims ⌃;
// only while Vim navigation is enabled.
type Tabs struct {
	Lineage bool // [ui.lineage] enabled
	VimNav  bool // [ui.vim] navigation
}

// BottomTabCommands are the bottom tabs' commands in position order:
// ⌃⌘1 runs the first. Lineage, when it exists, sits after Chart, followed
// by Diagnostics.
func BottomTabCommands(t Tabs) []string {
	cmds := []string{"bqui.showResults", "bqui.showJSON", "bqui.showChart"}
	if t.Lineage {
		cmds = append(cmds, "bqui.showLineage")
	}

	return append(cmds, "bqui.showDiagnostics", "bqui.showExecutionDetails", "bqui.showExecutionGraph", "bqui.showJobInfo", "bqui.showHistory")
}

// defaultKey is one default binding, as a keybindings.json entry. fields
// marks a default that leaves native text fields their own meaning of
// the key.
type defaultKey struct {
	key, cmd string
	fields   bool
}

// defaultsFor are bqui's default bindings for the tabs t: defaultKeys
// with the bottom tabs' ⌃⌘ digits after the sidebar's, plus ctrl+; for
// bqui.vimHints when Vim navigation is on (yielding ctrl+j to pane navigation).
// A command's first default is the one its menu item shows.
func defaultsFor(t Tabs) []defaultKey {
	at := slices.IndexFunc(defaultKeys, func(d defaultKey) bool { return d.cmd == "bqui.showHistory" }) + 1
	tabs := BottomTabCommands(t)
	extra := len(tabs)
	if t.VimNav {
		extra++
	}

	out := make([]defaultKey, 0, len(defaultKeys)+extra)
	out = append(out, defaultKeys[:at]...)

	for i, cmd := range tabs {
		out = append(out, defaultKey{key: "ctrl+cmd+" + strconv.Itoa(i+1), cmd: cmd})
	}

	for _, d := range defaultKeys[at:] {
		if t.VimNav && d.key == "ctrl+j" && d.cmd == "bqui.showHover" {
			continue
		}

		out = append(out, d)
	}

	if t.VimNav {
		out = append(out, defaultKey{key: "ctrl+;", cmd: "bqui.vimHints"})
	}

	return out
}

// defaultKeys are the default bindings other than the bottom tabs' ⌃⌘
// digits, which defaultsFor adds.
var defaultKeys = []defaultKey{
	{"cmd+,", "bqui.settings", false},
	{"cmd+n", "bqui.newQuery", false},
	{"cmd+shift+n", "bqui.newWindow", false},
	{"cmd+o", "bqui.open", false},
	{"ctrl+cmd+o", "bqui.openFolder", false},
	{"cmd+s", "bqui.save", false},
	{"cmd+shift+s", "bqui.saveAs", false},
	// The sidebar, bottom pane and inspector tabs, numbered by position
	// as in Xcode; ⌘1 to ⌘9 stay with the query slots. ⌘Y comes before
	// History's ⌃⌘ digit, so its menu item shows ⌘Y. No default uses ⌥:
	// on layouts such as Dvorak, ⌥ with a character key types an accent
	// instead. ⌃⇧⌘3 and ⌃⇧⌘4 take screenshots, so the inspector takes
	// ⌃⇧ digits.
	{"cmd+shift+0", "bqui.showExplorer", false},
	{"cmd+shift+1", "bqui.showWorkbooks", false},
	{"cmd+t", "bqui.searchEverywhere", false},
	{"cmd+y", "bqui.showHistory", false},
	{"ctrl+shift+1", "bqui.inspectorSchema", false},
	{"ctrl+shift+2", "bqui.inspectorDetails", false},
	{"ctrl+shift+3", "bqui.inspectorPreview", false},
	{"ctrl+shift+4", "bqui.inspectorPartitions", false},
	// ⌘1 to ⌘9 open the first nine queries of the open query's workbook.
	{"cmd+1", "bqui.openQuery1", false},
	{"cmd+2", "bqui.openQuery2", false},
	{"cmd+3", "bqui.openQuery3", false},
	{"cmd+4", "bqui.openQuery4", false},
	{"cmd+5", "bqui.openQuery5", false},
	{"cmd+6", "bqui.openQuery6", false},
	{"cmd+7", "bqui.openQuery7", false},
	{"cmd+8", "bqui.openQuery8", false},
	{"cmd+9", "bqui.openQuery9", false},
	{"cmd+i", "bqui.insertReference", false},
	{"ctrl+cmd+e", "bqui.toggleContent", false},
	// ⌘+ is ⇧⌘= on most layouts and a key of its own on others; plain
	// ⌘= zooms in too, as in other Mac apps.
	{"cmd++", "bqui.zoomIn", false},
	{"cmd+=", "bqui.zoomIn", false},
	{"cmd+shift++", "bqui.zoomIn", false},
	{"cmd+-", "bqui.zoomOut", false},
	{"cmd+0", "bqui.actualSize", false},
	{"cmd+enter", "bqui.run", false},
	{"cmd+shift+enter", "bqui.runStatement", false},
	// In a text field ⌘. cancels editing (cancelOperation:), like Escape.
	{"cmd+.", "bqui.stop", true},
	{"cmd+shift+f", "bqui.format", false},
	// Monaco's own key for the same action, so the editor loses nothing.
	{"f12", "bqui.goToDefinition", false},
	// Opens or focuses Monaco's hover at the cursor (DataGrip's Quick
	// Documentation key), leaving ⌥F12 to Monaco's Peek Definition.
	{"ctrl+j", "bqui.showHover", false},
	// ⌘I is Insert Reference; ⌘K starts Monaco's chords (⌘K ⌘C); ⌘J is Join
	// Lines in many editors. Monaco binds ⇧⌘I only on Linux.
	{"cmd+shift+i", "bqui.compose", false},
	// VS Code's ⌥\ with ⌃, which types no accent on any layout.
	{"ctrl+\\", "bqui.askGhostText", false},
}

// commandAliases maps retired command IDs to the command that does their
// job now, so keybinding files that name them keep working.
var commandAliases = map[string]string{
	// Open Job's draft is saved with Save (M20); the read-only job
	// document and its Save Job SQL to Workbook are gone.
	"bqui.saveJobToWorkbook": "bqui.save",
}

// IsCommand reports whether id is a bqui command.
func IsCommand(id string) bool {
	return slices.ContainsFunc(Commands, func(c Command) bool { return c.ID == id })
}

// binding is one effective binding of a Keymap.
type binding struct {
	key    Shortcut
	cmd    string
	when   When
	cond   bool // has a "when" clause
	user   bool // from keybindings.json
	editor bool // a Monaco command, run by the editor itself
	// fields leaves the key to native text fields (not the editor).
	fields bool
}

// Keybinding is one valid keybindings.json entry.
type Keybinding struct {
	Key     Shortcut
	Command string // without the leading "-" of a removal
	Remove  bool
	When    string // the clause as written ("" for none)

	when  When
	entry int // 1-based position in the file
}

func (kb Keybinding) bqui() bool { return strings.HasPrefix(kb.Command, "bqui.") }

// EditorRule is a binding the SQL editor (Monaco) applies itself.
type EditorRule struct {
	Code    string   `json:"code"` // monaco.KeyCode name
	Mods    []string `json:"mods"` // cmd, ctrl, alt, shift
	Command string   `json:"command"`
	When    string   `json:"when,omitempty"`
}

// Keymap maps keys to commands. It is immutable; build it with
// DefaultKeymap, ResolveKeymap or LoadKeybindings.
type Keymap struct {
	bindings []binding
	editor   []EditorRule
}

// editorCommandName is what a Monaco command ID may contain.
var editorCommandName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func defaultBindings(t Tabs) []binding {
	keys := defaultsFor(t)
	out := make([]binding, 0, len(keys))

	for _, d := range keys {
		sc, err := ParseShortcut(d.key)
		if err != nil {
			panic("app: default shortcut " + d.key + ": " + err.Error())
		}

		out = append(out, binding{key: sc, cmd: d.cmd, fields: d.fields})
	}

	return out
}

// DefaultKeymap returns bqui's default shortcuts for the tabs t.
func DefaultKeymap(t Tabs) Keymap {
	return Keymap{bindings: defaultBindings(t)}
}

// ParseKeybindings parses keybindings.json: a JSON array (comments and
// trailing commas allowed) of {"key", "command", "when"} objects. Invalid
// entries are skipped, each with a warning naming it; past MaxKeybindings
// entries the rest are ignored with a warning. A file that is not an array
// fails.
func ParseKeybindings(data []byte) ([]Keybinding, []string, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(stripJSONC(data), &raw); err != nil {
		return nil, nil, fmt.Errorf("%s is not a JSON array of bindings: %w", KeybindingsFile, err)
	}

	var warnings []string

	if len(raw) > MaxKeybindings {
		warnings = append(warnings, fmt.Sprintf("%s: only the first %d of %d entries are used", KeybindingsFile, MaxKeybindings, len(raw)))
		raw = raw[:MaxKeybindings]
	}

	out := make([]Keybinding, 0, len(raw))

	for i, r := range raw {
		kb, err := parseEntry(r)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s entry %d%s: %v, skipped", KeybindingsFile, i+1, entryLabel(r), err))

			continue
		}

		kb.entry = i + 1
		out = append(out, kb)
	}

	return out, warnings, nil
}

// entryLabel names an entry by its key and command, as far as they read.
func entryLabel(r json.RawMessage) string {
	var e struct {
		Key     any `json:"key"`
		Command any `json:"command"`
	}

	if json.Unmarshal(r, &e) != nil {
		return ""
	}

	key, _ := e.Key.(string)
	cmd, _ := e.Command.(string)

	if key == "" && cmd == "" {
		return ""
	}

	return fmt.Sprintf(" (%q → %q)", clip(key, maxKeyBytes), clip(cmd, maxCommandBytes))
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[:n] + "…"
}

func parseEntry(r json.RawMessage) (Keybinding, error) {
	var e map[string]json.RawMessage
	if err := json.Unmarshal(r, &e); err != nil || e == nil {
		return Keybinding{}, errors.New("not an object")
	}

	if _, ok := e["args"]; ok {
		return Keybinding{}, errors.New(`"args" are not supported`)
	}

	key, err := stringField(e, "key", maxKeyBytes, true)
	if err != nil {
		return Keybinding{}, err
	}

	cmd, err := stringField(e, "command", maxCommandBytes, true)
	if err != nil {
		return Keybinding{}, err
	}

	when, err := stringField(e, "when", maxWhenBytes, false)
	if err != nil {
		return Keybinding{}, err
	}

	sc, err := ParseShortcut(key)
	if err != nil {
		return Keybinding{}, err
	}

	kb := Keybinding{Key: sc, When: strings.TrimSpace(when)}
	kb.Command, kb.Remove = strings.CutPrefix(cmd, "-")

	if kb.bqui() {
		return kb, checkBquiEntry(&kb)
	}

	if !editorCommandName.MatchString(kb.Command) {
		return Keybinding{}, fmt.Errorf("command %q is not a command name", kb.Command)
	}

	if _, ok := sc.MonacoKey(); !ok {
		return Keybinding{}, fmt.Errorf("the editor has no key code for %q", sc.Key)
	}

	return kb, nil
}

func checkBquiEntry(kb *Keybinding) error {
	if to, ok := commandAliases[kb.Command]; ok {
		kb.Command = to
	}

	if !IsCommand(kb.Command) {
		return fmt.Errorf("unknown command %q", kb.Command)
	}

	if !kb.Key.Dispatchable() {
		return fmt.Errorf("%q needs cmd or ctrl, or must be a function key", kb.Key)
	}

	if kb.When != "" {
		w, err := ParseWhen(kb.When)
		if err != nil {
			return err
		}

		kb.when = w
	}

	return nil
}

func stringField(e map[string]json.RawMessage, name string, limit int, required bool) (string, error) {
	r, ok := e[name]
	if !ok {
		if required {
			return "", fmt.Errorf("missing %q", name)
		}

		return "", nil
	}

	var s string
	if json.Unmarshal(r, &s) != nil {
		return "", fmt.Errorf("%q is not a string", name)
	}

	if len(s) > limit {
		return "", fmt.Errorf("%q is longer than %d bytes", name, limit)
	}

	if required && strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("empty %q", name)
	}

	return s, nil
}

// ResolveKeymap applies user entries over the defaults:
//
//  1. "-bqui.x" with a key removes the default binding of bqui.x on that
//     key (a warning when there is none); "-editor.x" goes to the editor.
//  2. A user binding for a key replaces every default binding on that key.
//  3. Of the bindings that match a key in the current focus, the last one
//     in the file wins. An editor command matches only in the editor.
func ResolveKeymap(entries []Keybinding, t Tabs) (Keymap, []string) {
	var warnings []string

	defaults := defaultBindings(t)
	removed := make([]bool, len(defaults))

	var km Keymap

	for _, kb := range entries {
		if !kb.bqui() {
			km.editor = append(km.editor, editorRule(kb))
		}

		if kb.Remove {
			if kb.bqui() && !removeDefault(defaults, removed, kb) {
				warnings = append(warnings, fmt.Sprintf("%s entry %d: %q has no default binding on %q to remove",
					KeybindingsFile, kb.entry, kb.Command, kb.Key))
			}

			continue
		}

		for i, d := range defaults {
			if d.key == kb.Key {
				removed[i] = true
			}
		}
	}

	for i, d := range defaults {
		if !removed[i] {
			km.bindings = append(km.bindings, d)
		}
	}

	for _, kb := range entries {
		if !kb.Remove {
			km.bindings = append(km.bindings, binding{
				key: kb.Key, cmd: kb.Command, when: kb.when, cond: kb.When != "", user: true, editor: !kb.bqui(),
			})
		}
	}

	return km, warnings
}

func removeDefault(defaults []binding, removed []bool, kb Keybinding) bool {
	found := false

	for i, d := range defaults {
		if d.key == kb.Key && d.cmd == kb.Command {
			removed[i], found = true, true
		}
	}

	return found
}

func editorRule(kb Keybinding) EditorRule {
	code, _ := kb.Key.MonacoKey()
	r := EditorRule{Code: code, Mods: []string{}, Command: kb.Command, When: kb.When}

	if kb.Remove {
		r.Command = "-" + kb.Command
	}

	for _, p := range []struct {
		mod  Mod
		name string
	}{{ModCmd, "cmd"}, {ModCtrl, "ctrl"}, {ModAlt, "alt"}, {ModShift, "shift"}} {
		if kb.Key.Mods&p.mod != 0 {
			r.Mods = append(r.Mods, p.name)
		}
	}

	return r
}

// Lookup returns the command bound to a key event (its KeyCandidates) in
// focus context ctx. editor is true when the winner is an editor command,
// which the editor runs itself: the caller passes the key on. The ⌘.
// default does not match in a native text field, where the key cancels
// editing.
func (km Keymap) Lookup(cands []Shortcut, ctx Context) (cmd string, editor, ok bool) {
	for _, b := range slices.Backward(km.bindings) {
		if !slices.Contains(cands, b.key) {
			continue
		}

		if b.editor {
			if ctx&CtxEditor == 0 || b.cond {
				continue
			}

			return b.cmd, true, true
		}

		if b.fields && ctx&CtxTextInput != 0 && ctx&CtxEditor == 0 {
			continue
		}

		if b.cond && !b.when.Eval(ctx) {
			continue
		}

		return b.cmd, false, true
	}

	return "", false, false
}

// MenuShortcut returns the shortcut a command's menu item shows: its first
// user binding without "when" that is still effective (no later such
// binding takes the key), otherwise its first default.
func (km Keymap) MenuShortcut(cmd string) (Shortcut, bool) {
	for i, b := range km.bindings {
		if b.user && !b.editor && !b.cond && b.cmd == cmd && km.lastUnconditional(b.key) == i {
			return b.key, true
		}
	}

	for _, b := range km.bindings {
		if !b.user && b.cmd == cmd {
			return b.key, true
		}
	}

	return Shortcut{}, false
}

// lastUnconditional returns the index of the last user binding of a bqui
// command without "when" on key, or -1.
func (km Keymap) lastUnconditional(key Shortcut) int {
	for i, b := range slices.Backward(km.bindings) {
		if b.user && !b.editor && !b.cond && b.key == key {
			return i
		}
	}

	return -1
}

// TakesKey reports whether a user binding of a bqui command without "when"
// takes key everywhere, so a built-in menu item (Copy, Find…) gives up its
// key equivalent. With "when", the item keeps the key and gets it whenever
// the condition is false.
func (km Keymap) TakesKey(key Shortcut) bool {
	return km.lastUnconditional(key) >= 0
}

// EditorRules returns the bindings the editor applies itself, in file
// order.
func (km Keymap) EditorRules() []EditorRule {
	return slices.Clone(km.editor)
}

// Equal reports whether two keymaps bind the same keys the same way.
func (km Keymap) Equal(o Keymap) bool {
	return slices.Equal(km.bindings, o.bindings) &&
		slices.EqualFunc(km.editor, o.editor, func(a, b EditorRule) bool {
			return a.Code == b.Code && a.Command == b.Command && a.When == b.When && slices.Equal(a.Mods, b.Mods)
		})
}

// KeybindingsPath returns keybindings.json next to the user's bqlang
// config file; "" (defaults only) when there is no user config.
func KeybindingsPath(userConfig string) string {
	if userConfig == "" {
		return ""
	}

	return filepath.Join(filepath.Dir(userConfig), KeybindingsFile)
}

// LoadKeybindings reads keybindings.json at path and resolves it over the
// defaults. A missing file (or path "") gives the defaults without a
// warning; a file over MaxKeybindingsFileBytes or one that is not a JSON
// array gives the defaults and a warning saying why. At most
// MaxKeybindingWarnings warnings are returned, then one counting the rest.
func LoadKeybindings(path string, t Tabs) (Keymap, []string) {
	if path == "" {
		return DefaultKeymap(t), nil
	}

	data, err := fsbound.ReadFile(path, MaxKeybindingsFileBytes)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return DefaultKeymap(t), nil
	case errors.Is(err, fsbound.ErrTooLarge):
		return DefaultKeymap(t), []string{fmt.Sprintf("%s is larger than the %d MiB limit; using the default shortcuts", path, MaxKeybindingsFileBytes>>20)}
	case err != nil:
		return DefaultKeymap(t), []string{fmt.Sprintf("%s: %v; using the default shortcuts", KeybindingsFile, err)}
	}

	entries, warnings, err := ParseKeybindings(data)
	if err != nil {
		return DefaultKeymap(t), []string{err.Error() + "; using the default shortcuts"}
	}

	km, more := ResolveKeymap(entries, t)

	return km, capWarnings(append(warnings, more...))
}

func capWarnings(w []string) []string {
	if len(w) <= MaxKeybindingWarnings {
		return w
	}

	return append(w[:MaxKeybindingWarnings:MaxKeybindingWarnings],
		fmt.Sprintf("%s: and %d more warnings", KeybindingsFile, len(w)-MaxKeybindingWarnings))
}

// KeybindingsTemplate is the content of a new keybindings.json: an empty
// array under comments listing the commands, their defaults and the rules.
func KeybindingsTemplate() string {
	var b strings.Builder

	b.WriteString(`// bqui keyboard shortcuts (Help > Keyboard Shortcuts has the details).
//
// Add entries to the array at the end, in VS Code's format:
//   {"key": "cmd+r", "command": "bqui.run"}
//   {"key": "cmd+.", "command": "-bqui.stop"}  (removes a default)
//   {"key": "cmd+n", "command": "bqui.newQuery", "when": "!textInputFocus"}
//   {"key": "cmd+u", "command": "editor.action.transformToUppercase"}
//
// Rules:
//   - A binding replaces every default binding on its key.
//   - "-command" with a key removes that command's default on the key.
//   - When several bindings match, the last one in this file wins.
//   - "when" joins editorFocus, textInputFocus, listFocus, explorerFocus,
//     workbooksFocus and resultsFocus with && and negates them with !.
//   - Other commands (editor.action.*) run in the SQL editor only.
//
// Commands and their default keys, with [ui.lineage] on. With it off,
// Lineage has no ⌃⌘ digit and the bottom tabs after it move down one.
// bqui.vimHints takes ctrl+; only when [ui.vim] navigation is true.
`)

	for _, c := range Commands {
		var keys []string

		for _, d := range defaultsFor(Tabs{Lineage: true}) {
			if d.cmd == c.ID {
				keys = append(keys, d.key)
			}
		}

		line := fmt.Sprintf("//   %-28s %s", c.ID, strings.Join(keys, ", "))
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}

	b.WriteString("[\n]\n")

	return b.String()
}

// EnsureKeybindings creates keybindings.json at path from the template when
// it does not exist; it never overwrites a file.
func EnsureKeybindings(path string) error {
	if path == "" {
		return errors.New("no user config folder for " + KeybindingsFile)
	}

	if _, err := os.Stat(path); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("%s: %w", KeybindingsFile, err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("%s: %w", KeybindingsFile, err)
	}

	if _, err := f.WriteString(KeybindingsTemplate()); err != nil {
		_ = f.Close()

		return fmt.Errorf("%s: %w", KeybindingsFile, err)
	}

	return f.Close()
}
