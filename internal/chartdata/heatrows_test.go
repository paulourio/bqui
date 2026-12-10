package chartdata

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/colstyle"
)

func rowNamesOf(c *Chart) []string {
	var out []string
	for _, s := range c.Series {
		out = append(out, s.Name)
	}

	return out
}

// TestBuildHeatmapRowOrder sorts a heatmap's rows apart from its
// columns, and keeps each row's values with it.
func TestBuildHeatmapRowOrder(t *testing.T) {
	g := memGrid(fields("x:STRING", "k:STRING", "v:FLOAT64"), [][]any{
		{"a", "r10", 5.0},
		{"b", "r10", 1.0},
		{"a", "r9", 1.0},
		{"b", "r9", 2.0},
		{"a", "r100", 20.0},
		{"a", "R2", 1.0},
	})

	cases := map[RowOrder][]string{
		RowsTotalDesc: {"r100", "r10", "r9", "R2"},
		RowsTotalAsc:  {"R2", "r9", "r10", "r100"},
		RowsNameAsc:   {"R2", "r9", "r10", "r100"},
		RowsNameDesc:  {"r100", "r10", "r9", "R2"},
	}

	for rows, want := range cases {
		for _, order := range []Order{XAsc, XDesc} {
			c := build(t, g, Picks{Kind: Heatmap, X: "x", Y: []string{"v"}, Breakdown: "k", Rows: rows, Order: order})

			if got := rowNamesOf(c); !slices.Equal(got, want) {
				t.Errorf("%v/%v rows %v, want %v", rows, order, got, want)
			}

			wantCols := []string{"a", "b"}
			if order == XDesc {
				wantCols = []string{"b", "a"}
			}

			if got := labels(c); !slices.Equal(got, wantCols) {
				t.Errorf("%v/%v columns %v, want %v", rows, order, got, wantCols)
			}

			r10 := slices.IndexFunc(c.Series, func(s Series) bool { return s.Name == "r10" })
			a := slices.Index(labels(c), "a")

			if r10 < 0 || c.Series[r10].Values[a] != 5 || c.Series[r10].Total != 6 {
				t.Errorf("%v/%v: r10's values moved apart from it: %+v", rows, order, c.Series)
			}
		}
	}
}

// TestBuildHeatmapRowOrderKeepsLargest: past MaxHeatRows the cap keeps
// the largest series whatever the row order.
func TestBuildHeatmapRowOrderKeepsLargest(t *testing.T) {
	var data [][]any
	for k := range MaxHeatRows + 1 {
		data = append(data, []any{"x", fmt.Sprintf("k%03d", k), float64(k + 1)})
	}

	g := memGrid(fields("x:STRING", "k:STRING", "v:FLOAT64"), data)
	c := build(t, g, Picks{Kind: Heatmap, X: "x", Y: []string{"v"}, Breakdown: "k", Rows: RowsTotalAsc})

	if len(c.Series) != MaxHeatRows || c.Series[0].Name != "k001" || c.Series[MaxHeatRows-1].Name != "k100" {
		t.Fatalf("kept %d rows, %q … %q; want k001 … k100", len(c.Series), c.Series[0].Name, c.Series[len(c.Series)-1].Name)
	}
}

// TestBuildRowOrderOnlyHeatmap: other kinds keep the legend order.
func TestBuildRowOrderOnlyHeatmap(t *testing.T) {
	g := memGrid(fields("x:STRING", "k:STRING", "v:FLOAT64"), [][]any{{"a", "small", 1.0}, {"a", "big", 9.0}})
	c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"v"}, Breakdown: "k", Rows: RowsNameAsc})

	if got := rowNamesOf(c); !slices.Equal(got, []string{"big", "small"}) {
		t.Fatalf("bar series %v", got)
	}
}

func TestNaturalCompare(t *testing.T) {
	sorted := []string{"", "1", "01", "2", "10", "a", "a2", "a10", "a10b", "b", "x9y", "x10"}

	for i, a := range sorted {
		for j, b := range sorted {
			if got, want := naturalCompare(a, b), compareInts(i, j); got != want {
				t.Errorf("naturalCompare(%q, %q) = %d, want %d", a, b, got, want)
			}
		}
	}
}

