//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// The ⌃⌘ digits follow the live switch: off, ⌃⌘4 runs Diagnostics,
// Execution Details shows ⌃⌘5, and ⌃⌘8 runs History; on, ⌃⌘4 runs Lineage,
// ⌃⌘5 runs Diagnostics, Execution Details moves to ⌃⌘6, and ⌃⌘9 runs History.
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
		on                  bool
		four, details, nine string
	}{
		{false, "bqui.showDiagnostics", "5", ""},
		{true, "bqui.showLineage", "6", "bqui.showHistory"},
	} {
		flip(c.on)

		onMain(t, func() {
			if got := lookup("ctrl+cmd+4"); got != c.four {
				t.Errorf("lineage %v: ctrl+cmd+4 runs %q, want %q", c.on, got, c.four)
			}

			if got := lookup("ctrl+cmd+9"); got != c.nine {
				t.Errorf("lineage %v: ctrl+cmd+9 runs %q, want %q", c.on, got, c.nine)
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

				s.runKey(t, "5")

				if s.SelectedTab() != TabDiags {
					t.Errorf("ctrl+cmd+5 with lineage on selected tab %d", s.SelectedTab())
				}
			} else {
				s.ShowBottomTab(TabResults)
				s.runKey(t, "4")

				if s.SelectedTab() != TabDiags {
					t.Errorf("ctrl+cmd+4 with lineage off selected tab %d", s.SelectedTab())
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
