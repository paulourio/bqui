package chartdata

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// memGrid is a complete in-memory grid of rows.
func memGrid(fs []results.Field, rows [][]any) *results.Grid {
	m := &results.MemoryStore{}
	g := results.NewGrid(fs, m)
	results.AppendRows(g, m, rows)
	g.Finish(nil)

	return g
}

// build charts every row of g with p on a private budget.
func build(t *testing.T, g *results.Grid, p Picks) *Chart {
	t.Helper()

	c, _ := buildIn(t, privateBudget(), g, p)

	return c
}

func buildIn(t *testing.T, b *memBudget, g *results.Grid, p Picks) (*Chart, *Table) {
	t.Helper()

	r := resolved(t, p, g)
	tb := newTableIn(b, g, r)
	extend(t, tb)

	loaded, _, complete := g.Size()

	c, err := Build(t.Context(), tb, r, Options{Loaded: loaded, Complete: complete, Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}

	return c, tb
}

func values(c *Chart, s int) []float64 { return c.Series[s].Values }

func labels(c *Chart) []string {
	var ls []string
	for _, g := range c.Groups {
		ls = append(ls, g.Label)
	}

	return ls
}

func sameFloats(a, b []float64) bool {
	return slices.EqualFunc(a, b, func(x, y float64) bool { return x == y || math.IsNaN(x) && math.IsNaN(y) })
}

func TestBuildAggregations(t *testing.T) {
	g := memGrid(fields("k:STRING", "v:FLOAT64"), [][]any{
		{"b", 2.0}, {"a", 1.0}, {"b", nil}, {"a", 3.0}, {"b", 7.0}, {"c", nil},
	})

	want := map[Agg][]float64{
		Sum:   {4, 9, math.NaN()},
		Avg:   {2, 4.5, math.NaN()}, // the NULL is not a 0: (2+7)/2
		Min:   {1, 2, math.NaN()},
		Max:   {3, 7, math.NaN()},
		Count: {2, 2, math.NaN()},
	}

	for agg, w := range want {
		c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: agg})
		if got := values(c, 0); !sameFloats(got, w) || !reflect.DeepEqual(labels(c), []string{"a", "b", "c"}) {
			t.Errorf("%v: values %v over %v, want %v", agg, got, labels(c), w)
		}
	}
}

func TestBuildCountOnText(t *testing.T) {
	g := memGrid(fields("k:STRING", "s:STRING"), [][]any{{"a", "x"}, {"a", nil}, {"a", "y"}, {"b", "z"}})

	c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"s"}, Agg: Count})
	if got := values(c, 0); !sameFloats(got, []float64{2, 1}) || c.Series[0].Total != 3 {
		t.Fatalf("Count of STRING = %v, total %v", got, c.Series[0].Total)
	}
}

// hover is FormatAt of every group of series 0.
func hover(c *Chart) []string {
	var hs []string
	for g := range c.Groups {
		hs = append(hs, c.FormatAt(0, float64(g)))
	}

	return hs
}

func TestBuildExactInt64(t *testing.T) {
	big := int64(1)<<53 + 1
	g := memGrid(fields("k:STRING", "v:INT64"), [][]any{
		{"a", big}, {"a", big}, {"b", int64(math.MaxInt64)}, {"b", int64(math.MaxInt64)}, {"c", big}, {"c", big + 2},
	})

	want := map[Agg][]string{
		// The sum of b overflows int64: the float stands in, marked.
		Sum: {"18,014,398,509,481,986", "≈18,446,744,073,709,600,000", "18,014,398,509,481,988"},
		Min: {"9,007,199,254,740,993", "9,223,372,036,854,775,807", "9,007,199,254,740,993"},
		Max: {"9,007,199,254,740,993", "9,223,372,036,854,775,807", "9,007,199,254,740,995"},
		// AVG of INT64 is a FLOAT64, as in BigQuery; past 2^53 it is not
		// the exact mean, so it says "≈".
		Avg:   {"≈9,007,199,254,740,990", "≈9,223,372,036,854,780,000", "≈9,007,199,254,740,990"},
		Count: {"2", "2", "2"},
	}

	for agg, w := range want {
		if got := hover(build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: agg})); !reflect.DeepEqual(got, w) {
			t.Errorf("%v: hover %q, want %q", agg, got, w)
		}
	}
}

func TestBuildExactDecimals(t *testing.T) {
	g := memGrid(fields("k:STRING", "v:NUMERIC", "w:BIGNUMERIC"), [][]any{
		{"a", "0.1", "1"}, {"a", "0.2", "0.12345678901"}, {"b", "1", "2"}, {"b", "2", "2"}, {"b", "2", nil},
	})

	cases := []struct {
		p    Picks
		want []string
	}{
		{Picks{Kind: Bar, X: "k", Y: []string{"v"}}, []string{"0.3", "5"}},
		{Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: Avg}, []string{"0.15", "1.666666667"}},
		{Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: Max}, []string{"0.2", "2"}},
		// 11 fraction digits do not fit the exact form: "≈".
		{Picks{Kind: Bar, X: "k", Y: []string{"w"}}, []string{"≈1.12345678901", "4"}},
	}

	for _, c := range cases {
		if got := hover(build(t, g, c.p)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: hover %q, want %q", c.p, got, c.want)
		}
	}

	// Control: FLOAT64 shows the float64 result as BigQuery does.
	f := memGrid(fields("k:STRING", "v:FLOAT64"), [][]any{{"a", 0.1}, {"a", 0.2}})
	if got := hover(build(t, f, Picks{Kind: Bar, X: "k", Y: []string{"v"}})); got[0] != "0.30000000000000004" {
		t.Fatalf("FLOAT64 sum %q", got)
	}

	// Lines read the exact value at a point's X.
	line := memGrid(fields("x:INT64", "v:NUMERIC"), [][]any{{int64(1), "0.1"}, {int64(1), "0.2"}})
	if c := build(t, line, Picks{X: "x", Y: []string{"v"}}); c.FormatAt(0, 1) != "0.3" || c.FormatAt(0, 2) != "—" {
		t.Fatalf("line hover %q %q", c.FormatAt(0, 1), c.FormatAt(0, 2))
	}
}