func compareInts(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}

	return 0
}

// TestBuildFormatPick: a format pick covers every series, counts
// included; without one, counts stay plain and the others take
// Options.Format.
func TestBuildFormatPick(t *testing.T) {
	g := memGrid(fields("x:STRING", "v:FLOAT64"), [][]any{{"a", 0.125}, {"a", 0.5}})
	r := resolved(t, Picks{Kind: Heatmap, X: "x", Y: []string{"v"}}, g)

	pct, _ := colstyle.NumberSpec(colstyle.FormatPercent)
	cases := []struct {
		format colstyle.FormatKind
		prec   colstyle.Precision
		agg    Agg
		want   string
	}{
		{"", colstyle.PrecisionAuto, Sum, "0.625"}, // Options.Format is nil: Number
		{colstyle.FormatPercent, colstyle.PrecisionAuto, Sum, "62.5%"},
		{colstyle.FormatPercent, colstyle.Decimals(0), Sum, "63%"},
		{colstyle.FormatShortCurrency, colstyle.PrecisionAuto, Sum, "$1"},
		{colstyle.FormatShortCurrency, colstyle.Decimals(2), Sum, "$0.63"},
		{colstyle.FormatRatio, colstyle.Decimals(2), Avg, "0.31"},
		{colstyle.FormatRatio, colstyle.PrecisionAuto, Avg, "0.3125"},
		{colstyle.FormatPercent, colstyle.PrecisionAuto, Count, "200%"},
		{"", colstyle.PrecisionAuto, Count, "2"},
	}

	for _, c := range cases {
		rr := r
		rr.Picks.Format, rr.Picks.Precision, rr.Picks.Agg = c.format, c.prec, c.agg
		tb := newTableIn(privateBudget(), g, rr)
		extend(t, tb)

		ch, err := Build(t.Context(), tb, rr, Options{Complete: true})
		if err != nil {
			t.Fatal(err)
		}

		if got := ch.FormatAt(0, 0); got != c.want {
			t.Errorf("%q (precision %v) %v: %q, want %q", c.format, c.prec, c.agg, got, c.want)
		}

		if c.format == colstyle.FormatPercent && c.prec.IsAuto() && ch.AxisFormat() != pct {
			t.Errorf("%q %v: axis format %+v", c.format, c.agg, ch.AxisFormat())
		}
	}
}

// TestPicksNewKeys round-trips the keys added after the first release
// and reads picks stored before them as the defaults.
func TestPicksNewKeys(t *testing.T) {
	for rows := range RowOrder(len(rowNames)) {
		for _, f := range []colstyle.FormatKind{"", colstyle.FormatShortCurrency, colstyle.FormatRatio, colstyle.FormatDuration} {
			for _, hide := range []bool{false, true} {
				roundTrip(t, Picks{Kind: Heatmap, X: "x", Y: []string{"v"}, Rows: rows, Format: f, HideValues: hide})
			}
		}
	}

	old := `{"v":1,"type":"heatmap","x":"x","y":["v"],"scale":"linear","order":"x-asc","agg":"sum","heat":"min-avg-max"}`

	p, err := Decode([]byte(old))
	if err != nil || p.Rows != RowsTotalDesc || p.Format != "" || p.HideValues {
		t.Fatalf("old picks: %+v, %v", p, err)
	}

	b, err := p.Encode()
	if err != nil || string(b) != old {
		t.Fatalf("defaults re-encode as %s, %v; want %s", b, err, old)
	}

	p, err = Decode([]byte(`{"v":1,"type":"heatmap","x":"x","y":["v"],"rows":"sideways","format":"yesno"}`))
	if err != nil || p.Rows != RowsTotalDesc || p.Format != "" {
		t.Fatalf("unknown values: %+v, %v", p, err)
	}

	for _, f := range []colstyle.FormatKind{colstyle.FormatYesNo, colstyle.FormatSeconds, "sparkline"} {
		if err := (Picks{Format: f}).Validate(); err == nil {
			t.Errorf("format %q validated", f)
		}
	}

	if err := (Picks{Rows: RowOrder(len(rowNames))}).Validate(); err == nil {
		t.Error("an out-of-range row order validated")
	}
}

