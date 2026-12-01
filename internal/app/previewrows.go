package app

import "github.com/paulourio/bqui/internal/settings"

// PreviewRows reads [ui.preview] rows from the user file's [ui] table:
// how many rows a table or view preview shows. A missing or invalid value
// gives results.DefaultPreviewRows, with a warning for an invalid one.
func PreviewRows(ui map[string]any) (rows int, warnings []string) {
	values, warnings := settings.ReadUI(ui, "preview")
	rows, _ = values["rows"].(int)

	return rows, warnings
}