func TestBuildCountsNaN(t *testing.T) {
	g := memGrid(fields("k:STRING", "v:FLOAT64"), [][]any{{"a", 1.0}, {"a", math.NaN()}, {"a", nil}})

	if c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: Count}); values(c, 0)[0] != 2 {
		t.Fatalf("COUNT over {1, NaN, NULL} = %v, want 2", values(c, 0))
	}

	if c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}}); values(c, 0)[0] != 1 {
		t.Fatalf("SUM skips NaN: %v", values(c, 0))
	}
}

func TestParseScaled(t *testing.T) {
	cases := []struct {
		in string
		n  int64
		ok bool
	}{
		{"0.1", 100_000_000, true},
		{"-12.5", -12_500_000_000, true},
		{".25", 250_000_000, true},
		{"3", 3_000_000_000, true},
		{"1.5000000000000", 1_500_000_000, true},
		{"+2", 2_000_000_000, true},
		{"9223372036.854775807", math.MaxInt64, true},
		{"9223372036.854775808", 0, false},
		{"0.1234567891", 0, false},
		{"1e5", 0, false},
		{"", 0, false},
		{"-", 0, false},
		{"1.2.3", 0, false},
	}

	for _, c := range cases {
		if n, ok := parseScaled(c.in); n != c.n || ok != c.ok {
			t.Errorf("parseScaled(%q) = %d, %v", c.in, n, ok)
		}
	}

	if scaledText(-1) != "-0.000000001" || scaledText(math.MinInt64+1) != "-9223372036.854775807" {
		t.Fatalf("scaledText %q", scaledText(-1))
	}
}

func salesGrid() *results.Grid {
	return memGrid(fields("day:DATE", "country:STRING", "revenue:FLOAT64", "orders:INT64"), [][]any{
		{"2024-01-01", "BR", 10.0, int64(1)},
		{"2024-01-01", "US", 30.0, int64(2)},
		{"2024-01-02", "BR", 20.0, int64(3)},
		{"2024-01-02", "AR", 5.0, int64(4)},
	})
}

func names(c *Chart) []string {
	var ns []string
	for _, s := range c.Series {
		ns = append(ns, s.Name)
	}

	return ns
}

func TestBuildSeriesNames(t *testing.T) {
	g := salesGrid()

	cases := []struct {
		p    Picks
		want []string
	}{
		{Picks{X: "day", Y: []string{"revenue", "orders"}}, []string{"revenue", "orders"}},
		{Picks{X: "day", Y: []string{"revenue"}, Breakdown: "country"}, []string{"BR", "US", "AR"}},
		{
			Picks{X: "day", Y: []string{"revenue", "orders"}, Breakdown: "country"},
			[]string{"revenue · BR", "revenue · US", "revenue · AR", "orders · AR", "orders · BR", "orders · US"},
		},
	}

	for _, c := range cases {
		ch := build(t, g, c.p)
		if got := names(ch); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: series %v, want %v", c.p, got, c.want)
		}
	}

	ch := build(t, g, cases[2].p)
	if s := ch.Series[0]; s.Y != "revenue" || s.Key != "BR" || s.Total != 30 {
		t.Fatalf("series 0 = %+v", s)
	}
}

// seriesGrid has n breakdown values k00…, value k+1 for value k (so the
// largest last), one row each at X "x".
func seriesGrid(n int) *results.Grid {
	rows := make([][]any, n)
	for k := range rows {
		rows[k] = []any{"x", fmt.Sprintf("k%03d", k), float64(k + 1)}
	}

	return memGrid(fields("x:STRING", "k:STRING", "v:FLOAT64"), rows)
}

func TestBuildSeriesLimit(t *testing.T) {
	c := build(t, seriesGrid(MaxSeries), Picks{Kind: Bar, X: "x", Y: []string{"v"}, Breakdown: "k"})
	if len(c.Series) != MaxSeries || slices.ContainsFunc(c.Notes, func(n Note) bool { return n.Kind == NoteSeries }) {
		t.Fatalf("12 series: %d drawn, notes %v", len(c.Series), c.Notes)
	}

	c = build(t, seriesGrid(MaxSeries+1), Picks{Kind: Bar, X: "x", Y: []string{"v"}, Breakdown: "k"})
	if len(c.Series) != MaxSeries || !hasNote(c.Notes, NoteSeries, "+1 more series not shown") {
		t.Fatalf("13 series: %d drawn, notes %v", len(c.Series), c.Notes)
	}

	if c.Series[0].Name != "k012" || c.Series[MaxSeries-1].Name != "k001" {
		t.Fatalf("kept %v, want the largest first", names(c))
	}
}

func TestBuildSeriesTiesByName(t *testing.T) {
	g := memGrid(fields("x:STRING", "k:STRING", "v:FLOAT64"), [][]any{{"x", "b", 1.0}, {"x", "c", 2.0}, {"x", "a", 1.0}})

	if got := names(build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"v"}, Breakdown: "k"})); !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Fatalf("series %v", got)
	}
}

