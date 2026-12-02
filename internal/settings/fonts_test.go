package settings

import (
	"slices"
	"strings"
	"testing"
)

// A font_family value is a name of at most maxFontFamilyBytes without
// control characters; the name just under the bound is the control.
func TestFontFamilyValues(t *testing.T) {
	s, ok := Lookup(ResultsFontFamily)
	if !ok {
		t.Fatal(ResultsFontFamily + " missing")
	}

	for _, c := range []struct {
		v  any
		ok bool
	}{
		{"", true},
		{"IBM Plex Mono", true},
		{strings.Repeat("a", maxFontFamilyBytes), true},
		{strings.Repeat("a", maxFontFamilyBytes+1), false},
		{"Menlo\n", false},
		{int64(12), false},
	} {
		if err := s.Validate(c.v); (err == nil) != c.ok {
			t.Errorf("Validate(%q) = %v, want ok %v", c.v, err, c.ok)
		}
	}
}

// A picker offers the default, the app's list and the file's family when
// the list lacks it; without a list it offers only the default.
func TestFontFamilyChoices(t *testing.T) {
	t.Cleanup(func() { SetFontFamilies(nil, nil) })

	editor, _ := Lookup(EditorFontFamily)
	results, _ := Lookup(ResultsFontFamily)
	own := func(path, family string) map[string]any {
		parts := strings.Split(path, ".")

		return map[string]any{parts[0]: map[string]any{parts[1]: map[string]any{parts[2]: family}}}
	}

	if got := results.enumFrom(nil); !slices.Equal(got, []string{""}) {
		t.Errorf("no list: %q, want only the default", got)
	}

	SetFontFamilies(func() []string { return []string{"Menlo"} }, func() []string { return []string{"Menlo", "Skia"} })

	for _, c := range []struct {
		s      Setting
		family string
		want   []string
	}{
		{editor, "", []string{"", "Menlo"}},
		{results, "", []string{"", "Menlo", "Skia"}},
		{results, "Skia", []string{"", "Menlo", "Skia"}},
		{results, "Bradley Hand", []string{"", "Menlo", "Skia", "Bradley Hand"}},
	} {
		if got := c.s.enumFrom(own(c.s.Path, c.family)); !slices.Equal(got, c.want) {
			t.Errorf("%s with %q in the file: %q, want %q", c.s.Path, c.family, got, c.want)
		}
	}

	// FontChoices follows the latest list without the file; other keys
	// have none.
	SetFontFamilies(nil, func() []string { return []string{"Menlo", "PT Mono"} })

	if got, ok := results.FontChoices("Skia"); !ok || !slices.Equal(got, []string{"", "Menlo", "PT Mono", "Skia"}) {
		t.Errorf("FontChoices(Skia) = %q, %v", got, ok)
	}

	if got, ok := results.FontChoices(nil); !ok || !slices.Equal(got, []string{"", "Menlo", "PT Mono"}) {
		t.Errorf("FontChoices(unset) = %q, %v", got, ok)
	}

	if plain, _ := Lookup("ui.editor.word_wrap"); func() bool { _, ok := plain.FontChoices("on"); return ok }() {
		t.Error("word_wrap has font choices")
	}

	if got := editor.EnumTitle(""); got != "Default (Fira Code)" {
		t.Errorf("editor default title %q", got)
	}

	if got, want := results.EnumTitle("Menlo"), "Menlo"; got != want {
		t.Errorf("EnumTitle(Menlo) = %q", got)
	}

	if plain, _ := Lookup("ui.editor.word_wrap"); plain.EnumTitle("") != "(empty)" {
		t.Error("a key without a default title shows \"\" as (empty)")
	}
}

// ReadUI gives "" for an unset font_family and the name for a set one.
func TestReadUIFontFamily(t *testing.T) {
	got, warnings := ReadUI(map[string]any{"results": map[string]any{"font_family": "Menlo"}}, "results")
	if got["font_family"] != "Menlo" || len(warnings) != 0 {
		t.Errorf("set: %v %v", got["font_family"], warnings)
	}

	got, _ = ReadUI(nil, "editor")
	if got["font_family"] != "" {
		t.Errorf("unset: %q, want \"\"", got["font_family"])
	}
}
