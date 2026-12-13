package editor

import (
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

func stmt(text string, sl, sc, el, ec int) lsp.StatementInfo {
	return lsp.StatementInfo{
		Text:  text,
		Range: lsp.Range{Start: lsp.Position{Line: sl, Character: sc}, End: lsp.Position{Line: el, Character: ec}},
	}
}

func TestStatementAt(t *testing.T) {
	const text = "SELECT 1;\n\nSELECT 2; SELECT 3"

	sts := []lsp.StatementInfo{
		stmt("SELECT 1", 0, 0, 0, 8),
		stmt("SELECT 2", 2, 0, 2, 8),
		stmt("SELECT 3", 2, 10, 2, 18),
	}

	tests := []struct {
		line, char int
		want       string
	}{
		{0, 0, "SELECT 1"},
		{0, 4, "SELECT 1"},
		{0, 9, "SELECT 1"},  // after the semicolon
		{1, 0, "SELECT 1"},  // blank line between statements
		{2, 3, "SELECT 2"},  //
		{2, 9, "SELECT 2"},  // on "; "
		{2, 12, "SELECT 3"}, //
		{9, 0, "SELECT 3"},  // past the end
	}

	for _, tt := range tests {
		got, ok := StatementAt(sts, text, tt.line, tt.char)
		if !ok || got.Text != tt.want {
			t.Errorf("StatementAt(%d:%d) = %q, want %q", tt.line, tt.char, got.Text, tt.want)
		}
	}

	if _, ok := StatementAt(nil, "", 0, 0); ok {
		t.Error("empty input should report not found")
	}

	// Leading whitespace before the first statement picks the first one.
	if got, _ := StatementAt([]lsp.StatementInfo{stmt("SELECT 1", 3, 2, 3, 10)}, "\n\n\n  SELECT 1", 0, 0); got.Text != "SELECT 1" {
		t.Errorf("leading cursor = %q", got.Text)
	}
}

// Run Statement at Cursor on a comment line that heads a statement runs
// that statement, with bqpls' real ranges (which leave leading comments
// out). It used to run the statement above, here a DROP TABLE.
func TestStatementAtLeadingComment(t *testing.T) {
	tests := []struct {
		name, sql  string
		line, char int
		want       string // "" picks none
	}{
		{"comment line heads the next", "DROP TABLE scratch.old;\n\n-- now inspect remaining rows\nSELECT * FROM scratch.keep;\n", 2, 5, "SELECT * FROM scratch.keep"},
		{"start of the comment line", "DROP TABLE scratch.old;\n-- note\nSELECT 2;\n", 1, 0, "SELECT 2"},
		{"end of the comment line", "DROP TABLE scratch.old;\n-- note\nSELECT 2;\n", 1, 7, "SELECT 2"},
		{"hash comment", "DROP TABLE scratch.old;\n# note\nSELECT 2;\n", 1, 3, "SELECT 2"},
		{"inside a block comment", "DROP TABLE scratch.old;\n/* one\n   two */\nSELECT 2;\n", 2, 3, "SELECT 2"},
		{"next statement's line, before it", "DROP TABLE scratch.old;\n    SELECT 2;\n", 1, 1, "SELECT 2"},
		// Controls: the semicolon's line and a blank line below keep the
		// statement above, as a trailing comment on its line does.
		{"after the semicolon", "DROP TABLE scratch.old;\n\n-- note\nSELECT 2;\n", 0, 23, "DROP TABLE scratch.old"},
		{"blank line below", "DROP TABLE scratch.old;\n\n-- note\nSELECT 2;\n", 1, 0, "DROP TABLE scratch.old"},
		{"trailing comment on its line", "DROP TABLE scratch.old; -- note\nSELECT 2;\n", 0, 28, "DROP TABLE scratch.old"},
		{"comment past the last statement", "SELECT 1;\n-- trailing\n", 1, 3, "SELECT 1"},
		{"only comments", "-- only a comment\n/* and a block */\n", 0, 3, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.initialize(t)
			h.open(t, tt.sql)

			sts, err := h.b.Statements(t.Context(), testURI)
			if err != nil {
				t.Fatal(err)
			}

			got, ok := StatementAt(sts, tt.sql, tt.line, tt.char)
			if tt.want == "" {
				if ok || !OnlyComments(tt.sql) {
					t.Fatalf("picked %q (ok %v), OnlyComments %v; want none, true", got.Text, ok, OnlyComments(tt.sql))
				}

				return
			}

			if !ok || got.Text != tt.want {
				t.Fatalf("StatementAt(%d:%d) = %q, want %q (statements %+v)", tt.line, tt.char, got.Text, tt.want, sts)
			}
		})
	}
}

func TestOnlyComments(t *testing.T) {
	for text, want := range map[string]bool{
		"":                            true,
		" ;\n":                        true,
		"-- a\n# b\n/* c */;":         true,
		"/* unclosed":                 true,
		"-- a\nSELECT 1":              false,
		"/* a */ SELECT 1":            false,
		"SELECT 1 -- only a tail":     false,
		"# hash\n  \t\nWITH x AS (1)": false,
	} {
		if got := OnlyComments(text); got != want {
			t.Errorf("OnlyComments(%q) = %v, want %v", text, got, want)
		}
	}
}