// heatGrid has cols X values and rows breakdown values, one cell each.
func heatGrid(cols, rows int) *results.Grid {
	var data [][]any

	for x := range cols {
		for k := range rows {
			data = append(data, []any{fmt.Sprintf("x%03d", x), fmt.Sprintf("k%03d", k), 1.0})
		}
	}

	return memGrid(fields("x:STRING", "k:STRING", "v:FLOAT64"), data)
}

func TestBuildHeatmapLimits(t *testing.T) {
	cases := []struct {
		cols, rows int
		note       string
	}{
		{MaxHeatCols, MaxHeatRows, ""},
		{MaxHeatCols + 1, 2, "Showing 500 of 501 columns"},
		{2, MaxHeatRows + 1, "Showing 100 of 101 rows"},
		{MaxHeatCols + 1, MaxHeatRows + 1, "Showing 500 of 501 columns and 100 of 101 rows"},
	}

	for _, c := range cases {
		ch := build(t, heatGrid(c.cols, c.rows), Picks{Kind: Heatmap, X: "x", Y: []string{"v"}, Breakdown: "k"})

		if len(ch.Groups) != min(c.cols, MaxHeatCols) || len(ch.Series) != min(c.rows, MaxHeatRows) {
			t.Errorf("%d×%d: drawn %d×%d", c.cols, c.rows, len(ch.Groups), len(ch.Series))
		}

		heat := slices.IndexFunc(ch.Notes, func(n Note) bool { return n.Kind == NoteHeat })
		if c.note == "" && heat >= 0 || c.note != "" && (heat < 0 || ch.Notes[heat].Text != c.note) {
			t.Errorf("%d×%d: notes %v, want %q", c.cols, c.rows, ch.Notes, c.note)
		}

		if slices.ContainsFunc(ch.Notes, func(n Note) bool { return n.Kind == NoteSeries }) {
			t.Errorf("%d×%d: a series note on a heatmap", c.cols, c.rows)
		}
	}
}

func TestBuildBarLimit(t *testing.T) {
	for _, n := range []int{MaxBars, MaxBars + 1} {
		ch := build(t, heatGrid(n, 1), Picks{Kind: Stacked, X: "x", Y: []string{"v"}})

		note := hasNote(ch.Notes, NoteBars, "Showing 1,000 of 1,001 bars")
		if len(ch.Groups) != MaxBars || note != (n > MaxBars) {
			t.Errorf("%d groups: %d drawn, notes %v", n, len(ch.Groups), ch.Notes)
		}
	}
}

func TestBuildOrderByY(t *testing.T) {
	g := memGrid(fields("k:STRING", "a:FLOAT64", "b:FLOAT64"), [][]any{
		{"p", 1.0, 1.0}, {"q", 5.0, nil}, {"r", 2.0, 0.0}, {"s", 1.0, 4.0},
	})

	// Totals across series: p 2, q 5, r 2, s 5.
	asc := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"a", "b"}, Order: YAsc})
	if got := labels(asc); !reflect.DeepEqual(got, []string{"p", "r", "q", "s"}) {
		t.Fatalf("Y ascending: %v", got)
	}

	desc := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"a", "b"}, Order: YDesc})
	if got := labels(desc); !reflect.DeepEqual(got, []string{"q", "s", "p", "r"}) {
		t.Fatalf("Y descending: %v", got)
	}

	if desc.Groups[0].Total != 5 || !sameFloats(values(desc, 1), []float64{math.NaN(), 4, 1, 0}) {
		t.Fatalf("groups %+v, b %v", desc.Groups, values(desc, 1))
	}

	xdesc := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"a"}, Order: XDesc})
	if got := labels(xdesc); !reflect.DeepEqual(got, []string{"s", "r", "q", "p"}) {
		t.Fatalf("X descending: %v", got)
	}
}

func TestBuildContinuous(t *testing.T) {
	g := salesGrid()

	c := build(t, g, Picks{X: "day", Y: []string{"revenue"}, Order: XDesc})
	if c.X.Class != Continuous || !c.X.Descending || c.Groups != nil || c.X.Axis != chart.TimeAxisCivil {
		t.Fatalf("X %+v", c.X)
	}

	d1, d2 := float64(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()), float64(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC).UnixMicro())

	want := []chart.Point{{X: d1, Y: 40}, {X: d2, Y: 25}}
	if !reflect.DeepEqual(c.Series[0].Points, want) || c.XDomain != (chart.Domain{Min: d1, Max: d2}) {
		t.Fatalf("points %v domain %v", c.Series[0].Points, c.XDomain)
	}

	if c.YDomain != (chart.Domain{Min: 25, Max: 40}) || !c.HasY {
		t.Fatalf("Y domain %v", c.YDomain)
	}

	// A series without a value at an X has no point there.
	c = build(t, g, Picks{X: "day", Y: []string{"revenue"}, Breakdown: "country"})
	if us := c.Series[1]; us.Name != "US" || len(us.Points) != 1 || us.Points[0].X != d1 {
		t.Fatalf("US points %+v", us)
	}
}

