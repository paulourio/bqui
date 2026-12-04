//go:build darwin

package smoke

import (
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// FakeStorage is set by main for profile runs on the fake backend: it
// serves "orders_storage" queries through the Storage Read path, and the
// -storage grid phases run only then.
var FakeStorage *app.FakeStorage

const (
	restSQL     = "SELECT order_id, created_at, customer, items, total FROM orders LIMIT 200000"
	restRows    = 200_000
	storageSQL  = "SELECT order_id, created_at, customer, items, total FROM orders_storage LIMIT 500000"
	storageRows = 500_000
)

// storageCounts records what the fake storage path did since s0.
func storageCounts(ph *phaseRun, s0 app.FakeStorageStats) {
	if FakeStorage == nil {
		return
	}

	s := FakeStorage.Stats()
	ph.count("storage_batches", s.Batches-s0.Batches)
	ph.count("storage_bytes", s.Bytes-s0.Bytes)
	ph.count("line_count_calls", s.LineCounts-s0.LineCounts)
	// Batch decodes of either kind: split chunks decode Arrow records.
	ph.count("decode_calls", s.DecodeRows-s0.DecodeRows+s.DecodeRecords-s0.DecodeRecords)
}

func storageStats() app.FakeStorageStats {
	if FakeStorage == nil {
		return app.FakeStorageStats{}
	}

	return FakeStorage.Stats()
}

// queryPhase runs sql into the results grid, loads every window and checks
// the row count and source.
func (pr *profiler) queryPhase(s *ui.Shell, name, sql, source string, want int64) *app.Run {
	var run *app.Run

	pr.phase(name, func(ph *phaseRun) ([]time.Duration, string) {
		s0 := storageStats()

		run = waitRun(s, func() { s.SelectTab(ui.TabResults); s.RunSQL(sql) })
		if run == nil {
			ph.fail("query did not start")

			return nil, "no run"
		}

		// Load every window.
		for range 200 {
			var more bool

			onMain(func() {
				_, more = s.Results.LoadedRows()
				run.FetchMore(1_000_000)
			})

			if !more {
				break
			}

			time.Sleep(50 * time.Millisecond)
		}

		waitMain(loadTimeout, func() bool { _, more := s.Results.LoadedRows(); return !more })

		var rows, lines int64

		onMain(func() {
			rows, _ = s.Results.LoadedRows()
			lines = int64(s.Results.Table.Rows())
		})

		if rows != want {
			ph.fail("loaded %d rows, want %d", rows, want)
		}

		if got := run.Snapshot().Source; got != source {
			ph.fail("results came from %q, want %q", got, source)
		}

		ph.count("rows", rows)
		ph.count("lines", lines)
		ph.cacheCounts(runGrid(run))
		ph.count("chunk_loads", chunkLoads(runGrid(run))) // a new grid starts at 0
		storageCounts(ph, s0)

		return nil, fmt.Sprintf("rows=%d lines=%d source=%s", rows, lines, run.Snapshot().Source)
	})

	return run
}

// gridPhases scrolls, auto-fits, copies and browses the JSON view of the
// results of run; suffix names the phases ("" or "-storage").
//
//nolint:funlen,gocognit // one phase after another
func (pr *profiler) gridPhases(s *ui.Shell, suffix string, run *app.Run, pid string) {
	var lines int

	var rows int64

	onMain(func() {
		lines = s.Results.Table.Rows()
		rows, _ = s.Results.LoadedRows()
	})

	phase := func(name string, fn func(ph *phaseRun) ([]time.Duration, string)) {
		pr.phase(name+suffix, func(ph *phaseRun) ([]time.Duration, string) {
			s0, l0 := storageStats(), chunkLoads(runGrid(run))
			ops, note := fn(ph)

			ph.cacheCounts(runGrid(run))
			ph.count("chunk_loads", chunkLoads(runGrid(run))-l0)

			if suffix != "" {
				storageCounts(ph, s0)
			}

			return ops, note
		})
	}

	phase("scroll-seq", func(ph *phaseRun) ([]time.Duration, string) {
		var ops []time.Duration

		pr.toolAsync("sample-scroll"+suffix+".txt", "sample", pid, "6", "-mayDie")

		end := time.Now().Add(7 * time.Second)

		for row := 0; time.Now().Before(end); row += 37 {
			r := row % max(lines, 1)
			ops = append(ops, timedMain(s, func() { objc.Msg(s.Results.Table.View, "scrollRowToVisible:", int64(r)) }))
		}

		var made int

		onMain(func() {
			cols := objc.Send[int64](s.Results.Table.View, "numberOfColumns")
			for c := range cols {
				if objc.Msg(s.Results.Table.View, "viewAtColumn:row:makeIfNecessary:", c, int64(0), false) != objc.Nil {
					made++
				}
			}
		})

		ph.count("steps", int64(len(ops)))
		ph.count("cell_views_row0", int64(made))

		return ops, fmt.Sprintf("steps=%d cellViewsRow0=%d", len(ops), made)
	})

	phase("scroll-random", func(_ *phaseRun) ([]time.Duration, string) {
		rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // deterministic workload
		ops := make([]time.Duration, 0, 400)

		for range 400 {
			r := rng.IntN(max(lines, 1))
			ops = append(ops, timedMain(s, func() { objc.Msg(s.Results.Table.View, "scrollRowToVisible:", int64(r)) }))
		}

		// Horizontal sweep.
		for range 5 {
			for _, c := range []string{"c9", "c0"} {
				ops = append(ops, timedMain(s, func() { s.Results.Table.ScrollToColumn(c) }))
			}
		}

		return ops, ""
	})

	phase("autofit", func(_ *phaseRun) ([]time.Duration, string) {
		ops := make([]time.Duration, 0, 10)
		for range 10 {
			ops = append(ops, timedMain(s, s.Results.AutoFit))
		}

		return ops, ""
	})

	phase("copy", func(_ *phaseRun) ([]time.Duration, string) {
		ops := make([]time.Duration, 0, 3)

		for range 3 {
			ops = append(ops, timedMain(s, func() {
				s.Results.Table.SelectRows(0, 20_000)
				objc.Msg(s.Results.Table.View, "copy:", objc.Nil)
			}))
		}

		onMain(func() { s.Results.Table.SelectRows(0, 0) })

		return ops, "20001 lines x3"
	})

	phase("json", func(_ *phaseRun) ([]time.Duration, string) {
		ops := []time.Duration{timedMain(s, func() { s.SelectTab(ui.TabJSON) })}
		rng := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // deterministic workload

		for range 300 {
			r := rng.Int64N(max(rows, 1))
			ops = append(ops, timedMain(s, func() { objc.Msg(s.JSON.Table.View, "scrollRowToVisible:", r) }))
		}

		onMain(func() { s.SelectTab(ui.TabResults) })

		return ops, ""
	})
}
