//go:build darwin

package ui

import (
	"context"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/vimnav"
)

func writeVimTestConfig(t *testing.T, path string, editor, navigation bool) {
	t.Helper()

	src := "[ui.vim]\n"
	if editor {
		src += "editor = true\n"
	} else {
		src += "editor = false\n"
	}

	if navigation {
		src += "navigation = true\n"
	} else {
		src += "navigation = false\n"
	}

	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

func keyCodeForChar(ch string) uint16 {
	switch ch {
	case "\x1b":
		return keyEscape
	case "\r":
		return keyReturn
	case "\x7f":
		return keyDelete
	case "j":
		return 38
	case "k":
		return 40
	case "h":
		return 4
	case "l":
		return 37
	case "e":
		return 14
	case "f":
		return 3
	case "v":
		return 9
	case "y":
		return 16
	case "w":
		return 13
	case "/":
		return 44
	default:
		return 0
	}
}

func sendVimKey(win objc.ID, chars string, flags uint64) {
	winNum := objc.Send[int64](win, "windowNumber")
	objc.Msg(win, "sendEvent:", appkit.NewKeyEvent(appkit.EventKeyDown, flags, winNum, chars, keyCodeForChar(chars)))
}

func waitKeyWindow(t *testing.T, win objc.ID) {
	t.Helper()

	if !waitFor(5*time.Second, func() bool {
		var key bool
		onMain(t, func() { key = objc.Send[bool](win, "isKeyWindow") })

		return key
	}) {
		t.Skip("window cannot become key in this environment")
	}
}

func TestVimOffControl(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, false, false)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "SELECT 1 AS a")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitKeyWindow(t, s.Window)
	onMain(t, func() {
		if s.vimCfg.Navigation || s.vim.enabled {
			t.Errorf("default config enabled vimCfg.Navigation=%v vim.enabled=%v", s.vimCfg.Navigation, s.vim.enabled)

			return
		}

		if pill := s.Bar.VimPillView(); pill == objc.Nil || appkit.IsVisible(pill) || s.Bar.VimStatusText() != "" {
			t.Errorf("vimPill should be hidden by default (pill=%v visible=%v text=%q)", pill, appkit.IsVisible(pill), s.Bar.VimStatusText())

			return
		}

		// Trailing segments remain untouched.
		got := objc.ArrayItems(objc.Msg(s.Bar.TrailingView(), "arrangedSubviews"))
		want := []objc.ID{s.Bar.run, s.Bar.cost, s.usageBar.button, s.composeBar.popup, s.Bar.billing, s.healthBar.button}
		if !slices.Equal(got, want) {
			t.Errorf("trailing segments %v, want %v", got, want)
		}

		// View > Vim Hints is hidden, disabled, and unbound.
		if st, ok := appkit.MenuItemByID(s.NSApp, "bqui.vimHints"); !ok {
			t.Error("missing bqui.vimHints menu item")
		} else if st.Enabled || st.Key != "" {
			t.Errorf("off bqui.vimHints menu state = %+v, want disabled/unbound", st)
		}

		if mi := menuItemNamed(s.NSApp, "View", "Vim Hints", false); mi == objc.Nil || !objc.Send[bool](mi, "isHidden") {
			t.Errorf("off View > Vim Hints menu item hidden=%v, want true", mi != objc.Nil && objc.Send[bool](mi, "isHidden"))
		}

		if s.CommandEnabled("bqui.vimHints") {
			t.Error("bqui.vimHints should be disabled when navigation=false")
		}

		if s.vim.overlay.viewID() != objc.Nil || s.vim.overlay.active() {
			t.Error("hintOverlay must not be allocated or active when navigation=false")
		}

		// Sending 'f' to a table when navigation=false must not open hints.
		objc.Msg(s.Window, "makeFirstResponder:", s.Results.Table.View)
		sendVimKey(s.Window, "f", 0)
		if s.vim.overlay.active() || s.vim.state.Mode() != vimnav.ModeNormal {
			t.Error("plain 'f' triggered hint mode while navigation=false")
		}
	})

	eval := ghostPage(t, s)
	if got := eval(`const v = window.bqui.vimState(); return String(!!(v && v.active));`); got != "false" {
		t.Fatalf("bqui-vim.js active=%s when editor=false, want false", got)
	}
}

