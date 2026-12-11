package chartdata

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/results"
)

func TestRepro_S2_1_BandsAtOverflowReturnsNegativeIndex(t *testing.T) {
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

func TestRepro_S2_4_AvgMinInt64SumAbsOverflowOmitsApprox(t *testing.T) {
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

func TestRepro_S2_5_ContinuousLinesBridgesAcrossInfGap(t *testing.T) {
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

func TestContinuousLinesChunkBoundaryInfGap(t *testing.T) {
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
