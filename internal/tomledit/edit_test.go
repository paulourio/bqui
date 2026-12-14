package tomledit

import (
	"errors"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

const userFile = `# Your bqlang settings.
# A header comment.

[format]
keyword_style = "lower_case"   # my preference
soft_max_cols = 100

# Lint section, with a comment above.
[lint]
select = [
  "DEFAULT",  # the defaults
  "BQP",
]
note = """
[not.a.header]
x = 1 # not a comment
"""

[ui.editor]
minimap = false
`

func split(p string) []string { return strings.Split(p, ".") }

// changedLines returns the old and new lines between the common prefix and
// suffix, the only part an edit may touch.
func changedLines(a, b string) (removed, added []string) {
	al, bl := strings.SplitAfter(a, "\n"), strings.SplitAfter(b, "\n")

	i := 0
	for i < len(al) && i < len(bl) && al[i] == bl[i] {
		i++
	}

	j := 0
	for j < len(al)-i && j < len(bl)-i && al[len(al)-1-j] == bl[len(bl)-1-j] {
		j++
	}

	return al[i : len(al)-j], bl[i : len(bl)-j]
}

func TestSet(t *testing.T) {
	cases := []struct {
		name, src, path string
		value           any
		old, new        []string // the only lines that may differ
	}{
		{
			name: "existing key keeps its comment", src: userFile, path: "format.keyword_style", value: "UPPER_CASE",
			old: []string{"keyword_style = \"lower_case\"   # my preference\n"},
			new: []string{"keyword_style = \"UPPER_CASE\"   # my preference\n"},
		},
		{
			name: "multi-line array becomes one line", src: userFile, path: "lint.select", value: []string{"ALL"},
			old: []string{"select = [\n", "  \"DEFAULT\",  # the defaults\n", "  \"BQP\",\n", "]\n"},
			new: []string{"select = [\"ALL\"]\n"},
		},
		{
			name: "new key after the last key of its table", src: userFile, path: "format.indentation", value: int64(4),
			new: []string{"indentation = 4\n"},
		},
		{
			name: "multi-line string is not a header", src: userFile, path: "ui.editor.tab_size", value: int64(4),
			new: []string{"tab_size = 4\n"},
		},
		{
			name: "new table at the end", src: userFile, path: "cost.max_bytes_billed", value: "50 GB",
			new: []string{"\n", "[cost]\n", "max_bytes_billed = \"50 GB\"\n"},
		},
		{
			name: "top-level key goes before the first section", src: userFile, path: "extends", value: "..",
			new: []string{"extends = \"..\"\n", "\n"},
		},
		{
			name: "dotted keys under a table", src: "[ui]\neditor.minimap = true\n", path: "ui.editor.rulers", value: []int64{80, 120},
			new: []string{"editor.rulers = [80, 120]\n"},
		},
		{
			name: "top-level dotted key", src: "format.indentation = 2\n", path: "format.keyword_style", value: "AS_IS",
			new: []string{"format.keyword_style = \"AS_IS\"\n"},
		},
		{
			name: "empty file", src: "", path: "labels.team", value: "growth",
			new: []string{"[labels]\n", "team = \"growth\"\n"},
		},
		{
			name: "last line without newline", src: "[labels]\nteam = \"a\"", path: "labels.owner", value: "pat",
			old: []string{"team = \"a\""}, new: []string{"team = \"a\"\n", "owner = \"pat\"\n"},
		},
		{
			name: "quoted key", src: "[lint.severity]\n\"BQP001\" = \"error\"\n", path: "lint.severity.BQP001", value: "off",
			old: []string{"\"BQP001\" = \"error\"\n"}, new: []string{"\"BQP001\" = \"off\"\n"},
		},
		{
			name: "indented key keeps its indentation", src: "[format]\n  indentation = 2\n", path: "format.soft_max_cols", value: int64(90),
			new: []string{"  soft_max_cols = 90\n"},
		},
		{
			name: "CRLF line endings", src: "[format]\r\nindentation = 2\r\n", path: "format.soft_max_cols", value: int64(90),
			new: []string{"soft_max_cols = 90\r\n"},
		},
		{
			name: "literal strings and a float", src: "[cost]\nwarn_above = '$5' # dollars\n", path: "cost.price_per_tib", value: 6.25,
			new: []string{"price_per_tib = 6.25\n"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := Set([]byte(c.src), split(c.path), c.value)
			if err != nil {
				t.Fatal(err)
			}

			old, nw := changedLines(c.src, string(out))
			if strings.Join(old, "") != strings.Join(c.old, "") || strings.Join(nw, "") != strings.Join(c.new, "") {
				t.Fatalf("changed\n%q\nto\n%q\nwant\n%q\nto\n%q\nresult:\n%s", old, nw, c.old, c.new, out)
			}
		})
	}
}

func TestRemove(t *testing.T) {
	out, err := Remove([]byte(userFile), split("lint.select"))
	if err != nil {
		t.Fatal(err)
	}

	old, nw := changedLines(userFile, string(out))
	if len(nw) != 0 || len(old) != 4 || old[0] != "select = [\n" {
		t.Fatalf("removed %q, added %q", old, nw)
	}

	same, err := Remove([]byte(userFile), split("format.indentation"))
	if err != nil || string(same) != userFile {
		t.Fatalf("removing a missing key changed the file: %v", err)
	}
}

func TestRemovePrunesEmptyTable(t *testing.T) {
	const agentDoc = "[ui.compose.agents.custom]\ncommand = [\"wrapper\", \"\"\"\n[ui.editor]\n[prompt]\n\"\"\"]\n\n"

	cases := []struct {
		name, doc, key, want string
	}{
		{"header and blank lines go", "[a]\nx = 1\n\n[b]\ny = 2\n", "a.x", "[b]\ny = 2\n"},
		{"header inside a multi-line string stays", agentDoc + "[ui.editor]\ntab_size = 4\n", "ui.editor.tab_size", agentDoc[:len(agentDoc)-1]},
		{"comment under the header keeps it", "[a]\n# keep\nx = 1\n", "a.x", "[a]\n# keep\n"},
		{"comment on the header line keeps it", "[a] # keep\nx = 1\n", "a.x", "[a] # keep\n"},
		{"comment ending in ] on the header line keeps it", "[a] # see [x]\nx = 1\n[b]\ny = 2\n", "a.x", "[a] # see [x]\n[b]\ny = 2\n"},
		{"comment ending in ] on the last header keeps it", "[b]\ny = 1\n[a] # was [old]\nx = 1\n", "a.x", "[b]\ny = 1\n[a] # was [old]\n"},
		{"sub-table keeps the header", "[a]\nx = 1\n[a.b]\ny = 2\n", "a.x", "[a]\n[a.b]\ny = 2\n"},
		{"last header keeps the comment above", "# keep me\n[format]\nindentation = 4\n", "format.indentation", "# keep me\n"},
		{"CRLF", "# keep me\r\n\r\n[format]\r\nindentation = 4\r\n", "format.indentation", "# keep me\r\n"},
		{"top-level key", "x = 1\n[a]\ny = 2\n", "x", "[a]\ny = 2\n"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := Remove([]byte(c.doc), split(c.key))
			if err != nil {
				t.Fatal(err)
			}

			if string(out) != c.want {
				t.Fatalf("Remove(%s) =\n%q\nwant\n%q", c.key, out, c.want)
			}
		})
	}
}

