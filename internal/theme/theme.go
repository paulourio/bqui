// Package theme models bqui themes: app appearance, editor colors and
// per-token styles (bqls semantic token types), grid, JSON, plan and
// colour-scale colors, and fonts, each color with light and dark
// variants. Themes are TOML files; VS Code color themes can be imported.
package theme

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/paulourio/bqui/internal/fsbound"
)

// Appearance selects the app appearance.
type Appearance string

// Appearances.
const (
	System Appearance = "system"
	Light  Appearance = "light"
	Dark   Appearance = "dark"
)

// Theme is one complete theme.
type Theme struct {
	Name       string     `toml:"name"`
	Appearance Appearance `toml:"appearance"`
	Fonts      Fonts      `toml:"fonts"`
	Light      Palette    `toml:"light"`
	Dark       Palette    `toml:"dark"`

	// Path is where the theme was loaded from ("" for built-ins).
	Path string `toml:"-"`
}

// Fonts sets font sizes (the editor's font family is [ui.editor]
// font_family, Fira Code by default; docs/settings.md). A size left
// at 0 follows the interface font size ([ui.appearance] font_size): see
// Fonts.Editor and Fonts.Grid.
type Fonts struct {
	EditorSize float64 `toml:"editor_size,omitzero"`
	Ligatures  *bool   `toml:"ligatures,omitempty"`
	GridSize   float64 `toml:"grid_size,omitzero"`
}

// Interface font sizes. Every size bqui draws text at is designed for
// DefaultUIFontSize; Scaled moves it to another interface size.
const (
	DefaultUIFontSize = 13.0
	MinUIFontSize     = 9.0
	MaxUIFontSize     = 24.0
	// MaxFontSize caps theme editor/grid font sizes.
	MaxFontSize = 72.0

	defaultEditorSize = 13.0
	defaultGridSize   = 12.0
)

// Scaled returns size, designed for DefaultUIFontSize, at the interface
// font size ui (ui <= 0: DefaultUIFontSize). It does not round: macOS
// draws fractional sizes, and exact ratios let live views move from one
// interface size to another without drift.
func Scaled(size, ui float64) float64 {
	if math.IsNaN(ui) || math.IsInf(ui, 0) || ui <= 0 || ui == DefaultUIFontSize {
		return size
	}

	return size * ui / DefaultUIFontSize
}

// Editor is the editor's font size: the theme's own, else the default
// scaled to the interface font size ui.
func (f Fonts) Editor(ui float64) float64 {
	if f.EditorSize > 0 {
		return f.EditorSize
	}

	return Scaled(defaultEditorSize, ui)
}

// Grid is the results grids' font size: the theme's own, else the default
// scaled to the interface font size ui.
func (f Fonts) Grid(ui float64) float64 {
	if f.GridSize > 0 {
		return f.GridSize
	}

	return Scaled(defaultGridSize, ui)
}

// Palette is one appearance's colors. Colors are "#rrggbb" or "#rrggbbaa".
type Palette struct {
	Editor EditorColors     `toml:"editor"`
	Tokens map[string]Style `toml:"tokens"`
	Grid   GridColors       `toml:"grid"`
	JSON   JSONColors       `toml:"json"`
	Plan   PlanColors       `toml:"plan"`
	Scale  ScaleColors      `toml:"scale"`
}

// EditorColors are Monaco workbench colors.
type EditorColors struct {
	Background    string `toml:"background,omitempty"`
	Foreground    string `toml:"foreground,omitempty"`
	Selection     string `toml:"selection,omitempty"`
	LineHighlight string `toml:"line_highlight,omitempty"`
	Cursor        string `toml:"cursor,omitempty"`
	LineNumber    string `toml:"line_number,omitempty"`
}

// Style is a token style. Keys are bqls semantic token types, optionally
// with one modifier ("property.partitioned").
type Style struct {
	Color     string `toml:"color,omitempty"`
	Bold      bool   `toml:"bold,omitempty"`
	Italic    bool   `toml:"italic,omitempty"`
	Underline bool   `toml:"underline,omitempty"`
}

// GridColors style result cells ("" = system colors).
type GridColors struct {
	Null   string `toml:"null,omitempty"`
	Number string `toml:"number,omitempty"`
}

// JSONColors style the JSON results view.
type JSONColors struct {
	Key     string `toml:"key,omitempty"`
	String  string `toml:"string,omitempty"`
	Number  string `toml:"number,omitempty"`
	Literal string `toml:"literal,omitempty"` // true, false, null
}

// PlanColors style the execution graph heat scale.
type PlanColors struct {
	Hot string `toml:"hot,omitempty"`
}

