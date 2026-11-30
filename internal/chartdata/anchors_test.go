package chartdata

import (
	"testing"
)

// heat builds a one-row heatmap with one cell per value of y.
func heat(t *testing.T, typ string, ys ...any) *Chart {
	t.Helper()

	rows := make([][]any, len(ys))
	for i, y := range ys {
		rows[i] = []any{string(rune('a' + i)), y}
	}

	return build(t, memGrid(fields("c:STRING", "v:"+typ), rows), Picks{Kind: Heatmap, X: "c", Y: []string{"v"}})
}

func anchorTexts(c *Chart, a [3]float64) [3]string {
	f := c.AnchorFormat(a)

	return [3]string{f(a[0]), f(a[1]), f(a[2])}
}

func TestAnchorFormat(t *testing.T) {
	// FLOAT64: min and max are cells, shown as they are; the mean is
	// computed, rounded to 4 significant digits and marked.
	c := heat(t, "FLOAT64", 500.0, 525.0, 600.0)
	if got := anchorTexts(c, [3]float64{500, 1625.0 / 3, 600}); got != [3]string{"500", "≈541.7", "600"} {
		t.Fatalf("FLOAT64 anchors %q", got)
	}

	// Control: a computed anchor that rounds to itself is not marked.
	if got := anchorTexts(c, [3]float64{500, 550, 600}); got[1] != "550" {
		t.Fatalf("an exact computed anchor reads %q", got[1])
	}

	// Close anchors get the digits that tell them apart.
	if got := anchorTexts(c, [3]float64{1000.01, 1000.02, 1000.03}); got != [3]string{"1,000.01", "1,000.02", "1,000.03"} {
		t.Fatalf("close anchors %q", got)
	}

	// A NUMERIC cell is a data value: its exact digits, not the float's.
	n := heat(t, "NUMERIC", "0.1", "1", "2")
	if got := anchorTexts(n, [3]float64{0.1, 7.0 / 3, 2}); got != [3]string{"0.1", "≈2.333", "2"} {
		t.Fatalf("NUMERIC anchors %q", got)
	}

	// An INT64 sum past 2^53 keeps its exact digits as a data anchor.
	big := int64(1)<<53 + 1
	rows := [][]any{{"a", big}, {"a", big}, {"b", int64(1)}}
	i := build(t, memGrid(fields("c:STRING", "v:INT64"), rows), Picks{Kind: Heatmap, X: "c", Y: []string{"v"}})

	if got := anchorTexts(i, [3]float64{1, 2 * float64(big) / 2, 2 * float64(big)}); got[2] != "18,014,398,509,481,986" {
		t.Fatalf("INT64 data anchor %q", got[2])
	}
}

func TestApartDigits(t *testing.T) {
	cases := []struct {
		a    [3]float64
		want int
	}{
		{[3]float64{1, 2, 3}, 4},
		{[3]float64{5, 5, 5}, 4},
		{[3]float64{1000.01, 1000.02, 1000.03}, 6},
		{[3]float64{1, 1 + 1e-14, 2}, 15},
	}

	for _, c := range cases {
		if got := apartDigits(c.a); got != c.want {
			t.Errorf("apartDigits(%v) = %d, want %d", c.a, got, c.want)
		}
	}
}
