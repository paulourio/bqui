//go:build darwin

package ui

import (
	"math"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// The interface font size, [ui.appearance] font_size in the user file. It
// is read before the first window opens, so launch builds every view at
// that size, and again whenever the user settings are reread; a change
// then moves every open window live. The editor and the grids follow it
// through the theme (theme.Fonts.Editor and Grid), keeping each pane's zoom
// offset. Warnings are logged by each window's applyUserSettings.

// applyAppearance applies the user’s app icon, row colors and interface font size.
func (a *App) applyAppearance() {
	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		a.applyAppIcon(appicon.Auto)

		return // the window reports the broken file
	}

	appearance, _ := app.ReadAppearance(cfg.UI)
	a.applyAppIcon(appearance.Icon)
	appkit.SetZebraRows(appearance.ZebraRows)

	old := appkit.UIFontSize()

	if !appkit.SetUIFontSize(appearance.FontSize) || len(a.windows) == 0 {
		return
	}

	rescaleWindows(a.windows, old)

	for _, w := range a.results {
		w.panes.Results.rescaleUI()
		if w.pick != nil && w.pick.list != nil {
			w.pick.list.rescaleUI()
		}
	}

	for _, w := range a.inspectors {
		for _, grid := range w.pane.dataPanes() {
			grid.rescaleUI()
		}
	}

	if a.prefs != nil {
		a.prefs.rescaleUI(appkit.UIFontSize() / old)
	}

	if a.Theme != nil {
		a.ApplyTheme(a.Theme.Name) // the editor and the grids, at their zoom
	}
}

// rescaleWindows moves every window from the interface size old to the
// current one: the views appkit.RescaleWindows reaches, then what each
// main window sizes itself.
func rescaleWindows(windows []*Shell, old float64) {
	appkit.RescaleWindows(old)

	for _, s := range windows {
		s.rescaleUI()
	}
}

// rescaleUI resizes the window's fixed-height bars, the usage and health
// segments and the Export as button to the interface size;
// appkit.RescaleWindows has resized their text.
func (s *Shell) rescaleUI() {
	objc.Msg(s.Bar.height, "setConstant:", math.Ceil(appkit.UISize(statusBarHeight)))

	s.fitBottomTabs(true)
	objc.Msg(s.tabs.View, "sizeToFit")
	objc.Msg(s.tabHeight, "setConstant:", objc.Send[appkit.Size](s.tabs.View, "fittingSize").Height)
	s.fitSidebarMin()
	s.usageBar.rescaleUI()
	s.healthBar.rescaleUI()
	s.Results.rescaleUI()
	if s.pick != nil && s.pick.list != nil {
		s.pick.list.rescaleUI()
	}
}

// rescaleUI resizes the Settings rows built so far: the lists keep them
// outside the window's view tree while they are scrolled out of sight.
func (p *prefsWindow) rescaleUI(ratio float64) {
	for _, v := range []objc.ID{p.macCell, p.agentsCell} {
		appkit.RescaleView(v, ratio)
	}

	if p.macCell == objc.Nil {
		appkit.RescaleView(p.mac, ratio)
	}

	if p.agentsCell == objc.Nil {
		appkit.RescaleView(p.agents, ratio)
	}

	for _, pn := range p.panes {
		if pn == nil {
			continue
		}

		for _, row := range pn.rows {
			appkit.RescaleView(row.cell, ratio)
		}

		for _, h := range pn.headers {
			appkit.RescaleView(h, ratio)
		}

		pn.list.RefreshHeights()
	}
}
