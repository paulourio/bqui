package tomledit

import (
	"math"
	"testing"
)

func TestEditKeepsByteOrderMark(t *testing.T) {
	doc := bom + "# header comment\n[ui.editor]\nfont_size = 13\n"
	path := []string{"ui", "editor", "font_size"}

	out, err := Set([]byte(doc), path, 15)
	if err != nil {
		t.Fatalf("Set: %v", err)
	}

	if want := bom + "# header comment\n[ui.editor]\nfont_size = 15\n"; string(out) != want {
		t.Errorf("Set = %q, want %q", out, want)
	}

	out, err = Remove([]byte(doc), path)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if want := bom + "# header comment\n"; string(out) != want {
		t.Errorf("Remove = %q, want %q", out, want)
	}

	if got := Locate([]byte(doc), path); got != 3 {
		t.Errorf("Locate = %d, want 3", got)
	}

	// A new top-level key goes above the header's comment block and after
	// the mark.
	out, err = Set([]byte(doc), []string{"theme"}, "dark")
	if err != nil {
		t.Fatalf("Set top level: %v", err)
	}

	if want := bom + "theme = \"dark\"\n\n# header comment\n[ui.editor]\nfont_size = 13\n"; string(out) != want {
		t.Errorf("Set top level = %q, want %q", out, want)
	}

	// Control: the same document without a mark.
	out, err = Set([]byte(doc[len(bom):]), path, 15)
	if err != nil || string(out) != "# header comment\n[ui.editor]\nfont_size = 15\n" {
		t.Errorf("Set without mark = %q, %v", out, err)
	}
}

func TestEditWithUnrelatedNaN(t *testing.T) {
	doc := "threshold = nan\nlist = [nan, 1.0]\n[ui.editor]\nfont_size = 13\n"
	path := []string{"ui", "editor", "font_size"}

	out, err := Set([]byte(doc), path, 16)
	if err != nil {
		t.Fatalf("Set: %v", err)
	}

	if want := "threshold = nan\nlist = [nan, 1.0]\n[ui.editor]\nfont_size = 16\n"; string(out) != want {
		t.Errorf("Set = %q, want %q", out, want)
	}

	if _, err := Remove([]byte(doc), path); err != nil {
		t.Errorf("Remove: %v", err)
	}

	if _, err := Set([]byte(doc), []string{"ratio"}, math.NaN()); err != nil {
		t.Errorf("Set nan: %v", err)
	}

	// Control: an edit that changes another float still fails its check.
	if sameValue(map[string]any{"a": 1.0}, map[string]any{"a": 2.0}) {
		t.Error("sameValue(1.0, 2.0) = true")
	}

	if sameValue(map[string]any{"a": math.NaN()}, map[string]any{"a": 1.0}) {
		t.Error("sameValue(nan, 1.0) = true")
	}
}