// ScaleColors are the low, middle and high stops of the green–yellow–red
// colour scale (chart heatmaps, result cell backgrounds). Cell text is
// drawn over them in the label colour; the built-in stops keep it at
// 4.5:1, but user stops are used as given.
type ScaleColors struct {
	Low  string `toml:"low,omitempty"`
	Mid  string `toml:"mid,omitempty"`
	High string `toml:"high,omitempty"`
}

// TokenTypes are the bqls semantic token types (and the modifier
// combinations bqui styles).
var TokenTypes = []string{
	"keyword", "namespace", "class", "type", "function", "function.defaultLibrary",
	"variable", "property", "parameter", "property.partitioned", "property.clustered",
	"property.pseudo", "variable.pseudo", "string", "number", "comment", "macro", "enumMember",
}

// Palette returns the palette for an appearance.
func (t *Theme) Palette(dark bool) Palette {
	if dark {
		return t.Dark
	}

	return t.Light
}

// Validate checks names and colors.
func (t *Theme) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return errors.New("theme: name is required")
	}

	switch t.Appearance {
	case "", System, Light, Dark:
	default:
		return fmt.Errorf("theme %s: appearance must be system, light or dark, not %q", t.Name, t.Appearance)
	}

	if !validFontSize(t.Fonts.EditorSize) || !validFontSize(t.Fonts.GridSize) {
		return fmt.Errorf("theme %s: font sizes must be finite between 0 and %g (0 follows the interface size)", t.Name, MaxFontSize)
	}

	for _, v := range []struct {
		name string
		p    Palette
	}{{"light", t.Light}, {"dark", t.Dark}} {
		for key, c := range v.p.colors() {
			if c == "" {
				continue
			}

			if _, err := ParseColor(c); err != nil {
				return fmt.Errorf("theme %s: %s.%s: %w", t.Name, v.name, key, err)
			}
		}
	}

	return nil
}

func validFontSize(size float64) bool {
	return !math.IsNaN(size) && !math.IsInf(size, 0) && size >= 0 && size <= MaxFontSize
}

// colors lists every color of a palette by key (validation).
func (p Palette) colors() map[string]string {
	m := map[string]string{
		"editor.background": p.Editor.Background, "editor.foreground": p.Editor.Foreground,
		"editor.selection": p.Editor.Selection, "editor.line_highlight": p.Editor.LineHighlight,
		"editor.cursor": p.Editor.Cursor, "editor.line_number": p.Editor.LineNumber,
		"grid.null": p.Grid.Null, "grid.number": p.Grid.Number,
		"json.key": p.JSON.Key, "json.string": p.JSON.String, "json.number": p.JSON.Number, "json.literal": p.JSON.Literal,
		"plan.hot":  p.Plan.Hot,
		"scale.low": p.Scale.Low, "scale.mid": p.Scale.Mid, "scale.high": p.Scale.High,
	}

	for k, s := range p.Tokens {
		m["tokens."+k] = s.Color
	}

	return m
}

// RGBA is a parsed color with components in [0, 1].
type RGBA struct{ R, G, B, A float64 }

// ParseColor parses #rgb, #rgba, #rrggbb or #rrggbbaa.
func ParseColor(s string) (RGBA, error) {
	trimmed := strings.TrimSpace(s)
	h, ok := strings.CutPrefix(trimmed, "#")
	if !ok {
		return RGBA{}, fmt.Errorf("bad color %q (want #rrggbb)", s)
	}

	switch len(h) {
	case 3:
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2], 'f', 'f'})
	case 4:
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2], h[3], h[3]})
	case 6:
		h += "ff"
	case 8:
	default:
		return RGBA{}, fmt.Errorf("bad color %q (want #rrggbb)", s)
	}

	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return RGBA{}, fmt.Errorf("bad color %q (want #rrggbb)", s)
	}

	const maxByte = 255.0

	return RGBA{
		R: float64(v>>24&0xff) / maxByte, G: float64(v>>16&0xff) / maxByte,
		B: float64(v>>8&0xff) / maxByte, A: float64(v&0xff) / maxByte,
	}, nil
}

// merge fills unset fields of t from base (imports and partial user themes
// inherit the default theme).
func (t *Theme) merge(base *Theme) {
	if t.Appearance == "" {
		t.Appearance = base.Appearance
	}

	// Sizes stay 0 unless set: they follow the interface font size.
	if t.Fonts.Ligatures == nil {
		t.Fonts.Ligatures = base.Fonts.Ligatures
	}

	t.Light = mergePalette(t.Light, base.Light)
	t.Dark = mergePalette(t.Dark, base.Dark)
}

