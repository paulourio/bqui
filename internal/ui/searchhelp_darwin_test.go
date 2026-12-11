//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/sidebar"
)

// TestSearchHelpButtons checks the "?" buttons beside the History and
// sidebar search fields: each shows its own grammar's help, opens and
// closes its popover, and History's names past: and the prefixes it skips.
func TestSearchHelpButtons(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		hb, htext := s.History.HelpButton()
		sb, stext := s.SidebarHelp()

		if htext != app.JobSearchHelp() || !strings.Contains(htext, "past:") || !strings.Contains(htext, "Not used here: ds:") {
			t.Errorf("History help:\n%s", htext)
		}

		if stext != sidebar.Help() || !strings.Contains(stext, "Not used here: j:") {
			t.Errorf("sidebar help:\n%s", stext)
		}

		if !strings.Contains(picker.Help(), "j: or job:") {
			t.Errorf("Telescope help:\n%s", picker.Help())
		}

		if s.History.help.Button != hb || s.unified.help.Button != sb || !appkit.IsVisible(sb) {
			t.Error("help buttons are not the shown ones the accessors return")
		}

		// The sidebar's button opens and closes its popover.
		s.unified.help.toggle()
		if !s.unified.help.Shown() {
			t.Error("help popover did not open")
		}

		s.unified.help.toggle()
		if s.unified.help.Shown() {
			t.Error("help popover did not close")
		}
	})
}
