package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqui"
)

func mustShortcut(t *testing.T, s string) Shortcut {
	t.Helper()

	sc, err := ParseShortcut(s)
	if err != nil {
		t.Fatal(err)
	}

	return sc
}

// lookup resolves key s (canonical keybindings.json form) in ctx.
func lookup(t *testing.T, km Keymap, s string, ctx Context) (string, bool, bool) {
	t.Helper()

	return km.Lookup([]Shortcut{mustShortcut(t, s)}, ctx)
}

func resolve(t *testing.T, src string) (Keymap, []string) {
	t.Helper()

	entries, warnings, err := ParseKeybindings([]byte(src))
	if err != nil {
		t.Fatal(err)
	}

	km, more := ResolveKeymap(entries, Tabs{Lineage: true})

	return km, append(warnings, more...)
}

// TestZoomKeys checks the zoom shortcuts as the keyboard sends them: ⌘+
// is ⇧⌘= on US and Dvorak layouts (the unshifted character depends on the
// layout) and its own key on others, and ⌘= zooms in too.
func TestZoomKeys(t *testing.T) {
	km := DefaultKeymap(Tabs{Lineage: true})

	for _, k := range []struct {
		chars, unshifted string
		mods             Mod
		want             string
	}{
		{"+", "=", ModCmd | ModShift, "bqui.zoomIn"}, // US ⇧⌘=
		{"+", "]", ModCmd | ModShift, "bqui.zoomIn"}, // Dvorak's key code read as US
		{"=", "", ModCmd, "bqui.zoomIn"},
		{"+", "", ModCmd, "bqui.zoomIn"}, // a layout with a + key
		{"-", "", ModCmd, "bqui.zoomOut"},
		{"0", "", ModCmd, "bqui.actualSize"},
		{")", "0", ModCmd | ModShift, "bqui.showExplorer"}, // US ⇧⌘0
		{"0", "", ModCmd | ModAlt, ""},                     // control: another chord stays unbound
	} {
		cmd, _, _ := km.Lookup(KeyCandidates(k.chars, k.unshifted, k.mods), 0)
		if cmd != k.want {
			t.Errorf("%q/%q %v → %q, want %q", k.chars, k.unshifted, k.mods, cmd, k.want)
		}
	}

	if sc, _ := km.MenuShortcut("bqui.zoomIn"); sc.Symbols() != "⌘+" {
		t.Errorf("Zoom In shows %s, want ⌘+", sc.Symbols())
	}
}

func TestDefaultKeymap(t *testing.T) {
	km := DefaultKeymap(Tabs{Lineage: true})
	seen := map[Shortcut]string{}

	for _, d := range defaultsFor(Tabs{Lineage: true}) {
		sc := mustShortcut(t, d.key)
		if !IsCommand(d.cmd) || !sc.Dispatchable() {
			t.Errorf("default %s → %s: command known %v, dispatchable %v", d.key, d.cmd, IsCommand(d.cmd), sc.Dispatchable())
		}

		if prev, dup := seen[sc]; dup {
			t.Errorf("%s is bound to both %s and %s", d.key, prev, d.cmd)
		}

		seen[sc] = d.cmd
	}

	if sc, ok := km.MenuShortcut("bqui.newQuery"); !ok || sc.String() != "cmd+n" {
		t.Errorf("New Query shows %v, %v; want cmd+n", sc, ok)
	}

	for key, want := range map[string]string{
		"cmd+n": "bqui.newQuery", "cmd+shift+n": "bqui.newWindow", "cmd+i": "bqui.insertReference",
		"cmd+.": "bqui.stop", "cmd+s": "bqui.save", "cmd+enter": "bqui.run",
		"f12": "bqui.goToDefinition", "ctrl+j": "bqui.showHover", "ctrl+\\": "bqui.askGhostText",
		"ctrl+cmd+o": "bqui.openFolder", "cmd+shift+0": "bqui.showExplorer", "cmd+shift+1": "bqui.showWorkbooks",
		"ctrl+shift+1": "bqui.inspectorSchema", "ctrl+shift+4": "bqui.inspectorPartitions",
	} {
		for _, ctx := range []Context{0, CtxEditor | CtxTextInput, CtxList | CtxExplorer} {
			if cmd, editor, ok := lookup(t, km, key, ctx); !ok || editor || cmd != want {
				t.Errorf("%s in %b = %q, %v, %v; want %s", key, ctx, cmd, editor, ok, want)
			}
		}
	}

	// ⌘. stays cancelOperation: in a native text field; the editor and
	// other views stop the run.
	if cmd, _, ok := lookup(t, km, "cmd+.", CtxTextInput); ok {
		t.Errorf("cmd+. in a text field = %q, want it left to the field", cmd)
	}

	if cmd, _, _ := lookup(t, km, "cmd+n", CtxTextInput); cmd != "bqui.newQuery" {
		t.Errorf("cmd+n in a text field = %q", cmd)
	}

	for _, key := range []string{"cmd+z", "cmd+c", "cmd+v", "cmd+f"} {
		if cmd, _, ok := lookup(t, km, key, CtxEditor); ok {
			t.Errorf("%s is bound to %s; it must stay native", key, cmd)
		}
	}

	if _, ok := km.MenuShortcut("bqui.fixAll"); ok {
		t.Error("Fix All has a default shortcut")
	}

	if len(km.EditorRules()) != 0 || km.TakesKey(mustShortcut(t, "cmd+n")) {
		t.Error("defaults have editor rules or take built-in keys")
	}
}

