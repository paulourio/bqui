package theme

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/fsbound"
)

func TestBuiltinsAreCompleteAndValid(t *testing.T) {
	names := map[string]bool{}

	for _, th := range Builtins() {
		if err := th.Validate(); err != nil {
			t.Fatal(err)
		}

		if names[th.Name] {
			t.Errorf("duplicate theme %s", th.Name)
		}

		names[th.Name] = true

		for _, dark := range []bool{false, true} {
			p := th.Palette(dark)
			for _, tok := range TokenTypes {
				if p.Tokens[tok].Color == "" {
					t.Errorf("%s (dark=%v): token %s has no color", th.Name, dark, tok)
				}
			}

			if p.Editor.Background == "" || p.JSON.Key == "" || p.Plan.Hot == "" {
				t.Errorf("%s (dark=%v): missing colors %+v", th.Name, dark, p)
			}
		}
	}
}

func TestParseColor(t *testing.T) {
	c, err := ParseColor("#ff800080")
	if err != nil || c.R != 1 || c.B != 0 || c.A < 0.5 || c.A > 0.51 {
		t.Fatalf("color = %+v %v", c, err)
	}

	if c, _ := ParseColor("#fff"); c.G != 1 || c.A != 1 {
		t.Errorf("short color = %+v", c)
	}

	if c, err := ParseColor("#2688"); err != nil || c.R == 0 || c.A == 0 || c.A == 1 {
		t.Errorf("short alpha color = %+v, %v", c, err)
	}

	for _, bad := range []string{"red", "ff0000", "#ff000", "#gggggg"} {
		if _, err := ParseColor(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestSaveLoadAndList(t *testing.T) {
	dir := t.TempDir()

	// A partial user theme inherits everything else from Default.
	partial := "name = \"Mine\"\nappearance = \"dark\"\n[dark.tokens]\nkeyword = { color = \"#ff0000\", bold = true }\n"
	if err := os.WriteFile(filepath.Join(dir, "mine.toml"), []byte(partial), 0o600); err != nil {
		t.Fatal(err)
	}

	_ = os.WriteFile(filepath.Join(dir, "broken.toml"), []byte("name = \"B\"\n[light.editor]\nbackground = \"blue\"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600)

	themes, errs := List(dir)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "background") {
		t.Errorf("errs = %v", errs)
	}

	mine := Find(themes, "mine")
	if mine == nil || len(themes) != len(Builtins())+1 {
		t.Fatalf("themes = %d, mine = %v", len(themes), mine)
	}

	kw := mine.Dark.Tokens["keyword"]
	if kw.Color != "#ff0000" || !kw.Bold || mine.Dark.Tokens["string"].Color != Default().Dark.Tokens["string"].Color {
		t.Errorf("merged tokens = %+v", mine.Dark.Tokens)
	}

	if mine.Fonts.Editor(0) != 13 || mine.Fonts.EditorSize != 0 || mine.Light.Editor.Background != "#ffffff" {
		t.Errorf("inherited = %+v", mine)
	}

	// Round trip through Save.
	path := filepath.Join(dir, FileName("Mine Again!"))
	mine.Name = "Mine Again!"

	if err := Save(mine, path); err != nil {
		t.Fatal(err)
	}

	again, err := Load(path)
	if err != nil || again.Dark.Tokens["keyword"] != kw || filepath.Base(path) != "mine-again.toml" {
		t.Fatalf("reloaded = %+v %v", again, err)
	}
}

func TestMonacoCompile(t *testing.T) {
	mt := Monaco(Default().Dark, true)
	if mt.Base != "vs-dark" || mt.Colors["editor.background"] != "#1e1e1e" {
		t.Fatalf("monaco = %+v", mt)
	}

	rules := map[string]MonacoRule{}
	for _, r := range mt.Rules {
		rules[r.Token] = r
	}

	if r := rules["property.partitioned"]; r.Foreground != "9cdcfe" || r.FontStyle != "underline" {
		t.Errorf("partitioned = %+v", r)
	}

	if rules["keyword.sql"].Foreground != "569cd6" || rules[""].Foreground != "d4d4d4" {
		t.Errorf("aliases/default = %+v / %+v", rules["keyword.sql"], rules[""])
	}

	if _, err := json.Marshal(mt); err != nil {
		t.Fatal(err)
	}
}

const vscodeSample = `{
	// A comment, and trailing commas below.
	"name": "Sample Dark",
	"type": "dark",
	"colors": {
		"editor.background": "#101010",
		"editor.foreground": "#EEEEEE", /* inline */
		"editor.selectionBackground": "#334455",
	},
	"tokenColors": [
		{ "scope": "keyword", "settings": { "foreground": "#ff0000" } },
		{ "scope": "keyword.control", "settings": { "foreground": "#00ff00", "fontStyle": "bold" } },
		{ "scope": ["string", "string.quoted.single"], "settings": { "foreground": "#aaaa00" } },
		{ "scope": "comment, punctuation.definition.comment", "settings": { "foreground": "#777777", "fontStyle": "italic" } },
		{ "scope": "source.sql constant.numeric", "settings": { "foreground": "#00aaff" } },
		{ "scope": "entity.name.function", "settings": { "foreground": "#ffff00" } },
		{ "scope": "url", "settings": { "foreground": "http://not-a-color" } },
	],
	"semanticTokenColors": {
		"property.partitioned": { "foreground": "#123456", "underline": true },
		"*.pseudo": "#abcdef",
	},
}`

func TestImportVSCode(t *testing.T) {
	th, err := ImportVSCode([]byte(vscodeSample))
	if err != nil {
		t.Fatal(err)
	}

	d := th.Dark
	checks := map[string]string{
		"name": th.Name, "appearance": string(th.Appearance),
		"bg": d.Editor.Background, "fg": d.Editor.Foreground,
		"keyword": d.Tokens["keyword"].Color, "string": d.Tokens["string"].Color,
		"comment": d.Tokens["comment"].Color, "number": d.Tokens["number"].Color,
		"function": d.Tokens["function"].Color, "partitioned": d.Tokens["property.partitioned"].Color,
		"pseudo": d.Tokens["property.pseudo"].Color, "vpseudo": d.Tokens["variable.pseudo"].Color, "json.string": d.JSON.String,
		"light.bg": th.Light.Editor.Background,
	}
	want := map[string]string{
		"name": "Sample Dark", "appearance": "dark", "bg": "#101010", "fg": "#eeeeee",
		// SQL keywords are keyword.other.sql: "keyword" matches, keyword.control does not.
		"keyword": "#ff0000",
		"string":  "#aaaa00", "comment": "#777777", "number": "#00aaff", "function": "#ffff00",
		"partitioned": "#123456", "pseudo": "#abcdef", "vpseudo": "#abcdef", "json.string": "#aaaa00",
		"light.bg": "#ffffff", // the other appearance keeps Default
	}

	for k, w := range want {
		if checks[k] != w {
			t.Errorf("%s = %q, want %q", k, checks[k], w)
		}
	}

	if d.Tokens["keyword"].Bold || !d.Tokens["comment"].Italic || !d.Tokens["property.partitioned"].Underline {
		t.Errorf("styles = %+v", d.Tokens)
	}

	if _, ok := d.Tokens["pseudo"]; ok {
		t.Error(`"*.pseudo" created a "pseudo" token type`)
	}

	if _, err := ImportVSCode([]byte("{not json")); err == nil {
		t.Error("bad JSON imported")
	}
}

func TestStripJSONCKeepsStrings(t *testing.T) {
	in := `{"a": "x // not a comment, ]", "b": [1, 2,], /* c */ "d": "\"/*"}`

	var v map[string]any
	if err := json.Unmarshal(StripJSONC([]byte(in)), &v); err != nil {
		t.Fatal(err)
	}

	if v["a"] != "x // not a comment, ]" || v["d"] != `"/*` || len(v["b"].([]any)) != 2 {
		t.Errorf("parsed = %v", v)
	}
}

func TestLoadRefusesOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.toml")
	if err := os.WriteFile(path, []byte("name = \"Big\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(path, MaxFileBytes+1); err != nil { // sparse
		t.Fatal(err)
	}

	if _, err := Load(path); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}

	// List reports the file instead of loading it, and keeps the builtins.
	themes, errs := List(filepath.Dir(path))
	if len(errs) != 1 || !errors.Is(errs[0], fsbound.ErrTooLarge) || len(themes) != len(Builtins()) {
		t.Fatalf("list: %d themes, errs %v", len(themes), errs)
	}
}

func TestFontSizesFollowInterface(t *testing.T) {
	var follow Fonts

	own := Fonts{EditorSize: 16, GridSize: 10}

	for _, c := range []struct {
		ui, editor, grid float64
	}{
		{0, 13, 12},              // unset: the sizes bqui always had
		{13, 13, 12},             // the default interface size
		{15, 15, 12.0 * 15 / 13}, // scaled, not rounded
		{9, 9, 12.0 * 9 / 13},
		{26, 26, 24},
	} {
		if got := follow.Editor(c.ui); got != c.editor {
			t.Errorf("Editor(%v) = %v, want %v", c.ui, got, c.editor)
		}

		if got := follow.Grid(c.ui); got != c.grid {
			t.Errorf("Grid(%v) = %v, want %v", c.ui, got, c.grid)
		}

		// A theme's own sizes win over the interface size.
		if own.Editor(c.ui) != 16 || own.Grid(c.ui) != 10 {
			t.Errorf("own sizes at %v = %v, %v", c.ui, own.Editor(c.ui), own.Grid(c.ui))
		}
	}
}

func TestSavedThemeKeepsFollowing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copy.toml")
	copied := Default()
	copied.Name = "Copy"

	if err := Save(copied, path); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(b), "editor_size") || strings.Contains(string(b), "grid_size") {
		t.Errorf("a copy of Default pins its font sizes:\n%s", b)
	}

	bad := Default()
	bad.Fonts.GridSize = -1

	if bad.Validate() == nil {
		t.Error("negative grid_size validated")
	}
}

// scaleRGB parses a palette's scale stops.
func scaleRGB(t *testing.T, s ScaleColors) [3]colorscale.RGB {
	t.Helper()

	var out [3]colorscale.RGB

	for i, h := range []string{s.Low, s.Mid, s.High} {
		c, err := ParseColor(h)
		if err != nil {
			t.Fatalf("scale stop %d: %v", i, err)
		}

		out[i] = colorscale.RGB{R: c.R, G: c.G, B: c.B}
	}

	return out
}

// labelAlpha is the opacity of macOS label text (NSColor.labelColor).
const labelAlpha = 0.85

// TestBuiltinScaleContrast: on every built-in theme, label text (black
// on light palettes, white on dark ones, at 85 % opacity) reads at
// 4.5:1 or more on each scale stop and on the colours a quarter, half
// and three quarters between them.
func TestBuiltinScaleContrast(t *testing.T) {
	white, black := colorscale.RGB{R: 1, G: 1, B: 1}, colorscale.RGB{}

	// Control: Tableau red, the light high stop, fails under white text.
	red := scaleRGB(t, Default().Light.Scale)[2]
	if c := colorscale.Contrast(white, labelAlpha, red); c >= 4.5 {
		t.Fatalf("control: white on %v = %.2f, want < 4.5", red, c)
	}

	if d := Default().Light.Scale; d.Low != "#59a14f" || d.Mid != "#edc948" || d.High != "#e15759" {
		t.Errorf("light scale = %+v, want Tableau 10 green, yellow, red", d)
	}

	for _, th := range Builtins() {
		for _, dark := range []bool{false, true} {
			text := black
			if dark {
				text = white
			}

			g := colorscale.New(colorscale.Anchors{0, 4, 8}, scaleRGB(t, th.Palette(dark).Scale))
			for v := 0.0; v <= 8; v++ {
				c, _ := g.At(v)
				if r := colorscale.Contrast(text, labelAlpha, c); r < 4.5 {
					t.Errorf("%s (dark=%v) at %v/8: contrast %.2f < 4.5 on %v", th.Name, dark, v, r, c)
				}
			}
		}
	}
}

// TestScaleColorsLoadAndSave: user stops override per field, the rest
// come from Default, low-contrast stops still load, a bad one is named,
// and Save/Load keeps them.
func TestScaleColorsLoadAndSave(t *testing.T) {
	dir := t.TempDir()

	user := "name = \"Scales\"\n[light.scale]\nlow = \"#ffffff\"\n[dark.scale]\nhigh = \"#ff0000\"\n"
	path := filepath.Join(dir, "scales.toml")

	if err := os.WriteFile(path, []byte(user), 0o600); err != nil {
		t.Fatal(err)
	}

	th, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	def := Default()
	want := ScaleColors{Low: "#ffffff", Mid: def.Light.Scale.Mid, High: def.Light.Scale.High}

	if th.Light.Scale != want {
		t.Errorf("light scale = %+v, want %+v", th.Light.Scale, want)
	}

	if want := (ScaleColors{Low: def.Dark.Scale.Low, Mid: def.Dark.Scale.Mid, High: "#ff0000"}); th.Dark.Scale != want {
		t.Errorf("dark scale = %+v, want %+v", th.Dark.Scale, want)
	}

	again := filepath.Join(dir, "again.toml")
	if err = Save(th, again); err != nil {
		t.Fatal(err)
	}

	back, err := Load(again)
	if err != nil || back.Light.Scale != th.Light.Scale || back.Dark.Scale != th.Dark.Scale {
		t.Fatalf("round trip = %+v / %+v, %v", back.Light.Scale, back.Dark.Scale, err)
	}

	b, _ := os.ReadFile(again)
	if !strings.Contains(string(b), "[light.scale]") || !strings.Contains(string(b), "low = \"#ffffff\"") {
		t.Errorf("saved file lacks the scale table:\n%s", b)
	}

	bad := filepath.Join(dir, "bad.toml")
	_ = os.WriteFile(bad, []byte("name = \"Bad\"\n[dark.scale]\nmid = \"yellow\"\n"), 0o600)

	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "dark.scale.mid") {
		t.Errorf("Load(bad) error = %v, want one naming dark.scale.mid", err)
	}
}

