//go:build darwin

package ui

import "github.com/paulourio/bqui/internal/app"

// openSQLShowsWorkbooks is whether Open in Editor switches the sidebar to
// Workbooks after it opens the new query. It leaves it as it is (decided
// 2026-12-01), as ⌘-click's Query in New Query does; ⌘N switches.
const openSQLShowsWorkbooks = false

// OpenSQLInNewQuery opens sql (a job's or an object's whole SQL) in a new
// query "Query of <owner>" in the workbook ⌘N would use, or in a new
// workbook when there is none. Past app.CheckQuerySQL's bound (the 16 MiB
// query file limit less its header) it only says so and creates nothing.
func (s *Shell) OpenSQLInNewQuery(owner, sql string) {
	sql, err := app.CheckQuerySQL(sql)
	if err != nil {
		s.fail("Open in Editor", err)

		return
	}

	if s.Workspace.Library() == nil {
		s.failText("Open in Editor: no query library")

		return
	}

	var then func()
	if openSQLShowsWorkbooks {
		then = func() { s.SelectSidebar(SidebarWorkbooks) }
	}

	s.createQuery(s.Workbooks.SelectedWorkbook(), app.QueryOfName(owner), sql, "Open in Editor", then)
}

// OpenRowInEditor opens History row i's SQL as a double-click does (smoke
// checks).
func (p *HistoryPane) OpenRowInEditor(i int) { p.openInEditor(i) }