func TestResolveKeymapRules(t *testing.T) {
	t.Run("1 removal", func(t *testing.T) {
		km, w := resolve(t, `[
			{"key": "cmd+.", "command": "-bqui.stop"},
			{"key": "cmd+shift+n", "command": "-bqui.newWindow"},
			{"key": "cmd+j", "command": "-bqui.stop"},
			{"key": "cmd+k", "command": "-editor.action.deleteLines"}
		]`)
		if _, _, ok := lookup(t, km, "cmd+.", CtxEditor); ok {
			t.Error("cmd+. still bound")
		}

		if _, _, ok := lookup(t, km, "cmd+shift+n", 0); ok {
			t.Error("cmd+shift+n still opens a window")
		}

		if cmd, _, _ := lookup(t, km, "cmd+n", 0); cmd != "bqui.newQuery" {
			t.Error("removing New Window's cmd+shift+n also removed New Query's cmd+n")
		}

		if _, ok := km.MenuShortcut("bqui.stop"); ok {
			t.Error("Stop still shows a shortcut")
		}

		if len(w) != 1 || !strings.Contains(w[0], "entry 3") || !strings.Contains(w[0], "cmd+j") {
			t.Errorf("warnings %q, want one for entry 3", w)
		}

		if r := km.EditorRules(); len(r) != 1 || r[0].Command != "-editor.action.deleteLines" || r[0].Code != "KeyK" {
			t.Errorf("editor rules %+v", r)
		}
	})

	t.Run("2 replaces defaults on the key", func(t *testing.T) {
		km, w := resolve(t, `[{"key": "cmd+n", "command": "bqui.run"}]`)
		if len(w) != 0 {
			t.Fatal(w)
		}

		if cmd, _, _ := lookup(t, km, "cmd+n", 0); cmd != "bqui.run" {
			t.Errorf("cmd+n = %q", cmd)
		}

		if sc, ok := km.MenuShortcut("bqui.newQuery"); ok {
			t.Errorf("New Query shows %v, want none: the user took its only key", sc)
		}

		if sc, _ := km.MenuShortcut("bqui.run"); sc.String() != "cmd+n" {
			t.Errorf("Run shows %v, want the user's cmd+n", sc)
		}
	})

	t.Run("3 last wins in context", func(t *testing.T) {
		km, _ := resolve(t, `[
			{"key": "cmd+r", "command": "bqui.run"},
			{"key": "cmd+r", "command": "bqui.format", "when": "editorFocus"},
			{"key": "cmd+u", "command": "editor.action.transformToUppercase"}
		]`)
		if cmd, _, _ := lookup(t, km, "cmd+r", CtxEditor|CtxTextInput); cmd != "bqui.format" {
			t.Errorf("editor cmd+r = %q", cmd)
		}

		if cmd, _, _ := lookup(t, km, "cmd+r", CtxList); cmd != "bqui.run" {
			t.Errorf("list cmd+r = %q", cmd)
		}

		if cmd, editor, ok := lookup(t, km, "cmd+u", CtxEditor); !ok || !editor || cmd != "editor.action.transformToUppercase" {
			t.Errorf("editor cmd+u = %q, %v, %v", cmd, editor, ok)
		}

		if _, _, ok := lookup(t, km, "cmd+u", CtxList); ok {
			t.Error("an editor command matched outside the editor")
		}
	})

	t.Run("4 built-in keys", func(t *testing.T) {
		km, _ := resolve(t, `[
			{"key": "cmd+f", "command": "bqui.format"},
			{"key": "cmd+c", "command": "bqui.copyReference", "when": "listFocus"},
			{"key": "cmd+g", "command": "editor.action.selectAll"}
		]`)
		if !km.TakesKey(mustShortcut(t, "cmd+f")) {
			t.Error("an unconditional binding does not take cmd+f")
		}

		if km.TakesKey(mustShortcut(t, "cmd+c")) || km.TakesKey(mustShortcut(t, "cmd+g")) {
			t.Error("a when binding or an editor command took a built-in key")
		}

		if cmd, _, ok := lookup(t, km, "cmd+c", CtxTextInput); ok {
			t.Errorf("cmd+c in a text field = %q", cmd)
		}

		if cmd, _, _ := lookup(t, km, "cmd+c", CtxList|CtxExplorer); cmd != "bqui.copyReference" {
			t.Errorf("cmd+c in a list = %q", cmd)
		}
	})

	t.Run("5 menus", func(t *testing.T) {
		km, _ := resolve(t, `[
			{"key": "cmd+e", "command": "bqui.fixAll", "when": "editorFocus"},
			{"key": "cmd+r", "command": "bqui.format"},
			{"key": "cmd+j", "command": "bqui.format"},
			{"key": "cmd+r", "command": "bqui.run"}
		]`)
		if _, ok := km.MenuShortcut("bqui.fixAll"); ok {
			t.Error("a when binding shows in the menu")
		}

		if sc, _ := km.MenuShortcut("bqui.format"); sc.String() != "cmd+j" {
			t.Errorf("Format shows %v; cmd+r went to Run, so want cmd+j", sc)
		}

		if sc, _ := km.MenuShortcut("bqui.run"); sc.String() != "cmd+r" {
			t.Errorf("Run shows %v", sc)
		}
	})

	t.Run("equal", func(t *testing.T) {
		a, _ := resolve(t, `[{"key": "cmd+u", "command": "editor.action.transformToUppercase"}]`)
		b, _ := resolve(t, `[{"key": "cmd+u", "command": "editor.action.transformToUppercase"}]`)
		c, _ := resolve(t, `[{"key": "cmd+u", "command": "editor.action.transformToLowercase"}]`)

		if !a.Equal(b) || a.Equal(c) || a.Equal(DefaultKeymap(Tabs{Lineage: true})) || !DefaultKeymap(Tabs{Lineage: true}).Equal(DefaultKeymap(Tabs{Lineage: true})) {
			t.Error("Equal is wrong")
		}
	})
}

