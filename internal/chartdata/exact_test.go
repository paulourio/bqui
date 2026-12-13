package chartdata

import (
	"testing"

	"github.com/paulourio/bqui/internal/results"
)

// TestBigNumericAverage: a BIGNUMERIC mean past nine fraction digits is
// computed exactly and shown rounded with "≈"; NUMERIC still rounds to
// nine digits as BigQuery does, and an exact BIGNUMERIC mean stays exact
// (controls).
func TestBigNumericAverage(t *testing.T) {
	avg := func(typ string, vals ...string) string {
		t.Helper()

		fields := []results.Field{{Name: "k", Type: results.TypeString}, {Name: "v", Type: typ}}
		rows := make([][]any, len(vals))

		for i, v := range vals {
			rows[i] = []any{"a", v}
		}

		return build(t, memGrid(fields, rows), Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: Avg}).FormatAt(0, 0)
	}

	for _, c := range []struct {
		typ  string
		vals []string
		want string
	}{
		{results.TypeBigNumeric, []string{"0.000000001", "0"}, "≈0.0000000005"},
		{results.TypeBigNumeric, []string{"1", "0", "0"}, "≈0.333333333333333"},
		{results.TypeBigNumeric, []string{"1", "2"}, "1.5"},
		{results.TypeNumeric, []string{"0.000000001", "0"}, "0.000000001"},
		{results.TypeNumeric, []string{"1", "0", "0"}, "0.333333333"},
	} {
		if got := avg(c.typ, c.vals...); got != c.want {
			t.Errorf("%s AVG%q = %q, want %q", c.typ, c.vals, got, c.want)
		}
	}
}

// TestNumericExtremeExact: a value past the exact range (over 2^63 units
// of 10^-9) no longer rounds an exact winner; a winner past that range
// is still shown with "≈" (control).
func TestNumericExtremeExact(t *testing.T) {
	fields := []results.Field{{Name: "k", Type: results.TypeString}, {Name: "v", Type: results.TypeNumeric}}
	rows := [][]any{{"a", "10000000000"}, {"a", "1234567.123456789"}}

	if got := build(t, memGrid(fields, rows), Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: Min}).FormatAt(0, 0); got != "1,234,567.123456789" {
		t.Errorf("MIN = %q, want the exact 1,234,567.123456789", got)
	}

	if got := build(t, memGrid(fields, rows), Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: Max}).FormatAt(0, 0); got[:len("≈")] != "≈" {
		t.Errorf("control: MAX = %q, want ≈", got)
	}
}

// TestBandsAtLeftEdge: Bands.At finds group g at the left edge of its
// first bar in every layout of 1 to 300 groups across a range of widths;
// one pixel before the first group is outside (control).
func TestBandsAtLeftEdge(t *testing.T) {
	for _, kind := range []Kind{Heatmap, Bar} {
		for shown := 1; shown <= 300; shown++ {
			c := &Chart{Kind: kind, X: XInfo{Class: Band}, Groups: make([]Group, shown), Series: []Series{{Name: "s"}}}

			for w := shown * 2; w <= shown*2+50; w++ {
				b := c.Bands(float64(w))

				for g := range b.Shown {
					x0, x1 := b.Bar(g, 0)
					if got, ok := b.At(x0); !ok || got != g {
						t.Fatalf("%v width %d shown %d: At(Bar(%d).x0) = %d, %v", kind, w, b.Shown, g, got, ok)
					}

					if got, ok := b.At((x0 + x1) / 2); !ok || got != g {
						t.Fatalf("%v width %d: At(middle of %d) = %d", kind, w, g, got)
					}
				}

				if _, ok := b.At(float64(w) + 1); ok {
					t.Fatalf("control: width %d: a pixel past the end is in a group", w)
				}
			}
		}
	}

	if _, ok := (&Chart{Kind: Heatmap, Groups: make([]Group, 3), Series: []Series{{}}}).Bands(30).At(-1); ok {
		t.Error("control: -1 px is in a group")
	}
}