func TestBuildLogSkips(t *testing.T) {
	g := memGrid(fields("k:STRING", "v:FLOAT64"), [][]any{{"a", 0.0}, {"a", 10.0}, {"b", -3.0}, {"c", 100.0}, {"c", nil}})

	c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}, Scale: Log10})
	if !hasNote(c.Notes, NoteLogSkipped, "Log scale skips 2 zero or negative values") {
		t.Fatalf("notes %v", c.Notes)
	}

	if !sameFloats(values(c, 0), []float64{10, math.NaN(), 100}) || c.YDomain != (chart.Domain{Min: 10, Max: 100}) {
		t.Fatalf("values %v domain %v", values(c, 0), c.YDomain)
	}

	// A line walks its rows twice (count, then fill) and tallies once.
	line := memGrid(fields("x:INT64", "v:FLOAT64"), [][]any{{int64(1), 0.0}, {int64(2), 10.0}, {int64(3), -3.0}, {int64(3), 5.0}, {int64(4), -1.0}})
	if lc := build(t, line, Picks{X: "x", Y: []string{"v"}, Scale: Log10}); !hasNote(lc.Notes, NoteLogSkipped, "Log scale skips 3 zero or negative values") {
		t.Fatalf("line notes %v", lc.Notes)
	}

	// One skipped value reads in the singular.
	one := memGrid(fields("x:INT64", "v:FLOAT64"), [][]any{{int64(1), 0.0}, {int64(2), 10.0}})
	if oc := build(t, one, Picks{X: "x", Y: []string{"v"}, Scale: Log10}); !hasNote(oc.Notes, NoteLogSkipped, "Log scale skips 1 zero or negative value") {
		t.Fatalf("one skipped: notes %v", oc.Notes)
	}

	// Count draws counts: nothing to skip.
	c = build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}, Scale: Log10, Agg: Count})
	if slices.ContainsFunc(c.Notes, func(n Note) bool { return n.Kind == NoteLogSkipped }) {
		t.Fatalf("Count on log: notes %v", c.Notes)
	}
}

func TestBuildStackedDomain(t *testing.T) {
	g := memGrid(fields("k:STRING", "a:FLOAT64", "b:FLOAT64"), [][]any{{"p", 3.0, -2.0}, {"q", 4.0, 5.0}, {"r", -6.0, nil}})

	c := build(t, g, Picks{Kind: Stacked, X: "k", Y: []string{"a", "b"}})
	if c.YDomain != (chart.Domain{Min: -6, Max: 9}) {
		t.Fatalf("stacked domain %v", c.YDomain)
	}

	pos := memGrid(fields("k:STRING", "a:FLOAT64"), [][]any{{"p", 3.0}, {"q", 4.0}})
	if c := build(t, pos, Picks{Kind: Bar, X: "k", Y: []string{"a"}}); c.YDomain != (chart.Domain{Min: 0, Max: 4}) {
		t.Fatalf("bar domain %v, want it to include 0", c.YDomain)
	}
}

// On the Percent scale each value is its share of its group's absolute
// total: shares stack to 100% (a negative one down from zero), the
// total keeps data units, and a group of zeros draws nothing above 0.
func TestBuildPercent(t *testing.T) {
	g := memGrid(fields("k:STRING", "a:FLOAT64", "b:FLOAT64"), [][]any{
		{"p", 3.0, 1.0}, {"q", 1.0, nil}, {"r", -1.0, 3.0}, {"s", 0.0, 0.0},
	})

	c := build(t, g, Picks{Kind: Stacked, X: "k", Y: []string{"a", "b"}, Scale: Percent})
	if c.Scale != Percent || !slices.Equal(names(c), []string{"a", "b"}) || !slices.Equal(labels(c), []string{"p", "q", "r", "s"}) {
		t.Fatalf("scale %v, series %q, groups %q", c.Scale, names(c), labels(c))
	}

	abs := []float64{4, 1, 4, 0}
	for g, want := range abs {
		if c.Groups[g].Abs != want {
			t.Fatalf("group %d: Abs %v, want %v", g, c.Groups[g].Abs, want)
		}
	}

	// Shares are sizes: a group's add up to 1, the negative one's too.
	shares := [][]float64{{0.75, 1, 0.25, 0}, {0.25, math.NaN(), 0.75, 0}}
	drawn := [][]float64{{0.75, 1, -0.25, 0}, {0.25, math.NaN(), 0.75, 0}}

	for s, want := range shares {
		var got, bars []float64
		for g := range c.Groups {
			got, bars = append(got, c.Share(s, g)), append(bars, c.BarValue(s, g))
		}

		if !sameFloats(got, want) || !sameFloats(bars, drawn[s]) {
			t.Fatalf("series %d: shares %v, want %v; drawn %v, want %v", s, got, want, bars, drawn[s])
		}
	}

	if got := []float64{c.TotalShare(0), c.TotalShare(2), c.TotalShare(3), c.TotalShare(4)}; !sameFloats(got, []float64{1, 1, 0, math.NaN()}) {
		t.Fatalf("TotalShare = %v", got)
	}

	segs, total := c.Stack(0, nil)
	if !reflect.DeepEqual(segs, []Segment{{0, 0, 0.75}, {1, 0.75, 1}}) || total != 4 {
		t.Fatalf("Stack(p) = %v, total %v", segs, total)
	}

	segs, total = c.Stack(2, nil)
	if !reflect.DeepEqual(segs, []Segment{{0, -0.25, 0}, {1, 0, 0.75}}) || total != 2 {
		t.Fatalf("Stack(r) = %v, total %v", segs, total)
	}

	if !hasNote(c.Notes, NotePercentNegative, "Shares use the size of negative values in 1 group") {
		t.Fatalf("notes %v", c.Notes)
	}

	if c.YDomain != (chart.Domain{Min: -0.25, Max: 1}) || c.AxisFormat() != numfmt.Percent() {
		t.Fatalf("domain %v, axis format %v", c.YDomain, c.AxisFormat())
	}

	if got := c.FormatShare(c.Share(0, 0)); got != "75%" || c.FormatShare(math.NaN()) != "—" || c.FormatTotal(total) != "2" {
		t.Fatalf("FormatShare = %q, FormatTotal = %q", got, c.FormatTotal(total))
	}

	// Grouped bars: the tallest share sets the top, zero stays in.
	bars := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"a", "b"}, Scale: Percent})
	if bars.YDomain != (chart.Domain{Min: -0.25, Max: 1}) || bars.BarValue(1, 2) != 0.75 {
		t.Fatalf("bars: domain %v, BarValue %v", bars.YDomain, bars.BarValue(1, 2))
	}

	// The control: on a linear scale bars draw their values.
	lin := build(t, g, Picks{Kind: Stacked, X: "k", Y: []string{"a", "b"}})
	if lin.BarValue(0, 0) != 3 || lin.YDomain != (chart.Domain{Min: -1, Max: 4}) || lin.AxisFormat() == numfmt.Percent() ||
		slices.ContainsFunc(lin.Notes, func(n Note) bool { return n.Kind == NotePercentNegative }) {
		t.Fatalf("linear: BarValue %v, domain %v, notes %v", lin.BarValue(0, 0), lin.YDomain, lin.Notes)
	}
}

