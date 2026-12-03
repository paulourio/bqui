//go:build darwin

package ui

import (
	"net/url"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/store"
)

// OpenUserConfig opens the user's bqlang config.toml in its default editor,
// creating it first. Edits apply when bqui comes back to the front.
func (s *Shell) OpenUserConfig() {
	path := s.opts.Config.UserConfigPath()
	if path == "" {
		s.status("The bqlang user file is disabled (" + bqconfig.UserConfigEnv + ").")

		return
	}

	if err := app.EnsureUserConfig(path); err != nil {
		s.fail("Could not create the bqlang user file", err)

		return
	}

	if !appkit.OpenURL((&url.URL{Scheme: "file", Path: path}).String()) {
		appkit.RevealInFinder(path)
	}
}

// OpenKeybindings opens keybindings.json in the default editor, creating
// it from the template (commands, defaults, rules) when it is missing.
func (s *Shell) OpenKeybindings() {
	path := app.KeybindingsPath(s.opts.Config.UserConfigPath())
	if path == "" {
		s.warn("The bqlang user folder is disabled (" + bqconfig.UserConfigEnv + "), so there is no keyboard shortcuts file.")

		return
	}

	if err := app.EnsureKeybindings(path); err != nil {
		s.fail("Could not create the keyboard shortcuts file", err)

		return
	}

	if !appkit.OpenURL((&url.URL{Scheme: "file", Path: path}).String()) {
		appkit.RevealInFinder(path)
	}
}

// Preferences returns the saved preferences.
func (a *App) Preferences() store.Preferences { return a.settings.Prefs }

// ApplyPreferences validates, saves and applies preferences to every
// window (runs, bqls, spill limit).
func (a *App) ApplyPreferences(text store.PreferenceText) error {
	p, err := text.Parse()
	if err != nil {
		return err
	}

	a.settings.Prefs = p
	a.saveSettings()
	a.ApplyUserSettings() // the spill limit: the user file, else the old preference

	for _, s := range a.windows {
		s.Editor.ConfigureLSP(a.lspOptions())
		s.rebuildBillingMenu() // the status bar shows the location
	}

	return nil
}
