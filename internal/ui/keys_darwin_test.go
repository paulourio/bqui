//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// mainMenuKey returns the key equivalent and modifier mask of the main
// menu's item titled item in the menu titled menu.
func mainMenuKey(t *testing.T, s *Shell, menu, item string) (string, uint64) {
	t.Helper()

	bar := objc.Msg(s.NSApp, "mainMenu")

	for k := range objc.Send[int64](bar, "numberOfItems") {
		sub := objc.Msg(objc.Msg(bar, "itemAtIndex:", k), "submenu")
		if sub == objc.Nil || objc.GoString(objc.Msg(sub, "title")) != menu {
			continue
		}

		mi := objc.Msg(sub, "itemWithTitle:", objc.String(item))
		if mi == objc.Nil {
			break
		}

		return objc.GoString(objc.Msg(mi, "keyEquivalent")), objc.Send[uint64](mi, "keyEquivalentModifierMask")
	}

	t.Fatalf("no menu item %s ▸ %s", menu, item)

	return "", 0
}

func userKeymap(t *testing.T, src string) app.Keymap {
	t.Helper()

	entries, warnings, err := app.ParseKeybindings([]byte(src))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("keybindings: %v %q", err, warnings)
	}

	km, warnings := app.ResolveKeymap(entries, app.Tabs{Lineage: true})
	if len(warnings) != 0 {
		t.Fatalf("resolve: %q", warnings)
	}

	return km
}

// TestMenusFollowKeymap checks that menus, tooltips and the results
// placeholder show the keymap's shortcuts, and that a binding takes a
// built-in menu key only without "when".
func TestMenusFollowKeymap(t *testing.T) {
	onMain(t, func() {
		s, err := NewShell(Options{
			Deterministic: true,
			Backend:       &app.FakeBackend{},
			Queries:       &stubQueryBackend{},
			Jobs:          &app.FakeBackend{},
			SpillDir:      t.TempDir(),
		})
		if err != nil {
			t.Fatal(err)
		}

		defer objc.Msg(s.Window, "close")

		cmd, shift := appkit.ModCommand, appkit.ModShift

		// Defaults.
		for _, c := range []struct {
			menu, item, key string
			mods            uint64
		}{
			{"File", "New Query", "n", cmd},
			{"File", "New Window", "n", cmd | shift},
			{"File", "New Folder…", "", 0},
			{"File", "Open Folder…", "o", cmd | appkit.ModControl},
			{"Edit", "Insert Reference", "i", cmd},
			{"Edit", "Copy SQL Reference", "", 0},
			{"Query", "Stop", ".", cmd},
			{"Query", "Run", "\r", cmd},
			{"Edit", "Find…", "f", cmd},
			{"View", "Hide Editor and Results", "e", cmd | appkit.ModControl},
			{"Query", "Go to Definition", "\uF70F", 0},
		} {
			key, mods := mainMenuKey(t, s, c.menu, c.item)
			if key != c.key || (c.key != "" && mods != c.mods) {
				t.Errorf("default %s ▸ %s = %q %#x, want %q %#x", c.menu, c.item, key, mods, c.key, c.mods)
			}
		}

		// Items in View's submenus, by identifier.
		for _, c := range []struct {
			id, key string
			mods    uint64
		}{
			{"bqui.showChart", "3", cmd | appkit.ModControl},
			{"bqui.showExplorer", "0", cmd | shift},
			{"bqui.showHistory", "y", cmd},
			{"bqui.inspectorPreview", "3", appkit.ModControl | shift},
			{"bqui.askGhostText", "\\", appkit.ModControl},
		} {
			st, ok := appkit.MenuItemByID(s.NSApp, c.id)
			if !ok || st.Key != c.key || st.Mods != c.mods {
				t.Errorf("default %s = %+v (found %v), want %q %#x", c.id, st, ok, c.key, c.mods)
			}
		}

		if tip := appkit.ToolbarToolTip(s.Window, "run"); tip != "Run (⌘↩)" {
			t.Errorf("default run tooltip %q", tip)
		}

		s.applyKeymap(userKeymap(t, `[
			{"key": "cmd+shift+t", "command": "bqui.newQuery"},
			{"key": "cmd+n", "command": "-bqui.newQuery"},
			{"key": "cmd+r", "command": "bqui.run"},
			{"key": "cmd+f", "command": "bqui.format"},
			{"key": "cmd+g", "command": "bqui.fixAll", "when": "editorFocus"},
			{"key": "f5", "command": "bqui.stop"},
			{"key": "f6", "command": "bqui.toggleSession"}
		]`))

		if key, mods := mainMenuKey(t, s, "File", "New Query"); key != "t" || mods != cmd|shift {
			t.Errorf("user New Query = %q %#x, want t with cmd|shift", key, mods)
		}

		if key, _ := mainMenuKey(t, s, "Edit", "Find…"); key != "" {
			t.Errorf("Find… kept %q under an unconditional cmd+f binding", key)
		}

		if key, _ := mainMenuKey(t, s, "Edit", "Find Next"); key != "g" {
			t.Errorf("Find Next lost its key to a when binding: %q", key)
		}

		if key, mods := mainMenuKey(t, s, "Query", "Stop"); key != "\uF708" || mods != 0 {
			t.Errorf("Stop = %q %#x, want bare F5", key, mods)
		}

		if tip := appkit.ToolbarToolTip(s.Window, "run"); tip != "Run (⌘R)" {
			t.Errorf("user run tooltip %q", tip)
		}

		if got := appkit.StringValue(s.Results.empty); got != "Run a query with ⌘R to see results here." {
			t.Errorf("results placeholder %q", got)
		}

		if got := s.runBlockedHint(); got != "A query is running: Stop it first (F5)" {
			t.Errorf("run blocked hint %q", got)
		}

		// Dispatch: a bound key is consumed even when its command is
		// disabled (Stop without a run beeps); unbound and plain keys
		// are not.
		if !s.handleKey(appkit.KeyEvent{Chars: "\uF708", Flags: 1 << 23}) {
			t.Error("F5 (Stop) not consumed")
		}

		if s.handleKey(appkit.KeyEvent{Chars: "z", Flags: cmd}) || s.handleKey(appkit.KeyEvent{Chars: "j"}) {
			t.Error("⌘Z or a plain J was consumed")
		}

		// A held key: the repeats are consumed without running again.
		f6 := appkit.KeyEvent{Chars: "\uF709", Flags: 1 << 23}
		repeat := f6
		repeat.Repeat = true

		if !s.handleKey(repeat) {
			t.Error("a repeat of F6 was not consumed")
		}

		if on, _ := s.Workspace.SessionMode(); on {
			t.Error("a key repeat toggled session mode")
		}

		if s.handleKey(f6); !sessionOn(s) {
			t.Error("F6 did not toggle session mode")
		}

		s.EndSession()

		s.applyKeymap(app.DefaultKeymap(app.Tabs{Lineage: true}))

		if key, mods := mainMenuKey(t, s, "File", "New Query"); key != "n" || mods != cmd {
			t.Errorf("restored New Query = %q %#x", key, mods)
		}

		if key, _ := mainMenuKey(t, s, "Edit", "Find…"); key != "f" {
			t.Errorf("restored Find… = %q", key)
		}

		// ⌘. in a native text field is the field's cancel key; in a list
		// it is Stop (consumed, beeping without a run).
		search, _ := s.Explorer.HeaderViews()
		objc.Msg(s.Window, "makeFirstResponder:", search)

		if s.keyContext()&app.CtxTextInput == 0 {
			t.Fatal("the filter field did not take focus")
		}

		if s.handleKey(appkit.KeyEvent{Chars: ".", Flags: cmd}) {
			t.Error("⌘. in a text field was consumed; it must cancel editing")
		}

		s.Explorer.Outline.Focus()

		if !s.handleKey(appkit.KeyEvent{Chars: ".", Flags: cmd}) {
			t.Error("⌘. in the explorer was not consumed")
		}
	})
}

