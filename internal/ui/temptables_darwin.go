//go:build darwin

package ui

import (
	"context"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// tempLookupTimeout bounds one temp table lookup: reading the last run and up
// to app.MaxChildJobs of its child jobs.
const tempLookupTimeout = 30 * time.Second

// goToTemp moves the editor to the statement that creates a temp table
// (the last statement for the result) and focuses it.
func (p *WorkbooksPane) goToTemp(r app.TempRef) {
	if p.s.Editor != nil {
		p.s.Editor.GoTo(r.Line, r.Column)
	}
}

// tempMenu is the context menu of a temp table or the result.
func (p *WorkbooksPane) tempMenu(r app.TempRef) []appkit.MenuItem {
	items := []appkit.MenuItem{
		{Title: "Show Schema", Symbol: "list.bullet.rectangle", Run: func() { p.showTempSchema(r) }},
		{Title: "Preview", Symbol: "eye", Run: func() { p.previewTemp(r) }},
		{Title: "Go to Statement", Symbol: "arrow.right.to.line", Run: func() { p.goToTemp(r) }},
	}

	if !r.Result() {
		name := r.Name
		items = append(items, appkit.MenuItem{Title: "Copy Name", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(name) }})
	}

	return items
}

// previewTemp finds the table the open query's last run left for r and
// previews it in the inspector (Shell.Preview).
func (p *WorkbooksPane) previewTemp(r app.TempRef) {
	p.lookupTemp(r, func(what string, info app.ObjectInfo) {
		p.s.status("Previewing " + what + " from the last run: " + info.FullID())
		p.s.Preview(info)
	})
}

// showTempSchema finds the table the open query's last run left for r and
// shows its schema in the inspector (Shell.ShowSchema).
func (p *WorkbooksPane) showTempSchema(r app.TempRef) {
	p.lookupTemp(r, func(what string, info app.ObjectInfo) {
		p.s.status("Showing schema of " + what + " from the last run: " + info.FullID())
		p.s.ShowSchema(info)
	})
}

// lookupTemp finds the table the open query's last run left for r and
// passes it to open on the main thread. The lookup runs off the main
// thread; a newer lookup drops an older one's answer.
func (p *WorkbooksPane) lookupTemp(r app.TempRef, open func(what string, info app.ObjectInfo)) {
	s := p.s
	if s.opts.Jobs == nil {
		s.warn(app.TempLookupMessage(r.Name, app.ErrTempNoRun))

		return
	}

	p.tables.lookups++
	gen := p.tables.lookups

	what := r.Name
	if r.Result() {
		what = "the result"
	}

	s.progress("Finding " + what + " in the last run…")

	ws := s.workspace()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tempLookupTimeout)
		defer cancel()

		runs, _, err := ws.FileRuns(ctx, "")

		var info app.ObjectInfo

		if err == nil {
			job, jerr := app.TempRunJob(runs)
			if err = jerr; err == nil {
				t, ferr := app.FindTempTable(ctx, s.opts.Jobs, job, r.Name)
				err = ferr
				info = app.ObjectInfo{Kind: app.KindTable, Project: t.Project, Dataset: t.Dataset, Name: t.Table}
			}
		}

		s.main(func() {
			if gen != p.tables.lookups {
				return
			}

			if err != nil {
				s.warn(app.TempLookupMessage(r.Name, err))

				return
			}

			open(what, info)
		})
	}()
}
