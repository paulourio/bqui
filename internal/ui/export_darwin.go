//go:build darwin

package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/export"
)

// exportSourceFunc returns what to export, the file name to suggest and,
// for the results, how much of the result the export covers (nil for a
// table, which exports whole).
type exportSourceFunc func() (app.ExportSource, string, *app.Coverage)

// saveFile asks where to save an export (smoke checks replace it).
var saveFile = appkit.SaveFile

// SetSaveFile replaces the save panel of exports (smoke checks); nil
// restores it.
func SetSaveFile(fn func(title, name string) (string, bool)) {
	if fn == nil {
		fn = appkit.SaveFile
	}

	saveFile = fn
}

// resultsExportMenu is an Export Results submenu: a pick also becomes the
// Export as button's format.
func (s *Shell) resultsExportMenu() appkit.MenuItem {
	it := s.exportMenu("Export Results", s.resultsExportSource, s.pickExportFormat)
	it.ID = app.MenuExportResults // its items follow the results-window gate

	return it
}

// pickExportFormat records an Export Results pick for the Export as
// button.
func (s *Shell) pickExportFormat(c app.ExportChoice) {
	if st := s.savedState(); st != nil {
		st.SetExportFormat(c.ID)
	}

	s.Results.SyncExportButton()
}

// exportAsChoice is the Export as button's format: the last pick, or CSV;
// CSV also stands in for a columnar pick the result cannot take (no
// Storage table), and the pick stays.
func (s *Shell) exportAsChoice() app.ExportChoice {
	c := app.ExportChoices[0]

	if st := s.savedState(); st != nil {
		if picked, ok := app.ExportChoiceByID(st.ExportFormat()); ok {
			c = picked
		}
	}

	if c.Format.Columnar() {
		if src, _, _ := s.resultsExportSource(); src.Table == nil {
			c = app.ExportChoices[0]
		}
	}

	return c
}

// savedState is the app's saved state (nil for a shell built on its own
// in tests).
func (s *Shell) savedState() *app.State {
	if s.App == nil {
		return nil
	}

	return s.State
}

// exportAs is the Export as button: its title and action.
func (s *Shell) exportAs() (string, func()) {
	c := s.exportAsChoice()

	return "Export as " + c.Label + "…", func() { s.exportWith(c, s.resultsExportSource) }
}

// exportWith asks where to save, then exports src in c.
func (s *Shell) exportWith(c app.ExportChoice, src exportSourceFunc) {
	source, name, cov := src()
	if source.Table == nil && source.Grid == nil && source.Run == nil {
		s.status("Nothing to export yet.")

		return
	}

	if path, ok := saveFile("Export "+c.Format.String(), name+"."+c.Format.Ext()); ok {
		s.ExportTo(source, path, c.Format, c.Opts, cov)
	}
}

// exportMenu builds an Export submenu for a source; columnar formats are
// offered only when the Storage Read API can serve the source. pick, when
// set, hears which entry was chosen.
func (s *Shell) exportMenu(title string, src exportSourceFunc, pick func(app.ExportChoice)) appkit.MenuItem {
	items := make([]appkit.MenuItem, 0, len(app.ExportChoices))

	for _, c := range app.ExportChoices {
		if c.Format.Columnar() && s.opts.Storage == nil {
			continue
		}

		items = append(items, appkit.MenuItem{Title: c.Label + "…", Run: func() {
			if pick != nil {
				pick(c)
			}

			s.exportWith(c, src)
		}})
	}

	return appkit.MenuItem{Title: title, Symbol: "square.and.arrow.up", Submenu: &appkit.Menu{Title: title, Items: items}}
}

// resultsExportSource exports the current results (full destination table
// when available, else the loaded grid, held until the export ends).
func (s *Shell) resultsExportSource() (app.ExportSource, string, *app.Coverage) {
	src, name, cov := app.RunExportSource(s.Results.Current(), s.opts.Storage != nil)

	return src, name, &cov
}

