package colorscale

import (
	"math/rand/v2"
	"testing"
)

// BenchmarkSummarizeMaxValues summarizes MaxValues shuffled values (the
// percentiles sort a copy), the most a heatmap or a grid column hands
// it. A record for pinned runs, not a speed claim.
func BenchmarkSummarizeMaxValues(b *testing.B) {
	rng := rand.New(rand.NewPCG(3, 4))
	vs := make([]float64, MaxValues)

	for i := range vs {
		vs[i] = rng.NormFloat64() * 1000
	}

	b.ReportAllocs()

	for b.Loop() {
		if _, ok := Summarize(vs); !ok {
			b.Fatal("nothing summarized")
		}
	}

	b.ReportMetric(float64(MaxValues)*float64(b.N)/b.Elapsed().Seconds(), "values/s")
}
