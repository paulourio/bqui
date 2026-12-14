package colstyle

import (
	"context"
	"errors"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/results"
)

func scaleFields() []results.Field {
	return []results.Field{
		{Name: "i", Type: results.TypeInt64},
		{Name: "f", Type: results.TypeFloat64},
		{Name: "n", Type: results.TypeNumeric},
		{Name: "r", Type: results.TypeInt64, Repeated: true},
		{Name: "s", Type: results.TypeString},
	}
}

// scaleGrid holds n rows in chunks of chunk rows: i = k, f = k/2 (NULL
// every 7th), n = "k.5", r = [k, -k] and s = "k".
func scaleGrid(n, chunk int) (*results.Grid, [][]float64) {
	m := &results.MemoryStore{}
	g := results.NewGrid(scaleFields(), m)
	want := make([][]float64, 4)

	for start := 0; start < n; start += chunk {
		var rows [][]any

		for k := start; k < min(n, start+chunk); k++ {
			var f any = float64(k) / 2
			if k%7 == 0 {
				f = nil
			} else {
				want[1] = append(want[1], float64(k)/2)
			}

			rows = append(rows, []any{int64(k), f, strconv.Itoa(k) + ".5", []any{int64(k), int64(-k)}, strconv.Itoa(k)})
			want[0] = append(want[0], float64(k))
			want[2] = append(want[2], float64(k)+0.5)
			want[3] = append(want[3], float64(k), float64(-k))
		}

		results.AppendRows(g, m, rows)
	}

	return g, want
}

func TestScanStats(t *testing.T) {
	g, want := scaleGrid(1000, 128)
	cols := g.Columns()

	scales, cov, err := ScanStats(context.Background(), g, cols, 0)
	if err != nil || cov.Rows != 1000 || cov.Truncated {
		t.Fatalf("coverage %+v, %v", cov, err)
	}

	for i := range 4 {
		w, ok := colorscale.Summarize(want[i])
		if !scales[i].OK || !ok || scales[i].Stats != w {
			t.Errorf("%s: %+v, want %+v", cols[i].Name, scales[i].Stats, w)
		}
	}

	if scales[4].OK {
		t.Errorf("STRING column summarized: %+v", scales[4])
	}
}

func TestScanStatsTruncates(t *testing.T) {
	g, _ := scaleGrid(colorscale.MaxValues/2+1, 1<<16) // the array column holds MaxValues+2

	scales, cov, err := ScanStats(context.Background(), g, g.Columns()[3:4], 0)
	if err != nil || !cov.Truncated || scales[0].Stats.Count != colorscale.MaxValues {
		t.Fatalf("over the cap: %+v, %d values, %v", cov, scales[0].Stats.Count, err)
	}

	g, _ = scaleGrid(colorscale.MaxValues/2, 1<<16) // exactly MaxValues (control)

	scales, cov, err = ScanStats(context.Background(), g, g.Columns()[3:4], 0)
	if err != nil || cov.Truncated || scales[0].Stats.Count != colorscale.MaxValues {
		t.Fatalf("at the cap: %+v, %d values, %v", cov, scales[0].Stats.Count, err)
	}
}

// TestScanStatsSkipsNonFinite: NaN and ±Inf are not colour-scale values,
// so they do not fill the cap ahead of finite ones; NUMERIC text beyond
// float64 is skipped the same way.
func TestScanStatsSkipsNonFinite(t *testing.T) {
	m := &results.MemoryStore{}
	g := results.NewGrid([]results.Field{{Name: "f", Type: results.TypeFloat64}, {Name: "n", Type: results.TypeBigNumeric}}, m)

	var rows [][]any

	for range 10 {
		rows = append(rows, []any{math.NaN(), "1e400"})
	}

	rows = append(rows, []any{math.Inf(1), "-1e400"}, []any{math.Inf(-1), "NaN"})

	for k := range 5 {
		rows = append(rows, []any{float64(k), strconv.Itoa(k)})
	}

	results.AppendRows(g, m, rows)

	scales, cov, err := ScanStats(context.Background(), g, g.Columns(), 10)
	if err != nil || cov.Truncated {
		t.Fatalf("coverage %+v, %v", cov, err)
	}

	for i, sc := range scales {
		if !sc.OK || sc.Stats.Count != 5 || sc.Stats.Min != 0 || sc.Stats.Max != 4 {
			t.Errorf("column %d: OK=%v %+v, want 5 values in [0, 4]", i, sc.OK, sc.Stats)
		}
	}

	// Control: five finite values over a cap of four still truncate.
	if scales, cov, err := ScanStats(context.Background(), g, g.Columns(), 4); err != nil || !cov.Truncated || scales[0].Stats.Count != 4 {
		t.Fatalf("over the cap: %+v, %+v, %v", cov, scales[0].Stats, err)
	}
}

func TestScanStatsCancelled(t *testing.T) {
	g, _ := scaleGrid(1000, 100)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, cov, err := ScanStats(ctx, g, g.Columns(), 0); !errors.Is(err, context.Canceled) || cov.Rows != 0 {
		t.Fatalf("cancelled scan: %+v, %v", cov, err)
	}
}

func TestNextScan(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name           string
		now, last      time.Time
		dur            time.Duration
		then, rows     int64
		complete, want bool
		at             time.Time
	}{
		{"first", t0, time.Time{}, 0, 0, 10, false, true, t0},
		{"no new rows", t0.Add(time.Hour), t0, 0, 100, 100, true, false, time.Time{}},
		{"under 10%", t0.Add(time.Hour), t0, 0, 100, 109, false, false, time.Time{}},
		{"at 10%", t0.Add(time.Hour), t0, 0, 100, 110, false, true, t0.Add(time.Hour)},
		{"complete under 10%", t0.Add(time.Hour), t0, 0, 100, 101, true, true, t0.Add(time.Hour)},
		{"min gap", t0.Add(time.Second / 2), t0, 0, 100, 200, false, true, t0.Add(time.Second)},
		{"4x cost", t0.Add(time.Second), t0, time.Second, 100, 200, false, true, t0.Add(4 * time.Second)},
		{"4x cost passed", t0.Add(5 * time.Second), t0, time.Second, 100, 200, false, true, t0.Add(5 * time.Second)},
	}

	for _, c := range cases {
		at, ok := NextScan(c.now, c.last, c.dur, c.then, c.rows, c.complete)
		if ok != c.want || !at.Equal(c.at) {
			t.Errorf("%s: %v %v, want %v %v", c.name, at, ok, c.at, c.want)
		}
	}
}

func BenchmarkScanStats(b *testing.B) {
	g, _ := scaleGrid(100_000, 16384)
	cols := g.Columns()[:3]

	b.ReportAllocs()

	for b.Loop() {
		if _, _, err := ScanStats(context.Background(), g, cols, 0); err != nil {
			b.Fatal(err)
		}
	}
}