func TestListEntryBoundAndSaveAtomic(t *testing.T) {
	orig := maxListEntries
	maxListEntries = 4
	t.Cleanup(func() { maxListEntries = orig })

	dir := t.TempDir()
	base := Default()

	// Control: exactly maxListEntries themes load with zero errors.
	for i := range 4 {
		th := *base
		th.Name = "Custom " + string(rune('A'+i))
		if err := Save(&th, filepath.Join(dir, FileName(th.Name))); err != nil {
			t.Fatalf("Save %d: %v", i, err)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 4 {
		t.Fatalf("saved dir has %d entries (leftover temp files?), want 4", len(entries))
	}

	_, errs := List(dir)
	if len(errs) != 0 {
		t.Fatalf("List at bound: errs = %v, want none", errs)
	}

	// Over bound: one more entry triggers a truncation error naming the limit.
	extra := *base
	extra.Name = "Custom Z"
	if err := Save(&extra, filepath.Join(dir, FileName(extra.Name))); err != nil {
		t.Fatal(err)
	}

	_, errs = List(dir)
	if len(errs) == 0 || !strings.Contains(errs[0].Error(), "more than 4 entries") {
		t.Fatalf("List over bound: errs = %v, want error naming limit 4", errs)
	}
}

func TestValidateFontBoundsAndMonacoShortAlpha(t *testing.T) {
	for _, badSize := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1), MaxFontSize + 1} {
		th := Default()
		th.Fonts.EditorSize = badSize
		if err := th.Validate(); err == nil {
			t.Errorf("Validate accepted EditorSize=%v", badSize)
		}

		th2 := Default()
		th2.Fonts.GridSize = badSize
		if err := th2.Validate(); err == nil {
			t.Errorf("Validate accepted GridSize=%v", badSize)
		}
	}

	th := Default()
	th.Light.Tokens["keyword"] = Style{Color: " #2688 "}
	mt := Monaco(th.Light, false)
	for _, r := range mt.Rules {
		if r.Token == "keyword" && r.Foreground != "226688" {
			t.Errorf("Monaco keyword Foreground = %q, want 226688", r.Foreground)
		}
	}
}

