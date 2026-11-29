package app

import (
	"slices"
	"strings"
	"testing"
)

func TestParseShortcut(t *testing.T) {
	for _, tc := range []struct {
		in, canon, symbols, menu, monaco string
		mods                             Mod
	}{
		{"cmd+t", "cmd+t", "⌘T", "t", "KeyT", ModCmd},
		{"Cmd+Shift+F", "shift+cmd+f", "⇧⌘F", "f", "KeyF", ModCmd | ModShift},
		{"meta+enter", "cmd+enter", "⌘↩", "\r", "Enter", ModCmd},
		{"ctrl+alt+return", "ctrl+alt+enter", "⌃⌥↩", "\r", "Enter", ModCtrl | ModAlt},
		{"control+option+opt+shift+command+.", "ctrl+alt+shift+cmd+.", "⌃⌥⇧⌘.", ".", "Period", ModCtrl | ModAlt | ModShift | ModCmd},
		{"f5", "f5", "F5", "\uF708", "F5", 0},
		{"shift+F19", "shift+f19", "⇧F19", "\uF716", "F19", ModShift},
		{"cmd+1", "cmd+1", "⌘1", "1", "Digit1", ModCmd},
		{"cmd+,", "cmd+,", "⌘,", ",", "Comma", ModCmd},
		{"cmd++", "cmd++", "⌘+", "+", "", ModCmd},
		{"ctrl+esc", "ctrl+escape", "⌃⎋", "\x1b", "Escape", ModCtrl},
		{"cmd+up", "cmd+up", "⌘↑", "\uF700", "UpArrow", ModCmd},
		{"cmd+pagedown", "cmd+pagedown", "⌘⇟", "\uF72D", "PageDown", ModCmd},
		{"cmd+space", "cmd+space", "⌘Space", " ", "Space", ModCmd},
		{"cmd+>", "cmd+>", "⌘>", ">", "", ModCmd},
	} {
		sc, err := ParseShortcut(tc.in)
		if err != nil {
			t.Errorf("ParseShortcut(%q): %v", tc.in, err)

			continue
		}

		if sc.Mods != tc.mods || sc.String() != tc.canon || sc.Symbols() != tc.symbols || sc.MenuKey() != tc.menu {
			t.Errorf("ParseShortcut(%q) = %+v: String %q Symbols %q MenuKey %q; want %q %q %q",
				tc.in, sc, sc.String(), sc.Symbols(), sc.MenuKey(), tc.canon, tc.symbols, tc.menu)
		}

		if code, ok := sc.MonacoKey(); code != tc.monaco || ok != (tc.monaco != "") {
			t.Errorf("%q MonacoKey = %q, %v; want %q", tc.in, code, ok, tc.monaco)
		}

		if again, err := ParseShortcut(sc.String()); err != nil || again != sc {
			t.Errorf("%q does not round-trip: %+v, %v", sc.String(), again, err)
		}
	}

	for _, in := range []string{"", "cmd+", "cmd+foo", "cmd+t+u", "hyper+t", "f0", "f20", "cmd+k cmd+c"} {
		if sc, err := ParseShortcut(in); err == nil {
			t.Errorf("ParseShortcut(%q) = %+v, want an error", in, sc)
		}
	}

	if _, err := ParseShortcut("cmd+k cmd+c"); err == nil || !strings.Contains(err.Error(), "chords") {
		t.Errorf("chord error = %v, want it to name chords", err)
	}
}

func TestShortcutDispatchable(t *testing.T) {
	for in, want := range map[string]bool{
		"cmd+t": true, "ctrl+j": true, "f5": true, "shift+f5": true,
		"j": false, "shift+j": false, "alt+j": false, "enter": false,
	} {
		sc, err := ParseShortcut(in)
		if err != nil {
			t.Fatal(err)
		}

		if got := sc.Dispatchable(); got != want {
			t.Errorf("%q Dispatchable = %v, want %v", in, got, want)
		}
	}
}

