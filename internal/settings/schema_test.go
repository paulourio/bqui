package settings

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/results"
)

func TestAllPathsUniqueAndDefaultsValid(t *testing.T) {
	seen := map[string]bool{}

	for _, s := range All() {
		if seen[s.Path] {
			t.Errorf("duplicate path %s", s.Path)
		}

		seen[s.Path] = true

		if s.Title == "" || s.Description == "" {
			t.Errorf("%s: missing title or description", s.Path)
		}

		if s.UserOnly != strings.HasPrefix(s.Path, "ui.") {
			t.Errorf("%s: UserOnly = %v", s.Path, s.UserOnly)
		}

		if s.UserOnly && s.Default != nil {
			if err := s.Validate(s.Default); err != nil {
				t.Errorf("%s: default %v invalid: %v", s.Path, s.Default, err)
			}
		}
	}

	if _, ok := Lookup("format.keyword_style"); !ok {
		t.Error("Lookup misses a bqconfig key")
	}

	if s, ok := Lookup("ui.snapshots.keep"); !ok || s.Validate(int64(101)) == nil || s.Validate(int64(0)) != nil {
		t.Errorf("ui.snapshots.keep bounds: %+v %v", s, ok)
	}
}

func TestEditableKinds(t *testing.T) {
	for _, s := range All() {
		want := s.Kind != bqconfig.KindComplex && s.Path != "extends" && s.Path != "unset"
		if s.Editable() != want {
			t.Errorf("%s: Editable() = %v", s.Path, s.Editable())
		}
	}
}

func TestReadUI(t *testing.T) {
	ui := map[string]any{"editor": map[string]any{
		"minimap": false, "rulers": []any{int64(80)}, "word_wrap": "sideways", "fonts": "x",
	}}

	got, warnings := ReadUI(ui, "editor")
	if got["minimap"] != false || !reflect.DeepEqual(got["rulers"], []int{80}) {
		t.Fatalf("values = %v", got)
	}

	if got["word_wrap"] != "off" {
		t.Errorf("an invalid value keeps the default, got %v", got["word_wrap"])
	}

	if len(warnings) != 2 || !strings.HasPrefix(warnings[0], "[ui.editor] word_wrap: ") ||
		warnings[1] != "[ui.editor] fonts: unknown option" {
		t.Errorf("warnings = %q", warnings)
	}

	// A key without a default is absent unless set and valid.
	if v, _ := ReadUI(nil, "results"); v["spill_limit"] != nil || v["json_width"] != results.DefaultColumns {
		t.Errorf("unset spill_limit and json_width = %v", v)
	}

	if v, w := ReadUI(map[string]any{"results": map[string]any{"spill_limit": "2 GB"}}, "results"); v["spill_limit"] != int64(2e9) || len(w) != 0 {
		t.Errorf("spill_limit = %v, %q", v, w)
	}
}

func TestSettingsDocCurrent(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "settings.md")

	doc, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no repository checkout (a cross-compiled test binary)")
	}

	if err != nil {
		t.Fatal(err)
	}

	want, err := RenderDoc(string(doc))
	if err != nil {
		t.Fatal(err)
	}

	if want != string(doc) {
		t.Fatal("docs/settings.md is stale: run go run ./tools/settingsdoc")
	}
}

func TestRenderDocRequiresEveryTable(t *testing.T) {
	if _, err := RenderDoc("<!-- generated: ui.appearance -->\n<!-- end generated -->\n" +
		"<!-- generated: ui.folders -->\n<!-- end generated -->\n" +
		"<!-- generated: ui.editor -->\n<!-- end generated -->\n"); err == nil ||
		!strings.Contains(err.Error(), "ui.vim") {
		t.Errorf("a missing table: err = %v", err)
	}

	if _, err := RenderDoc("<!-- generated: ui.nothing -->\n<!-- end generated -->\n"); err == nil {
		t.Error("a marker naming no keys must fail")
	}
}

