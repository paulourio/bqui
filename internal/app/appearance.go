package app

import "github.com/paulourio/bqui/internal/settings"

// Appearance contains the user settings for native interface elements.
type Appearance struct {
	FontSize  float64
	ZebraRows bool
	Icon      string
}

// ReadAppearance reads [ui.appearance], using schema defaults for missing
// or invalid values.
func ReadAppearance(ui map[string]any) (Appearance, []string) {
	values, warnings := settings.ReadUI(ui, "appearance")
	size, _ := values["font_size"].(int)
	zebra, _ := values["zebra_rows"].(bool)
	icon, _ := values["icon"].(string)

	return Appearance{FontSize: float64(size), ZebraRows: zebra, Icon: icon}, warnings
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