func TestRefusesKeysEditedAsText(t *testing.T) {
	cases := []struct{ src, path string }{
		{"[labels]\nteam = \"a\"\nx = { y = 1 }\n", "labels.x.y"},
		{"[labels]\nx = { y = 1 }\n", "labels.x"},
		{"[[format.styles]]\nname = \"dbt\"\n", "format.styles.name"},
		{"rulers = [1]\n", "rulers.x"},
	}

	for _, c := range cases {
		if _, err := Set([]byte(c.src), split(c.path), int64(2)); !errors.Is(err, ErrNotEditable) {
			t.Errorf("Set %s in %q: err = %v", c.path, c.src, err)
		}

		if _, err := Remove([]byte(c.src), split(c.path)); !errors.Is(err, ErrNotEditable) {
			t.Errorf("Remove %s in %q: err = %v", c.path, c.src, err)
		}
	}
}

func TestRejectsBadInput(t *testing.T) {
	if _, err := Set([]byte("[format\n"), split("format.x"), true); err == nil {
		t.Error("an invalid document must be refused")
	}

	if _, err := Set([]byte(""), split("labels.x"), map[string]any{"a": 1}); err == nil {
		t.Error("a table value must be refused")
	}

	if _, err := Set([]byte(""), nil, true); err == nil {
		t.Error("an empty path must be refused")
	}
}

func TestLocate(t *testing.T) {
	cases := map[string]int{
		"format.soft_max_cols": 6,
		"format.indentation":   4, // absent: its table's header
		"format":               4, // exact table header match
		"lint":                 9, // exact table header match
		"ui.editor":            19,
		"lint.severity.BQP001": 9,
		"cost.warn_above":      0,
	}

	for path, want := range cases {
		if got := Locate([]byte(userFile), split(path)); got != want {
			t.Errorf("Locate(%s) = %d, want %d", path, got, want)
		}
	}

	// Array-of-tables exact header match.
	arrDoc := "\n[[format.styles]]\nname = \"dbt\"\n"
	if got := Locate([]byte(arrDoc), split("format.styles")); got != 2 {
		t.Errorf("Locate([[format.styles]]) = %d, want 2", got)
	}
}