func mergePalette(p, base Palette) Palette {
	fill := func(dst *string, src string) {
		if *dst == "" {
			*dst = src
		}
	}

	fill(&p.Editor.Background, base.Editor.Background)
	fill(&p.Editor.Foreground, base.Editor.Foreground)
	fill(&p.Editor.Selection, base.Editor.Selection)
	fill(&p.Editor.LineHighlight, base.Editor.LineHighlight)
	fill(&p.Editor.Cursor, base.Editor.Cursor)
	fill(&p.Editor.LineNumber, base.Editor.LineNumber)
	fill(&p.Grid.Null, base.Grid.Null)
	fill(&p.Grid.Number, base.Grid.Number)
	fill(&p.JSON.Key, base.JSON.Key)
	fill(&p.JSON.String, base.JSON.String)
	fill(&p.JSON.Number, base.JSON.Number)
	fill(&p.JSON.Literal, base.JSON.Literal)
	fill(&p.Plan.Hot, base.Plan.Hot)
	fill(&p.Scale.Low, base.Scale.Low)
	fill(&p.Scale.Mid, base.Scale.Mid)
	fill(&p.Scale.High, base.Scale.High)

	tokens := maps.Clone(base.Tokens)
	if tokens == nil {
		tokens = map[string]Style{}
	}

	maps.Copy(tokens, p.Tokens)
	p.Tokens = tokens

	return p
}

// Load reads a theme file; missing values inherit the default theme.
func Load(path string) (*Theme, error) {
	var t Theme

	b, err := fsbound.ReadFile(path, MaxFileBytes)
	if err != nil {
		return nil, fmt.Errorf("theme: %w", err)
	}

	if _, err := toml.Decode(string(b), &t); err != nil {
		return nil, fmt.Errorf("theme: %s: %w", filepath.Base(path), err)
	}

	if t.Name == "" {
		t.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}

	t.merge(Default())
	t.Path = path

	if err := t.Validate(); err != nil {
		return nil, err
	}

	return &t, nil
}

// Save writes a theme as TOML (atomically).
func Save(t *Theme, path string) error {
	if err := t.Validate(); err != nil {
		return err
	}

	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(t); err != nil {
		return fmt.Errorf("theme: encode: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("theme: %w", err)
	}

	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("theme: %w", err)
	}

	tmp := f.Name()
	cleanup := true

	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()

	if err := f.Chmod(filePerm); err != nil {
		return fmt.Errorf("theme: %w", err)
	}

	if _, err := f.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("theme: %w", err)
	}

	if err := f.Sync(); err != nil {
		return fmt.Errorf("theme: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("theme: %w", err)
	}

	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("theme: %w", err)
	}

	cleanup = false

	return nil
}

const (
	dirPerm  = 0o750
	filePerm = 0o600
	themeExt = ".toml"

	// MaxFileBytes caps a theme or VS Code theme file; real ones are a few
	// hundred KiB.
	MaxFileBytes = 4 << 20

	// MaxListEntries caps directory entries inspected by List.
	MaxListEntries = 512
)

var maxListEntries = MaxListEntries

// FileName returns a file name for a theme name ("My Theme" →
// "my-theme.toml").
func FileName(name string) string {
	var b strings.Builder

	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}

	n := strings.Trim(b.String(), "-")
	if n == "" {
		n = "theme"
	}

	return n + themeExt
}

// List returns the built-in themes followed by the valid themes in dir
// (sorted by name). Invalid files and entry-limit truncation are reported in
// errs, not fatal.
func List(dir string) (themes []*Theme, errs []error) {
	themes = Builtins()

	d, err := os.Open(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return themes, nil
		}

		return themes, []error{err}
	}
	defer d.Close()

	entries, err := d.ReadDir(maxListEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return themes, []error{err}
	}

	if len(entries) > maxListEntries {
		entries = entries[:maxListEntries]
		errs = append(errs, fmt.Errorf("theme: %s has more than %d entries; remaining entries skipped", dir, maxListEntries))
	}

	var user []*Theme

	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), themeExt) {
			continue
		}

		t, err := Load(filepath.Join(dir, e.Name()))
		if err != nil {
			errs = append(errs, err)

			continue
		}

		user = append(user, t)
	}

	slices.SortFunc(user, func(a, b *Theme) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return append(themes, user...), errs
}

// Find returns the theme with a name (case-insensitive) or nil.
func Find(themes []*Theme, name string) *Theme {
	for _, t := range themes {
		if strings.EqualFold(t.Name, name) {
			return t
		}
	}

	return nil
}