// Shares that add up past 1 in float64 keep the axis at 100%.
func TestBuildPercentStaysWithin100(t *testing.T) {
	rows := [][]any{
		{"a", 0.1, 0.2, 0.7}, {"b", 1.0 / 3, 1.0 / 3, 1.0 / 3}, {"c", 0.3, 0.6, 0.1}, {"d", 1e-9, 7.0, 1e300},
	}
	g := memGrid(fields("k:STRING", "x:FLOAT64", "y:FLOAT64", "z:FLOAT64"), rows)

	c := build(t, g, Picks{Kind: Stacked, X: "k", Y: []string{"x", "y", "z"}, Scale: Percent})
	if c.YDomain.Min != 0 || c.YDomain.Max > 1 || c.YDomain.Max < 1-1e-12 {
		t.Fatalf("domain %v", c.YDomain)
	}

	if slices.ContainsFunc(c.Notes, func(n Note) bool { return n.Kind == NotePercentNegative }) {
		t.Fatalf("negative-values note without negatives: %v", c.Notes)
	}
}

func TestBuildNothingToDraw(t *testing.T) {
	g := memGrid(fields("k:STRING", "v:FLOAT64"), [][]any{{"a", nil}, {"b", nil}})

	c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}})
	if c.HasY || len(c.Series) != 0 || len(c.Groups) != 2 {
		t.Fatalf("all-NULL Y: %+v", c)
	}

	empty := memGrid(fields("k:STRING", "v:FLOAT64"), nil)
	for _, k := range []Kind{Line, Bar, Stacked, Heatmap} {
		if c := build(t, empty, Picks{Kind: k, X: "k", Y: []string{"v"}}); c.HasY || len(c.Groups) != 0 {
			t.Fatalf("%v over an empty table: %+v", k, c)
		}
	}

	if c := build(t, memGrid(fields("x:INT64", "v:FLOAT64"), nil), Picks{X: "x", Y: []string{"v"}}); c.HasY || c.X.Class != Continuous {
		t.Fatalf("empty line: %+v", c)
	}
}

func TestBuildNullXAndBreakdown(t *testing.T) {
	g := memGrid(fields("k:STRING", "b:STRING", "v:FLOAT64"), [][]any{{nil, "u", 1.0}, {"a", nil, 2.0}, {nil, nil, 3.0}, {"a", "u", 4.0}})

	c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}, Breakdown: "b"})
	if !hasNote(c.Notes, NoteNoX, "2 rows without an X value left out") || !reflect.DeepEqual(names(c), []string{"u", "NULL"}) {
		t.Fatalf("notes %v series %v", c.Notes, names(c))
	}

	line := memGrid(fields("x:INT64", "v:FLOAT64"), [][]any{{nil, 1.0}, {int64(1), 2.0}})
	if c := build(t, line, Picks{X: "x", Y: []string{"v"}}); !hasNote(c.Notes, NoteNoX, "1 row without an X value left out") {
		t.Fatalf("line notes %v", c.Notes)
	}

	// An infinite X is not a missing one (control: a NULL X is).
	inf := memGrid(fields("x:FLOAT64", "v:FLOAT64"), [][]any{{1.0, 1.0}, {math.Inf(1), 2.0}, {math.NaN(), 3.0}, {nil, 4.0}})
	for _, k := range []Kind{Line, Bar} {
		want := "1 row without an X value left out; 2 rows with an infinite or not-a-number X left out"
		if c := build(t, inf, Picks{Kind: k, X: "x", Y: []string{"v"}}); !hasNote(c.Notes, NoteNoX, want) {
			t.Fatalf("%v: notes %v", k, c.Notes)
		}
	}
}

