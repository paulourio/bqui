package chartdata

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/results"
)

// The benchmarks below are records for pinned runs, not speed claims.
// End to end: best (BuildBestLine1K), typical (BuildTypicalBar100K,
// Build1M) and adversarial (BuildAdversarial*) inputs. Kernels: hover
// lookups and Lines downsampling here, ScanRows in internal/results,
// Summarize in internal/colorscale. Every one reports allocations, and
// rows/s (or lookups/s, points/s) where it reads data. See A/impl.md,
// "Polish", for the command.

// BenchmarkBuild1M records the cost of charting a million generated rows
// (TIMESTAMP X, two FLOAT64 Y columns, a 20-value breakdown) as a line:
// reading them into a table, then aggregating and downsampling to 1,000
// pixel columns. It is a record, not a speed claim; run with
// -benchtime=3x -benchmem.
func BenchmarkBuild1M(b *testing.B) {
	labels := make([]string, 20)
	for k := range labels {
		labels[k] = string(rune('A'+k)) + "country"
	}

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	g := newGenGrid(fields("ts:TIMESTAMP", "country:STRING", "revenue:FLOAT64", "orders:FLOAT64"), 8192, func(i int64) []any {
		return []any{start.Add(time.Duration(i/20) * time.Minute), labels[i%20], float64(i % 1000), float64(i % 7)}
	})
	g.add(MaxRows)
	g.Finish(nil)

	p := Picks{X: "ts", Y: []string{"revenue", "orders"}, Breakdown: "country"}
	r := Resolve(&p, g.Columns())

	for b.Loop() {
		tb := newTableIn(privateBudget(), g.Grid, r)
		if err := tb.Extend(b.Context()); err != nil {
			b.Fatal(err)
		}

		c, err := Build(b.Context(), tb, r, Options{Loaded: MaxRows, Complete: true, Loc: time.UTC})
		if err != nil {
			b.Fatal(err)
		}

		if _, _, err := c.Lines(b.Context(), 1000); err != nil {
			b.Fatal(err)
		}

		if tb.Rows() != MaxRows || len(c.Series) != MaxSeries {
			b.Fatalf("charted %d rows in %d series", tb.Rows(), len(c.Series))
		}

		c.Release()
		tb.Release()
	}
}

// benchBuild charts g with p end to end per iteration (Extend, Build and,
// for a line, Lines at 1,000 columns) on a private budget, and reports
// rows/s over the rows charted.
func benchBuild(b *testing.B, g genGrid, p Picks) {
	b.Helper()

	r := Resolve(&p, g.Columns())
	if r.NoChart != "" {
		b.Fatal(r.NoChart)
	}

	loaded, _, _ := g.Size()

	var rows int64

	b.ReportAllocs()

	for b.Loop() {
		tb := newTableIn(privateBudget(), g.Grid, r)
		if err := tb.Extend(b.Context()); err != nil {
			b.Fatal(err)
		}

		c, err := Build(b.Context(), tb, r, Options{Loaded: loaded, Complete: true, Loc: time.UTC})
		if err != nil {
			b.Fatal(err)
		}

		if p.Kind == Line {
			if _, _, err := c.Lines(b.Context(), 1000); err != nil {
				b.Fatal(err)
			}
		}

		rows = c.Rows.Charted
		c.Release()
		tb.Release()
	}

	b.ReportMetric(float64(rows)*float64(b.N)/b.Elapsed().Seconds(), "rows/s")
}

// yColumns is n FLOAT64 (or typ) Y fields and their names.
func yColumns(n int, typ string) ([]results.Field, []string) {
	fs := make([]results.Field, n)
	names := make([]string, n)

	for j := range n {
		names[j] = fmt.Sprintf("y%02d", j)
		fs[j] = results.Field{Name: names[j], Type: typ}
	}

	return fs, names
}

// BenchmarkBuildBestLine1K: the best case, a 1,000-row line of one Y over
// a distinct TIMESTAMP X.
func BenchmarkBuildBestLine1K(b *testing.B) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	g := newGenGrid(fields("ts:TIMESTAMP", "v:FLOAT64"), 1000, func(i int64) []any {
		return []any{start.Add(time.Duration(i) * time.Hour), float64(i % 97)}
	})
	g.add(1000)
	g.Finish(nil)

	benchBuild(b, g, Picks{X: "ts", Y: []string{"v"}})
}