func TestParseKeybindingsSkipsInvalid(t *testing.T) {
	long := strings.Repeat("x", maxWhenBytes+1)
	src := `// comment
	[
		{"key": "cmd+r", "command": "bqui.run"}, // valid
		42,
		{"command": "bqui.run"},
		{"key": "cmd+k cmd+c", "command": "bqui.run"},
		{"key": "cmd+nope", "command": "bqui.run"},
		{"key": "cmd+e", "command": "bqui.noSuchCommand"},
		{"key": "shift+j", "command": "bqui.run"},
		{"key": "cmd+j", "command": "bqui.run", "when": "a || b"},
		{"key": "cmd+j", "command": "bqui.run", "args": {"x": 1}},
		{"key": "cmd+j", "command": "bqui.run", "when": "` + long + `"},
		{"key": "cmd+>", "command": "editor.action.selectAll"},
		{"key": "cmd+j", "command": "editor action"},
		/* valid */ {"key": "cmd+u", "command": "editor.action.transformToUppercase"},
	]`

	entries, warnings, err := ParseKeybindings([]byte(src))
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 2 || entries[0].Command != "bqui.run" || entries[1].Command != "editor.action.transformToUppercase" {
		t.Errorf("entries %+v", entries)
	}

	want := []string{
		"entry 2:", "entry 3 (", "entry 4 (\"cmd+k cmd+c\"", "entry 5 (\"cmd+nope\"",
		"entry 6 (\"cmd+e\" → \"bqui.noSuchCommand\")", "entry 7 (", "entry 8 (", "entry 9 (",
		"entry 10 (", "entry 11 (\"cmd+>\"", "entry 12 (",
	}
	if len(warnings) != len(want) {
		t.Fatalf("%d warnings, want %d: %q", len(warnings), len(want), warnings)
	}

	for i, w := range want {
		if !strings.Contains(warnings[i], w) {
			t.Errorf("warning %d = %q, want it to contain %q", i, warnings[i], w)
		}
	}

	if !strings.Contains(warnings[2], "chords") || !strings.Contains(warnings[7], "args") || !strings.Contains(warnings[5], "cmd or ctrl") {
		t.Errorf("warnings do not say why: %q", warnings)
	}

	if _, _, err := ParseKeybindings([]byte(`{"key": "cmd+r"}`)); err == nil {
		t.Error("an object instead of an array parsed")
	}
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadKeybindingsBounds(t *testing.T) {
	t.Run("size", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), KeybindingsFile)
		writeFile(t, path, "[")

		if err := os.Truncate(path, MaxKeybindingsFileBytes+1); err != nil {
			t.Fatal(err)
		}

		km, w := LoadKeybindings(path, Tabs{Lineage: true})
		if len(w) != 1 || !strings.Contains(w[0], "1 MiB limit") || !km.Equal(DefaultKeymap(Tabs{Lineage: true})) {
			t.Errorf("over the bound: warnings %q", w)
		}

		// Control: exactly the limit reads ("[", spaces, "]").
		writeFile(t, path, "["+strings.Repeat(" ", MaxKeybindingsFileBytes-2)+"]")

		if _, w := LoadKeybindings(path, Tabs{Lineage: true}); len(w) != 0 {
			t.Errorf("at the bound: warnings %q", w)
		}
	})

	t.Run("count", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), KeybindingsFile)
		entries := func(n int) string {
			var b strings.Builder

			b.WriteString("[")

			for range n - 1 {
				b.WriteString(`{"key": "cmd+j", "command": "bqui.run"},`)
			}

			b.WriteString(`{"key": "cmd+j", "command": "bqui.format"}]`)

			return b.String()
		}

		// MaxKeybindings+1 entries: the last (Format) is past the bound.
		writeFile(t, path, strings.TrimSuffix(entries(MaxKeybindings), "]")+`,{"key": "cmd+j", "command": "bqui.stop"}]`)

		km, w := LoadKeybindings(path, Tabs{Lineage: true})
		if len(w) != 1 || !strings.Contains(w[0], fmt.Sprintf("only the first %d", MaxKeybindings)) {
			t.Errorf("over the bound: warnings %q", w)
		}

		if cmd, _, _ := lookup(t, km, "cmd+j", 0); cmd != "bqui.format" {
			t.Errorf("cmd+j = %q, want entry %d (bqui.format), not the ignored one", cmd, MaxKeybindings)
		}

		// Control: exactly MaxKeybindings entries.
		writeFile(t, path, entries(MaxKeybindings))

		if _, w := LoadKeybindings(path, Tabs{Lineage: true}); len(w) != 0 {
			t.Errorf("at the bound: warnings %q", w)
		}
	})

	t.Run("missing and empty", func(t *testing.T) {
		if km, w := LoadKeybindings(filepath.Join(t.TempDir(), "none.json"), Tabs{Lineage: true}); len(w) != 0 || !km.Equal(DefaultKeymap(Tabs{Lineage: true})) {
			t.Errorf("missing: %q", w)
		}

		if km, w := LoadKeybindings("", Tabs{Lineage: true}); len(w) != 0 || !km.Equal(DefaultKeymap(Tabs{Lineage: true})) {
			t.Errorf("no path: %q", w)
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), KeybindingsFile)
		writeFile(t, path, `[{"key": "cmd+r", "command": "bqui.run"`)

		if km, w := LoadKeybindings(path, Tabs{Lineage: true}); len(w) != 1 || !strings.Contains(w[0], "default shortcuts") || !km.Equal(DefaultKeymap(Tabs{Lineage: true})) {
			t.Errorf("invalid: %q", w)
		}
	})

	t.Run("warnings", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), KeybindingsFile)
		writeFile(t, path, "["+strings.Repeat(`{"key": "cmd+j", "command": "bqui.nope"},`, MaxKeybindingWarnings+5)+"]")

		_, w := LoadKeybindings(path, Tabs{Lineage: true})
		if len(w) != MaxKeybindingWarnings+1 || !strings.Contains(w[MaxKeybindingWarnings], "and 5 more") {
			t.Errorf("%d warnings, last %q", len(w), w[len(w)-1])
		}

		// Control: exactly the cap, no summary line.
		writeFile(t, path, "["+strings.Repeat(`{"key": "cmd+j", "command": "bqui.nope"},`, MaxKeybindingWarnings)+"]")

		if _, w := LoadKeybindings(path, Tabs{Lineage: true}); len(w) != MaxKeybindingWarnings || strings.Contains(w[len(w)-1], "more") {
			t.Errorf("at the cap: %d warnings", len(w))
		}
	})
}