// tableExportSource exports a whole table from the explorer.
func tableExportSource(info app.ObjectInfo) exportSourceFunc {
	return func() (app.ExportSource, string, *app.Coverage) {
		ref := info.ObjectRef()

		return app.ExportSource{Table: &ref}, info.ObjectRef().Table, nil
	}
}

// ExportTo runs an export and reports progress in the status bar. cov,
// for an export of the results, is how much of the result it covers: a
// finished export of a sample says so in its status and in the results'
// sample note (nil leaves the note alone).
func (s *Shell) ExportTo(src app.ExportSource, path string, f export.Format, opts export.Options, cov *app.Coverage) {
	s.runExport(src, path, f, opts, cov, func(p app.ExportProgress) string {
		return exportText("✓ Exported to "+path, p)
	})
}

// runExport is ExportTo with the status of a finished export: done runs
// once the file is complete and returns the status text, which gets the
// truncation and sample suffixes.
func (s *Shell) runExport(src app.ExportSource, path string, f export.Format, opts export.Options, cov *app.Coverage,
	done func(app.ExportProgress) string,
) {
	if s.exportCancel != nil {
		s.exportCancel()
	}

	s.exportSeq++
	seq := s.exportSeq
	shownRun := s.Results.Current()

	name := filepath.Base(path)
	s.progress("Exporting " + name + "…")

	s.exportCancel = s.Runner.Export(src, path, f, opts, func(p app.ExportProgress) {
		if seq != s.exportSeq {
			return
		}

		s.lastExport = p

		switch {
		case !p.Done:
			s.progress(exportText("Exporting "+name+"…", p))
		case p.Cancelled:
			s.exportCancel = nil
			s.syncControls()
			s.status("Export cancelled.")
		case errors.Is(p.Err, app.ErrResultsClosed):
			s.exportCancel = nil
			s.syncControls()
			s.failText("Export failed: the results were discarded; run the query again.")
		case errors.Is(p.Err, app.ErrNoColumns):
			s.exportCancel = nil
			s.status("Nothing to export: the table has no columns.")
		case p.Err != nil:
			s.exportCancel = nil
			s.syncControls()
			s.fail("Export failed", p.Err)
		default:
			s.exportCancel = nil
			s.syncControls()
			s.status(done(p) + exportCutSuffix(p) + exportSampleSuffix(name, cov))
			if cov != nil && s.Results.Current() == shownRun && (src.Run == nil || src.Run == shownRun) {
				s.Results.sample.follow(name+" holds", cov)
			}
		}
	})
	s.syncControls()
}

// exportCutSuffix is the status suffix of an export a format limit ended
// early ("" otherwise).
func exportCutSuffix(p app.ExportProgress) string {
	if sf, ok := errors.AsType[*export.SheetFullError](p.Truncated); ok {
		return " · stopped at " + sf.Limit
	}

	if p.Truncated != nil {
		return " · stopped early: " + p.Truncated.Error()
	}

	return ""
}

// exportSampleSuffix is the status suffix of a finished export of a
// sample of the result ("" when it holds every row or is not of the
// results).
func exportSampleSuffix(name string, cov *app.Coverage) string {
	if cov == nil {
		return ""
	}

	if note := app.SampleNote(name+" holds", *cov); note != "" {
		return " · " + note
	}

	return ""
}

// LastExport returns the most recent export progress (smoke checks).
func (s *Shell) LastExport() app.ExportProgress { return s.lastExport }

func exportText(prefix string, p app.ExportProgress) string {
	parts := []string{prefix, app.CountInt(p.Rows)}

	if !p.Done && p.EstRows > 0 {
		parts[1] += " of ~" + app.CountInt(p.EstRows)
	}

	parts[1] += " rows"
	parts = append(parts, app.Bytes(p.Bytes)+" written", seconds(p.Elapsed))

	if p.ScannedEst > 0 {
		parts = append(parts, fmt.Sprintf("~%s read (≈$%.2f Storage Read API)", app.Bytes(p.ScannedEst), app.StorageReadUSD(p.ScannedEst)))
	}

	return strings.Join(parts, " · ")
}