func TestVimLiveToggleAndNavigation(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, false, false)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.setPaneCollapsed(sidebarItem, false)
		s.setPaneCollapsed(inspectorItem, false)
	})
	waitKeyWindow(t, s.Window)

	// Enable navigation live via config reload.
	writeVimTestConfig(t, cfgPath, false, true)
	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
	})

	waitMain(t, "vim navigation keymap reload", func() bool {
		sc, ok := s.Keymap().MenuShortcut("bqui.vimHints")

		return s.vimCfg.Navigation && s.vim.enabled && ok && sc.String() == "ctrl+;"
	})

	onMain(t, func() {
		if st, ok := appkit.MenuItemByID(s.NSApp, "bqui.vimHints"); !ok || !st.Enabled {
			t.Errorf("on bqui.vimHints menu state = %+v, want enabled", st)
		}

		if mi := menuItemNamed(s.NSApp, "View", "Vim Hints", false); mi == objc.Nil || objc.Send[bool](mi, "isHidden") {
			t.Errorf("on View > Vim Hints menu item hidden, want visible")
		}
	})

	// 1. Sidebar navigation: j/k, /, Esc blur, l/h expand/collapse.
	onMain(t, func() {
		s.unified.Outline.Focus()
		if got := s.Bar.VimStatusText(); got != "NAV · SIDEBAR" {
			t.Errorf("sidebar status pill = %q, want NAV · SIDEBAR", got)
		}

		// Move selection down with j.
		before := s.unified.Outline.Selected()
		sendVimKey(s.Window, "j", 0)
		after := s.unified.Outline.Selected()
		if after == 0 || after == before {
			t.Errorf("j in sidebar did not move selection (before=%d after=%d)", before, after)
		}

		// '/' focuses sidebar filter; Esc blurs back to outline.
		sendVimKey(s.Window, "/", 0)
		fr := objc.Msg(s.Window, "firstResponder")
		if !isResponderInView(fr, s.unified.Filter) {
			t.Errorf("/ did not focus unified.Filter (fr=%v isVisible=%v outlineFocused=%v)", fr, appkit.IsVisible(s.unified.Filter), s.unified.Outline.Focused())

			return
		}

		// Plain keys inside text input pass through without activating Vimium.
		if kind, _ := s.vim.currentFocus(); kind != vimnav.FocusTextInput {
			t.Errorf("filter focus kind = %v, want FocusTextInput", kind)
		}

		sendVimKey(s.Window, "\x1b", 0)
		if !s.unified.Outline.Focused() {
			t.Error("Esc in filter did not return focus to unified.Outline")
		}
	})

	// 2. ResultsPane 2D cell selection + VisualGrid + y copy.
	var runErr error

	onMain(t, func() {
		s.RunSQL("SELECT order_id, created_at, customer, items, total FROM orders LIMIT 5")
	})

	if !waitFor(10*time.Second, func() bool {
		var ready bool

		onMain(t, func() {
			n, _ := s.Results.LoadedRows()
			ready = n == 5 && s.Results.Table.Rows() == 5
			if r := s.Results.Current(); r != nil {
				runErr = r.Snapshot().Err
			}
		})

		return ready
	}) {
		onMain(t, func() {
			n, more := s.Results.LoadedRows()
			var state app.RunState
			if r := s.Results.Current(); r != nil {
				state = r.Snapshot().State
			}

			t.Errorf("fake query results not loaded: loaded=%d more=%v tableRows=%d cur=%v state=%v err=%v",
				n, more, s.Results.Table.Rows(), s.Results.Current() != nil, state, runErr)
		})

		return
	}

	onMain(t, func() {
		s.ShowBottomTab(TabResults)
		s.Results.FocusGrid(s.Window)

		sendVimKey(s.Window, "j", 0)
		sendVimKey(s.Window, "v", 0)
		if got := s.Bar.VimStatusText(); got != "VISUAL · RESULTS" {
			t.Errorf("VisualGrid status pill = %q, want VISUAL · RESULTS", got)
		}

		sendVimKey(s.Window, "l", 0)
		sendVimKey(s.Window, "j", 0)

		cols := s.Results.Table.SelectedColumns()
		rows := s.Results.Table.SelectedRows()
		if len(cols) < 2 || len(rows) < 2 {
			t.Errorf("VisualGrid 2D selection cols=%v rows=%v, want >=2 cols and >=2 rows", cols, rows)

			return
		}

		appkit.CopyToPasteboard("")
		sendVimKey(s.Window, "y", 0)
		if got := s.Bar.VimStatusText(); got != "NAV · RESULTS" {
			t.Errorf("after y in VisualGrid, status pill = %q, want NAV · RESULTS", got)
		}
	})

	waitMain(t, "2D TSV copied to pasteboard", func() bool {
		pb := appkit.PasteboardString()

		return strings.Contains(pb, "\t") && strings.Contains(pb, "\n")
	})

	// 3. Spatial Ctrl+W pane switching across Results -> Editor -> Sidebar -> Inspector.
	onMain(t, func() {
		s.Results.FocusGrid(s.Window)

		// Ctrl+W k from Results goes up to Editor.
		sendVimKey(s.Window, "w", appkit.ModControl)
		if got := s.Bar.VimStatusText(); !strings.Contains(got, "⌃W") {
			t.Errorf("Ctrl+W pending status = %q, want ⌃W", got)
		}
		sendVimKey(s.Window, "k", 0)
		if !s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
			t.Error("Ctrl+W k from Results did not focus Editor")
		}

		// Ctrl+W h from Editor goes left to Sidebar (via onVimNav / direct pane focus).
		s.onVimNav(VimNavEvent{Action: "pane", Dir: "h"})
		if !s.unified.Outline.Focused() {
			t.Error("Ctrl+W h from Editor did not focus Sidebar")
		}

		// Ctrl+W l twice goes Sidebar -> Editor -> Inspector.
		s.vim.focusPane(vimnav.DirRight, 1)
		s.vim.focusPane(vimnav.DirRight, 1)
		fr := objc.Msg(s.Window, "firstResponder")
		if !objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSView")) || !objc.Send[bool](fr, "isDescendantOf:", s.Inspector.View) {
			t.Errorf("Ctrl+W l from Editor did not focus Inspector (fr=%v)", fr)
		}
	})

	// 4. Hint Mode: f / ShowVimHints populates <= MaxHintTargets badges and activates target on typed letters.
	onMain(t, func() {
		s.Results.FocusGrid(s.Window)
		sendVimKey(s.Window, "f", 0)

		if s.vim.state.Mode() != vimnav.ModeHints || !s.vim.overlay.active() {
			t.Errorf("f did not enter Hint Mode (mode=%v active=%v)", s.vim.state.Mode(), s.vim.overlay.active())

			return
		}

		cnt := s.vim.overlay.count()
		if cnt == 0 || cnt > vimnav.MaxHintTargets {
			t.Errorf("hint count = %d, want 1..%d", cnt, vimnav.MaxHintTargets)

			return
		}

		if got := s.Bar.VimStatusText(); got != "HINTS" {
			t.Errorf("Hint mode status pill = %q, want HINTS", got)
		}

		// Find the hint targeting the JSON tab (or first non-active target) and type its label.
		lbl := s.vim.targets[0].label
		for _, ch := range lbl {
			sendVimKey(s.Window, string(ch), 0)
		}

		if s.vim.state.Mode() != vimnav.ModeNormal || s.vim.overlay.active() {
			t.Error("typing full hint label did not exit Hint Mode and hide overlay")
		}
	})

	// 5. Live-disable tears down filter, overlay, pill, and menu item cleanly.
	writeVimTestConfig(t, cfgPath, false, false)
	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
	})

	waitMain(t, "vim navigation disabled", func() bool {
		return !s.vimCfg.Navigation && !s.vim.enabled
	})

	onMain(t, func() {
		if s.vim.overlay.viewID() != objc.Nil || s.vim.overlay.active() {
			t.Error("live-disable left hintOverlay allocated or active")
		}

		if s.Bar.VimStatusText() != "" || appkit.IsVisible(s.Bar.VimPillView()) {
			t.Errorf("live-disable left vimPill visible (%q)", s.Bar.VimStatusText())
		}

		if st, ok := appkit.MenuItemByID(s.NSApp, "bqui.vimHints"); !ok || st.Enabled {
			t.Errorf("live-disable bqui.vimHints menu state = %+v, want disabled", st)
		}

		if mi := menuItemNamed(s.NSApp, "View", "Vim Hints", false); mi == objc.Nil || !objc.Send[bool](mi, "isHidden") {
			t.Errorf("live-disable View > Vim Hints menu item not hidden")
		}
	})
}