func TestBuildNumberBandCategories(t *testing.T) {
	for _, n := range []int{MaxCategories, MaxCategories + 1} {
		rows := make([][]any, n)
		for i := range rows {
			rows[i] = []any{int64(n - i), 1.0}
		}

		g := memGrid(fields("x:INT64", "v:FLOAT64"), rows)

		c := build(t, g, Picks{Kind: Line, X: "x", Y: []string{"v"}}) // continuous: no cap
		if len(c.Series[0].Points) != n {
			t.Fatalf("line over %d X values: %d points", n, len(c.Series[0].Points))
		}

		for _, o := range []Order{XAsc, XDesc} {
			c = build(t, g, Picks{Kind: Heatmap, X: "x", Y: []string{"v"}, Order: o})

			note := hasNote(c.Notes, NoteCategories, "10,000 X values shown; 1 row with others left out")
			if note != (n > MaxCategories) {
				t.Fatalf("%d X values, %v: notes %v", n, o, c.Notes)
			}

			// The kept window follows the order: the smallest for XAsc,
			// the largest for XDesc.
			if first := c.Groups[0].Value; o == XAsc && first != 1 || o == XDesc && first != float64(n) {
				t.Fatalf("%d X values, %v: first group %v", n, o, first)
			}
		}
	}
}

func TestBuildCategoryAndBreakdownCapNotes(t *testing.T) {
	// Row 10,000 brings the 10,001st X value, row 10,001 the 10,001st
	// breakdown value: one row past each cap.
	g := newGenGrid(fields("c:STRING", "y:INT64", "b:STRING"), 4096, func(i int64) []any {
		c, k := i, i
		if i > MaxCategories {
			c = 0
		}

		if i == MaxCategories {
			k = 0
		}

		return []any{fmt.Sprintf("c%05d", c), i, fmt.Sprintf("b%05d", k)}
	})
	g.add(MaxCategories + 2)

	c := build(t, g.Grid, Picks{Kind: Line, X: "c", Y: []string{"y"}, Breakdown: "b"})
	if !hasNote(c.Notes, NoteCategories, "10,000 X values shown (the first seen); 1 row with others left out") {
		t.Fatalf("notes %v", c.Notes)
	}

	want := "+9,988 more series not shown; 10,000 breakdown values tracked (the first seen), 1 row with others left out"
	if !hasNote(c.Notes, NoteSeries, want) {
		t.Fatalf("notes %v, want %q", c.Notes, want)
	}
}

func TestBuildRowsNote(t *testing.T) {
	for _, n := range []int{MaxRows, MaxRows + 1} {
		g := numberGrid(n)
		c := build(t, g.Grid, Picks{X: "x", Y: []string{"y"}})

		has := hasNote(c.Notes, NoteRows, "Charted 1,048,576 of 1,048,577 rows")
		if has != (n > MaxRows) || c.Rows.Charted != MaxRows {
			t.Fatalf("%d rows: notes %v rows %+v", n, c.Notes, c.Rows)
		}

		if !hasNote(c.Notes, NoteLoading, "rows still loading") {
			t.Fatal("generated grid is not finished: want the loading note")
		}
	}

	// A total beyond the loaded rows reads in SI.
	g := salesGrid()
	r := resolved(t, Picks{X: "day", Y: []string{"revenue"}}, g)
	tb := newTableIn(privateBudget(), g, r)
	extend(t, tb)

	c, err := Build(t.Context(), tb, r, Options{Loaded: 4, Total: 4_200_000, Complete: true})
	if err != nil || !hasNote(c.Notes, NoteRows, "Charted 4 of 4.2M rows") || hasNote(c.Notes, NoteLoading, "rows still loading") {
		t.Fatalf("notes %v (%v)", c.Notes, err)
	}
}

func TestBuildMemoryNote(t *testing.T) {
	g := numberGrid(20_000)
	probe := newTableIn(privateBudget(), g.Grid, resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid))
	b := &memBudget{max: 3*probe.blockCost + probe.room(3*blockRows)}

	c, _ := buildIn(t, b, g.Grid, Picks{X: "x", Y: []string{"y"}})
	if want := "Charted " + count(c.Rows.Charted) + " of 20,000 rows (chart memory limit of 128 MiB)"; c.Rows.Charted >= 20_000 || !hasNote(c.Notes, NoteRows, want) {
		t.Fatalf("notes %v, want %q", c.Notes, want)
	}
}

// TestBuildChartsFewerRowsWhenShort: a table holds every row but another
// owner took the room to chart them; the chart takes the first rows that
// fit and says so, and a later build with the room charts them all.
func TestBuildChartsFewerRowsWhenShort(t *testing.T) {
	// The table was read for a bar chart; the user switched to a line,
	// whose points need more than the table's room.
	b := privateBudget()
	g := numberGrid(1_000_000)
	r := resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid)
	tb := newTableIn(b, g.Grid, resolved(t, Picks{Kind: Bar, X: "x", Y: []string{"y"}}, g.Grid))
	extend(t, tb)

	other := b.newHold()
	if !other.reserve(b.available() - 100_000) {
		t.Fatal("cannot take the room")
	}

	c, err := Build(t.Context(), tb, r, Options{Loaded: 1_000_000, Complete: true})
	if err != nil {
		t.Fatal(err)
	}

	if c.Rows.Charted >= 1_000_000 || c.Rows.Charted == 0 || b.inUse() > b.max {
		t.Fatalf("charted %d rows; budget %d of %d", c.Rows.Charted, b.inUse(), b.max)
	}

	if !hasNote(c.Notes, NoteRows, "Charted "+count(c.Rows.Charted)+" of 1M rows (chart memory limit of 128 MiB)") {
		t.Fatalf("notes %v", c.Notes)
	}

	other.drop()
	c.Release()

	if c, err = Build(t.Context(), tb, r, Options{Loaded: 1_000_000, Complete: true}); err != nil || c.Rows.Charted != 1_000_000 {
		t.Fatalf("with room: charted %d (%v)", c.Rows.Charted, err)
	}

	// Control: the budget cannot hold even the slack; nothing is charted
	// and nothing is reserved beyond the budget.
	c.Release()

	other = b.newHold()
	other.reserve(b.available())

	if c, err = Build(t.Context(), tb, r, Options{Loaded: 1_000_000, Complete: true}); err != nil || c.Rows.Charted != 0 || c.HasY {
		t.Fatalf("no room: charted %d (%v)", c.Rows.Charted, err)
	}
}

