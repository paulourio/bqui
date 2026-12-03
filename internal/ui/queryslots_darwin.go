//go:build darwin

package ui

import (
	"strconv"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/store"
)

// openQuerySubmenu is Query ▸ Open Query: one item per slot, each showing
// its ⌘n shortcut. A slot with no query is disabled, and its key beeps.
func (s *Shell) openQuerySubmenu() appkit.MenuItem {
	items := make([]appkit.MenuItem, 0, app.QuerySlots)

	for n := 1; n <= app.QuerySlots; n++ {
		items = append(items, appkit.MenuItem{
			Title:  "Open Query " + strconv.Itoa(n),
			Symbol: strconv.Itoa(n) + ".square",
			ID:     app.QuerySlotCommand(n),
			Run:    func() { s.openQuerySlot(n) },
			Enabled: func() bool {
				_, ok := s.querySlot(n)

				return ok
			},
		})
	}

	return appkit.MenuItem{Title: "Open Query", Symbol: "rectangle.stack", Submenu: &appkit.Menu{Title: "Open Query", Items: items}}
}

// querySlot returns the query in slot n of the open query's workbook, in
// the library's order (the Workbooks tree's). It reads the workbook folder
// rather than the tree, which is built only while its sidebar tab shows
// and ignores the tree's filter. Without an open library query, or when
// the folder cannot be read, there is none; a failed read shows a warning
// in the status bar, once until a read succeeds or the error changes
// (validation asks for all nine slots at a time).
//
// Menu validation calls it for every slot, so it reads the library's
// cached listing (Library.CachedQueries): one stat of the folder when
// nothing changed.
func (s *Shell) querySlot(n int) (store.Query, bool) {
	cur, ok := s.Workspace.CurrentQuery()
	lib := s.Workspace.Library()

	if !ok || lib == nil {
		return store.Query{}, false
	}

	queries, _, err := lib.CachedQueries(cur.Workbook)
	if err != nil {
		if msg := "Can't list workbook “" + cur.Workbook + "” for ⌘1–⌘9: " + err.Error(); msg != s.slotErr {
			s.slotErr = msg
			s.main(func() { s.slotWarning(msg) })
		}

		return store.Query{}, false
	}

	s.slotErr = ""

	return app.QueryInSlot(queries, n)
}

// slotWarning shows a failed Open Query listing in the status bar. It is
// posted after menu validation returns (querySlot defers it with s.main),
// and straight to the bar: unlike warn, it leaves an app error banner in
// Results alone, since the warning is about another thing.
func (s *Shell) slotWarning(msg string) {
	if s.Bar != nil {
		s.Bar.Post(app.NewStatus(app.StatusWarning, msg))
	}
}

// openQuerySlot opens the query in slot n (⌘n) and puts the focus in the
// editor, from whatever view had it. OpenLibraryQuery leaves the focus
// alone on a switch, so that arrow keys keep walking the Workbooks tree.
func (s *Shell) openQuerySlot(n int) {
	if q, ok := s.querySlot(n); ok {
		s.OpenLibraryQuery(q.Path)
		s.Editor.Focus()
	}
}