func TestVimEditorAndMultiCursor(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, false, false)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitKeyWindow(t, s.Window)
	onMain(t, func() {
		s.Editor.Focus()
	})

	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	// Enable [ui.vim] editor = true live.
	writeVimTestConfig(t, cfgPath, true, false)
	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
	})

	eval := ghostPage(t, s)
	if got := eval(`
		await waitFor(() => { const v = window.bqui.vimState(); return v && v.active; });
		return window.bqui.vimState().mode;
	`); got != "NORMAL" {
		t.Fatalf("editor vim mode = %q, want NORMAL", got)
	}

	waitMain(t, "status bar shows NORMAL", func() bool {
		return s.Bar.VimStatusText() == "NORMAL"
	})

	// Insert mode -> type SQL -> Esc -> Normal.
	if got := eval(`
		key('i', 'KeyI', 73);
		await waitFor(() => window.bqui.vimState().mode === 'INSERT');
		return window.bqui.vimState().mode;
	`); got != "INSERT" {
		t.Fatalf("after 'i', mode = %q, want INSERT", got)
	}

	waitMain(t, "status bar shows INSERT", func() bool {
		return s.Bar.VimStatusText() == "INSERT"
	})

	if got := eval(`
		type('SELECT id, id FROM t');
		key('Escape', 'Escape', 27);
		await waitFor(() => window.bqui.vimState().mode === 'NORMAL');
		return m.getValue() + '|' + window.bqui.vimState().mode;
	`); got != "SELECT id, id FROM t|NORMAL" {
		t.Fatalf("after insert + Esc: %q", got)
	}

	// Multi-cursor ⌘D x 2 -> VISUAL -> c -> replacement -> Esc -> u (atomic undo).
	if got := eval(`
		ed.setPosition({ lineNumber: 1, column: 8 });
		ed.trigger('keyboard', 'editor.action.addSelectionToNextFindMatch', null);
		ed.trigger('keyboard', 'editor.action.addSelectionToNextFindMatch', null);
		await waitFor(() => ed.getSelections().length === 2 && window.bqui.vimState().mode === 'VISUAL');
		key('c', 'KeyC', 67);
		await waitFor(() => window.bqui.vimState().mode === 'INSERT');
		type('col');
		key('Escape', 'Escape', 27);
		await waitFor(() => window.bqui.vimState().mode === 'NORMAL');
		const afterEdit = m.getValue();
		key('u', 'KeyU', 85);
		const afterUndo = m.getValue();
		return afterEdit + '|' + afterUndo;
	`); got != "SELECT col, col FROM t|SELECT id, id FROM t" {
		t.Fatalf("multi-cursor c/undo = %q, want SELECT col, col FROM t|SELECT id, id FROM t", got)
	}

	// Ex :w saves the dirty library query through vimSave -> bqui.save.
	waitMain(t, "workspace synced dirty text", func() bool {
		return s.Workspace.Unsaved()
	})

	eval(`
		key(':', 'Semicolon', 186, { shiftKey: true });
		const input = document.querySelector('.bqui-vim-bar input');
		input.value = 'w';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, bubbles: true, cancelable: true }));
	`)

	waitMain(t, ":w saved query via vimSave", func() bool {
		return !s.Workspace.Unsaved()
	})

	// Live-disable editor = false restores clean off state and hides pill.
	writeVimTestConfig(t, cfgPath, false, false)
	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
	})

	if got := eval(`
		await waitFor(() => { const v = window.bqui.vimState(); return v && !v.active; });
		return String(window.bqui.vimState().active);
	`); got != "false" {
		t.Fatalf("after disable, active=%q, want false", got)
	}

	waitMain(t, "status bar hides pill when editor disabled", func() bool {
		return s.Bar.VimStatusText() == "" && !appkit.IsVisible(s.Bar.VimPillView())
	})
}

func TestVimKeyInputNormalization(t *testing.T) {
	cases := []struct {
		name string
		ev   appkit.KeyEvent
		want vimnav.KeyInput
	}{
		{
			name: "ctrl+h control code",
			ev:   appkit.KeyEvent{Chars: "\b", Flags: appkit.ModControl, KeyCode: 4},
			want: vimnav.KeyInput{Char: "h", Ctrl: true},
		},
		{
			name: "ctrl+j control code",
			ev:   appkit.KeyEvent{Chars: "\n", Flags: appkit.ModControl, KeyCode: 38},
			want: vimnav.KeyInput{Char: "j", Ctrl: true},
		},
		{
			name: "ctrl+m control code",
			ev:   appkit.KeyEvent{Chars: "\r", Flags: appkit.ModControl, KeyCode: 46},
			want: vimnav.KeyInput{Char: "m", Ctrl: true},
		},
		{
			name: "ctrl+[ escape",
			ev:   appkit.KeyEvent{Chars: "\x1b", Flags: appkit.ModControl, KeyCode: 33},
			want: vimnav.KeyInput{Ctrl: true, Escape: true},
		},
		{
			name: "hardware delete with ctrl",
			ev:   appkit.KeyEvent{Chars: "\x7f", Flags: appkit.ModControl, KeyCode: keyDelete},
			want: vimnav.KeyInput{Ctrl: true, Backspace: true},
		},
		{
			name: "hardware return with ctrl",
			ev:   appkit.KeyEvent{Chars: "\r", Flags: appkit.ModControl, KeyCode: keyReturn},
			want: vimnav.KeyInput{Ctrl: true, Enter: true},
		},
		{
			name: "plain backspace",
			ev:   appkit.KeyEvent{Chars: "\b"},
			want: vimnav.KeyInput{Backspace: true},
		},
		{
			name: "plain enter",
			ev:   appkit.KeyEvent{Chars: "\r"},
			want: vimnav.KeyInput{Enter: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := toVimKeyInput(tc.ev); got != tc.want {
				t.Errorf("toVimKeyInput(%+v) = %+v, want %+v", tc.ev, got, tc.want)
			}
		})
	}
}

