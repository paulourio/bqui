package app

import (
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/theme"
)

// UIFontSize reads [ui.appearance] font_size from the user file's [ui]
// table: the interface font size in points. A missing key gives
// theme.DefaultUIFontSize; an invalid value keeps it and returns a warning,
// as does an unknown key.
func UIFontSize(ui map[string]any) (size float64, warnings []string) {
	values, warnings := settings.ReadUI(ui, "appearance")

	n, ok := values["font_size"].(int)
	if !ok {
		return theme.DefaultUIFontSize, warnings
	}

	return float64(n), warnings
}

// FontFamilies reads [ui.editor] and [ui.results] font_family from the user
// file's [ui] table: the families the editor and the results draw in, ""
// for the defaults (Fira Code; the system's grid fonts). An invalid value
// reads as "". The tables' warnings come with EditorOptions and
// SpillLimit, which read the same tables.
func FontFamilies(ui map[string]any) (editor, results string) {
	ed, _ := settings.ReadUI(ui, "editor")
	res, _ := settings.ReadUI(ui, "results")
	editor, _ = ed["font_family"].(string)
	results, _ = res["font_family"].(string)

	return editor, results
}