func TestBuildFormats(t *testing.T) {
	g := salesGrid()
	c := build(t, g, Picks{Kind: Bar, X: "day", Y: []string{"revenue"}})

	if !reflect.DeepEqual(labels(c), []string{"2024-01-01", "2024-01-02"}) || c.Groups[0].Value != float64(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()) {
		t.Fatalf("DATE groups %+v", c.Groups)
	}

	for _, tc := range []struct {
		typ  string
		v    any
		want string
	}{
		{results.TypeTimestamp, time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC), "2024-03-04 05:06:07 UTC"},
		{results.TypeTimestamp, time.Date(2024, 3, 4, 5, 6, 7, 120000000, time.UTC), "2024-03-04 05:06:07.12 UTC"},
		{results.TypeDatetime, "2024-03-04T05:06:07", "2024-03-04 05:06:07"},
		{results.TypeTime, "05:06:07.5", "05:06:07.5"},
		{results.TypeInt64, int64(1234567), "1,234,567"},
	} {
		if got := formatX(chart.ColumnValue(tc.typ, tc.v), tc.typ, time.UTC, c.xFormat); got != tc.want {
			t.Errorf("formatX(%s %v) = %q, want %q", tc.typ, tc.v, got, tc.want)
		}
	}
}

func TestBuildRefusesOtherColumns(t *testing.T) {
	g := salesGrid()
	tb := newTableIn(privateBudget(), g, resolved(t, Picks{X: "day", Y: []string{"revenue"}}, g))

	if _, err := Build(t.Context(), tb, resolved(t, Picks{X: "day", Y: []string{"orders"}}, g), Options{}); err == nil {
		t.Fatal("built from a table of other columns")
	}

	bad := Picks{X: "nope", Y: []string{"revenue"}}
	if _, err := Build(t.Context(), tb, Resolve(&bad, g.Columns()), Options{}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("NoChart: %v", err)
	}
}

func TestBuildRefusesAReleasedTable(t *testing.T) {
	g := salesGrid()
	r := resolved(t, Picks{X: "day", Y: []string{"revenue"}}, g)
	tb := newTableIn(privateBudget(), g, r)
	extend(t, tb)
	tb.Release()

	if _, err := Build(t.Context(), tb, r, Options{Loaded: 4}); !errors.Is(err, ErrReleased) {
		t.Fatalf("Build of a released table: %v", err)
	}
}

// TestTableReleaseFromAnotherGoroutine releases a table while its
// worker extends and builds (run with -race).
func TestTableReleaseFromAnotherGoroutine(t *testing.T) {
	for range 20 {
		b := privateBudget()
		g := numberGrid(100_000)
		r := resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid)
		tb := newTableIn(b, g.Grid, r)

		done := make(chan error, 1)

		go func() {
			err := tb.Extend(context.Background())
			if err == nil {
				_, err = Build(context.Background(), tb, r, Options{Loaded: 100_000})
			}

			done <- err
		}()

		tb.Release()
		tb.Release()

		if err := <-done; err != nil && !errors.Is(err, ErrReleased) {
			t.Fatal(err)
		}

		if err := tb.Extend(t.Context()); !errors.Is(err, ErrReleased) {
			t.Fatalf("Extend after Release: %v", err)
		}

		if b.inUse() != 0 {
			t.Fatalf("budget holds %d after Release", b.inUse())
		}
	}
}

func TestChartHoldsOnlyWhatItKeeps(t *testing.T) {
	b := privateBudget()
	c, tb := buildIn(t, b, numberGrid(100_000).Grid, Picks{X: "x", Y: []string{"y"}})

	// After the build only the table and what the chart keeps are held.
	kept := c.mem.reserved()
	if kept != c.bytes() || b.inUse() != tb.Bytes()+kept {
		t.Fatalf("budget %d; table %d, chart %d (bytes %d)", b.inUse(), tb.Bytes(), kept, c.bytes())
	}

	if pts := int64(len(c.Series[0].Points)); kept < 16*pts || kept > 16*pts+buildSlack+4096 {
		t.Fatalf("chart holds %d bytes for %d points", kept, pts)
	}

	tb.Release()

	if b.inUse() != kept {
		t.Fatalf("after the table's release the budget holds %d, want the chart's %d", b.inUse(), kept)
	}

	c.Release()
	c.Release()

	if b.inUse() != 0 {
		t.Fatalf("budget holds %d after both released", b.inUse())
	}
}