func TestVimDualModeEditorAndNavigation(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, true, true)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.setPaneCollapsed(sidebarItem, false)
		s.Editor.Focus()
	})
	waitKeyWindow(t, s.Window)

	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	eval := ghostPage(t, s)
	if got := eval(`
		await waitFor(() => { const v = window.bqui.vimState(); return v && v.active; });
		return window.bqui.vimState().mode;
	`); got != "NORMAL" {
		t.Fatalf("dual-mode editor vim mode = %q, want NORMAL", got)
	}

	onMain(t, func() {
		if kind := s.vim.currentFocusKind(); kind != vimnav.FocusVimEditor {
			t.Fatalf("editor focus kind with editor=true = %v, want FocusVimEditor", kind)
		}
	})

	// Enter Insert mode: Ctrl+W through BQUIWindow.sendEvent: must NOT be hijacked into vimController pending ⌃W.
	if got := eval(`
		key('i', 'KeyI', 73);
		await waitFor(() => window.bqui.vimState().mode === 'INSERT');
		return window.bqui.vimState().mode;
	`); got != "INSERT" {
		t.Fatalf("mode = %q, want INSERT", got)
	}

	onMain(t, func() {
		sendVimKey(s.Window, "w", appkit.ModControl)
		if pend := s.vim.state.Pending(); pend != "" {
			t.Errorf("Ctrl+W in Insert mode armed Go vimController pending=%q, want empty", pend)
		}

		sendVimKey(s.Window, "h", 0)
		if !s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
			t.Error("Ctrl+W h in Insert mode yanked focus out of Editor")
		}
	})

	// Back to Normal mode: Ctrl+W W (uppercase W -> DirPrev) moves focus via onVimNav.
	if got := eval(`
		key('Escape', 'Escape', 27);
		await waitFor(() => window.bqui.vimState().mode === 'NORMAL');
		return window.bqui.vimState().mode;
	`); got != "NORMAL" {
		t.Fatalf("mode = %q, want NORMAL", got)
	}

	onMain(t, func() {
		s.onVimNav(VimNavEvent{Action: "pane", Dir: "W"})
		if s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
			t.Error("onVimNav(pane, W) did not move focus out of Editor")
		}
	})

	// Switch to editor=false, navigation=true: FocusEditor shows NORMAL ⌃W on Ctrl+W.
	writeVimTestConfig(t, cfgPath, false, true)
	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
		s.Editor.Focus()
	})

	waitMain(t, "editor=false FocusEditor", func() bool {
		return !s.vimCfg.Editor && s.vimCfg.Navigation && s.vim.currentFocusKind() == vimnav.FocusEditor
	})

	onMain(t, func() {
		sendVimKey(s.Window, "w", appkit.ModControl)
		if got := s.Bar.VimStatusText(); got != "WINDOW ⌃W (hjklw)" {
			t.Errorf("editor=false FocusEditor Ctrl+W status = %q, want %q", got, "WINDOW ⌃W (hjklw)")
		}

		sendVimKey(s.Window, "\x1b", 0)
		if got := s.Bar.VimStatusText(); got != "" {
			t.Errorf("after Esc in editor=false FocusEditor, status = %q, want empty", got)
		}
	})
}

type recordLogHandler struct {
	mu   sync.Mutex
	msgs []string
}

func (h *recordLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordLogHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		b.WriteByte(' ')
		b.WriteString(a.Key)
		b.WriteByte('=')
		b.WriteString(a.Value.String())

		return true
	})

	h.mu.Lock()
	h.msgs = append(h.msgs, b.String())
	h.mu.Unlock()

	return nil
}
func (h *recordLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordLogHandler) WithGroup(string) slog.Handler      { return h }

func TestVimHintsCallbacksStepModeFocusCancelAndWarnings(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[ui.vim]\nnavigation = true\nhint_chars = \"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	// Zero duplicate [ui.vim] warnings when applyUserSettings runs on invalid config.
	rec := &recordLogHandler{}
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(rec))
	defer slog.SetDefault(prevLogger)

	onMain(t, func() {
		s.warned = nil
		_ = s.opts.Config.Invalidate()
		s.applyUserSettings()
	})

	rec.mu.Lock()
	var vimWarns int
	for _, m := range rec.msgs {
		if strings.Contains(m, "ui.vim") {
			vimWarns++
		}
	}
	rec.mu.Unlock()

	if vimWarns != 1 {
		t.Errorf("[ui.vim] warning log count = %d, want 1 (messages=%v)", vimWarns, rec.msgs)
	}

	// Switch to clean navigation=true config.
	writeVimTestConfig(t, cfgPath, false, true)
	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.setPaneCollapsed(sidebarItem, false)
		s.setPaneCollapsed(inspectorItem, false)
	})
	waitKeyWindow(t, s.Window)

	onMain(t, func() {
		s.RunSQL("SELECT order_id, created_at, customer, items, total FROM orders LIMIT 5")
	})

	if !waitFor(10*time.Second, func() bool {
		var ok bool
		onMain(t, func() { ok = s.Results.Table.Rows() == 5 })

		return ok
	}) {
		t.Fatal("fake query results did not load")
	}

	// Show a plan stage in docked Inspector so auto-sized stepMode is visible.
	onMain(t, func() {
		p := &plan.Plan{Stages: []plan.Stage{{ID: 0, Name: "S00: Input", Steps: []plan.Step{{Kind: "READ", Substeps: []string{"$1:a"}}}}}}
		s.ShowStage(p, 0)
		objc.Msg(s.Window, "layoutIfNeeded")

		rects := s.Inspector.stepMode.VisibleSegmentRects(s.Window)
		if len(rects) < 2 || rects[0].Size.Width <= 0 || rects[1].Size.Width <= 0 {
			t.Fatalf("auto-sized stepMode VisibleSegmentRects = %+v, want 2 positive-width rects", rects)
		}

		// Enter Hint Mode and verify a real target callback fires when typed (activate stepMode segment 1).
		s.Results.FocusGrid(s.Window)
		s.ShowVimHints()
		if s.vim.state.Mode() != vimnav.ModeHints || !s.vim.overlay.active() {
			t.Fatal("ShowVimHints did not activate ModeHints")
		}

		var stepLbl string
		for _, it := range s.vim.targets {
			if math.Abs(it.rect.Origin.X-rects[1].Origin.X) <= 1 && math.Abs(it.rect.Origin.Y-rects[1].Origin.Y) <= 1 {
				stepLbl = it.label

				break
			}
		}

		if stepLbl == "" {
			t.Fatalf("stepMode segment 1 (%+v) missing from %d hint targets", rects[1], len(s.vim.targets))
		}

		for _, ch := range stepLbl {
			sendVimKey(s.Window, string(ch), 0)
		}

		if s.Inspector.stepMode.Selected() != 1 {
			t.Errorf("activating stepMode hint did not run callback (selected=%d, want 1)", s.Inspector.stepMode.Selected())
		}

		// Focus change cancels click-through ModeHints.
		s.ShowVimHints()
		if s.vim.state.Mode() != vimnav.ModeHints || !s.vim.overlay.active() {
			t.Fatal("ModeHints did not open for focus-cancel test")
		}

		objc.Msg(s.Window, "makeFirstResponder:", s.unified.Filter)
		if s.vim.state.Mode() != vimnav.ModeNormal || s.vim.overlay.active() {
			t.Errorf("focus switch to filter did not cancel ModeHints (mode=%v active=%v)", s.vim.state.Mode(), s.vim.overlay.active())
		}

		// Focus change clears pending 5g.
		s.Results.FocusGrid(s.Window)
		sendVimKey(s.Window, "5", 0)
		sendVimKey(s.Window, "g", 0)
		if got := s.vim.state.Pending(); got != "5g" {
			t.Fatalf("pending = %q, want 5g", got)
		}

		s.unified.Outline.Focus()
		if got := s.vim.state.Pending(); got != "" {
			t.Errorf("focus change did not clear pending 5g (got %q)", got)
		}

		// Focus change out of VisualGrid collapses old grid selection.
		s.Results.FocusGrid(s.Window)
		sendVimKey(s.Window, "v", 0)
		sendVimKey(s.Window, "l", 0)
		sendVimKey(s.Window, "j", 0)
		if len(s.Results.Table.SelectedColumns()) < 2 || len(s.Results.Table.SelectedRows()) < 2 {
			t.Fatalf("VisualGrid did not establish 2D selection")
		}

		s.unified.Outline.Focus()
		if s.vim.state.Mode() != vimnav.ModeNormal {
			t.Errorf("leaving VisualGrid left mode=%v, want ModeNormal", s.vim.state.Mode())
		}

		if len(s.Results.Table.SelectedColumns()) > 1 || len(s.Results.Table.SelectedRows()) > 1 {
			t.Errorf("leaving VisualGrid did not collapse selection (cols=%v rows=%v)",
				s.Results.Table.SelectedColumns(), s.Results.Table.SelectedRows())
		}

		// Opening Telescope cancels active hints and blocks background Shell hints.
		s.Results.FocusGrid(s.Window)
		s.ShowVimHints()
		if !s.vim.overlay.active() {
			t.Fatal("hints not active before openPicker")
		}

		s.openPicker()
		if s.vim.overlay.active() || s.vim.state.Mode() != vimnav.ModeNormal {
			t.Error("openPicker did not cancel active hints")
		}

		if s.searchWin != nil && s.searchWin.window != objc.Nil {
			objc.Msg(s.searchWin.window, "close")
		}
	})
}

