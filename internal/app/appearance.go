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