func TestKeybindingsTemplate(t *testing.T) {
	tpl := KeybindingsTemplate()

	entries, warnings, err := ParseKeybindings([]byte(tpl))
	if err != nil || len(entries) != 0 || len(warnings) != 0 {
		t.Fatalf("template parses to %d entries, %q, %v", len(entries), warnings, err)
	}

	for _, c := range Commands {
		if !strings.Contains(tpl, c.ID) {
			t.Errorf("template does not list %s", c.ID)
		}
	}

	path := filepath.Join(t.TempDir(), "sub", KeybindingsFile)
	if err := EnsureKeybindings(path); err != nil {
		t.Fatal(err)
	}

	writeFile(t, path, "[]")

	if err := EnsureKeybindings(path); err != nil {
		t.Fatal(err)
	}

	if b, _ := os.ReadFile(path); string(b) != "[]" {
		t.Error("EnsureKeybindings overwrote the file")
	}

	if KeybindingsPath("") != "" || KeybindingsPath(filepath.Join("a", "config.toml")) != filepath.Join("a", KeybindingsFile) {
		t.Error("KeybindingsPath")
	}
}

// TestKeybindingsDoc keeps docs/keybindings.md in step with the command
// table: every command and every default shortcut must appear there.
func TestKeybindingsDoc(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "keybindings.md"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("docs/keybindings.md not found: the host run checks it") // a test binary copied to the VM
	}

	if err != nil {
		t.Fatal(err)
	}

	text := string(doc)

	for _, c := range Commands {
		if !strings.Contains(text, "`"+c.ID+"`") {
			t.Errorf("docs/keybindings.md does not list %s", c.ID)
		}
	}

	allDefaults := append(defaultsFor(Tabs{Lineage: true, VimNav: true}), defaultsFor(Tabs{})...)
	for _, d := range allDefaults {
		sym := mustShortcut(t, d.key).Symbols()

		row := ""

		for line := range strings.Lines(text) {
			if strings.HasPrefix(line, "| `"+d.cmd+"`") {
				row = line
			}
		}

		if !strings.Contains(row, sym) {
			t.Errorf("docs/keybindings.md: the %s row %q does not show %s", d.cmd, strings.TrimSpace(row), sym)
		}
	}

	for _, want := range []string{"1 MiB", "1,000 entries", "20 warnings"} {
		if !strings.Contains(text, want) {
			t.Errorf("docs/keybindings.md does not state the bound %q", want)
		}
	}
}

