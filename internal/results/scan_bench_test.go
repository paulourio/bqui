package results

import (
	"encoding/json"
	"testing"
)

// BenchmarkScanRowsSpilled1M scans every row of a fully spilled grid of
// 1,048,576 rows (64 JSON blobs of 16,384 rows, a chunk cache too small
// to hold any of them), as a chart's Extend does: each chunk is decoded
// once and dropped. A record for pinned runs, not a speed claim.
func BenchmarkScanRowsSpilled1M(b *testing.B) {
	const rows, blob = 1 << 20, 16_384

	sp, err := NewSpillStore(b.TempDir(), jsonDecode)
	if err != nil {
		b.Fatal(err)
	}

	defer sp.Close()

	g := newGridIn([]Field{{Name: "id", Type: TypeInt64}, {Name: "v", Type: TypeFloat64}}, sp,
		newBudget[int, [][]any](1), newBudget[int64, *renderedRow](1))

	chunk := make([][]any, blob)

	for first := 0; first < rows; first += blob {
		for i := range chunk {
			chunk[i] = []any{first + i, float64((first + i) % 1000)}
		}

		data, err := json.Marshal(chunk)
		if err != nil {
			b.Fatal(err)
		}

		if err := AppendSpilled(g, sp, data); err != nil {
			b.Fatal(err)
		}
	}

	g.Finish(nil)
	b.ReportAllocs()

	for b.Loop() {
		n, err := g.ScanRows(b.Context(), 0, rows, func([]any) bool { return true })
		if err != nil || n != rows {
			b.Fatalf("scanned %d rows: %v", n, err)
		}
	}

	b.ReportMetric(float64(rows)*float64(b.N)/b.Elapsed().Seconds(), "rows/s")
}
