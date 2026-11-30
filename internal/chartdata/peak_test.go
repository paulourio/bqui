package chartdata

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/results"
)

// peakSlack is what a chart may use beyond MaxChartBytes: the one
// decoded chunk a scan holds (1,024 generated rows here), Lines' 1 MiB of
// buffers and its output, and the garbage a 5% GC target lets the heap
// carry (about 6.4 MiB over 128 MiB).
const peakSlack = 16 << 20

// heapSampler records the largest HeapAlloc while it runs. With a low GC
// target HeapAlloc stays close to the live heap.
type heapSampler struct {
	stop, done chan struct{}
	peak       atomic.Uint64
}

func sampleHeap() *heapSampler {
	s := &heapSampler{stop: make(chan struct{}), done: make(chan struct{})}

	go func() {
		defer close(s.done)

		var ms runtime.MemStats

		for {
			runtime.ReadMemStats(&ms)
			if ms.HeapAlloc > s.peak.Load() {
				s.peak.Store(ms.HeapAlloc)
			}

			select {
			case <-s.stop:
				return
			case <-time.After(500 * time.Microsecond):
			}
		}
	}()

	return s
}

func (s *heapSampler) end() uint64 {
	close(s.stop)
	<-s.done

	return s.peak.Load()
}

func liveHeap() uint64 {
	runtime.GC()
	runtime.GC()

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	return ms.HeapAlloc
}

// lineGrid has MaxRows rows of a distinct TIMESTAMP X and ys FLOAT64 Y
// columns: the worst case for chart memory (one point per row and
// series).
func lineGrid(ys int) (genGrid, Picks) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fs := []results.Field{{Name: "ts", Type: results.TypeTimestamp}}
	p := Picks{X: "ts"}

	for j := range ys {
		fs = append(fs, results.Field{Name: fmt.Sprintf("y%d", j), Type: results.TypeFloat64})
		p.Y = append(p.Y, fmt.Sprintf("y%d", j))
	}

	g := newGenGrid(fs, 1024, func(i int64) []any {
		row := []any{start.Add(time.Duration(i) * time.Second)}
		for j := range ys {
			row = append(row, float64((i*7+int64(j))%1000))
		}

		return row
	})
	g.add(MaxRows)
	g.Finish(nil)

	return g, p
}

// heatGrid32 has MaxRows rows of 10,000 STRING X values, 10,000 breakdown
// values and ys FLOAT64 Y columns: the worst band case (100 heatmap rows
// of accumulators over 10,000 groups).
func heatGrid32() (genGrid, Picks) {
	fs := []results.Field{{Name: "c", Type: results.TypeString}, {Name: "k", Type: results.TypeString}}
	p := Picks{Kind: Heatmap, X: "c", Breakdown: "k"}

	for j := range MaxY {
		fs = append(fs, results.Field{Name: fmt.Sprintf("y%d", j), Type: results.TypeFloat64})
		p.Y = append(p.Y, fmt.Sprintf("y%d", j))
	}

	cats, keys := make([]string, MaxCategories), make([]string, MaxBreakdown)
	for k := range cats {
		cats[k], keys[k] = fmt.Sprintf("cat%05d", k), fmt.Sprintf("key%05d", k)
	}

	g := newGenGrid(fs, 1024, func(i int64) []any {
		row := []any{cats[i%MaxCategories], keys[(i/7)%MaxBreakdown]}
		for j := range MaxY {
			row = append(row, float64((i*7+int64(j))%1000))
		}

		return row
	})
	g.add(MaxRows)
	g.Finish(nil)

	return g, p
}

// bar4Int is a bar of 4 INT64 Y over a distinct INT64 X: every row
// charts (decision #1), as no line room is kept for it.
func bar4Int() (genGrid, Picks) {
	fs := []results.Field{{Name: "x", Type: results.TypeInt64}}
	p := Picks{Kind: Bar, X: "x"}

	for j := range 4 {
		fs = append(fs, results.Field{Name: fmt.Sprintf("y%d", j), Type: results.TypeInt64})
		p.Y = append(p.Y, fmt.Sprintf("y%d", j))
	}

	g := newGenGrid(fs, 1024, func(i int64) []any {
		row := []any{i}
		for j := range 4 {
			row = append(row, (i*7+int64(j))%1000)
		}

		return row
	})
	g.add(MaxRows)
	g.Finish(nil)

	return g, p
}