// TestPicksPrecision round-trips a picked format's precision and reads
// retired Ratio picks with the decimals they showed.
func TestPicksPrecision(t *testing.T) {
	// A precision round-trips with its format, 0 decimals included.
	for _, prec := range colstyle.Precisions {
		roundTrip(t, Picks{Kind: Heatmap, X: "x", Y: []string{"v"}, Format: colstyle.FormatRatio, Precision: prec})
	}

	b, err := Picks{Kind: Bar, X: "x", Y: []string{"v"}, Format: colstyle.FormatNumber, Precision: colstyle.Decimals(0)}.Encode()
	if err != nil || !strings.Contains(string(b), `"format":"number","precision":0`) {
		t.Fatalf("explicit 0 precision encodes as %s, %v", b, err)
	}

	// Ratio with 2, 3 or 4 decimals is saved as the retired kind with
	// those decimals, which an older bqui shows the same; it ignores a
	// precision, so other decimals keep "ratiofull" and the precision.
	for prec, want := range map[colstyle.Precision]string{
		colstyle.PrecisionAuto: `"format":"ratiofull","hide`,
		colstyle.Decimals(0):   `"format":"ratiofull","precision":0`,
		colstyle.Decimals(1):   `"format":"ratiofull","precision":1`,
		colstyle.Decimals(2):   `"format":"ratio2","hide`,
		colstyle.Decimals(3):   `"format":"ratio","hide`,
		colstyle.Decimals(4):   `"format":"ratio4","hide`,
		colstyle.Decimals(5):   `"format":"ratiofull","precision":5`,
		colstyle.Decimals(6):   `"format":"ratiofull","precision":6`,
	} {
		b, err := Picks{Kind: Heatmap, X: "x", Y: []string{"v"}, Format: colstyle.FormatRatio, Precision: prec, HideValues: true}.Encode()
		if err != nil || !strings.Contains(string(b), want) {
			t.Errorf("Ratio precision %v encodes as %s, %v; want %s", prec, b, err, want)
		}
	}

	// Retired Ratio kinds decode to Ratio with their decimals, as in
	// sidecars; "ratiofull" is today's Ratio with Auto. A stored precision
	// overrides the one a retired kind implies; an out-of-range one keeps
	// it.
	for stored, want := range map[string]colstyle.Precision{
		`"format":"ratio2"`:                  colstyle.Decimals(2),
		`"format":"ratio"`:                   colstyle.Decimals(3),
		`"format":"ratio4"`:                  colstyle.Decimals(4),
		`"format":"ratiofull"`:               colstyle.PrecisionAuto,
		`"format":"ratio2","precision":5`:    colstyle.Decimals(5),
		`"format":"ratio2","precision":9`:    colstyle.Decimals(2),
		`"format":"ratiofull","precision":0`: colstyle.Decimals(0),
	} {
		p, err := Decode([]byte(`{"v":1,"type":"heatmap","x":"x","y":["v"],` + stored + `}`))
		if err != nil || p.Format != colstyle.FormatRatio || p.Precision != want {
			t.Errorf("chart picks with %s: got %q precision %v, %v; want ratiofull precision %v", stored, p.Format, p.Precision, err, want)
		}
	}

	// A precision needs a number format: without one it reads as Auto and
	// does not validate.
	for _, stored := range []string{`"precision":2`, `"format":"yesno","precision":2`} {
		p, err := Decode([]byte(`{"v":1,"type":"heatmap","x":"x","y":["v"],` + stored + `}`))
		if err != nil || p.Format != "" || !p.Precision.IsAuto() {
			t.Errorf("chart picks with %s: got %q precision %v, %v", stored, p.Format, p.Precision, err)
		}
	}

	if err := (Picks{Precision: colstyle.Decimals(2)}).Validate(); err == nil {
		t.Error("a precision without a number format validated")
	}

	if err := (Picks{Format: colstyle.FormatNumber, Precision: colstyle.Precision(9)}).Validate(); err == nil {
		t.Error("an out-of-range precision validated")
	}
}
