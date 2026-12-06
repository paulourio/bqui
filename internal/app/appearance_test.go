package app

import (
	"strings"
	"testing"
)

func TestUIFontSizeSetting(t *testing.T) {
	at := func(v any) map[string]any { return map[string]any{"appearance": map[string]any{"font_size": v}} }

	cases := []struct {
		name     string
		ui       map[string]any
		want     float64
		warnings int
	}{
		{"missing", nil, 13, 0},
		{"min", at(int64(9)), 9, 0},
		{"max", at(int64(24)), 24, 0},
		{"just under min", at(int64(8)), 13, 1},
		{"just over max", at(int64(25)), 13, 1},
		{"float", at(14.5), 13, 1},
		{"string", at("15"), 13, 1},
		{"unknown key", map[string]any{"appearance": map[string]any{"size": int64(15)}}, 13, 1},
	}

	for _, c := range cases {
		appearance, warnings := ReadAppearance(c.ui)
		if appearance.FontSize != c.want || !appearance.ZebraRows || len(warnings) != c.warnings {
			t.Errorf("%s: appearance %+v, warnings %q", c.name, appearance, warnings)
		}

		for _, w := range warnings {
			if !strings.HasPrefix(w, "[ui.appearance] ") {
				t.Errorf("%s: warning %q does not name the table", c.name, w)
			}
		}
	}
}

func TestZebraRowsSetting(t *testing.T) {
	for _, c := range []struct {
		value any
		want  bool
		warn  bool
	}{
		{true, true, false},
		{false, false, false},
		{"false", true, true},
	} {
		ui := map[string]any{"appearance": map[string]any{"zebra_rows": c.value}}
		got, warnings := ReadAppearance(ui)
		if got.ZebraRows != c.want || (len(warnings) > 0) != c.warn {
			t.Errorf("zebra_rows = %#v: got %t, warnings %q", c.value, got.ZebraRows, warnings)
		}
	}
}