func TestReadUIFolderExtensions(t *testing.T) {
	if v, w := ReadUI(nil, "folders"); !reflect.DeepEqual(v["extensions"], []string{".sql", ".bql"}) || len(w) != 0 {
		t.Errorf("default = %v, %q", v, w)
	}

	ui := map[string]any{"folders": map[string]any{"extensions": []any{"bql", ".sqlx", ".bql"}}}
	if v, w := ReadUI(ui, "folders"); !reflect.DeepEqual(v["extensions"], []string{".bql", ".sqlx"}) || len(w) != 0 {
		t.Errorf("normalized = %v, %q", v, w)
	}

	for _, bad := range []any{[]any{}, []any{".a/b"}, []any{int64(1)}, ".sql"} {
		ui := map[string]any{"folders": map[string]any{"extensions": bad}}

		v, w := ReadUI(ui, "folders")
		if !reflect.DeepEqual(v["extensions"], []string{".sql", ".bql"}) || len(w) != 1 ||
			!strings.HasPrefix(w[0], "[ui.folders] extensions: ") {
			t.Errorf("%v: values %v, warnings %q", bad, v, w)
		}
	}
}

func TestVimSettingsSchema(t *testing.T) {
	// Section ordering: Vim sits right after Editor on the User tab only.
	userSections := Sections(LevelUser)
	if !strings.Contains(strings.Join(userSections, ","), "Editor,Vim,Completion") {
		t.Errorf("user sections = %v, want Editor,Vim,Completion", userSections)
	}

	if strings.Contains(strings.Join(Sections(LevelWorkbook), ","), "Vim") {
		t.Errorf("workbook sections must omit Vim: %v", Sections(LevelWorkbook))
	}

	for _, path := range []string{"ui.vim.editor", "ui.vim.navigation", "ui.vim.hint_chars"} {
		s, ok := Lookup(path)
		if !ok || !s.UserOnly || s.Section() != "ui.vim" || SectionTitle(s.Section()) != "Vim" {
			t.Errorf("Lookup(%q) = %+v, %v", path, s, ok)
		}
	}

	// Defaults: both booleans off, home-row hint_chars.
	v, w := ReadUI(nil, "vim")
	if v["editor"] != false || v["navigation"] != false || v["hint_chars"] != "asdfghjkl" || len(w) != 0 {
		t.Fatalf("defaults = %v, warnings %q", v, w)
	}

	// Valid hint_chars: lower bound (4), Dvorak, uppercase normalization, upper bound (26).
	for _, tc := range []struct {
		in, want string
	}{
		{"asdf", "asdf"},
		{"ASDF", "asdf"},
		{"AoEuIdHtNs", "aoeuidhtns"},
		{"abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwxyz"},
		{"ZYXWVUTSRQPONMLKJIHGFEDCBA", "zyxwvutsrqponmlkjihgfedcba"},
	} {
		got, warnings := ReadUI(map[string]any{"vim": map[string]any{"hint_chars": tc.in}}, "vim")
		if got["hint_chars"] != tc.want || len(warnings) != 0 {
			t.Errorf("hint_chars %q: got %v, warnings %q; want %q", tc.in, got["hint_chars"], warnings, tc.want)
		}
	}

	// Invalid hint_chars: <4, >26, duplicates (same & mixed case), digits, spaces,
	// controls, punctuation, non-ASCII (including Unicode Kelvin sign U+212A), non-string.
	invalid := []any{
		"",
		"asd",
		"abcdefghijklmnopqrstuvwxyza",
		strings.Repeat("a", 1024),
		"asda",
		"asdA",
		"asdf1",
		"asdf ",
		" asdf",
		"asdf\t",
		"asdf\n",
		"asdf\x00",
		"asdf;",
		"asdfé",
		"asd\u212a", // Kelvin sign lowercases to ASCII 'k' in Unicode, must be rejected
		int64(1234),
		true,
	}

	for _, bad := range invalid {
		got, warnings := ReadUI(map[string]any{"vim": map[string]any{"hint_chars": bad}}, "vim")
		if got["hint_chars"] != "asdfghjkl" || len(warnings) != 1 || !strings.HasPrefix(warnings[0], "[ui.vim] hint_chars: ") {
			t.Errorf("invalid hint_chars %#v: got %v, warnings %q", bad, got["hint_chars"], warnings)
		}
	}
}