func TestMultilineEscapedNewlineLineNumberAndSliceTypes(t *testing.T) {
	// Escaped newline inside """...""" must advance s.line so later errors report
	// the true line number.
	bad := "a = \"\"\"hello\\\nworld\\\nend\"\"\"\n[broken\n"
	if _, err := scan(bad); err == nil || !strings.Contains(err.Error(), "line 4:") {
		t.Fatalf("escaped multiline error = %v, want line 4", err)
	}

	// encodeValue supports []int, []float64, and []bool in addition to []string/[]int64.
	for _, tc := range []struct {
		key  string
		val  any
		want string
	}{
		{"ints", []int{1, 2, 3}, "ints = [1, 2, 3]\n"},
		{"floats", []float64{1.5, 2.25}, "floats = [1.5, 2.25]\n"},
		{"bools", []bool{true, false}, "bools = [true, false]\n"},
	} {
		out, err := Set(nil, []string{tc.key}, tc.val)
		if err != nil {
			t.Fatalf("Set(%s, %T): %v", tc.key, tc.val, err)
		}

		if string(out) != tc.want {
			t.Errorf("Set(%s) = %q, want %q", tc.key, out, tc.want)
		}
	}
}

func TestLargeDocumentIsLinear(t *testing.T) {
	var b strings.Builder

	b.WriteString("[labels]\n")

	for i := 0; b.Len() < 1<<20; i++ {
		b.WriteString("k")
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteString(strings.Repeat("y", i/7%50))
		b.WriteString("_")
		b.WriteString(strings.Repeat("z", i/350))
		b.WriteString(" = \"v\"\n")
	}

	if _, err := Set([]byte(b.String()), split("labels.new"), "v"); err != nil {
		t.Fatal(err)
	}
}

func TestHexEscapeEdgeCases(t *testing.T) {
	doc := []byte("[cost]\nsym = \"\\xe9\"\n[ui.editor]\nminimap = true\n")
	out, err := Set(doc, split("ui.editor.minimap"), false)
	if err != nil {
		t.Fatalf("Set with \\xe9 failed: %v", err)
	}
	if !strings.Contains(string(out), `sym = "\xe9"`) {
		t.Fatalf("output corrupted: %s", out)
	}

	for _, bad := range []string{`a = "\x2"`, `a = "\xzz"`} {
		if _, err := scan(bad + "\n"); err == nil {
			t.Errorf("scan(%q) unexpectedly succeeded", bad)
		}
	}
}

// tomlValue decodes src and returns the value at path, ok false when src
// does not decode or has no value there.
func tomlValue(t *testing.T, src []byte, path []string) (any, bool) {
	t.Helper()

	var doc map[string]any
	if _, err := toml.Decode(string(src), &doc); err != nil {
		t.Errorf("the edited document does not decode: %v\n%s", err, src)

		return nil, false
	}

	var cur any = doc
	for _, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		if cur, ok = m[k]; !ok {
			return nil, false
		}
	}

	return cur, true
}

// A TOML 1.1 \x escape in another key's string does not stop Locate or
// Set on an unrelated key, and the edit decodes to the new value.
func TestEditBesideTOML11HexEscape(t *testing.T) {
	input := []byte("[cost]\ncurrency_symbol = \"\\x24\"\n\n[ui.editor]\nminimap = true\n")
	path := []string{"ui", "editor", "minimap"}

	if line := Locate(input, path); line != 5 {
		t.Errorf("Locate(ui.editor.minimap) = %d, want 5", line)
	}

	out, err := Set(input, path, false)
	if err != nil {
		t.Fatalf("Set(ui.editor.minimap): %v", err)
	}

	if v, ok := tomlValue(t, out, path); !ok || v != false {
		t.Errorf("after Set, ui.editor.minimap = %v (found %v), want false:\n%s", v, ok, out)
	}

	if v, ok := tomlValue(t, out, []string{"cost", "currency_symbol"}); !ok || v != "$" {
		t.Errorf("after Set, cost.currency_symbol = %v (found %v), want $:\n%s", v, ok, out)
	}
}

// Set adds a key next to dotted keys that define the same tables, inside a
// table and at the top level, and the result decodes with both values.
func TestSetBesideDottedKeys(t *testing.T) {
	cases := []struct {
		name, src  string
		path, kept []string
		val, old   any
	}{
		{
			name: "dotted_in_table_then_sibling_subtable",
			src:  "[ui.compose]\nagents.kiro.model = \"claude\"\n",
			path: []string{"ui", "compose", "agents", "agy", "model"},
			val:  "gemini",
			kept: []string{"ui", "compose", "agents", "kiro", "model"},
			old:  "claude",
		},
		{
			name: "top_dotted_then_parent_table_sibling",
			src:  "ui.editor.minimap = false\n",
			path: []string{"ui", "appearance", "font_size"},
			val:  int64(14),
			kept: []string{"ui", "editor", "minimap"},
			old:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Set([]byte(tc.src), tc.path, tc.val)
			if err != nil {
				t.Fatalf("Set(%v): %v", tc.path, err)
			}

			if v, ok := tomlValue(t, out, tc.path); !ok || v != tc.val {
				t.Errorf("after Set, %v = %v (found %v), want %v:\n%s", tc.path, v, ok, tc.val, out)
			}

			if v, ok := tomlValue(t, out, tc.kept); !ok || v != tc.old {
				t.Errorf("after Set, %v = %v (found %v), want %v:\n%s", tc.kept, v, ok, tc.old, out)
			}
		})
	}
}
