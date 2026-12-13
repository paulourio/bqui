//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/store"
)

func rowMenuItem(items []appkit.MenuItem, prefix string) (appkit.MenuItem, bool) {
	for _, it := range items {
		if strings.HasPrefix(it.Title, prefix) {
			return it, true
		}
	}

	return appkit.MenuItem{}, false
}

// A Runs context menu acts on the run its row showed when it opened, even
// after a reload put another run above it; once the run is gone it does
// nothing. It used to act on whatever run then sat at the row's index.
func TestRunsMenuActsOnTheRunItOpenedOn(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	opened := store.Run{ID: 1, SQL: "SELECT 'opened'"}
	above := store.Run{ID: 2, SQL: "SELECT 'inserted above'"}

	onMain(t, func() {
		s.Runs.runs = []store.Run{opened}

		item, ok := rowMenuItem(s.Runs.menu(0, ""), "Run Again")
		if !ok {
			t.Error("no Run Again item")

			return
		}

		s.Runs.runs = []store.Run{above, opened} // a reload while the menu was open
		item.Run()

		cur := s.Results.Current()
		if cur == nil || cur.Snapshot().SQL != opened.SQL {
			t.Errorf("Run Again ran %v, want %q", cur, opened.SQL)
		}

		s.Stop()

		// Control: the run left the list; the item does nothing.
		s.Runs.runs = []store.Run{above}
		blocked := s.BlockedRuns()
		item.Run()

		if now := s.Results.Current(); now != cur || s.BlockedRuns() != blocked {
			t.Errorf("Run Again on a run the list dropped started %v (blocked %d → %d)", now, blocked, s.BlockedRuns())
		}
	})
}

// A Diagnostics context menu goes to the problem it opened on after new
// problems are listed above it, and does nothing once it is gone.
func TestDiagnosticsMenuGoesToTheProblemItOpenedOn(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	first := editor.Diagnostic{Severity: editor.SeverityError, Line: 10, Column: 4, Code: "catalog", Source: "bqls", Message: "Unrecognized name: a"}
	opened := editor.Diagnostic{Severity: editor.SeverityWarning, Line: 18, Column: 6, Code: "BQP001", Source: "bqls", Message: "Table requires a partition filter"}
	above := editor.Diagnostic{Severity: editor.SeverityError, Line: 2, Column: 1, Code: "syntax", Source: "bqls", Message: "Syntax error"}

	list := func(ds ...editor.Diagnostic) editor.DiagnosticList {
		return editor.DiagnosticList{URI: "file:///bqui/tab-1.sql", Total: len(ds), Diagnostics: ds}
	}

	onMain(t, func() {
		s.ApplyDiagnostics(list(first, opened))

		item, ok := rowMenuItem(s.Diags.Menu(1), "Go to Line")
		if !ok {
			t.Error("no Go to Line item")

			return
		}

		s.ApplyDiagnostics(list(above, first, opened))
		item.Run()

		if ln, col := s.Editor.LastGoTo(); ln != 18 || col != 6 {
			t.Errorf("Go to Line went to %d:%d, want the problem it opened on, 18:6", ln, col)
		}

		// Control: the problem is gone; the item leaves the cursor alone.
		s.Diags.GoToRow(0)
		s.ApplyDiagnostics(list(above, first))
		item.Run()

		if ln, col := s.Editor.LastGoTo(); ln != 2 || col != 1 {
			t.Errorf("Go to Line on a dropped problem went to %d:%d, want no move (2:1)", ln, col)
		}
	})
}