// The ⌃⌘ digits number the bottom tabs by position: with Lineage on it
// takes ⌃⌘4 and the tabs after it move up one; with it off the keys are
// those from before the Lineage tab.
func TestBottomTabKeysFollowPositions(t *testing.T) {
	for _, c := range []struct {
		tabs Tabs
		want map[string]string // key → command
	}{
		{Tabs{Lineage: true}, map[string]string{
			"ctrl+cmd+3": "bqui.showChart", "ctrl+cmd+4": "bqui.showLineage", "ctrl+cmd+5": "bqui.showDiagnostics",
			"ctrl+cmd+6": "bqui.showExecutionDetails", "ctrl+cmd+7": "bqui.showExecutionGraph",
			"ctrl+cmd+8": "bqui.showJobInfo", "ctrl+cmd+9": "bqui.showHistory",
		}},
		{Tabs{}, map[string]string{
			"ctrl+cmd+3": "bqui.showChart", "ctrl+cmd+4": "bqui.showDiagnostics",
			"ctrl+cmd+5": "bqui.showExecutionDetails", "ctrl+cmd+6": "bqui.showExecutionGraph",
			"ctrl+cmd+7": "bqui.showJobInfo", "ctrl+cmd+8": "bqui.showHistory",
		}},
	} {
		km := DefaultKeymap(c.tabs)

		for key, cmd := range c.want {
			got, _, ok := km.Lookup([]Shortcut{mustShortcut(t, key)}, Context(0))
			if !ok || got != cmd {
				t.Errorf("lineage %v: %s runs %q, want %q", c.tabs.Lineage, key, got, cmd)
			}
		}

		if _, _, ok := km.Lookup([]Shortcut{mustShortcut(t, "ctrl+cmd+9")}, Context(0)); ok != c.tabs.Lineage {
			t.Errorf("lineage %v: ctrl+cmd+9 bound %v", c.tabs.Lineage, ok)
		}

		if sc, ok := km.MenuShortcut("bqui.showHistory"); !ok || sc != mustShortcut(t, "cmd+y") {
			t.Errorf("lineage %v: History's menu key %v", c.tabs.Lineage, sc)
		}

		if _, ok := km.MenuShortcut("bqui.showLineage"); ok != c.tabs.Lineage {
			t.Errorf("lineage %v: Lineage has a menu key %v", c.tabs.Lineage, ok)
		}
	}
}

