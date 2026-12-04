//go:build darwin

package ui

import (
	"time"

	"github.com/paulourio/bqui/internal/app"
)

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

// applyLineage follows [ui.lineage] enabled after the user file changed:
// switched off, every window loses its Lineage tab, View menu item and
// window, and forgets what it built; switched on, the tab comes back
// after Chart. The ⌃⌘ digits follow the tabs, so the keymap reloads.
func (a *App) applyLineage() { a.setLineageOn(a.readLineageOn()) }

// setLineageOn applies the switch's value (applyLineage).
func (a *App) setLineageOn(on bool) {
	if on == a.lineageOn {
		return
	}

	a.lineageOn = on

	for _, s := range a.windows {
		s.setLineageTab(on)
	}

	a.RebuildMenus()

	if len(a.windows) > 0 {
		a.windows[0].reloadKeybindings()
	}
}

// setLineageTab adds or removes the Lineage segment, keeping the
// selected tab by ID (Results when Lineage itself goes).
func (s *Shell) setLineageTab(on bool) {
	sel := s.SelectedTab()
	if !on && sel == TabLineage {
		sel = TabResults
	}

	s.lineage.setEnabled(on) // builds or drops the tab's pane

	s.tabOrder = bottomTabOrder(on)
	s.tabs.SetLabels(labelsOf(s.tabOrder, bottomTabLabels))
	s.tabs.SetFont(bottomTabFontSize)
	s.fitBottomTabs(true)

	for _, i := range []int{TabPlan, TabGraph, TabJob} {
		s.tabs.SetEnabled(segOf(s.tabOrder, i), s.tabEnabled(i))
	}

	s.SelectTab(sel)
}

// SetLineageOn switches lineage on or off as saving the user file does
// (smoke checks).
func (s *Shell) SetLineageOn(on bool) { s.setLineageOn(on) }

// SetLineageStaleDelay sets how long a broken build waits before the
// graph turns grey (smoke checks; 2 s otherwise).
func (s *Shell) SetLineageStaleDelay(d time.Duration) { s.lineage.tracker.SetDelay(d) }
