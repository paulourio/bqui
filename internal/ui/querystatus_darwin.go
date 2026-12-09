//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/store"
)

// The sidebar's Folders section (and the hidden Workbooks tree) shows
// each query's latest editor run on its row: the running icon while it
// goes, then how it ended until the query is opened, when the row's own
// doc.text comes back. The status is the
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

	if s.statusRuns == nil {
		s.statusRuns = map[int]int{}
	}

	s.statusRuns[id] = qs.Started(path)
	s.queryStatusChanged(path)
}

// queryFinished notes how a query's run ended; a query open in a window
// goes straight back to its own icon (the user is looking at it).
func (s *Shell) queryFinished(snap app.RunSnapshot) {
	s.queryEnded(snap.ID, snap.State)
}

// queryEnded notes how run id of the window ended; the query keeps
// running while another window runs it.
func (s *Shell) queryEnded(id int, state app.RunState) {
	token, ok := s.statusRuns[id]
	if !ok {
		return
	}

	delete(s.statusRuns, id)

	qs := s.queryStatus()

	path, ok := qs.Finished(token, state)
	if !ok {
		return
	}

	for _, w := range s.windows {
		if !w.closed && w.Workspace.DocPath() == path {
			qs.Seen(path)

			break
		}
	}

	s.queryStatusChanged(path)
}

// queryRunsStopped notes every editor run of the window as cancelled
// (the window closes: their last updates never arrive).
func (s *Shell) queryRunsStopped() {
	for id := range s.statusRuns {
		s.queryEnded(id, app.RunCancelled)
	}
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

// queryStatusChanged redraws path's row in every window's sidebar, once
// per turn of the main loop for each.
func (a *App) queryStatusChanged(path string) {
	for _, w := range a.windows {
		if p := w.Workbooks; p != nil {
			p.statusChanged(path)
		}
	}
}

// statusChanged marks path's row, here and in the window's unified
// sidebar, for a redraw on the next turn.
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

			p.s.unified.redrawQuery(path)
		}

		clear(p.statusDirty)
	})
}

// queryCell is a saved query's row in the unified sidebar: the icon and
// tooltip line of its run status, as queryStatusCell gives them.
func (u *UnifiedSidebar) queryCell(n sidebarNode) appkit.OutlineCell {
	sym, tip := "doc.text", ""
	if path, ok := savedQueryPath(n); ok {
		sym, tip = u.s.queryStatusCell(path)
	}

	return appkit.OutlineCell{Title: n.title, Symbol: sym, ToolTip: n.detail + tip}
}

// redrawQuery redraws the row of the saved query at path when the
// sidebar shows it; a no-op before the sidebar exists.
func (u *UnifiedSidebar) redrawQuery(path string) {
	if u == nil {
		return
	}

	for _, p := range []string{path, store.CanonicalPath(path)} {
		if id, ok := u.ids["query:"+p]; ok {
			if _, shown := u.nodes[id]; shown {
				u.Outline.RedrawItem(id)

				return
			}
		}
	}
}

// dropLeftStatuses forgets the finished statuses of queries the tree no
// longer lists (moved to the Trash, renamed outside bqui).
func (p *WorkbooksPane) dropLeftStatuses() {
	if qs := p.s.queryStatus(); qs != nil && p.filter == "" {
		qs.Keep(func(path string) bool { _, ok := p.ids[path]; return ok })
	}
}

// SidebarQuerySymbol is the icon the sidebar's row of the saved query at
// path shows on screen, its folders unfolded ("" without a row; smoke
// checks).
func (s *Shell) SidebarQuerySymbol(path string) string {
	id, ok := s.SidebarRowForPath(path)
	if !ok {
		return ""
	}

	sym, _ := s.unified.Outline.ShownSymbol(id)

	return sym
}
