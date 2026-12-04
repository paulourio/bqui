package app

import "github.com/paulourio/bqui/internal/settings"

// LineageEnabled reads [ui.lineage] enabled from the user file's [ui]
// table: whether the Lineage tab and window exist. A missing key gives
// true; an invalid value keeps it and returns a warning, as does an
// unknown key.
func LineageEnabled(ui map[string]any) (on bool, warnings []string) {
	values, warnings := settings.ReadUI(ui, "lineage")
	on, _ = values["enabled"].(bool)

	return on, warnings
}