func TestVimTabsCountMotionsAndVisualYank(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, false, true)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.setPaneCollapsed(inspectorItem, false)
		s.RunSQL("SELECT order_id, created_at, customer, items, total FROM orders LIMIT 5")
		s.Inspector.Show(app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "orders"})
	})
	waitKeyWindow(t, s.Window)

	if !waitFor(10*time.Second, func() bool {
		var ok bool
		onMain(t, func() {
			ok = s.Results.Table.Rows() == 5 && s.Inspector.TabEnabled(segDetails) && s.Inspector.TabEnabled(segPreview)
		})

		return ok
	}) {
		t.Fatal("results or inspector metadata did not load")
	}

	// 1. gt / gT preserves focus in Bottom Pane and docked Inspector.
	onMain(t, func() {
		s.ShowBottomTab(TabResults)
		s.Results.FocusGrid(s.Window)

		sendVimKey(s.Window, "g", 0)
		sendVimKey(s.Window, "t", 0)
		if s.SelectedTab() != TabJSON {
			t.Errorf("gt from Results selected tab %d, want TabJSON (%d)", s.SelectedTab(), TabJSON)
		}

		if fr := objc.Msg(s.Window, "firstResponder"); fr != s.JSON.Table.View {
			t.Errorf("gt from Results dropped focus (fr=%v, want JSON table %v)", fr, s.JSON.Table.View)
		}

		sendVimKey(s.Window, "g", 0)
		sendVimKey(s.Window, "T", 0)
		if s.SelectedTab() != TabResults {
			t.Errorf("gT from JSON selected tab %d, want TabResults (%d)", s.SelectedTab(), TabResults)
		}

		if fr := objc.Msg(s.Window, "firstResponder"); fr != s.Results.Table.View {
			t.Errorf("gT from JSON dropped focus (fr=%v, want Results table %v)", fr, s.Results.Table.View)
		}

		// Docked Inspector: 1st gt -> Details (focused), 2nd gt -> Preview (still Inspector, NOT Bottom Pane).
		s.Inspector.SelectSegment(segSchema)
		objc.Msg(s.Window, "makeFirstResponder:", s.Inspector.schema.View)

		sendVimKey(s.Window, "g", 0)
		sendVimKey(s.Window, "t", 0)
		if s.Inspector.Segment() != segDetails {
			t.Errorf("1st Inspector gt selected seg %d, want segDetails (%d)", s.Inspector.Segment(), segDetails)
		}

		if !isResponderInView(objc.Msg(s.Window, "firstResponder"), s.Inspector.View) {
			t.Error("1st Inspector gt dropped focus out of Inspector")
		}

		bottomBefore := s.SelectedTab()
		sendVimKey(s.Window, "g", 0)
		sendVimKey(s.Window, "t", 0)
		if s.Inspector.Segment() != segPreview {
			t.Errorf("2nd Inspector gt selected seg %d, want segPreview (%d)", s.Inspector.Segment(), segPreview)
		}

		if s.SelectedTab() != bottomBefore {
			t.Errorf("2nd Inspector gt wrongly switched Bottom Pane (%d -> %d)", bottomBefore, s.SelectedTab())
		}
	})

	// 2. [count]gg, [count]G, [count]yy, and Visual y collapse.
	onMain(t, func() {
		s.ShowBottomTab(TabResults)
		s.Results.FocusGrid(s.Window)

		sendVimKey(s.Window, "4", 0)
		sendVimKey(s.Window, "g", 0)
		sendVimKey(s.Window, "g", 0)
		if row, ok := s.Results.Table.FirstSelectedRow(); !ok || row != 3 {
			t.Errorf("4gg selected row=%d ok=%v, want 3", row, ok)
		}

		sendVimKey(s.Window, "2", 0)
		sendVimKey(s.Window, "G", 0)
		if row, ok := s.Results.Table.FirstSelectedRow(); !ok || row != 1 {
			t.Errorf("2G selected row=%d ok=%v, want 1", row, ok)
		}

		sendVimKey(s.Window, "g", 0)
		sendVimKey(s.Window, "g", 0)
		if row, ok := s.Results.Table.FirstSelectedRow(); !ok || row != 0 {
			t.Errorf("gg selected row=%d ok=%v, want 0", row, ok)
		}

		appkit.CopyToPasteboard("")
		sendVimKey(s.Window, "3", 0)
		sendVimKey(s.Window, "y", 0)
		sendVimKey(s.Window, "y", 0)
	})

	waitMain(t, "3yy copies 3 TSV rows", func() bool {
		pb := strings.TrimSpace(appkit.PasteboardString())

		return pb != "" && len(strings.Split(pb, "\n")) == 3
	})

	onMain(t, func() {
		sendVimKey(s.Window, "v", 0)
		sendVimKey(s.Window, "l", 0)
		sendVimKey(s.Window, "j", 0)
		if len(s.Results.Table.SelectedColumns()) < 2 || len(s.Results.Table.SelectedRows()) < 2 {
			t.Fatal("Visual selection did not span >=2x2")
		}

		sendVimKey(s.Window, "y", 0)
		if s.vim.state.Mode() != vimnav.ModeNormal {
			t.Errorf("after Visual y, mode=%v, want ModeNormal", s.vim.state.Mode())
		}

		if len(s.Results.Table.SelectedColumns()) > 1 || len(s.Results.Table.SelectedRows()) > 1 {
			t.Errorf("Visual y did not collapse cell selection (cols=%v rows=%v)",
				s.Results.Table.SelectedColumns(), s.Results.Table.SelectedRows())
		}
	})
}