// Load refuses font sizes that are not finite numbers (TOML inf and nan).
func TestLoadRefusesNonFiniteFontSizes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "broken.toml")

	if err := os.WriteFile(p, []byte("name = \"InfTheme\"\n[fonts]\neditor_size = inf\ngrid_size = nan\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if th, err := Load(p); err == nil {
		ed, gr := th.Fonts.Editor(13), th.Fonts.Grid(13)
		t.Errorf("Load accepted inf and nan font sizes: Fonts.Editor(13)=%v (inf %v), Fonts.Grid(13)=%v", ed, math.IsInf(ed, 0), gr)
	}
}

// ImportVSCode reads a theme file that starts with a UTF-8 byte order mark
// and keeps a 4-digit #RGBA color.
func TestImportVSCodeBOMAndShortAlphaHex(t *testing.T) {
	raw := []byte("\xef\xbb\xbf{\n  // VS Code theme with BOM and #RGBA\n  \"name\": \"BOM Theme\",\n  \"type\": \"dark\",\n  \"colors\": {\n    \"editor.selectionBackground\": \"#2688\"\n  }\n}\n")

	th, err := ImportVSCode(raw)
	if err != nil {
		t.Fatalf("ImportVSCode with a BOM: %v", err)
	}

	if th.Dark.Editor.Selection != "#2688" {
		t.Errorf("selection color %q, want #2688", th.Dark.Editor.Selection)
	}
}