// A retired command ID still binds its key, to the command that took over
// its job: bqui.saveJobToWorkbook is Save since Open Job (M20). Control:
// an ID that never existed is still rejected.
func TestRetiredCommandAlias(t *testing.T) {
	km, warnings := resolve(t, `[{"key": "cmd+alt+s", "command": "bqui.saveJobToWorkbook"}, {"key": "cmd+alt+x", "command": "bqui.noSuchCommand"}]`)

	if cmd, _, ok := lookup(t, km, "cmd+alt+s", 0); !ok || cmd != "bqui.save" {
		t.Fatalf("cmd+alt+s = %q %v, want bqui.save", cmd, ok)
	}

	if _, _, ok := lookup(t, km, "cmd+alt+x", 0); ok {
		t.Fatal("an unknown command bound a key")
	}

	if len(warnings) != 1 || !strings.Contains(warnings[0], "bqui.noSuchCommand") {
		t.Fatalf("warnings = %q, want one for the unknown command", warnings)
	}
}

func TestBundledDocsAndCommandsParity(t *testing.T) {
	settingsDoc, err := bqui.Docs.ReadFile("docs/settings.md")
	if err != nil {
		t.Fatal(err)
	}

	kbDoc, err := bqui.Docs.ReadFile("docs/keybindings.md")
	if err != nil {
		t.Fatal(err)
	}

	kmOn := DefaultKeymap(Tabs{Lineage: true})
	for key, wantCmd := range map[string]string{
		"ctrl+cmd+4": "bqui.showLineage",
		"ctrl+cmd+5": "bqui.showDiagnostics",
		"ctrl+cmd+6": "bqui.showExecutionDetails",
	} {
		cmd, _, ok := lookup(t, kmOn, key, 0)
		if !ok || cmd != wantCmd {
			t.Fatalf("DefaultKeymap(Lineage: true) %s = (%q, %v), want %q", key, cmd, ok, wantCmd)
		}
	}

	sText := string(settingsDoc)
	if !strings.Contains(sText, "⌃⌘4 shows Lineage") ||
		!strings.Contains(sText, "Diagnostics moves to ⌃⌘5") ||
		!strings.Contains(sText, "Execution Details moves to ⌃⌘6") {
		t.Errorf("bundled docs/settings.md bottom-tab shortcut prose out of sync with DefaultKeymap")
	}

	var showWorkbooksTitle string
	for _, c := range Commands {
		if c.ID == "bqui.showWorkbooks" {
			showWorkbooksTitle = c.Title
		}
	}

	if showWorkbooksTitle != "Folders" {
		t.Errorf("Commands[bqui.showWorkbooks].Title = %q, want \"Folders\"", showWorkbooksTitle)
	}

	if !strings.Contains(string(kbDoc), "| `bqui.showWorkbooks` | View > Sidebar > Folders") {
		t.Errorf("bundled docs/keybindings.md missing View > Sidebar > Folders for bqui.showWorkbooks")
	}
}

