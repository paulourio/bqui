package chartdata

import (
	"context"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

func lineChart(series ...[]chart.Point) *Chart {
	c := &Chart{Kind: Line, X: XInfo{Class: Continuous}}
	for _, ps := range series {
		c.Series = append(c.Series, Series{Points: ps, Format: numfmt.Number()})
	}

	c.XDomain = pointsXDomain(c.Series)

	return c
}

func TestNearestX(t *testing.T) {
	c := lineChart([]chart.Point{{X: 0, Y: 1}, {X: 10, Y: 2}}, []chart.Point{{X: 5, Y: 3}, {X: 20, Y: 4}})

	cases := []struct{ at, want float64 }{
		{0, 0}, {4, 5}, {2.5, 0}, {7.5, 5}, {15, 10}, {-100, 0}, {100, 20}, {12, 10},
	}
	for _, tc := range cases {
		if got, ok := c.NearestX(tc.at); !ok || got != tc.want {
			t.Errorf("NearestX(%v) = %v, %v; want %v", tc.at, got, ok, tc.want)
		}
	}

	if _, ok := c.NearestX(math.NaN()); ok {
		t.Error("NearestX(NaN) found a value")
	}

	if _, ok := (&Chart{X: XInfo{Class: Band}}).NearestX(1); ok {
		t.Error("NearestX on a band chart")
	}

	// Distances that overflow float64 still pick the nearer point.
	far := lineChart([]chart.Point{{X: -1.7e308, Y: 1}}, []chart.Point{{X: -1.5e308, Y: 2}})
	if got, ok := far.NearestX(0.5e308); !ok || got != -1.5e308 {
		t.Errorf("NearestX(0.5e308) over {-1.7e308, -1.5e308} = %v, %v; want -1.5e308", got, ok)
	}

	if got, ok := far.NearestX(-1.65e308); !ok || got != -1.7e308 {
		t.Errorf("NearestX(-1.65e308) = %v, %v; want -1.7e308", got, ok)
	}

	if _, ok := lineChart(nil).NearestX(1); ok {
		t.Error("NearestX without points")
	}
}

func TestValuesAt(t *testing.T) {
	c := lineChart([]chart.Point{{X: 0, Y: 1}, {X: 10, Y: 2}}, []chart.Point{{X: 5, Y: 3}, {X: 10, Y: 4}})

	if got := c.ValuesAt(10, nil); !sameFloats(got, []float64{2, 4}) {
		t.Fatalf("ValuesAt(10) = %v", got)
	}

	if got := c.ValuesAt(5, make([]float64, 7)); !sameFloats(got, []float64{math.NaN(), 3}) {
		t.Fatalf("ValuesAt(5) = %v", got)
	}

	band := &Chart{X: XInfo{Class: Band}, Series: []Series{{Values: []float64{1, 2}}}}
	if got := band.ValuesAt(1, nil); !sameFloats(got, []float64{2}) {
		t.Fatalf("band ValuesAt(1) = %v", got)
	}

	if got := band.ValuesAt(0.5, nil); !math.IsNaN(got[0]) {
		t.Fatalf("band ValuesAt(0.5) = %v", got)
	}
}

// TestHoverReadsAggregatedValues: a spike the downsampled line drops
// still answers hover with its aggregated value.
func TestHoverReadsAggregatedValues(t *testing.T) {
	var ps []chart.Point
	for i := range 10_000 {
		ps = append(ps, chart.Point{X: float64(i), Y: float64(i % 10)})
	}

	c := lineChart(ps)

	lines, down, err := c.Lines(t.Context(), 100)
	if err != nil || !down || len(lines) != 1 {
		t.Fatalf("Lines: %d lines, downsampled %v, %v", len(lines), down, err)
	}

	drawn := map[float64]bool{}
	for _, seg := range lines[0].Segments {
		for _, p := range seg {
			drawn[p.X] = true
		}
	}

	x := -1.0

	for _, p := range ps {
		if !drawn[p.X] && p.Y != 0 {
			x = p.X

			break
		}
	}

	if x < 0 {
		t.Fatal("downsampling kept every point")
	}

	nx, ok := c.NearestX(x + 0.2)
	if !ok || nx != x {
		t.Fatalf("NearestX = %v, want %v", nx, x)
	}

	if got := c.ValuesAt(nx, nil)[0]; got != float64(int(x)%10) {
		t.Fatalf("hover value %v, want the aggregated %v", got, float64(int(x)%10))
	}

	// Negative control: the downsampled line has no point at x.
	found := slices.ContainsFunc(lines[0].Segments, func(seg []chart.Point) bool {
		return slices.ContainsFunc(seg, func(p chart.Point) bool { return p.X == x })
	})
	if found {
		t.Fatal("control: the downsampled line kept the hovered point")
	}
}

func TestLinesOverBands(t *testing.T) {
	c := &Chart{Kind: Line, X: XInfo{Class: Band}, Groups: make([]Group, 3), XDomain: chart.Domain{Min: -0.5, Max: 2.5}}
	c.Series = []Series{{Values: []float64{1, math.NaN(), 3}}}

	lines, down, err := c.Lines(t.Context(), 100)
	if err != nil || down || len(lines[0].Segments) != 2 {
		t.Fatalf("band line %+v, %v, %v", lines, down, err)
	}

	if lines[0].Segments[1][0] != (chart.Point{X: 2, Y: 3}) {
		t.Fatalf("segments %v", lines[0].Segments)
	}
}

func TestLinesEdgeCases(t *testing.T) {
	// One X value (a zero-span domain) and zero pixel columns.
	g := memGrid(fields("x:INT64", "y:FLOAT64"), [][]any{{int64(5), 1.0}, {int64(5), 2.0}})
	c := build(t, g, Picks{X: "x", Y: []string{"y"}})

	for _, cols := range []int{800, 0} {
		lines, _, err := c.Lines(t.Context(), cols)
		if err != nil || len(lines) != 1 || len(lines[0].Segments) != 1 || lines[0].Segments[0][0] != (chart.Point{X: 5, Y: 3}) {
			t.Fatalf("%d columns: %+v, %v", cols, lines, err)
		}
	}

	// A series longer than one chunk joins into one segment that keeps its
	// ends.
	var ps []chart.Point
	for i := range 3*linesChunk + 5 {
		ps = append(ps, chart.Point{X: float64(i), Y: float64(i % 3)})
	}

	lines, down, err := lineChart(ps).Lines(t.Context(), 100)
	if err != nil || !down || len(lines[0].Segments) != 1 || lines[0].Read != len(ps) {
		t.Fatalf("long series: %d segments, read %d, %v", len(lines[0].Segments), lines[0].Read, err)
	}

	seg := lines[0].Segments[0]
	if seg[0].X != 0 || seg[len(seg)-1].X != float64(len(ps)-1) || len(seg) > 4*(100+2)+4*4 {
		t.Fatalf("long series: %d points from %v to %v", len(seg), seg[0], seg[len(seg)-1])
	}
}

func barChart(kind Kind, groups, series int) *Chart {
	c := &Chart{Kind: kind, Groups: make([]Group, groups)}
	for range series {
		c.Series = append(c.Series, Series{Values: make([]float64, groups)})
	}

	return c
}

func TestBandsMinimumWidth(t *testing.T) {
	// 10 groups of one bar: a 2.5 px step leaves a 0.5 px gap and a 2 px bar.
	b := barChart(Bar, 10, 1).Bands(25)
	if b.Shown != 10 || b.BarW != MinBarPx || b.Step != 2.5 || b.Gap != 0.5 {
		t.Fatalf("2 px bars: %+v", b)
	}

	if _, ok := b.Note(); ok {
		t.Fatal("note with every bar shown")
	}

	b = barChart(Bar, 10, 1).Bands(24.9) // 1.99 px bars
	if b.Shown != 9 || b.BarW < MinBarPx {
		t.Fatalf("1.99 px bars: %+v", b)
	}

	if n, ok := b.Note(); !ok || n != (Note{NoteNarrowBars, "Showing 9 of 10 bars (2 px each)"}) {
		t.Fatalf("note %+v", n)
	}

	// Grouped bars need room for every series' bar.
	if b := barChart(Bar, 10, 3).Bands(75); b.Shown != 10 || b.PerGroup != 3 || b.BarW != MinBarPx {
		t.Fatalf("grouped: %+v", b)
	}

	// Heatmap cells have no gap; lines show every group.
	if b := barChart(Heatmap, 10, 3).Bands(20); b.Shown != 10 || b.Gap != 0 || b.BarW != 2 {
		t.Fatalf("heatmap: %+v", b)
	}

	if n, ok := barChart(Heatmap, 10, 3).Bands(19).Note(); !ok || n.Text != "Showing 9 of 10 columns of cells (2 px each)" {
		t.Fatalf("heatmap note %+v", n)
	}

	if b := barChart(Line, 1000, 1).Bands(10); b.Shown != 1000 {
		t.Fatalf("line: %+v", b)
	}

	if b := barChart(Bar, 10, 1).Bands(0); b.Shown != 0 {
		t.Fatalf("no width: %+v", b)
	}

	if _, ok := barChart(Bar, 10, 1).Bands(math.NaN()).At(1); ok {
		t.Fatal("At on a NaN width")
	}
}

func TestBandsAtAndBar(t *testing.T) {
	b := barChart(Bar, 4, 2).Bands(100) // step 25, gap 5, bars 10

	cases := []struct {
		px    float64
		group int
		ok    bool
	}{
		{0, 0, true}, {24.999, 0, true}, {25, 1, true}, {99.999, 3, true}, {100, 0, false}, {-0.001, 0, false},
	}
	for _, c := range cases {
		if g, ok := b.At(c.px); g != c.group || ok != c.ok {
			t.Errorf("At(%v) = %d, %v", c.px, g, ok)
		}
	}

	if x0, x1 := b.Bar(1, 1); x0 != 25+2.5+10 || x1 != 25+2.5+20 {
		t.Fatalf("Bar(1, 1) = %v, %v", x0, x1)
	}
}

func TestPlaceBox(t *testing.T) {
	plot := Rect{X: 10, Y: 20, W: 300, H: 200}
	const w, h = 80.0, 40.0

	// Fits exactly: right edge at plot.X + plot.W.
	x := plot.X + plot.W - w - boxGap
	if r := PlaceBox(x, 100, w, h, plot); r.X != x+boxGap || r.Y != 80 {
		t.Fatalf("fit = %+v", r)
	}

	if r := PlaceBox(x+1, 100, w, h, plot); r.X != x+1-boxGap-w {
		t.Fatalf("one point further = %+v, want flipped left", r)
	}

	if r := PlaceBox(plot.X+plot.W-2, 21, w, h, plot); r.X+r.W > plot.X+plot.W || r.X > plot.X+plot.W-2 || r.Y != plot.Y {
		t.Fatalf("near the right edge and top = %+v", r)
	}

	if r := PlaceBox(50, plot.Y+plot.H, w, h, plot); r.Y+r.H != plot.Y+plot.H {
		t.Fatalf("bottom = %+v", r)
	}

	if r := PlaceBox(plot.X+20, 100, 400, h, plot); r.X != plot.X {
		t.Fatalf("wider than the plot = %+v", r)
	}
}

func TestStack(t *testing.T) {
	c := barChart(Stacked, 1, 4)
	for k, v := range []float64{3, -2, math.NaN(), 4} {
		c.Series[k].Values[0] = v
	}

	segs, total := c.Stack(0, nil)

	want := []Segment{{0, 0, 3}, {1, -2, 0}, {3, 3, 7}}
	if !reflect.DeepEqual(segs, want) || total != 5 {
		t.Fatalf("Stack = %v, %v", segs, total)
	}

	if again, _ := c.Stack(1, segs); len(again) != 0 {
		t.Fatal("Stack of a missing group")
	}

	if segs, _ := barChart(Bar, 1, 1).Stack(0, nil); len(segs) != 0 {
		t.Fatal("Stack of a bar chart")
	}
}

func TestHeatValuesAndFormats(t *testing.T) {
	c := barChart(Heatmap, 2, 2)
	c.Series[0].Values = []float64{1, math.NaN()}
	c.Series[1].Values = []float64{3, 4}

	if got := c.HeatValues(); !reflect.DeepEqual(got, []float64{1, 3, 4}) {
		t.Fatalf("HeatValues = %v", got)
	}

	if barChart(Bar, 1, 1).HeatValues() != nil {
		t.Fatal("HeatValues of a bar chart")
	}

	c.Series[0].Format, c.Series[1].Format = numfmt.Percent(), numfmt.Percent()
	if c.AxisFormat() != numfmt.Percent() || c.FormatY(0, 0.25) != "25%" || c.FormatY(1, math.NaN()) != "—" {
		t.Fatalf("formats: %v %q", c.AxisFormat(), c.FormatY(0, 0.25))
	}

	c.Series[1].Format = numfmt.Number()
	if c.AxisFormat() != numfmt.Number() {
		t.Fatal("mixed formats share one")
	}
}

func TestFormatXOfBuiltChart(t *testing.T) {
	c := build(t, salesGrid(), Picks{X: "day", Y: []string{"revenue"}})
	if got := c.FormatX(c.Series[0].Points[0].X); got != "2024-01-01" {
		t.Fatalf("FormatX = %q", got)
	}

	g := memGrid(fields("n:FLOAT64", "v:FLOAT64"), [][]any{{1234.5, 1.0}})
	if got := build(t, g, Picks{X: "n", Y: []string{"v"}}).FormatX(1234.5); got != "1,234.5" {
		t.Fatalf("FormatX(number) = %q", got)
	}
}

// TestBandsAtFarPixelsStayInRange: Bands.At on an infinite or huge pixel
// returns no group or one in range, never a negative index.
func TestBandsAtFarPixelsStayInRange(t *testing.T) {
	fields := []results.Field{
		{Name: "cat", Type: results.TypeString},
		{Name: "val", Type: results.TypeInt64},
	}
	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)
	results.AppendRows(g, m, [][]any{{"A", int64(10)}, {"B", int64(20)}})
	g.Finish(nil)

	res := Resolve(&Picks{Kind: Bar, X: "cat", Y: []string{"val"}}, g.Columns())
	tbl := NewTable(g, res)
	defer tbl.Release()
	if err := tbl.Extend(context.Background()); err != nil {
		t.Fatal(err)
	}
	ch, err := Build(context.Background(), tbl, res, Options{Loaded: 2, Complete: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Release()

	bands := ch.Bands(200)
	for _, px := range []float64{math.Inf(1), 1e22} {
		grp, ok := bands.At(px)
		if ok && (grp < 0 || grp >= len(ch.Groups)) {
			t.Errorf("bands.At(%v) = (group=%d, ok=%v), out of range [0, %d)", px, grp, ok, len(ch.Groups))
		}
	}
}

// TestLinesBreakAtInfiniteY: a continuous line breaks into two segments
// at a point whose Y is infinite.
func TestLinesBreakAtInfiniteY(t *testing.T) {
	fields := []results.Field{
		{Name: "x", Type: results.TypeFloat64},
		{Name: "y", Type: results.TypeFloat64},
	}
	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)
	results.AppendRows(g, m, [][]any{
		{1.0, 10.0},
		{2.0, math.Inf(1)},
		{3.0, 10.0},
	})
	g.Finish(nil)

	res := Resolve(&Picks{Kind: Line, X: "x", Y: []string{"y"}, Agg: Sum}, g.Columns())
	tbl := NewTable(g, res)
	defer tbl.Release()
	if err := tbl.Extend(context.Background()); err != nil {
		t.Fatal(err)
	}
	ch, err := Build(context.Background(), tbl, res, Options{Loaded: 3, Complete: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Release()

	lines, _, err := ch.Lines(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines[0].Segments) != 2 {
		t.Fatalf("Continuous line across +Inf gap produced %d segment(s) %v, want 2 disconnected segments",
			len(lines[0].Segments), lines[0].Segments)
	}
}

// TestLinesBreakAtInfiniteYAcrossChunks: the break holds when the
// infinite Y ends one downsampling chunk.
func TestLinesBreakAtInfiniteYAcrossChunks(t *testing.T) {
	ps := make([]chart.Point, 0, 2*linesChunk)
	for i := range linesChunk - 1 {
		ps = append(ps, chart.Point{X: float64(i), Y: 1})
	}
	ps = append(ps, chart.Point{X: float64(linesChunk - 1), Y: math.Inf(1)}) // trailing +Inf on chunk 0
	for i := linesChunk; i < 2*linesChunk; i++ {
		ps = append(ps, chart.Point{X: float64(i), Y: 2})
	}

	lines, _, err := lineChart(ps).Lines(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines[0].Segments) != 2 {
		t.Fatalf("across chunk boundary +Inf gap produced %d segment(s), want 2", len(lines[0].Segments))
	}
}
