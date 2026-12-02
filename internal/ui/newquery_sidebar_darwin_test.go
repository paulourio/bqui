//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// TestNewQuerySidebar pins where each way of making a query leaves the
// sidebar (user, 2026-12-01). Query in New Query (⌘-click) and Open in
// Editor (History's double-click goes through it too) keep the explorer
// shown, so the user can go on picking objects; ⌘N switches to
// Workbooks to show the new query. Each makes one new query, opened, in
// the open query's workbook.
func TestNewQuerySidebar(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	table := app.ObjectInfo{Kind: app.KindTable, Project: "p", Dataset: "d", Name: "t"}

	for _, c := range []struct {
		name, wantName, wantSQL string
		run                     func()
		wantSide                int
	}{
		{"⌘-click (Query in New Query)", "Untitled-", strings.TrimSpace(selectStar(table)), func() { s.QueryInNewQuery(table) }, SidebarExplorer},
		{"Open in Editor", "Query of p.d.v", "select 2", func() { s.OpenSQLInNewQuery("p.d.v", "select 2") }, SidebarExplorer},
		{"⌘N (control)", "Untitled-", "", s.NewQuery, SidebarWorkbooks},
	} {
		base := len(mustQueries(t, lib, qs[0].Workbook))

		var (
			name, sql string
			side      int
		)

		onMain(t, func() {
			s.SelectSidebar(SidebarExplorer)
			c.run()

			q, _ := s.Workspace.CurrentQuery()
			name, sql, side = q.Name, strings.TrimSpace(s.Workspace.Tab().SQL), s.sideTabs.Selected()
		})

		if side != c.wantSide {
			t.Errorf("%s: sidebar %d, want %d", c.name, side, c.wantSide)
		}

		if !strings.HasPrefix(name, c.wantName) || sql != c.wantSQL {
			t.Errorf("%s: opened %q holding %q, want %q… holding %q", c.name, name, sql, c.wantName, c.wantSQL)
		}

		if n := len(mustQueries(t, lib, qs[0].Workbook)); n != base+1 {
			t.Errorf("%s: %d queries in the workbook, want %d", c.name, n, base+1)
		}
	}
}
