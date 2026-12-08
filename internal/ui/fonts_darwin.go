//go:build darwin

package ui

import (
	"fmt"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/settings"
)

// Font families, [ui.editor] and [ui.results] font_family in the user file.
// The editor gets the family's name with its other options (the page falls
// back to Fira Code); the App resolves the results' family once per reread
// and gives it to every window's results grid, JSON view, table preview and
// row inspector values, and to the results windows. The Settings window's
// lists come from a scan of the installed families
// (appkit.ScanFontFamilies), started after the first window opens and again
// whenever Settings opens.

// appFonts is the resolved font_family of the user file.
type appFonts struct {
	// results is the results' family: "" when unset or not installed.
	results string
	// warnings name the families bqui cannot use as asked.
	warnings []string
}

// applyFontFamilies rereads the font families and, when the results'
// family changed, redraws every window's results in it.
func (a *App) applyFontFamilies() {
	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return // the windows report the broken file
	}

	old := a.fonts.results
	a.fonts = resolveFonts(app.FontFamilies(cfg.UI))

	if a.fonts.results == old {
		return
	}

	for _, s := range a.windows {
		s.applyZoomPane(app.ZoomResults)
		s.applyZoomPane(app.ZoomPreview)
		s.Inspector.rows.setFontFamily(a.fonts.results)
	}

	for _, w := range a.results {
		w.applyZoom()
		w.drawer.rows.setFontFamily(a.fonts.results)
	}

	for _, w := range a.inspectors {
		w.applyZoom()
		w.drawer.rows.setFontFamily(a.fonts.results)
	}
}

// resolveFonts checks the named families: a results family that is not
// installed falls back to the system's fonts, and one whose digits vary is
// kept with a warning; an editor family that is not installed gets a
// warning (the page falls back by itself).
func resolveFonts(editor, results string) appFonts {
	var f appFonts

	if editor != "" && !appkit.FontInstalled(editor) {
		f.warnings = append(f.warnings, fmt.Sprintf(
			"[ui.editor] font_family: %q is not installed; the editor uses Fira Code", editor))
	}

	if results == "" {
		return f
	}

	installed, fixed := appkit.GridFontStatus(results)
	if !installed && appkit.FontInstalled(results) {
		// Installed since its fonts were cached: build them again.
		appkit.RefreshGridFonts()
		installed, fixed = appkit.GridFontStatus(results)
	}

	switch {
	case !installed:
		f.warnings = append(f.warnings, fmt.Sprintf(
			"[ui.results] font_family: %q is not installed; the results use the system font", results))
	case !fixed:
		f.results = results
		f.warnings = append(f.warnings, fmt.Sprintf(
			"[ui.results] font_family: %q has digits of varying widths, so numbers may not line up", results))
	default:
		f.results = results
	}

	return f
}

// setUpFontLists gives the Settings window's font pickers their lists and
// starts the first scan of the installed families.
func (a *App) setUpFontLists() {
	settings.SetFontFamilies(
		func() []string { return familyNames(func(f appkit.FontFamily) bool { return f.Monospaced }) },
		func() []string { return familyNames(func(f appkit.FontFamily) bool { return f.FixedDigits }) },
	)

	a.scanFontFamilies()
}

// scanFontFamilies lists the installed families again and then refreshes
// an open Settings window's font pickers (only them: see
// refreshFontPickers).
func (a *App) scanFontFamilies() {
	appkit.ScanFontFamilies(func([]appkit.FontFamily) {
		if a.prefs != nil {
			a.prefs.refreshFontPickers()
		}
	})
}

// familyNames is the names of the last scan's families that keep says to
// (none before the first scan ends).
func familyNames(keep func(appkit.FontFamily) bool) []string {
	list, _ := appkit.FontFamilies()
	out := make([]string, 0, len(list))

	for _, f := range list {
		if keep(f) {
			out = append(out, f.Name)
		}
	}

	return out
}