// bar32Dec is a bar of 32 NUMERIC Y over 20,000 DATE values.
func bar32Dec() (genGrid, Picks) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fs := []results.Field{{Name: "d", Type: results.TypeDate}}
	p := Picks{Kind: Bar, X: "d"}

	for j := range MaxY {
		fs = append(fs, results.Field{Name: fmt.Sprintf("y%d", j), Type: results.TypeNumeric})
		p.Y = append(p.Y, fmt.Sprintf("y%d", j))
	}

	g := newGenGrid(fs, 1024, func(i int64) []any {
		row := []any{start.AddDate(0, 0, int(i%20_000)).Format(time.DateOnly)}
		for j := range MaxY {
			row = append(row, fmt.Sprintf("%d.%03d", (i+int64(j))%1000, i%1000))
		}

		return row
	})
	g.add(MaxRows)
	g.Finish(nil)

	return g, p
}

// barLongLabels has 10,000 X values and 10,000 breakdown values of about
// 1 KiB each: label text dominates what the chart keeps.
func barLongLabels() (genGrid, Picks) {
	fs := []results.Field{{Name: "c", Type: results.TypeString}, {Name: "k", Type: results.TypeString}, {Name: "y", Type: results.TypeFloat64}}
	pad := strings.Repeat("x", 1000)

	g := newGenGrid(fs, 1024, func(i int64) []any {
		return []any{fmt.Sprintf("%s%05d", pad, i%MaxCategories), fmt.Sprintf("%s%05d", pad, (i/3)%MaxBreakdown), 1.0}
	})
	g.add(MaxRows)
	g.Finish(nil)

	return g, Picks{Kind: Bar, X: "c", Y: []string{"y"}, Breakdown: "k"}
}

// TestChartPeakHeap measures the live heap of reading, building and
// downsampling a million-row line chart against MaxChartBytes: the
// budget bounds real memory, not an estimate of it.
func TestChartPeakHeap(t *testing.T) {
	if testing.Short() {
		t.Skip("measures a million-row build")
	}

	old := debug.SetGCPercent(5)
	defer debug.SetGCPercent(old)

	cases := []struct {
		name string
		grid func() (genGrid, Picks)
	}{
		{"line, 4 Y", func() (genGrid, Picks) { return lineGrid(4) }},
		{"line, 32 Y", func() (genGrid, Picks) { return lineGrid(MaxY) }},
		{"heatmap, 32 Y", heatGrid32},
		{"bar, 4 INT64 Y", bar4Int},
		{"bar, labels of 1 KiB", barLongLabels},
		{"bar, 32 NUMERIC Y, DATE X", bar32Dec},
	}

	for _, tc := range cases {
		g, p := tc.grid()
		r := Resolve(&p, g.Columns())
		b := privateBudget()

		base := liveHeap()
		s := sampleHeap()

		tb := newTableIn(b, g.Grid, r)
		extend(t, tb)

		c, err := Build(t.Context(), tb, r, Options{Loaded: MaxRows, Complete: true, Loc: time.UTC})
		if err != nil {
			t.Fatal(err)
		}

		if _, _, err := c.Lines(t.Context(), 1000); err != nil {
			t.Fatal(err)
		}

		peak := s.end() - base
		retained := liveHeap() - base
		reserved := b.inUse()

		t.Logf("%s: %d rows charted; peak live heap %.1f MiB, retained %.1f MiB, reserved %.1f MiB (budget %d MiB)",
			tc.name, c.Rows.Charted, float64(peak)/(1<<20), float64(retained)/(1<<20), float64(reserved)/(1<<20), MaxChartBytes>>20)

		if peak > MaxChartBytes+peakSlack {
			t.Errorf("%s: peak live heap %d over the budget %d + %d", tc.name, peak, MaxChartBytes, peakSlack)
		}

		if retained > uint64(reserved)+peakSlack {
			t.Errorf("%s: retained %d, reserved %d", tc.name, retained, reserved)
		}

		// A bar keeps no line room: it charts every row its table can
		// hold, all of them for 4 Y (decision #1).
		if p.Kind == Bar && (c.Rows.Charted != tb.Cap() || len(p.Y) <= 4 && tb.Cap() != MaxRows) {
			t.Errorf("%s: charted %d rows, Cap %d", tc.name, c.Rows.Charted, tb.Cap())
		}

		if c.Rows.MemoryCut {
			t.Errorf("%s: alone on its budget, but marked cut by memory", tc.name)
		}

		c.Release()
		tb.Release()
		runtime.KeepAlive(c)
		runtime.KeepAlive(tb)
	}
}
