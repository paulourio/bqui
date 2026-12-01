package app

import "github.com/paulourio/bqui/internal/export"

// ExportChoice is one way to export results: the entries of the Export
// Results submenus and of the Export as button, in that order.
type ExportChoice struct {
	ID     string // saved as the last pick (store.Layout.ExportFormat)
	Label  string // "Export as <Label>…", and the menu title with "…"
	Format export.Format
	Opts   export.Options
}

// ExportChoices lists the export formats; the first is the default.
var ExportChoices = []ExportChoice{
	{ID: "csv", Label: "CSV", Format: export.CSV},
	{ID: "csv-json", Label: "CSV with JSON Cells", Format: export.CSV, Opts: export.Options{CSVNesting: export.CSVJSONCells}},
	{ID: "ndjson", Label: "NDJSON", Format: export.NDJSON},
	{ID: "parquet", Label: "Parquet", Format: export.Parquet},
}

// ExportChoiceByID returns the choice id names, or false.
func ExportChoiceByID(id string) (ExportChoice, bool) {
	for _, c := range ExportChoices {
		if c.ID == id {
			return c, true
		}
	}

	return ExportChoice{}, false
}

// ExportFormat returns the last export format picked from an Export
// Results menu, by ID; "" before any pick or for an ID no choice has.
func (s *State) ExportFormat() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := ExportChoiceByID(s.layout.ExportFormat); ok {
		return s.layout.ExportFormat
	}

	return ""
}

// SetExportFormat records the export format picked last (an
// ExportChoices ID; others are ignored) and schedules a write. Every
// window shares it.
func (s *State) SetExportFormat(id string) {
	if _, ok := ExportChoiceByID(id); !ok {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.layout.ExportFormat != id {
		s.layout.ExportFormat = id
		s.scheduleLocked()
	}
}
