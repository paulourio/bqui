//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/help"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/webkit"
)

// TestHelpWindow opens the Help menu's pages in the Help window, which
// loads them from the bundled docs, reuses one window, and frees its web
// view when it closes.
func TestHelpWindow(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var owners0 webkit.OwnerCounts

	onMain(t, func() {
		owners0 = webkit.Owners()

		for _, id := range []string{"bqui.help", "bqui.helpKeyboardShortcuts", "bqui.helpVim", "bqui.helpSettings"} {
			if st, ok := appkit.MenuItemByID(s.NSApp, id); !ok || !st.Enabled {
				t.Errorf("Help menu item %s: %+v found %v", id, st, ok)
			}
		}

		it, _ := s.commandItem("bqui.helpKeyboardShortcuts")
		it.Run()
	})

	served := func(file string) func() bool {
		return func() bool {
			_, pages := s.HelpWindow()

			return slices.Contains(pages, file)
		}
	}

	waitMain(t, "keybindings page served", served(help.KeyboardShortcuts.File()))

	var first objc.ID

	onMain(t, func() {
		first, _ = s.HelpWindow()
		if !objc.Send[bool](first, "isVisible") {
			t.Error("Help window not visible")
		}

		if r := (&helpWindow{a: s.App}).serve("help", "/../ROADMAP.md"); r.Status != 404 {
			t.Errorf("an unbundled file served with status %d", r.Status)
		}

		s.ShowHelp(help.VimMode)
	})

	waitMain(t, "vim mode page served", served(help.VimMode.File()))

	onMain(t, func() {
		s.ShowHelp(help.SettingsReference)
	})

	waitMain(t, "settings page served", served(help.SettingsReference.File()))

	onMain(t, func() {
		if w, _ := s.HelpWindow(); w != first {
			t.Error("a second Help window opened")
		}

		s.CloseHelp()

		if w, _ := s.HelpWindow(); w != objc.Nil {
			t.Error("the Help window is still held after closing")
		}
	})

	// The navigation delegate goes too (help views have one).
	waitMain(t, "web view freed", func() bool { return webkit.Owners() == owners0 })
}
