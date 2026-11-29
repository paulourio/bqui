//go:build darwin

package ui

import (
	"net/url"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/logs"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

const (
	prefsWidth   = 520.0
	prefsHeight  = 430.0
	prefsField   = 260.0
	prefsPadding = 20.0
)

// prefsWindow is the Settings window.
type prefsWindow struct {
	window  objc.ID
	fields  []objc.ID // location, dataset
	message objc.ID
	compose *composePrefs
}

// PreferencesWindow is the Settings window, once shown (smoke checks).
func (s *Shell) PreferencesWindow() objc.ID {
	if s.prefs == nil {
		return objc.Nil
	}

	return s.prefs.window
}

// PreferencesMessageView returns the Settings validation message label (smoke checks).
func (s *Shell) PreferencesMessageView() objc.ID {
	if s.prefs == nil {
		return objc.Nil
	}

	return s.prefs.message
}

// ShowPreferences opens the Settings window (created once).
func (s *Shell) ShowPreferences() {
	if s.prefs == nil {
		s.prefs = s.newPrefsWindow()
	}

	t := s.settings.Prefs.Text()
	for i, v := range []string{t.Location, t.DefaultDataset} {
		appkit.SetString(s.prefs.fields[i], v)
	}

	s.showComposePrefs(s.prefs.compose)

	appkit.SetString(s.prefs.message, "")
	objc.Msg(s.prefs.message, "setLineBreakMode:", lineBreakWordWrap)
	objc.Msg(s.prefs.window, "center")
	objc.Msg(s.prefs.window, "makeKeyAndOrderFront:", objc.Nil)
}

func (s *Shell) newPrefsWindow() *prefsWindow {
	p := &prefsWindow{window: appkit.NewPanelWindow(AppName+" Settings", appkit.MakeRect(0, 0, prefsWidth, prefsHeight))}

	// The byte limit, cost warning and spill limit live in the user file.
	labels := []string{"Default location:", "Default dataset:"}
	placeholders := []string{"Automatic (where the data lives)", "project.dataset"}

	rows := make([][]objc.ID, 0, len(labels)+2)

	for i, l := range labels {
		f := appkit.TextField(placeholders[i], prefsField)
		p.fields = append(p.fields, f)
		rows = append(rows, []objc.ID{appkit.Label(l, 0), f})
	}

	p.message = appkit.WrappingLabel("", 0)
	objc.Msg(p.message, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
	appkit.UseAutoLayout(p.message)
	appkit.Activate(appkit.EqualConst(appkit.Anchor(p.message, "widthAnchor"), prefsField))

	apply := appkit.Button("Apply", func() { s.applyPrefsWindow() })
	appkit.SetDefaultButton(apply)

	logsButton := appkit.Button("Open Logs Folder", func() {
		if dir, err := logs.DefaultDir(); err == nil {
			appkit.RevealInFinder(dir)
		}
	})

	configButton := appkit.Button("Open bqlang Settings File", s.OpenUserConfig)

	rows = append(rows, s.composeRows(p)...)
	rows = append(rows,
		[]objc.ID{appkit.GridEmptyCell(), p.message},
		[]objc.ID{configButton, appkit.GridEmptyCell()},
		[]objc.ID{logsButton, apply})

	grid := appkit.Grid(rows)
	content := objc.Msg(p.window, "contentView")
	objc.Msg(content, "addSubview:", grid)

	appkit.Activate(
		appkit.Equal(appkit.Anchor(grid, "topAnchor"), appkit.Anchor(content, "topAnchor"), prefsPadding),
		appkit.Equal(appkit.Anchor(grid, "centerXAnchor"), appkit.Anchor(content, "centerXAnchor"), 0),
		appkit.LessOrEqual(appkit.Anchor(grid, "bottomAnchor"), appkit.Anchor(content, "bottomAnchor"), -prefsPadding),
	)

	return p
}

func (s *Shell) applyPrefsWindow() {
	// Preferences that moved to the user file pass through unchanged; they
	// are only set for users whose user file predates the move.
	f := s.prefs.fields
	text := s.settings.Prefs.Text()
	text.Location, text.DefaultDataset = appkit.StringValue(f[0]), appkit.StringValue(f[1])

	if err := s.ApplyPreferences(text); err != nil {
		s.prefs.setMessage("✕ " + err.Error())

		return
	}

	if err := s.setComposeKeys(s.composePrefsKeys(s.prefs.compose)); err != nil {
		s.prefs.setMessage("✕ Compose: " + err.Error())

		return
	}

	s.showComposePrefs(s.prefs.compose)
	s.prefs.setMessage("✓ Saved. Applies to the next run.")
}

// SetPreferencesMessage updates the Settings validation message (smoke checks).
func (s *Shell) SetPreferencesMessage(text string) {
	if s.prefs == nil {
		return
	}

	s.prefs.setMessage(text)
}

func (p *prefsWindow) setMessage(text string) {
	appkit.SetString(p.message, text)

	mode := lineBreakWordWrap
	if needsCharWrap(text) {
		mode = lineBreakCharWrap
	}

	objc.Msg(p.message, "setLineBreakMode:", mode)
}

// OpenUserConfig opens the user's bqlang config.toml in its default editor,
// creating it first. Edits apply when bqui comes back to the front.
func (s *Shell) OpenUserConfig() {
	path := s.opts.Config.UserConfigPath()
	if path == "" {
		s.status("The bqlang user file is disabled (" + bqconfig.UserConfigEnv + ").")

		return
	}

	if err := app.EnsureUserConfig(path); err != nil {
		s.status(err.Error())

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
		s.warn(err.Error())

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
		s.rebuildProjectPicker() // the status bar shows the location
	}

	return nil
}
