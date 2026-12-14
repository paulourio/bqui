package app

import (
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/vimnav"
)

// DefaultHintChars is the default home-row alphabet for Vimium hint badges.
const DefaultHintChars = vimnav.DefaultHintChars

// VimConfig holds the resolved [ui.vim] settings.
type VimConfig struct {
	Editor     bool   `json:"editor"`
	Navigation bool   `json:"navigation"`
	HintChars  string `json:"hintChars"`
}

// VimSettings reads [ui.vim] from the user file's [ui] table, returning
// defaults for missing or invalid keys along with any warnings.
func VimSettings(ui map[string]any) (VimConfig, []string) {
	v, warnings := settings.ReadUI(ui, "vim")
	ed, _ := v["editor"].(bool)
	nav, _ := v["navigation"].(bool)
	chars, _ := v["hint_chars"].(string)

	if chars == "" {
		chars = DefaultHintChars
	}

	return VimConfig{Editor: ed, Navigation: nav, HintChars: chars}, warnings
}