// TestDocsAgreeWithCommands: the bundled docs and the command table
// name and bind commands the same way.
func TestDocsAgreeWithCommands(t *testing.T) {
	kmOn := DefaultKeymap(Tabs{Lineage: true})
	cmd5, _, ok5 := lookup(t, kmOn, "ctrl+cmd+5", 0)
	cmd6, _, ok6 := lookup(t, kmOn, "ctrl+cmd+6", 0)
	if !ok5 || !ok6 {
		t.Fatalf("missing ctrl+cmd+5/6 bindings: ok5=%v ok6=%v", ok5, ok6)
	}

	settingsDoc, err := bqui.Docs.ReadFile("docs/settings.md")
	if err != nil {
		t.Fatal(err)
	}
	kbDoc, err := bqui.Docs.ReadFile("docs/keybindings.md")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(settingsDoc), "Execution Details moves to ⌃⌘5") && cmd5 != "bqui.showExecutionDetails" {
		t.Errorf("bundled docs/settings.md claims \"Execution Details moves to ⌃⌘5\" with Lineage on, but DefaultKeymap binds ⌃⌘5=%q and ⌃⌘6=%q",
			cmd5, cmd6)
	}

	var cmdWorkbooksTitle string
	for _, c := range Commands {
		if c.ID == "bqui.showWorkbooks" {
			cmdWorkbooksTitle = c.Title
		}
	}
	if cmdWorkbooksTitle != "Folders" && strings.Contains(string(kbDoc), "| `bqui.showWorkbooks` | View > Sidebar > Folders") {
		t.Errorf("app.Commands titles bqui.showWorkbooks %q (emitted in KeybindingsTemplate), whereas menus and docs/keybindings.md title it \"Folders\"",
			cmdWorkbooksTitle)
	}
}

// TestKeymapConditionalEditorRuleKeepsBquiCommand: a Monaco rule with a
// "when" condition does not shadow a bqui command on the same key in the
// editor.
func TestKeymapConditionalEditorRuleKeepsBquiCommand(t *testing.T) {
	km, warnings := resolve(t, `[
		{"key": "cmd+r", "command": "bqui.run"},
		{"key": "cmd+r", "command": "acceptSelectedSuggestion", "when": "suggestWidgetVisible"}
	]`)
	if len(warnings) > 0 {
		t.Fatalf("unexpected keybinding warnings: %v", warnings)
	}

	cmd, editor, ok := lookup(t, km, "cmd+r", CtxEditor|CtxTextInput)
	if ok && editor {
		t.Errorf("Keymap.Lookup(cmd+r, CtxEditor) returned (cmd=%q, editor=true) for conditional Monaco rule (when=\"suggestWidgetVisible\"), preventing bqui.run from ever running in the editor when suggestWidgetVisible is false",
			cmd)
	}
}