// TestChartsShareTheBudgetConcurrently builds two charts at once on a
// budget too small for both and releases them from other goroutines (run
// with -race): the budget is never exceeded and the cut chart says so.
func TestChartsShareTheBudgetConcurrently(t *testing.T) {
	const rows = 30_000

	probe := newTableIn(privateBudget(), numberGrid(0).Grid, resolved(t, Picks{X: "x", Y: []string{"y"}}, numberGrid(0).Grid))
	b := &memBudget{max: 12*probe.blockCost + probe.room(12*blockRows)}

	var (
		wg     sync.WaitGroup
		charts [2]*Chart
		tables [2]*Table
	)

	for i := range 2 {
		wg.Go(func() {
			charts[i], tables[i] = buildIn(t, b, numberGrid(rows).Grid, Picks{X: "x", Y: []string{"y"}})
		})
	}

	wg.Wait()

	if b.inUse() > b.max || charts[0].Rows.Charted+charts[1].Rows.Charted >= 2*rows {
		t.Fatalf("charted %d and %d rows, budget %d of %d", charts[0].Rows.Charted, charts[1].Rows.Charted, b.inUse(), b.max)
	}

	for _, c := range charts {
		if c.Rows.Charted < rows && !hasNote(c.Notes, NoteRows, "Charted "+count(c.Rows.Charted)+" of 30,000 rows (chart memory limit of 128 MiB)") {
			t.Fatalf("notes %v", c.Notes)
		}
	}

	for i := range 2 {
		wg.Go(tables[i].Release)
		wg.Go(charts[i].Release)
	}

	wg.Wait()

	if b.inUse() != 0 {
		t.Fatalf("budget holds %d", b.inUse())
	}
}

// TestBuildRanksByAbsoluteSum: a series of large losses ranks above small
// gains (decision on L6), so the 12-series cap keeps it; the smallest
// gain is the one cut.
func TestBuildRanksByAbsoluteSum(t *testing.T) {
	rows := [][]any{{"x", "loss", -1000.0}}
	for k := range MaxSeries {
		rows = append(rows, []any{"x", fmt.Sprintf("gain%02d", k), float64(k + 1)})
	}

	g := memGrid(fields("x:STRING", "k:STRING", "v:FLOAT64"), rows)

	c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"v"}, Breakdown: "k"})
	if got := names(c); got[0] != "loss" || slices.Contains(got, "gain00") || len(got) != MaxSeries {
		t.Fatalf("series %v", got)
	}

	if c.Series[0].Total != 1000 || !hasNote(c.Notes, NoteSeries, "+1 more series not shown") {
		t.Fatalf("total %v, notes %v", c.Series[0].Total, c.Notes)
	}

	// Control: Count ranks by the count, all ties, broken by name.
	c = build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"v"}, Breakdown: "k", Agg: Count})
	if got := names(c); got[0] != "gain00" || slices.Contains(got, "loss") {
		t.Fatalf("count series %v", got)
	}
}

// TestBuildAverageOfLargeInt64: AVG of INT64 past 2^53 is a float64 that
// is not the exact mean, so hover marks it.
func TestBuildAverageOfLargeInt64(t *testing.T) {
	g := memGrid(fields("k:STRING", "v:INT64"), [][]any{{"a", int64(1) << 62}, {"a", int64(1)<<62 + 1}, {"b", int64(3)}, {"b", int64(4)}})

	c := build(t, g, Picks{Kind: Bar, X: "k", Y: []string{"v"}, Agg: Avg})
	if got := hover(c); got[0] != "≈4,611,686,018,427,390,000" || got[1] != "3.5" {
		t.Fatalf("hover %q", got)
	}
}

// TestBuildInt64BandsStayApart: INT64 X values past 2^53 that share a
// float64 are distinct groups with exact labels.
func TestBuildInt64BandsStayApart(t *testing.T) {
	big := int64(1) << 53
	g := memGrid(fields("x:INT64", "v:FLOAT64"), [][]any{{big + 1, 1.0}, {big, 2.0}, {big + 1, 4.0}, {int64(7), 8.0}})

	c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"v"}})

	want := []string{"7", "9,007,199,254,740,992", "9,007,199,254,740,993"}
	if !reflect.DeepEqual(labels(c), want) || !sameFloats(values(c, 0), []float64{8, 2, 5}) {
		t.Fatalf("groups %v values %v", labels(c), values(c, 0))
	}

	// Control: a FLOAT64 X of the same values has one group for both.
	f := memGrid(fields("x:FLOAT64", "v:FLOAT64"), [][]any{{float64(big + 1), 1.0}, {float64(big), 2.0}})
	if c := build(t, f, Picks{Kind: Bar, X: "x", Y: []string{"v"}}); len(c.Groups) != 1 {
		t.Fatalf("FLOAT64 groups %v", labels(c))
	}
}

// TestAvgMarksApproxWhenInt64SumOverflows: an INT64 average whose sum
// reaches MinInt64 is shown as approximate ("≈").
func TestAvgMarksApproxWhenInt64SumOverflows(t *testing.T) {
	fields := []results.Field{
		{Name: "cat", Type: results.TypeString},
		{Name: "val", Type: results.TypeInt64},
	}
	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)
	halfMin := int64(-1 << 62) // -4611686018427387904; 2*halfMin == math.MinInt64
	results.AppendRows(g, m, [][]any{
		{"a_min_sum", halfMin},
		{"a_min_sum", halfMin},
		{"a_min_sum", int64(0)},
		{"b_control", halfMin},
		{"b_control", halfMin + 1},
		{"b_control", int64(0)},
	})
	g.Finish(nil)

	res := Resolve(&Picks{Kind: Bar, X: "cat", Y: []string{"val"}, Agg: Avg}, g.Columns())
	tbl := NewTable(g, res)
	defer tbl.Release()
	if err := tbl.Extend(context.Background()); err != nil {
		t.Fatal(err)
	}
	ch, err := Build(context.Background(), tbl, res, Options{Loaded: 6, Complete: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Release()

	gotMin := ch.FormatAt(0, 0)
	gotCtrl := ch.FormatAt(0, 1)
	if !strings.HasPrefix(gotMin, "≈") {
		t.Fatalf("sum=MinInt64/3 FormatAt = %q (missing ≈ prefix; control sum=(MinInt64+1)/3 = %q)", gotMin, gotCtrl)
	}
}
