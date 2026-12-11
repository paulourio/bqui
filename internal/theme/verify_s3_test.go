package theme

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepro_ThemeFontSizeNaNAndInf(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "broken.toml")
	if err := os.WriteFile(p, []byte("name = \"InfTheme\"\n[fonts]\neditor_size = inf\ngrid_size = nan\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	th, err := Load(p)
	if err == nil {
		ed := th.Fonts.Editor(13)
		gr := th.Fonts.Grid(13)
		t.Errorf("Load accepted inf/nan font sizes without error! Fonts.Editor(13)=%v (isInf=%v), Fonts.Grid(13)=%v",
			ed, math.IsInf(ed, 0), gr)
	}
}

func TestRepro_ThemeColorWhitespaceBreaksMonacoHex(t *testing.T) {
	th := Default()
	th.Light.Editor.Foreground = " #112233 "
	th.Light.Tokens["keyword"] = Style{Color: " #ff00aa "}

	if err := th.Validate(); err != nil {
		t.Fatalf("Validate rejected padded color: %v", err)
	}

	mt := Monaco(th.Light, false)
	for _, r := range mt.Rules {
		if r.Token == "" || r.Token == "keyword" {
			if strings.Contains(r.Foreground, "#") || strings.Contains(r.Foreground, " ") || len(r.Foreground) != 6 {
				t.Errorf("Monaco rule %q has malformed Foreground %q (Validate accepted %q)", r.Token, r.Foreground, " #ff00aa ")
			}
		}
	}
}

func TestRepro_VSCodeImportBOMAndShortAlphaHex(t *testing.T) {
	// UTF-8 BOM + 4-digit #RGBA selection color, both common in VS Code themes.
	raw := []byte("\xef\xbb\xbf{\n  // VS Code theme with BOM and #RGBA\n  \"name\": \"BOM Theme\",\n  \"type\": \"dark\",\n  \"colors\": {\n    \"editor.selectionBackground\": \"#2688\"\n  }\n}\n")
	th, err := ImportVSCode(raw)
	if err != nil {
		t.Errorf("ImportVSCode failed on UTF-8 BOM: %v", err)
		return
	}
	if th.Dark.Editor.Selection != "#2688" {
		t.Errorf("ImportVSCode dropped #RGBA selection color: got %q", th.Dark.Editor.Selection)
	}
}
