//go:build darwin

package ui

import "github.com/paulourio/bqui/internal/app"

// readLineageOn reads [ui.lineage] enabled from the user file; a file
// that does not load keeps the default, on (each window reports it).
func (a *App) readLineageOn() bool {
	if a.opts.Config == nil {
		return true
	}

	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return true
	}

	on, _ := app.LineageEnabled(cfg.UI)

	return on
}
