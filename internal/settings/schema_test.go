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
		!strings.Contains(err.Error(), "ui.completion") {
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
