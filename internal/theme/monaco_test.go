package theme

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMonacoExpandsShortHexColors(t *testing.T) {
	p := filepath.Join(t.TempDir(), "short.toml")
	raw := []byte(`
name = "ShortHex"
appearance = "dark"
[dark.editor]
background = "#111"
foreground = "#EEE"
cursor = "#f0f8"
selection = "#123456"
`)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	th, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	mt := Monaco(th.Palette(true), true)
	want := map[string]string{
		"editor.background":          "#111111",
		"editor.foreground":          "#eeeeee",
		"editorCursor.foreground":    "#ff00ff88",
		"editor.selectionBackground": "#123456", // control: long form kept
		"editorGutter.background":    "#111111",
		"minimap.background":         "#111111",
	}

	for k, v := range want {
		if got := mt.Colors[k]; got != v {
			t.Errorf("Colors[%q] = %q, want %q", k, got, v)
		}
	}

	if mt.Rules[0].Token != "" || mt.Rules[0].Foreground != "eeeeee" {
		t.Errorf("default rule = %+v, want foreground eeeeee", mt.Rules[0])
	}

	vs, err := ImportVSCode([]byte(`{"name":"VSShort","type":"dark","colors":{"editor.background":"#123","editor.foreground":"#fed"}}`))
	if err != nil {
		t.Fatalf("ImportVSCode: %v", err)
	}

	if got := Monaco(vs.Palette(true), true).Colors["editor.background"]; got != "#112233" {
		t.Errorf("imported editor.background = %q, want #112233", got)
	}

	for _, c := range []struct{ in, want string }{
		{"\t#abc ", "#aabbcc"},
		{"#ggg", "#ggg"},
		{"red", "red"},
		{"", ""},
	} {
		if got := monacoColor(c.in); got != c.want {
			t.Errorf("monacoColor(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A color with spaces around it passes Validate and reaches Monaco as six
// hex digits, without '#' or spaces.
func TestMonacoTrimsPaddedColors(t *testing.T) {
	th := Default()
	th.Light.Editor.Foreground = " #112233 "
	th.Light.Tokens["keyword"] = Style{Color: " #ff00aa "}

	if err := th.Validate(); err != nil {
		t.Fatalf("Validate refused a padded color: %v", err)
	}

	for _, r := range Monaco(th.Light, false).Rules {
		if r.Token == "" || r.Token == "keyword" {
			if strings.Contains(r.Foreground, "#") || strings.Contains(r.Foreground, " ") || len(r.Foreground) != 6 {
				t.Errorf("Monaco rule %q has foreground %q, want six hex digits", r.Token, r.Foreground)
			}
		}
	}
}