func TestVimSecondaryWindowsResultsInspectorLineage(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, false, true)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "SELECT o.order_id FROM `sales.orders` o JOIN `sales.customers` c ON o.customer = c.customer_id")
	defer onMain(t, func() {
		s.closeInspectorWindows()
		s.closeResultsWindows()
		s.lineage.closeWindow()
		objc.Msg(s.Window, "close")
	})

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.lineageOn = true
		s.setLineageTab(true)
		s.RunSQL("SELECT order_id, created_at, customer, items, total FROM orders LIMIT 5")
		s.Inspector.Show(app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "orders"})
	})
	waitKeyWindow(t, s.Window)

	if !waitFor(10*time.Second, func() bool {
		var ok bool
		onMain(t, func() {
			ok = s.Results.Table.Rows() == 5 && s.Inspector.CanOpenWindow() && s.Inspector.TabEnabled(segDetails)
		})

		return ok
	}) {
		t.Fatal("results or inspector not ready")
	}

	// 1. ResultsWindow: gt preserves focus, bqui.vimHints routes to ResultsWindow, background Shell stays clean.
	var rw *ResultsWindow
	onMain(t, func() {
		rw = s.OpenResultsWindow(TabResults)
		if rw == nil {
			t.Fatal("OpenResultsWindow returned nil")
		}

		objc.Msg(rw.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitKeyWindow(t, rw.Window)

	onMain(t, func() {
		rw.panes.Results.FocusGrid(rw.Window)
		sendVimKey(rw.Window, "g", 0)
		sendVimKey(rw.Window, "t", 0)
		if rw.tabs.Selected() != TabJSON {
			t.Errorf("ResultsWindow gt selected tab %d, want TabJSON", rw.tabs.Selected())
		}

		if fr := objc.Msg(rw.Window, "firstResponder"); fr != rw.panes.JSON.Table.View {
			t.Errorf("ResultsWindow gt dropped focus (fr=%v, want JSON table)", fr)
		}

		if !s.RunCommand("bqui.vimHints") {
			t.Error("RunCommand(bqui.vimHints) returned false while ResultsWindow is key")
		}

		if !rw.vim.overlay.active() {
			t.Error("bqui.vimHints did not open hints on key ResultsWindow")
		}

		if s.vim.overlay.active() {
			t.Error("bqui.vimHints wrongly opened hints on background Shell")
		}

		s.ShowVimHints()
		if s.vim.overlay.active() {
			t.Error("direct Shell.ShowVimHints opened hints on non-key Shell")
		}

		objc.Msg(rw.Window, "close")
	})

	// 2. InspectorWindow: gt preserves focus and bqui.vimHints routes to InspectorWindow.
	var iw *InspectorWindow
	onMain(t, func() {
		iw = s.OpenInspectorWindow()
		if iw == nil {
			t.Fatal("OpenInspectorWindow returned nil")
		}

		objc.Msg(iw.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitKeyWindow(t, iw.Window)

	onMain(t, func() {
		iw.pane.SelectSegment(segSchema)
		objc.Msg(iw.Window, "makeFirstResponder:", iw.pane.schema.View)
		sendVimKey(iw.Window, "g", 0)
		sendVimKey(iw.Window, "t", 0)
		if iw.pane.Segment() != segDetails {
			t.Errorf("InspectorWindow gt selected seg %d, want segDetails", iw.pane.Segment())
		}

		if !isResponderInView(objc.Msg(iw.Window, "firstResponder"), iw.pane.View) {
			t.Error("InspectorWindow gt dropped focus")
		}

		if !s.RunCommand("bqui.vimHints") || !iw.vim.overlay.active() {
			t.Error("bqui.vimHints did not open hints on key InspectorWindow")
		}

		if s.vim.overlay.active() {
			t.Error("bqui.vimHints wrongly opened hints on background Shell while InspectorWindow is key")
		}

		objc.Msg(iw.Window, "close")
	})

	// 3. LineageWindow: hjkl/+/0 work on focusable canvas, bqui.vimHints routes to LineageWindow, no background Shell hints.
	onMain(t, func() {
		s.OpenLineageWindow()
		if s.lineage.win == nil {
			t.Fatal("OpenLineageWindow did not create lineageWindow")
		}

		objc.Msg(s.lineage.win.window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitKeyWindow(t, s.lineage.win.window)

	if !waitFor(10*time.Second, func() bool {
		var ready bool
		onMain(t, func() { ready = s.lineage.win != nil && s.lineage.win.pane.Layout() != nil })

		return ready
	}) {
		t.Fatal("lineageWindow layout did not compute")
	}

	onMain(t, func() {
		lw := s.lineage.win
		if kind := lw.vim.currentFocusKind(); kind != vimnav.FocusCanvas {
			t.Fatalf("lineageWindow focus kind = %v, want FocusCanvas", kind)
		}

		mag0 := objc.Send[float64](lw.pane.Scroll, "magnification")
		sendVimKey(lw.window, "+", 0)
		mag1 := objc.Send[float64](lw.pane.Scroll, "magnification")
		if mag1 <= mag0 {
			t.Errorf("lineageWindow '+' did not zoom in (before=%v after=%v)", mag0, mag1)
		}

		// Pan with j/l without error and reset with '0'.
		sendVimKey(lw.window, "j", 0)
		sendVimKey(lw.window, "l", 0)
		sendVimKey(lw.window, "0", 0)
		magFit := objc.Send[float64](lw.pane.Scroll, "magnification")
		if magFit < lineageMinZoom || magFit > lineageMaxZoom {
			t.Errorf("lineageWindow '0' magnification = %v, out of [%v..%v]", magFit, lineageMinZoom, lineageMaxZoom)
		}

		if !s.CommandEnabled("bqui.vimHints") {
			t.Error("CommandEnabled(bqui.vimHints) = false while lineageWindow is key")
		}

		if !s.RunCommand("bqui.vimHints") || !lw.vim.overlay.active() {
			t.Error("bqui.vimHints did not route to key lineageWindow")
		}

		if s.vim.overlay.active() {
			t.Error("bqui.vimHints wrongly opened hints on background Shell while lineageWindow is key")
		}

		s.ShowVimHints()
		if s.vim.overlay.active() {
			t.Error("Shell.ShowVimHints opened hints on non-key Shell while lineageWindow is key")
		}

		objc.Msg(lw.window, "close")
	})
}

func TestVimFluidSwitchCollapsedHintsAndClipboard(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, true, true)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "SELECT alpha, beta\nFROM gamma")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.setPaneCollapsed(sidebarItem, true)
		s.setPaneCollapsed(inspectorItem, true)
		objc.Msg(s.Window, "layoutIfNeeded")
	})
	waitKeyWindow(t, s.Window)

	// 1. Collapsed sidebar & inspector toggle buttons get window-space hints in the child overlay window.
	onMain(t, func() {
		s.Editor.Focus()
		s.ShowVimHints()
		if !s.vim.overlay.active() {
			t.Fatal("ShowVimHints did not activate child overlay window")
		}

		if objc.Msg(s.vim.overlay.overlayWin, "parentWindow") != s.Window {
			t.Error("hint overlay child window is not attached above Shell window")
		}

		var windowTargets int
		for _, it := range s.vim.targets {
			if it.inWindow {
				windowTargets++
			}
		}

		if windowTargets == 0 {
			t.Errorf("collapsed panels produced 0 toolbar window targets (total targets=%d)", len(s.vim.targets))
		}

		s.vim.cancelHints()
		s.setPaneCollapsed(sidebarItem, false)
		s.setPaneCollapsed(inspectorItem, false)
		objc.Msg(s.Window, "layoutIfNeeded")
	})

	// 2. Return to editor via 'e' and clean Escape from Sidebar, plus Editor hint badge from GUI pane.
	onMain(t, func() {
		s.unified.Outline.Focus()
		if got := s.Bar.VimStatusText(); got != "NAV · SIDEBAR" {
			t.Errorf("sidebar pill = %q, want NAV · SIDEBAR", got)
		}

		// Hint Mode from Sidebar includes a badge for the SQL editor.
		s.ShowVimHints()
		edRect, ok := appkit.ViewRectInContent(s.Window, s.Editor.Web.View)
		if !ok {
			t.Fatal("ViewRectInContent(Editor) failed")
		}

		var edHint string
		for _, it := range s.vim.targets {
			if !it.inWindow && math.Abs(it.rect.Origin.X-edRect.Origin.X) <= 1 && math.Abs(it.rect.Origin.Y-edRect.Origin.Y) <= 1 {
				edHint = it.label

				break
			}
		}

		if edHint == "" {
			t.Fatalf("Editor target missing from Hint Mode when focused in Sidebar (%d targets)", len(s.vim.targets))
		}

		for _, ch := range edHint {
			sendVimKey(s.Window, string(ch), 0)
		}

		if !s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
			t.Error("activating Editor hint did not focus Editor")
		}

		// 'e' from Sidebar returns straight to Editor.
		s.unified.Outline.Focus()
		sendVimKey(s.Window, "e", 0)
		if !s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
			t.Error("'e' in Sidebar did not return focus to Editor")
		}

		// Clean Esc from Sidebar returns straight to Editor.
		s.unified.Outline.Focus()
		sendVimKey(s.Window, "\x1b", 0)
		if !s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
			t.Error("clean Esc in Sidebar did not return focus to Editor")
		}

		// Ctrl+L from Sidebar jumps right back to Editor.
		s.unified.Outline.Focus()
		sendVimKey(s.Window, "l", appkit.ModControl)
		if !s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
			t.Error("Ctrl+L in Sidebar did not jump right to Editor")
		}

		// Hinting a bottom tab from Editor focuses that tab.
		s.ShowBottomTab(TabResults)
		s.Editor.Focus()
		s.ShowVimHints()
		tabRects := s.tabs.VisibleSegmentRects(s.Window)
		if len(tabRects) > 1 {
			var jsonHint string
			for _, it := range s.vim.targets {
				if !it.inWindow && math.Abs(it.rect.Origin.X-tabRects[1].Origin.X) <= 1 && math.Abs(it.rect.Origin.Y-tabRects[1].Origin.Y) <= 1 {
					jsonHint = it.label

					break
				}
			}

			if jsonHint != "" {
				for _, ch := range jsonHint {
					sendVimKey(s.Window, string(ch), 0)
				}

				if s.Editor.isViewOrDescendant(objc.Msg(s.Window, "firstResponder")) {
					t.Error("hinting a bottom tab from Editor left focus stuck in Editor")
				}
			} else {
				s.vim.cancelHints()
			}
		} else {
			s.vim.cancelHints()
		}
	})

	// 3. Native system clipboard write via <leader>yy in the real WKWebView.
	onMain(t, func() {
		appkit.CopyToPasteboard("before")
		s.Editor.Focus()
	})

	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	eval := ghostPage(t, s)
	eval(`
		await waitFor(() => { const v = window.bqui.vimState(); return v && v.active && v.mode === 'NORMAL'; });
		ed.setPosition({ lineNumber: 1, column: 1 });
		key(' ', 'Space', 32);
		key('y', 'KeyY', 89);
		key('y', 'KeyY', 89);
	`)

	waitMain(t, "<leader>yy wrote line to macOS pasteboard", func() bool {
		return appkit.PasteboardString() == "SELECT alpha, beta"
	})
}

