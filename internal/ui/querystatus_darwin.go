//go:build darwin

package ui

import "github.com/paulourio/bqui/internal/app"

// The Workbooks tree shows each query's latest editor run on its row: the
// running icon while it goes, then how it ended until the query is
// opened, when the row's own doc.text comes back. The status is the
// App's (every window shows it); runs that are not the editor's
// (previews, reopened jobs) leave it alone.

// queryStatus is the App's table (nil while the Shell is built alone, in
// tests).
func (s *Shell) queryStatus() *app.QueryStatus {
	if s.App == nil {
		return nil
	}

	return s.App.queryStatus
}

// queryStarted notes an editor run of the library query at path.
func (s *Shell) queryStarted(id int, path string) {
	qs := s.queryStatus()
	if qs == nil || path == "" || s.Workspace.Library() == nil {
		return
	}

	if _, ok := s.Workspace.Library().Find(path); !ok {
		return
	}

	if s.statusPaths == nil {
		s.statusPaths = map[int]string{}
	}

	s.statusPaths[id] = path
	qs.Started(path)
	s.queryStatusChanged(path)
}

// queryFinished notes how a query's run ended; a query open in a window
// goes straight back to its own icon (the user is looking at it).
func (s *Shell) queryFinished(snap app.RunSnapshot) {
	path, ok := s.statusPaths[snap.ID]
	if !ok {
		return
	}

	delete(s.statusPaths, snap.ID)

	qs := s.queryStatus()
	qs.Finished(path, snap.State)

	for _, w := range s.windows {
		if w.Workspace.DocPath() == path {
			qs.Seen(path)

			break
		}
	}

	s.queryStatusChanged(path)
}

// querySeen notes that the query at path was opened.
func (s *Shell) querySeen(path string) {
	if qs := s.queryStatus(); qs != nil && path != "" {
		if st, _ := qs.State(path); st != app.QueryIdle && st != app.QueryRunning {
			qs.Seen(path)
			s.queryStatusChanged(path)
		}
	}
}

// queryStatusCell is a query row's icon and the tooltip line its status
// adds.
func (s *Shell) queryStatusCell(path string) (symbol, tip string) {
	qs := s.queryStatus()
	if qs == nil {
		return "doc.text", ""
	}

	st, at := qs.State(path)
	if st == app.QueryIdle {
		return "doc.text", ""
	}

	return queryStateSymbol(st), "\n" + app.QueryStatusTip(st, at)
}

func queryStateSymbol(st app.QueryState) string {
	switch st {
	case app.QueryRunning:
		return "circle.dotted"
	case app.QueryDone:
		return "checkmark.circle"
	case app.QueryFailed:
		return "xmark.octagon"
	case app.QueryCancelled:
		return "slash.circle"
	case app.QueryIdle:
	}

	return "doc.text"
}

// queryStatusChanged redraws path's row in every window, once per turn of
// the main loop for each.
func (a *App) queryStatusChanged(path string) {
	for _, w := range a.windows {
		if p := w.Workbooks; p != nil {
			p.statusChanged(path)
		}
	}
}

// statusChanged marks path's row for a redraw on the next turn.
func (p *WorkbooksPane) statusChanged(path string) {
	if p.statusDirty == nil {
		p.statusDirty = map[string]bool{}
	}

	p.statusDirty[path] = true

	if p.statusQueued {
		return
	}

	p.statusQueued = true
	p.s.main(func() {
		p.statusQueued = false

		for path := range p.statusDirty {
			if id, ok := p.ID(path); ok {
				p.Outline.RedrawItem(id)
			}
		}

		clear(p.statusDirty)
	})
}

// dropLeftStatuses forgets the finished statuses of queries the tree no
// longer lists (moved to the Trash, renamed outside bqui).
func (p *WorkbooksPane) dropLeftStatuses() {
	if qs := p.s.queryStatus(); qs != nil && p.filter == "" {
		qs.Keep(func(path string) bool { _, ok := p.ids[path]; return ok })
	}
}

// QuerySymbol is the icon of the query row at path (smoke checks).
func (p *WorkbooksPane) QuerySymbol(path string) string {
	id, ok := p.ID(path)
	if !ok {
		return ""
	}

	return workbooksSource{p}.Cell(id).Symbol
}
