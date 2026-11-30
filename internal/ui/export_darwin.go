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

// exportChoice is one entry of the Export submenu.
type exportChoice struct {
	title  string
	format export.Format
	opts   export.Options
}

var exportChoices = []exportChoice{
	{"CSV…", export.CSV, export.Options{}},
	{"CSV with JSON Cells…", export.CSV, export.Options{CSVNesting: export.CSVJSONCells}},
	{"NDJSON…", export.NDJSON, export.Options{}},
	{"Parquet…", export.Parquet, export.Options{}},
}

// exportSourceFunc returns what to export, the file name to suggest and,
// for the results, how much of the result the export covers (nil for a
// table, which exports whole).
type exportSourceFunc func() (app.ExportSource, string, *app.Coverage)

// exportMenu builds an Export submenu for a source; columnar formats are
// offered only when the Storage Read API can serve the source.
func (s *Shell) exportMenu(title string, src exportSourceFunc) appkit.MenuItem {
	items := make([]appkit.MenuItem, 0, len(exportChoices))

	for _, c := range exportChoices {
		if c.format.Columnar() && s.opts.Storage == nil {
			continue
		}

		items = append(items, appkit.MenuItem{Title: c.title, Run: func() {
			source, name, cov := src()
			if source.Table == nil && source.Grid == nil && source.Run == nil {
				s.status("Nothing to export yet.")

				return
			}

			path, ok := appkit.SaveFile("Export "+c.format.String(), name+"."+c.format.Ext())
			if ok {
				s.ExportTo(source, path, c.format, c.opts, cov)
			}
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
	if s.exportCancel != nil {
		s.exportCancel()
	}

	name := filepath.Base(path)
	s.progress("Exporting " + name + "…")

	s.exportCancel = s.Runner.Export(src, path, f, opts, func(p app.ExportProgress) {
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
			s.status("✕ Export failed: the results were discarded; run the query again.")
		case errors.Is(p.Err, app.ErrNoColumns):
			s.exportCancel = nil
			s.status("Nothing to export: the table has no columns.")
		case p.Err != nil:
			s.exportCancel = nil
			s.syncControls()
			s.status("✕ Export failed: " + p.Err.Error())
		default:
			s.exportCancel = nil
			s.syncControls()
			s.status(exportText("✓ Exported to "+path, p) + exportSampleSuffix(name, cov))
			s.Results.sample.follow(name+" holds", cov)
		}
	})
	s.syncControls()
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