func TestVimSidebarTreeOperations(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, false, true)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, lib, _ := newLibraryShell(t, "")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	teamDir := filepath.Join(lib.Root, "team")
	if err := os.MkdirAll(teamDir, 0o755); err != nil {
		t.Fatal(err)
	}

	reportPath := filepath.Join(teamDir, "report.sql")
	if err := os.WriteFile(reportPath, []byte("SELECT 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Workbooks.Reload()
		s.unified.Outline.Expand(s.unified.idOf("section:queries"), true)
		s.unified.Outline.Expand(s.unified.idOf("dir:team"), true)
	})
	waitKeyWindow(t, s.Window)

	var queryRowID, folderRowID, currentRowID uint64
	onMain(t, func() {
		queryRowID = s.unified.idOf("query:" + reportPath)
		folderRowID = s.unified.idOf("dir:team")
		currentRowID = s.unified.idOf("section:current")
		if _, ok := s.unified.nodes[queryRowID]; !ok {
			t.Fatalf("sidebar missing query row for %s", reportPath)
		}

		s.unified.Outline.Focus()
		s.unified.Outline.Select(queryRowID)
	})

	// 1. Unbound plain keys and single 'd' never trigger macOS type-to-select.
	onMain(t, func() {
		sendVimKey(s.Window, "x", 0)
		if got := s.unified.Outline.Selected(); got != queryRowID {
			t.Errorf("after unbound 'x', selected = %d, want %d (type-select leaked)", got, queryRowID)
		}

		sendVimKey(s.Window, "d", 0)
		if got := s.unified.Outline.Selected(); got != queryRowID {
			t.Errorf("after first 'd', selected = %d, want %d (type-select leaked)", got, queryRowID)
		}

		if got := s.vim.state.Pending(); got != "d" {
			t.Errorf("after first 'd', pending = %q, want \"d\"", got)
		}

		sendVimKey(s.Window, "\x1b", 0)
		if got := s.vim.state.Pending(); got != "" {
			t.Errorf("after d+Esc, pending = %q, want empty", got)
		}

		if !s.unified.Outline.Focused() {
			t.Error("d+Esc left sidebar focus instead of only cancelling pending d")
		}
	})

	// 2. '%' prompts New Query in the query's folder; 'A' prompts New Folder; 'r' prompts Rename.
	var prompts []string
	onMain(t, func() {
		s.SetPrompt(func(message, _, value string) (string, bool) {
			prompts = append(prompts, message+"|"+value)

			return "", false
		})
		sendVimKey(s.Window, "%", appkit.ModShift)
		sendVimKey(s.Window, "A", appkit.ModShift)
		sendVimKey(s.Window, "r", 0)
	})

	waitMain(t, "sidebar %, A, r dispatched prompts", func() bool {
		return len(prompts) == 3
	})

	onMain(t, func() {
		s.SetPrompt(nil)
		want := []string{
			"New Query in “team”|",
			"New Folder in “team”|",
			"Rename Query|report",
		}
		if !slices.Equal(prompts, want) {
			t.Errorf("prompts = %q, want %q", prompts, want)
		}
	})

	// 3. 'dd' on a query always asks for confirmation; Cancel keeps file, Confirm trashes it.
	var confirms []string
	answer := appkit.AlertSecond
	onMain(t, func() {
		s.confirm = func(message, _ string, _ ...string) int {
			confirms = append(confirms, message)

			return answer
		}
		sendVimKey(s.Window, "d", 0)
		sendVimKey(s.Window, "d", 0)
	})

	waitMain(t, "first dd prompted confirmation", func() bool {
		return len(confirms) == 1
	})

	if _, err := os.Stat(reportPath); err != nil {
		t.Fatalf("cancelled dd removed query: %v", err)
	}

	onMain(t, func() {
		answer = appkit.AlertFirst
		sendVimKey(s.Window, "d", 0)
		sendVimKey(s.Window, "d", 0)
	})

	waitMain(t, "confirmed dd trashed query", func() bool {
		_, err := os.Stat(reportPath)

		return os.IsNotExist(err)
	})

	// 4. 'dd' on a folder asks for confirmation and respects Cancel.
	onMain(t, func() {
		answer = appkit.AlertSecond
		s.unified.Outline.Select(folderRowID)
		sendVimKey(s.Window, "d", 0)
		sendVimKey(s.Window, "d", 0)
	})

	waitMain(t, "folder dd prompted confirmation", func() bool {
		return len(confirms) == 3
	})

	if _, err := os.Stat(teamDir); err != nil {
		t.Fatalf("cancelled folder dd removed folder: %v", err)
	}

	// 5. Non-Queries rows ignore %, A, r, dd cleanly without prompting.
	onMain(t, func() {
		prompts = nil
		s.SetPrompt(func(message, _, value string) (string, bool) {
			prompts = append(prompts, message+"|"+value)

			return "", false
		})
		s.unified.Outline.Select(currentRowID)
		sendVimKey(s.Window, "%", appkit.ModShift)
		sendVimKey(s.Window, "A", appkit.ModShift)
		sendVimKey(s.Window, "r", 0)
		sendVimKey(s.Window, "d", 0)
		sendVimKey(s.Window, "d", 0)
	})

	onMain(t, func() {
		s.SetPrompt(nil)
		s.confirm = nil
		if len(prompts) != 0 {
			t.Errorf("non-Queries row triggered prompts: %q", prompts)
		}

		if len(confirms) != 3 {
			t.Errorf("non-Queries row triggered confirm: %q", confirms)
		}
	})
}