func sessionOn(s *Shell) bool {
	on, _ := s.Workspace.SessionMode()

	return on
}

// TestReloadKeybindingsCoalesces checks that activations during a load
// coalesce into one more load, and that the last file content wins.
func TestReloadKeybindingsCoalesces(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(bqconfig.UserConfigEnv, filepath.Join(dir, "config.toml"))

	path := filepath.Join(dir, app.KeybindingsFile)
	if err := os.WriteFile(path, []byte(`[{"key": "cmd+r", "command": "bqui.run"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       &app.FakeBackend{},
			Queries:       &stubQueryBackend{},
			Jobs:          &app.FakeBackend{},
			SpillDir:      t.TempDir(),
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	loads := func() (n int) {
		onMain(t, func() { n = s.KeybindingLoads() })

		return n
	}

	time.Sleep(300 * time.Millisecond) // any launch load lands first

	start := loads()

	onMain(t, func() {
		s.reloadKeybindings() // starts a load
		s.reloadKeybindings() // coalesces
		s.reloadKeybindings() // coalesces into the same extra load

		// Atomically, as editors save: the running load may read either.
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(`[{"key": "cmd+j", "command": "bqui.run"}]`), 0o600); err != nil {
			t.Error(err)
		}

		if err := os.Rename(tmp, path); err != nil {
			t.Error(err)
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for loads() < start+2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	time.Sleep(300 * time.Millisecond) // a third load would have finished

	if n := loads() - start; n != 2 {
		t.Errorf("%d loads for three reloads in one turn, want 2", n)
	}

	onMain(t, func() {
		if sc, _ := s.Keymap().MenuShortcut("bqui.run"); sc.String() != "cmd+j" {
			t.Errorf("Run shows %v, want the last file's cmd+j", sc)
		}
	})
}
