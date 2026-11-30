package chartdata

import (
	"testing"
	"time"
)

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