func TestEditorMultiCursorCaseInsensitive(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeVimTestConfig(t, cfgPath, false, false)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitKeyWindow(t, s.Window)
	onMain(t, func() { s.Editor.Focus() })

	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	eval := ghostPage(t, s)

	// Cmd+D from collapsed cursor matches case-insensitively (whole word, skipping foobar).
	if got := eval(`
		m.setValue('SELECT foo, FOO, Foo, foobar FROM t');
		ed.setPosition({ lineNumber: 1, column: 8 });
		ed.trigger('keyboard', 'editor.action.addSelectionToNextFindMatch', null);
		ed.trigger('keyboard', 'editor.action.addSelectionToNextFindMatch', null);
		ed.trigger('keyboard', 'editor.action.addSelectionToNextFindMatch', null);
		return ed.getSelections().map(s => m.getValueInRange(s)).join('|');
	`); got != "foo|FOO|Foo" {
		t.Fatalf("Cmd+D selections = %q, want foo|FOO|Foo", got)
	}

	// Shift+Cmd+L (selectHighlights) from collapsed cursor also matches case-insensitively.
	if got := eval(`
		ed.setPosition({ lineNumber: 1, column: 8 });
		ed.trigger('keyboard', 'editor.action.selectHighlights', null);
		return ed.getSelections().map(s => m.getValueInRange(s)).join('|');
	`); got != "foo|FOO|Foo" {
		t.Fatalf("Shift+Cmd+L selections = %q, want foo|FOO|Foo", got)
	}

	// Explicit Find Match Case toggle still enforces case-sensitive Cmd+D.
	if got := eval(`
		const fc = ed.getContribution('editor.contrib.findController');
		fc.getState().change({ matchCase: true }, false);
		ed.setPosition({ lineNumber: 1, column: 8 });
		ed.trigger('keyboard', 'editor.action.addSelectionToNextFindMatch', null);
		ed.trigger('keyboard', 'editor.action.addSelectionToNextFindMatch', null);
		const out = ed.getSelections().map(s => m.getValueInRange(s)).join('|');
		fc.getState().change({ matchCase: false }, false);
		return out;
	`); got != "foo" {
		t.Fatalf("Cmd+D with matchCase=true selections = %q, want foo", got)
	}
}
