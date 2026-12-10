package tomledit

import (
	"testing"

	"github.com/BurntSushi/toml"
)

func TestRepro_TOML11HexEscapeInUnrelatedString(t *testing.T) {
	// Valid TOML 1.1 accepted by BurntSushi/toml v1.6.0 (e.g. currency_symbol = "\x24").
	input := []byte("[cost]\ncurrency_symbol = \"\\x24\"\n\n[ui.editor]\nminimap = true\n")

	var doc map[string]any
	if _, err := toml.Decode(string(input), &doc); err != nil {
		t.Fatalf("BurntSushi/toml rejected input: %v", err)
	}

	// Locate an unrelated key in the same valid TOML file.
	if line := Locate(input, []string{"ui", "editor", "minimap"}); line != 5 {
		t.Errorf("Locate(ui.editor.minimap) = %d, want 5", line)
	}

	// Edit an unrelated key in the same valid TOML file.
	out, err := Set(input, []string{"ui", "editor", "minimap"}, false)
	if err != nil {
		t.Fatalf("Set(ui.editor.minimap) failed on valid TOML 1.1 document: %v", err)
	}
	t.Logf("output:\n%s", out)
}

func TestRepro_DottedSubtableThenSiblingSubtable(t *testing.T) {
	// Valid TOML where [ui.compose] defines agents.kiro.model via a dotted key,
	// or top-level defines ui.compose.agents.kiro.model = "claude".
	cases := []struct {
		name string
		src  string
		path []string
		val  any
	}{
		{
			name: "dotted_in_table_then_sibling_subtable",
			src:  "[ui.compose]\nagents.kiro.model = \"claude\"\n",
			path: []string{"ui", "compose", "agents", "agy", "model"},
			val:  "gemini",
		},
		{
			name: "top_dotted_then_parent_table_sibling",
			src:  "ui.editor.minimap = false\n",
			path: []string{"ui", "appearance", "font_size"},
			val:  int64(14),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if _, err := toml.Decode(tc.src, &doc); err != nil {
				t.Fatalf("BurntSushi/toml rejected input: %v", err)
			}
			out, err := Set([]byte(tc.src), tc.path, tc.val)
			if err != nil {
				t.Fatalf("Set(%v) failed: %v", tc.path, err)
			}
			t.Logf("Set(%v) succeeded:\n%s", tc.path, out)
		})
	}
}
