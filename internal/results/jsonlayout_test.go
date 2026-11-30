package results

import (
	"strings"
	"testing"
)

func TestIndentRowJSONColumns(t *testing.T) {
	// A 46-byte inline object: one line at 60 columns, expanded at 40.
	fields := []Field{{Name: "a", Type: TypeString}, {Name: "b", Type: TypeString}}
	row := []any{"0123456789", "0123456789abcdef"}

	if got := string(IndentRowJSON(fields, row, 60)); strings.Contains(got, "\n") {
		t.Errorf("60 columns: %q", got)
	}

	if got := string(IndentRowJSON(fields, row, 40)); !strings.Contains(got, "\n") {
		t.Errorf("40 columns: %q", got)
	}

	// Widths outside the bounds are clamped, never rejected.
	fx := indentFixtures()[0]
	for _, c := range []struct{ cols, want int }{{0, MinColumns}, {-5, MinColumns}, {1 << 30, MaxColumns}} {
		if got, want := IndentRowJSON(fx.fields, fx.row, c.cols), IndentRowJSON(fx.fields, fx.row, c.want); string(got) != string(want) {
			t.Errorf("%d columns: differs from %d", c.cols, c.want)
		}
	}
}