// BenchmarkBuildTypicalBar100K: a typical bar chart, 100,000 rows over 50
// STRING categories with 3 FLOAT64 Y.
func BenchmarkBuildTypicalBar100K(b *testing.B) {
	cats := make([]string, 50)
	for k := range cats {
		cats[k] = fmt.Sprintf("category %02d", k)
	}

	ys, names := yColumns(3, results.TypeFloat64)
	g := newGenGrid(append([]results.Field{{Name: "c", Type: results.TypeString}}, ys...), 8192, func(i int64) []any {
		return []any{cats[i%50], float64(i % 13), float64(i % 101), float64(i % 7)}
	})
	g.add(100_000)
	g.Finish(nil)

	benchBuild(b, g, Picks{Kind: Bar, X: "c", Y: names})
}

// BenchmarkBuildAdversarialBar10Kx10K: 1M rows with 10,000 distinct X
// categories and a 10,000-value breakdown, as bars: both dictionaries at
// their caps and 10,000 tracked series ranked.
func BenchmarkBuildAdversarialBar10Kx10K(b *testing.B) {
	cats, keys := make([]string, MaxCategories), make([]string, MaxBreakdown)
	for k := range cats {
		cats[k], keys[k] = fmt.Sprintf("cat%05d", k), fmt.Sprintf("key%05d", k)
	}

	g := newGenGrid(fields("c:STRING", "k:STRING", "v:FLOAT64"), 8192, func(i int64) []any {
		return []any{cats[i%MaxCategories], keys[(i/7)%MaxBreakdown], float64(i % 1000)}
	})
	g.add(MaxRows)
	g.Finish(nil)

	benchBuild(b, g, Picks{Kind: Bar, X: "c", Y: []string{"v"}, Breakdown: "k"})
}

// BenchmarkBuildAdversarialNumeric32: 32 NUMERIC Y over 1M rows (decimal
// parsing, exact sums), as bars over a DATE X; the table charts what the
// chart budget holds.
func BenchmarkBuildAdversarialNumeric32(b *testing.B) {
	g, p := bar32Dec()
	benchBuild(b, g, p)
}

// BenchmarkBuildAdversarialHeatmapCap: a heatmap at its 500 × 100 cap
// over 1M rows.
func BenchmarkBuildAdversarialHeatmapCap(b *testing.B) {
	cats, keys := make([]string, MaxHeatCols), make([]string, MaxHeatRows)
	for k := range cats {
		cats[k] = fmt.Sprintf("col%03d", k)
	}

	for k := range keys {
		keys[k] = fmt.Sprintf("row%03d", k)
	}

	g := newGenGrid(fields("c:STRING", "k:STRING", "v:FLOAT64"), 8192, func(i int64) []any {
		return []any{cats[i%MaxHeatCols], keys[(i/MaxHeatCols)%MaxHeatRows], float64(i % 1000)}
	})
	g.add(MaxRows)
	g.Finish(nil)

	benchBuild(b, g, Picks{Kind: Heatmap, X: "c", Y: []string{"v"}, Breakdown: "k"})
}

// pointsChart is a line of one INT64 Y over 1M distinct INT64 X values:
// one series of 1M aggregated points.
func pointsChart(b *testing.B) *Chart {
	b.Helper()

	g := newGenGrid(fields("x:INT64", "v:INT64"), 8192, func(i int64) []any { return []any{i, i % 1000} })
	g.add(MaxRows)
	g.Finish(nil)

	p := Picks{X: "x", Y: []string{"v"}}
	r := Resolve(&p, g.Columns())

	tb := newTableIn(privateBudget(), g.Grid, r)
	if err := tb.Extend(b.Context()); err != nil {
		b.Fatal(err)
	}

	c, err := Build(b.Context(), tb, r, Options{Loaded: MaxRows, Complete: true})
	if err != nil || len(c.Series[0].Points) != MaxRows {
		b.Fatalf("points chart: %v", err)
	}

	return c
}

// BenchmarkHoverLookup1M: the hover kernel on a 1M-point series: the
// nearest X to a pointer position, then the hovered value's text.
func BenchmarkHoverLookup1M(b *testing.B) {
	c := pointsChart(b)
	rng := rand.New(rand.NewPCG(1, 2))
	xs := make([]float64, 4096)

	for i := range xs {
		xs[i] = rng.Float64() * MaxRows
	}

	b.ReportAllocs()

	i := 0

	for b.Loop() {
		x, _ := c.NearestX(xs[i&4095])
		_ = c.FormatAt(0, x)
		i++
	}

	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "lookups/s")
}

// BenchmarkLines: downsampling a 1M-point series to 1,000 and 4,000
// pixel columns.
func BenchmarkLines(b *testing.B) {
	c := pointsChart(b)

	for _, cols := range []int{1000, 4000} {
		b.Run(fmt.Sprintf("columns=%d", cols), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				if _, _, err := c.Lines(b.Context(), cols); err != nil {
					b.Fatal(err)
				}
			}

			b.ReportMetric(float64(MaxRows)*float64(b.N)/b.Elapsed().Seconds(), "points/s")
		})
	}
}
