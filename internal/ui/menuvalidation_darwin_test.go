//go:build darwin

package ui

import (
	"encoding/json"
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// TestMenuValidation checks the items that used to be always enabled:
// Fix All needs a marker it may fix in an editable document, Go to
// Definition needs the editor's focus, and End Session needs session
// mode.
func TestMenuValidation(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	onMain(t, func() {
		gutter := func(lint int) {
			raw, _ := json.Marshal(map[string]int{"lintMarkers": lint})
			s.Editor.onGutter(raw)
		}

		if s.CommandEnabled("bqui.fixAll") {
			t.Error("Fix All enabled on a clean document")
		}

		gutter(1)

		if !s.CommandEnabled("bqui.fixAll") {
			t.Error("Fix All disabled with a lint marker")
		}

		gutter(0)

		if s.CommandEnabled("bqui.fixAll") {
			t.Error("Fix All enabled after the markers went")
		}

		s.Explorer.Outline.Focus()

		if s.CommandEnabled("bqui.goToDefinition") {
			t.Error("Go to Definition enabled with the explorer focused")
		}

		if s.CommandEnabled("bqui.showHover") {
			t.Error("Show Hover enabled with the explorer focused")
		}

		s.Editor.Focus()

		if !s.CommandEnabled("bqui.goToDefinition") {
			t.Error("Go to Definition disabled with the editor focused")
		}

		if !s.CommandEnabled("bqui.showHover") {
			t.Error("Show Hover disabled with the editor focused")
		}

		if s.CommandEnabled("bqui.endSession") {
			t.Error("End Session enabled with session mode off")
		}

		s.Workspace.SetSessionMode(true)

		if !s.CommandEnabled("bqui.endSession") {
			t.Error("End Session disabled with session mode on")
		}

		s.Workspace.SetSessionMode(false)
	})
}
