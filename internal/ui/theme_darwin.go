//go:build darwin

package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/theme"
)

const (
	appearanceAqua     = "NSAppearanceNameAqua"
	appearanceDarkAqua = "NSAppearanceNameDarkAqua"
	// AppleInterfaceThemeChangedNotification is posted (distributed) when
	// the system switches between light and dark.
	interfaceThemeChanged = "AppleInterfaceThemeChangedNotification"
	gridRowPadding        = 10.0
	minGridRowHeight      = 22.0
	themesDirPerm         = 0o750
)

// themeFor finds the theme named name, or Default.
func (a *App) themeFor(name string) *theme.Theme {
	if t := theme.Find(a.Themes, name); t != nil {
		return t
	}

	return theme.Find(a.Themes, theme.DefaultName)
}

// applyTheme restyles the window's panes for t, the theme App applied.
func (s *Shell) applyTheme(t *theme.Theme) {
	s.Editor.SetTheme(t)

	h := gridRowHeight(t.Fonts.Grid(appkit.UIFontSize()))
	s.History.Table.SetRowHeight(h)
	s.Runs.Table.SetRowHeight(h)
	// The editor, results and preview: the theme's sizes at their zoom.
	s.applyZoom()

	s.restyle()
}

// Restyle resolves the theme colors for the app's current appearance, as
// a system light/dark switch does (smoke checks).
func (s *Shell) Restyle() { s.restyle() }

// restyle resolves the theme colors for the current appearance.
func (s *Shell) restyle() {
	if s.Theme == nil {
		return
	}

	p := s.Theme.Palette(s.Dark())

	for _, c := range s.themeColors {
		objc.Release(c)
	}

	s.themeColors = s.themeColors[:0]

	preview := s.Inspector.PreviewPane()
	s.Results.NullColor, s.Results.NumberColor = s.color(p.Grid.Null), s.color(p.Grid.Number)
	preview.NullColor, preview.NumberColor = s.Results.NullColor, s.Results.NumberColor
	stops := scaleStops(p.Scale)
	s.Results.SetScaleStops(stops)
	preview.SetScaleStops(stops)
	s.JSON.colors = map[results.JSONKind]objc.ID{
		results.JSONKey: s.color(p.JSON.Key), results.JSONString: s.color(p.JSON.String),
		results.JSONNumber: s.color(p.JSON.Number), results.JSONLiteral: s.color(p.JSON.Literal),
	}
	s.Graph.Hot = s.color(p.Plan.Hot)

	sqlColors := map[app.SQLKind]objc.ID{
		app.SQLKeyword: s.color(p.Tokens["keyword"].Color), app.SQLString: s.color(p.Tokens["string"].Color),
		app.SQLNumber: s.color(p.Tokens["number"].Color), app.SQLComment: s.color(p.Tokens["comment"].Color),
		app.SQLFunction: s.color(p.Tokens["function"].Color),
	}
	s.Inspector.detailsSrc.sqlColors, s.Job.src.sqlColors = sqlColors, sqlColors

	s.Results.Table.Reload()
	s.JSON.Table.Reload()
	s.History.Table.Reload()
	s.Runs.Table.Reload()
	preview.Table.Reload()
	s.Inspector.details.Reload(0)
	s.Inspector.recolorRowJSON()
	s.Job.Outline.Reload(0)
	appkit.SetNeedsDisplay(s.Graph.Canvas)
	s.Chart.restyle()
}

// color converts a theme color (retained until the next restyle).
func (s *Shell) color(hex string) objc.ID {
	if hex == "" {
		return objc.Nil
	}

	c, err := theme.ParseColor(hex)
	if err != nil {
		return objc.Nil
	}

	id := objc.Retain(appkit.RGB(c.R, c.G, c.B, c.A))
	s.themeColors = append(s.themeColors, id)

	return id
}

// themeMenu lists themes (with a check on the current one) and actions.
func (s *Shell) themeMenu() appkit.MenuItem {
	items := make([]appkit.MenuItem, 0, len(s.Themes)+6)

	for _, t := range s.Themes {
		name := t.Name
		items = append(items, appkit.MenuItem{
			Title:   name,
			Run:     func() { s.ApplyTheme(name); s.RebuildMenus() },
			Checked: func() bool { return s.Theme != nil && s.Theme.Name == name },
		})
	}

	items = append(items, appkit.MenuItem{},
		appkit.MenuItem{Title: "Import VS Code Theme…", Symbol: "square.and.arrow.down", Run: s.chooseVSCodeTheme},
		appkit.MenuItem{Title: "Duplicate Current Theme", Symbol: "plus.square.on.square", Run: s.duplicateTheme},
		appkit.MenuItem{Title: "Reload Themes", Symbol: "arrow.clockwise", Run: func() { s.ReloadThemes() }},
		appkit.MenuItem{Title: "Show Themes Folder", Symbol: "folder", Run: s.showThemesFolder},
	)

	return appkit.MenuItem{Title: "Theme", Symbol: "paintpalette", Submenu: &appkit.Menu{Title: "Theme", Items: items}}
}

// ReloadThemes rereads theme files (after editing them) and reapplies.
func (s *Shell) ReloadThemes() {
	name := theme.DefaultName
	if s.Theme != nil {
		name = s.Theme.Name
	}

	s.loadThemes()
	s.ApplyTheme(name)
	s.RebuildMenus()

	if len(s.themeErrs) > 0 {
		s.status("✕ " + s.themeErrs[0].Error())
	} else {
		s.status(fmt.Sprintf("Loaded %d themes.", len(s.Themes)))
	}
}

func (s *Shell) chooseVSCodeTheme() {
	path, ok := appkit.OpenFile("Import VS Code Theme", "", "json")
	if !ok {
		return
	}

	if _, err := s.ImportVSCodeTheme(path); err != nil {
		s.status("✕ " + err.Error())
	}
}

// ImportVSCodeTheme converts a VS Code theme, saves it to the themes folder
// and applies it.
func (s *Shell) ImportVSCodeTheme(path string) (*theme.Theme, error) {
	data, err := fsbound.ReadFile(path, theme.MaxFileBytes)
	if err != nil {
		return nil, err
	}

	t, err := theme.ImportVSCode(data)
	if err != nil {
		return nil, err
	}

	if err := s.saveTheme(t); err != nil {
		return nil, err
	}

	s.status("Imported theme " + t.Name + ".")

	return t, nil
}

func (s *Shell) duplicateTheme() {
	if s.Theme == nil {
		return
	}

	t := *s.Theme
	t.Name += " Copy"

	if err := s.saveTheme(&t); err != nil {
		s.status("✕ " + err.Error())

		return
	}

	s.status("Saved " + t.Path + " — edit it, then View ▸ Theme ▸ Reload Themes.")
}

// saveTheme writes t into the themes folder, reloads the list and applies it.
func (s *Shell) saveTheme(t *theme.Theme) error {
	if s.opts.ThemesDir == "" {
		return errors.New("no themes folder")
	}

	t.Path = filepath.Join(s.opts.ThemesDir, theme.FileName(t.Name))
	if err := theme.Save(t, t.Path); err != nil {
		return err
	}

	s.loadThemes()
	s.ApplyTheme(t.Name)
	s.RebuildMenus()

	return nil
}

func (s *Shell) showThemesFolder() {
	if s.opts.ThemesDir == "" {
		return
	}

	_ = os.MkdirAll(s.opts.ThemesDir, themesDirPerm)
	appkit.RevealInFinder(s.opts.ThemesDir)
}
