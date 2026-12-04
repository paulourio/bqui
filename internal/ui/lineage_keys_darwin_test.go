//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// The ⌃⌘ digits follow the live switch: off, ⌃⌘4 runs Execution Details
// and its menu shows ⌃⌘4; on, ⌃⌘4 runs Lineage, Execution Details moves
// to ⌃⌘5 and ⌃⌘8 runs History.
func TestLineageKeysFollowSwitch(t *testing.T) {
	s := newReleaseShell(t)

	lookup := func(key string) string {
		sc, err := app.ParseShortcut(key)
		if err != nil {
			t.Fatal(err)
		}

		cmd, _, _ := s.Keymap().Lookup([]app.Shortcut{sc}, 0)

		return cmd
	}

	flip := func(on bool) {
		var loads int

		onMain(t, func() {
			loads = s.KeybindingLoads()
			s.setLineageOn(on)
		})
		waitMain(t, "the keymap reload", func() bool { return s.KeybindingLoads() > loads && !s.keys.loading })
	}

	for _, c := range []struct {
		on                   bool
		four, details, eight string
	}{
		{false, "bqui.showExecutionDetails", "4", ""},
		{true, "bqui.showLineage", "5", "bqui.showHistory"},
	} {
		flip(c.on)

		onMain(t, func() {
			if got := lookup("ctrl+cmd+4"); got != c.four {
				t.Errorf("lineage %v: ctrl+cmd+4 runs %q, want %q", c.on, got, c.four)
			}

			if got := lookup("ctrl+cmd+8"); got != c.eight {
				t.Errorf("lineage %v: ctrl+cmd+8 runs %q, want %q", c.on, got, c.eight)
			}

			if st, ok := appkit.MenuItemByID(s.NSApp, "bqui.showExecutionDetails"); !ok || st.Key != c.details {
				t.Errorf("lineage %v: Execution Details shows key %q (found %v), want %q", c.on, st.Key, ok, c.details)
			}

			if c.on {
				s.ShowBottomTab(TabResults)
				s.runKey(t, "4")

				if s.SelectedTab() != TabLineage {
					t.Errorf("ctrl+cmd+4 with lineage on selected tab %d", s.SelectedTab())
				}
			}
		})
	}
}

// runKey runs the command ⌃⌘key is bound to, as handleKey does.
func (s *Shell) runKey(t *testing.T, key string) {
	t.Helper()

	if !s.handleKey(appkit.KeyEvent{Chars: key, Unshifted: key, Flags: appkit.ModCommand | appkit.ModControl}) {
		t.Errorf("ctrl+cmd+%s was not handled", key)
	}
}