func TestKeyCandidates(t *testing.T) {
	for _, tc := range []struct {
		chars, unshifted string
		mods             Mod
		want             []Shortcut
	}{
		{"F", "f", ModCmd | ModShift, []Shortcut{{"f", ModCmd | ModShift}}},
		{">", ".", ModCmd | ModShift, []Shortcut{{">", ModCmd | ModShift}, {".", ModCmd | ModShift}}},
		{"\r", "", ModCmd, []Shortcut{{"enter", ModCmd}}},
		{"\x03", "", ModCmd, []Shortcut{{"enter", ModCmd}}},
		{"\uF700", "", ModCmd, []Shortcut{{"up", ModCmd}}},
		{"\uF708", "", 0, []Shortcut{{"f5", 0}}},
		{"\x19", "\t", ModCtrl | ModShift, []Shortcut{{"tab", ModCtrl | ModShift}}},
		{"\x7f", "", ModCmd, []Shortcut{{"backspace", ModCmd}}},
		{".", "", ModCmd, []Shortcut{{".", ModCmd}}},
		{"", "", ModCmd, nil},
		{"ab", "", ModCmd, nil},
	} {
		if got := KeyCandidates(tc.chars, tc.unshifted, tc.mods); !slices.Equal(got, tc.want) {
			t.Errorf("KeyCandidates(%q, %q, %v) = %v, want %v", tc.chars, tc.unshifted, tc.mods, got, tc.want)
		}
	}

	if c := KeyCandidates("j", "", 0); len(c) != 1 || c[0].Dispatchable() {
		t.Errorf("a bare j = %v, want one non-dispatchable candidate", c)
	}
}

func TestModsFlagsRoundTrip(t *testing.T) {
	all := ModCtrl | ModAlt | ModShift | ModCmd
	if got := ModsFromFlags(all.AppKitMask() | 1<<16 | 1<<23); got != all {
		t.Errorf("ModsFromFlags(AppKitMask) = %v, want %v (Caps Lock and fn ignored)", got, all)
	}

	if ModCmd.AppKitMask() != 1<<20 || ModShift.AppKitMask() != 1<<17 {
		t.Errorf("AppKit masks: cmd %#x shift %#x", ModCmd.AppKitMask(), ModShift.AppKitMask())
	}
}

func TestShortcutFromMenu(t *testing.T) {
	for _, tc := range []struct {
		key  string
		mods uint64
		want string
		ok   bool
	}{
		{"f", 0, "cmd+f", true},
		{"f", appkitCommand | appkitOption, "alt+cmd+f", true},
		{"F", 0, "shift+cmd+f", true},
		{"\r", appkitCommand | appkitShift, "shift+cmd+enter", true},
		{"1", appkitCommand | appkitOption, "alt+cmd+1", true},
		{"", 0, "", false},
	} {
		sc, ok := ShortcutFromMenu(tc.key, tc.mods)
		if ok != tc.ok || (ok && sc.String() != tc.want) {
			t.Errorf("ShortcutFromMenu(%q, %#x) = %v, %v; want %q", tc.key, tc.mods, sc, ok, tc.want)
		}
	}
}

func TestParseWhen(t *testing.T) {
	for _, tc := range []struct {
		in       string
		holds    []Context
		notHolds []Context
	}{
		{"editorFocus", []Context{CtxEditor, CtxEditor | CtxTextInput}, []Context{0, CtxList}},
		{"editorTextFocus", []Context{CtxEditor}, []Context{CtxTextInput}},
		{"!textInputFocus", []Context{0, CtxList}, []Context{CtxTextInput}},
		{"listFocus && !resultsFocus", []Context{CtxList | CtxExplorer}, []Context{CtxList | CtxResults, CtxExplorer}},
		{" explorerFocus&&listFocus ", []Context{CtxList | CtxExplorer}, []Context{CtxList}},
		{"workbooksFocus", []Context{CtxWorkbooks}, []Context{CtxExplorer}},
	} {
		w, err := ParseWhen(tc.in)
		if err != nil {
			t.Errorf("ParseWhen(%q): %v", tc.in, err)

			continue
		}

		for _, c := range tc.holds {
			if !w.Eval(c) {
				t.Errorf("%q should hold in %b", tc.in, c)
			}
		}

		for _, c := range tc.notHolds {
			if w.Eval(c) {
				t.Errorf("%q should not hold in %b", tc.in, c)
			}
		}
	}

	nine := strings.Repeat("listFocus && ", MaxWhenTerms) + "listFocus"
	eight := strings.Repeat("listFocus && ", MaxWhenTerms-1) + "listFocus"

	if _, err := ParseWhen(eight); err != nil {
		t.Errorf("%d terms: %v", MaxWhenTerms, err)
	}

	for _, in := range []string{"editorFocus || listFocus", "(editorFocus)", "a == b", "editorLangId == sql", "noSuchKey", "", "  ", nine} {
		if _, err := ParseWhen(in); err == nil {
			t.Errorf("ParseWhen(%q) succeeded, want an error", in)
		}
	}

	if !(When{}).Eval(0) {
		t.Error("the zero When should always hold")
	}
}