func TestVimNavKeymap(t *testing.T) {
	// Negative control: VimNav off leaves ctrl+; unbound and bqui.vimHints without a shortcut.
	off := DefaultKeymap(Tabs{Lineage: true})
	if cmd, _, ok := lookup(t, off, "ctrl+;", 0); ok {
		t.Errorf("VimNav off: ctrl+; bound to %q, want unbound", cmd)
	}

	if sc, ok := off.MenuShortcut("bqui.vimHints"); ok {
		t.Errorf("VimNav off: MenuShortcut(bqui.vimHints) = %v, want none", sc)
	}

	if cmd, _, ok := lookup(t, off, "ctrl+j", CtxEditor|CtxTextInput); !ok || cmd != "bqui.showHover" {
		t.Errorf("VimNav off: ctrl+j = %q, %v; want bqui.showHover", cmd, ok)
	}

	// Removing ctrl+; when VimNav is off warns because there is no default to remove.
	entries, w, err := ParseKeybindings([]byte(`[{"key": "ctrl+;", "command": "-bqui.vimHints"}]`))
	if err != nil || len(w) != 0 {
		t.Fatalf("ParseKeybindings: %v, %q", err, w)
	}

	if _, rw := ResolveKeymap(entries, Tabs{Lineage: true}); len(rw) != 1 {
		t.Errorf("VimNav off: removing ctrl+; warnings = %q, want 1", rw)
	}

	// VimNav on: ctrl+; binds bqui.vimHints across all focus contexts, avoids Option and reserved keys.
	on := DefaultKeymap(Tabs{Lineage: true, VimNav: true})
	seen := map[Shortcut]string{}
	reserved := map[Shortcut]string{}
	for k, what := range reservedKeys {
		reserved[mustShortcut(t, k)] = what
	}

	allowed := map[Shortcut]bool{}
	for k := range allowedReserved {
		allowed[mustShortcut(t, k)] = true
	}

	for _, d := range defaultsFor(Tabs{Lineage: true, VimNav: true}) {
		sc := mustShortcut(t, d.key)
		if sc.Mods&ModAlt != 0 {
			t.Errorf("VimNav on: default %s (%s) uses ⌥", d.key, d.cmd)
		}

		if what, ok := reserved[sc]; ok && !allowed[sc] {
			t.Errorf("VimNav on: default %s (%s) takes %s's key", d.key, d.cmd, what)
		}

		if prev, dup := seen[sc]; dup {
			t.Errorf("VimNav on: %s bound to both %s and %s", d.key, prev, d.cmd)
		}

		seen[sc] = d.cmd
	}

	if sc, ok := on.MenuShortcut("bqui.vimHints"); !ok || sc.String() != "ctrl+;" || sc.Symbols() != "⌃;" {
		t.Errorf("VimNav on: MenuShortcut(bqui.vimHints) = %v (%s), %v; want ctrl+; (⌃;)", sc, sc.Symbols(), ok)
	}

	if cmd, _, ok := lookup(t, on, "ctrl+j", CtxEditor|CtxTextInput); ok {
		t.Errorf("VimNav on: ctrl+j bound to %q, want unbound (yielded to pane navigation)", cmd)
	}

	for _, ctx := range []Context{0, CtxEditor | CtxTextInput, CtxTextInput, CtxList | CtxExplorer, CtxResults} {
		if cmd, editor, ok := lookup(t, on, "ctrl+;", ctx); !ok || editor || cmd != "bqui.vimHints" {
			t.Errorf("VimNav on: ctrl+; in %b = %q, %v, %v; want bqui.vimHints", ctx, cmd, editor, ok)
		}
	}

	// User can remove ctrl+; cleanly when VimNav is on.
	resolved, rw := ResolveKeymap(entries, Tabs{Lineage: true, VimNav: true})
	if len(rw) != 0 {
		t.Errorf("VimNav on: removing ctrl+; warnings = %q, want none", rw)
	}

	if cmd, _, ok := lookup(t, resolved, "ctrl+;", 0); ok {
		t.Errorf("after removal: ctrl+; = %q, want unbound", cmd)
	}
}
