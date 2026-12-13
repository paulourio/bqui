package chartdata

import (
	"strconv"
	"testing"
)

// BenchmarkBuildBigNumericAvg: the BIGNUMERIC average path, 1M rows of a
// line over 1,000 INT64 X values whose means pass nine fraction digits
// (one 1 and two 0s per X). It builds against 2c6e5f6d too, for an A/B.
func BenchmarkBuildBigNumericAvg(b *testing.B) {
	g := newGenGrid(fields("x:INT64", "v:BIGNUMERIC"), 8192, func(i int64) []any {
		v := "0"
		if (i/1000)%3 == 0 {
			v = "1"
		}

		return []any{i % 1000, v + "." + strconv.FormatInt(i%7, 10)}
	})
	g.add(MaxRows)
	g.Finish(nil)

	benchBuild(b, g, Picks{Kind: Line, X: "x", Y: []string{"v"}, Agg: Avg})
}
