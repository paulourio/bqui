package results

import (
	"context"
	"slices"
	"testing"
)

// TestCopyCellsIsTheRangeWithoutHeader copies a rectangle out of a nested
// row: only the picked columns, in the picked order, no header, blank
// continuation cells kept so the range pastes with its shape.
func TestCopyCellsIsTheRangeWithoutHeader(t *testing.T) {
	g, _ := buildGrid(t, 3) // row 0: lines 0-2 (x/1/t1, t2, y/2)

	for _, c := range []struct {
		name  string
		lines []int64
		cols  []int
		want  string
	}{
		{"sku and tags", []int64{0, 1, 2}, []int{3, 5}, "x\tt1\n\tt2\ny\t\n"},
		{"display order", []int64{0}, []int{4, 3}, "1\tx\n"},
		{"null and scalar", []int64{3}, []int{1, 2}, "b\tnull\n"},
		{"column out of range", []int64{0}, []int{0, 99}, "0\t\n"},
	} {
		out, err := CopyCells(context.Background(), g, slices.Values(c.lines), c.cols, CopyLimits{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		if out.Text != c.want || out.Lines != len(c.lines) {
			t.Errorf("%s: %q (%d lines), want %q", c.name, out.Text, out.Lines, c.want)
		}
	}

	// The limits hold as for CopyLines: two lines fit, the third is cut.
	out, err := CopyCells(context.Background(), g, slices.Values([]int64{0, 1, 2}), []int{3}, CopyLimits{Lines: 2})
	if err != nil || out.Text != "x\n\n" || out.Cut != CutLines {
		t.Errorf("line cap: %+v, %v", out, err)
	}
}
