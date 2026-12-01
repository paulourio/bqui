package app

// Latency probes for very large rows (see bigrow_probe_test.go): the
// end-to-end timeline of a run, and the latency of what the UI thread
// does per frame. Wall clock: run them on an idle host, pinned, e.g.
//
//	BQUI_BIGROW=1 GOMAXPROCS=4 taskset -c 4,6,8,10 go test ./internal/app -run 'BigRowProbeTimeline' -v -count=5
//	BQUI_BIGROW=1 GOMAXPROCS=1 taskset -c 4 go test ./internal/app -run 'BigRowProbeOps' -v -count=3
//
// The fakes have no network: the timeline is bqui's own pipeline (decode,
// line counting, spill writes, rendering) with an infinitely fast
// BigQuery. Spill goes to TMPDIR.

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow/memory"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// frameLines is the visible line count of a tall results pane.
const frameLines = 50

// frameBudget is one frame at 60 Hz.
const frameBudget = time.Second / 60

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// latencyStats summarizes samples in milliseconds.
func latencyStats(samples []time.Duration) map[string]any {
	s := slices.Clone(samples)
	slices.Sort(s)

	at := func(q float64) float64 { return millis(s[min(len(s)-1, int(q*float64(len(s))))]) }
	over := 0

	for _, d := range s {
		if d > frameBudget {
			over++
		}
	}

	return map[string]any{
		"n": len(s), "p50_ms": at(0.50), "p95_ms": at(0.95), "max_ms": millis(s[len(s)-1]),
		"over_frame": over,
	}
}

func timeIt(fn func()) time.Duration {
	start := time.Now()
	fn()

	return time.Since(start)
}

// ---- Timeline -------------------------------------------------------

// shapeBackend serves rows of one shape: the first page inline (decoded
// into the client library's generic rows, as bq.Client does), the rest as
// a destination table (Storage) or as raw getQueryResults pages.
type shapeBackend struct {
	schema    *bigquery.TableSchema
	firstJSON []byte // the "rows" of the inline first page
	pageJSON  []byte // the "rows" of every later page
	perPage   int
	total     int
	storage   bool
}

func (b *shapeBackend) Query(_ context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	job := bq.JobRef{Project: FakeProject, JobID: "job_shape", Location: "US"}
	if req.OnJob != nil {
		req.OnJob(job)
	}

	var first []json.RawMessage // count the rows only
	if err := json.Unmarshal(b.firstJSON, &first); err != nil {
		return nil, err
	}

	res := &bq.QueryResult{
		Job: &job, Statement: "SELECT", Schema: b.schema, RawRows: b.firstJSON,
		TotalRows: uint64(b.total), PageToken: strconv.Itoa(len(first)),
	}
	if b.storage {
		res.Destination = &bq.TableRef{Project: FakeProject, Dataset: "_anon", Table: "shape"}
	}

	return res, nil
}

func (*shapeBackend) CancelJob(context.Context, bq.JobRef) error { return nil }

func (*shapeBackend) ResultPage(context.Context, bq.JobRef, string, int64) (*bigquery.GetQueryResultsResponse, error) {
	return nil, errors.New("shape: only raw pages")
}

func (b *shapeBackend) ResultPageRaw(_ context.Context, _ bq.JobRef, token string, _ int64) (*bq.RawPage, error) {
	start, err := strconv.Atoi(token)
	if err != nil {
		return nil, err
	}

	p := &bq.RawPage{Schema: b.schema, Rows: b.pageJSON, TotalRows: uint64(b.total), JobComplete: true}
	if next := start + b.perPage; next < b.total {
		p.PageToken = strconv.Itoa(next)
	}

	return p, nil
}

// timelineCap bounds every timeline run's spill.
const timelineCap = 256 << 20

// perBatch is how many rows of rowBytes fill about 8 MiB, as a Storage
// batch or a REST page would hold (at least 1, at most 1000).
func perBatch(rowBytes int) int { return min(1000, max(1, (8<<20)/max(1, rowBytes))) }

// TestBigRowProbeTimeline runs one query per shape and path and logs when
// the first rows reached the grid and the UI, when the first screen was
// painted, and when fetching stopped (paused for demand, truncated at the
// spill cap, or done).
func TestBigRowProbeTimeline(t *testing.T) {
	needBigRowProbes(t)

	for _, s := range bigRowShapes() {
		one := restRowsJSON(t, s.fields, s.row, 1)
		oneArrow := arrowBatch(t, s.fields, s.row, 1)

		for _, storage := range []bool{true, false} {
			path, rowBytes := "rest", len(one)
			if storage {
				path, rowBytes = "storage", len(oneArrow)
			}

			n := perBatch(rowBytes)
			total := min(20_000, timelineCap/rowBytes+2*n)

			be := &shapeBackend{
				schema: &bigquery.TableSchema{Fields: restSchema(s.fields)}, firstJSON: one,
				perPage: n, total: total, storage: storage,
			}
			if !storage {
				be.pageJSON = restRowsJSON(t, s.fields, s.row, n)
			}

			sess := &arrowStorage{mem: memory.DefaultAllocator, rows: int64(total)}
			if storage {
				batch := arrowBatch(t, s.fields, s.row, n)
				for range (total + n - 1) / n {
					sess.batches = append(sess.batches, batch)
				}
			}

			logProbe(t, timeline(t, s, path, be, sess, total))
		}
	}
}

func timeline(t *testing.T, s bigRowShape, path string, be *shapeBackend, sess *arrowStorage, total int) map[string]any {
	t.Helper()

	var (
		mu       sync.Mutex
		uiRows   time.Duration // first UI update with lines
		uiEvents int
		start    time.Time
	)

	opts := RunnerOptions{
		Backend: be, Metadata: &FakeBackend{}, SpillDir: t.TempDir(), MaxSpillBytes: timelineCap,
		Post: func(fn func()) { fn() },
		OnUpdate: func(r *Run) {
			mu.Lock()
			defer mu.Unlock()

			uiEvents++

			if g := r.Snapshot().Grid; uiRows == 0 && g != nil {
				if _, lines, _ := g.Size(); lines > 0 {
					uiRows = time.Since(start)
				}
			}
		},
	}
	if be.storage {
		opts.Storage = func(context.Context, bq.TableRef) (StorageSession, error) { return sess, nil }
	}

	rn := NewRunner(opts)

	var ms0, ms1 runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&ms0)

	start = time.Now()
	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM shape"})

	var (
		gridRows, painted, settled time.Duration
		peakHeap                   uint64
		paintErr                   error
	)

	for deadline := start.Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		var m runtime.MemStats

		runtime.ReadMemStats(&m)
		peakHeap = max(peakHeap, m.HeapAlloc)

		snap := r.Snapshot()
		if snap.Err != nil {
			t.Fatalf("%s/%s: %v", s.name, path, snap.Err)
		}

		if snap.Grid == nil {
			continue
		}

		rows, lines, _ := snap.Grid.Size()

		if gridRows == 0 && lines > 0 {
			gridRows = time.Since(start)

			// The first screen, painted on this (the "UI") goroutine while
			// the fetcher keeps ingesting.
			var dst []results.Cell
			for line := range min(lines, frameLines) {
				if dst, _, paintErr = snap.Grid.LineCells(line, dst); paintErr != nil {
					t.Fatal(paintErr)
				}
			}

			painted = time.Since(start)
		}

		if snap.More && !snap.LoadingMore || snap.Truncated || rows >= int64(total) || snap.FetchErr != nil {
			settled = time.Since(start)

			break
		}
	}

	runtime.ReadMemStats(&ms1)

	snap := r.Snapshot()
	rows, _, _ := snap.Grid.Size()

	r.mu.Lock()
	spilled := r.spill.Bytes()
	r.mu.Unlock()

	r.Close()

	mu.Lock()
	defer mu.Unlock()

	return map[string]any{
		"probe": "timeline", "shape": s.name, "path": path, "rows_per_batch": be.perPage,
		"grid_rows_ms": millis(gridRows), "ui_rows_ms": millis(uiRows), "first_paint_ms": millis(painted),
		"settled_ms": millis(settled), "ui_updates": uiEvents,
		"rows_loaded": rows, "spill_bytes": spilled, "paused": snap.More, "truncated": snap.Truncated,
		"mb_per_s":     float64(spilled) / (1 << 20) / settled.Seconds(),
		"peak_heap_mb": float64(peakHeap) / (1 << 20),
		"gc_runs":      ms1.NumGC - ms0.NumGC, "gc_pause_ms": float64(ms1.PauseTotalNs-ms0.PauseTotalNs) / 1e6,
	}
}

// ---- UI-thread operations ---------------------------------------------

// TestBigRowProbeOps samples the latency of what the UI thread does per
// shape, over a grid of 8 copies of the row (each its own chunk; 1000
// copies per chunk for the typical shape):
//
//   - cold_screen: the first screen of a fresh grid (decode + render).
//   - warm_frame: the same screen again (caches hot).
//   - boundary_frame: a screen across the end of one copy and the start of
//     the next, repeated (both rows in view).
//   - jump_frame: a screen at a random copy (scroller dragged far).
//   - inspector: the value tree of one row.
func TestBigRowProbeOps(t *testing.T) {
	needBigRowProbes(t)

	const chunks = 8

	for _, s := range bigRowShapes() {
		perChunk := 1
		if s.name == "typical" {
			perChunk = 1000
		}

		frame := func(g *results.Grid, from int64) {
			_, total, _ := g.Size()

			var (
				dst []results.Cell
				err error
			)

			for line := max(0, from); line < min(total, from+frameLines); line++ {
				if dst, _, err = g.LineCells(line, dst); err != nil {
					t.Fatal(err)
				}
			}
		}

		record := func(op string, samples []time.Duration) {
			st := latencyStats(samples)
			st["probe"], st["shape"], st["op"] = "ops", s.name, op
			logProbe(t, st)
		}

		var cold []time.Duration

		for range 10 {
			g := arrowGridOf(t, s.fields, s.row, chunks, perChunk)
			cold = append(cold, timeIt(func() { frame(g, 0) }))
			g.Release()
		}

		record("cold_screen", cold)

		g := arrowGridOf(t, s.fields, s.row, chunks, perChunk)

		frame(g, 0)

		var warm []time.Duration
		for range 100 {
			warm = append(warm, timeIt(func() { frame(g, 0) }))
		}

		record("warm_frame", warm)

		mid, err := g.FirstLine(int64(perChunk))
		if err != nil {
			t.Fatal(err)
		}

		var boundary []time.Duration
		for range 30 {
			boundary = append(boundary, timeIt(func() { frame(g, mid-frameLines/2) }))
		}

		record("boundary_frame", boundary)

		rng := rand.New(rand.NewPCG(1, 2))

		var jump []time.Duration

		for range 30 {
			line, err := g.FirstLine(int64(rng.IntN(chunks) * perChunk))
			if err != nil {
				t.Fatal(err)
			}

			jump = append(jump, timeIt(func() { frame(g, line) }))
		}

		record("jump_frame", jump)
		g.Release()

		var tree []time.Duration
		for range 10 {
			tree = append(tree, timeIt(func() { results.Tree(s.fields, s.row) }))
		}

		record("inspector", tree)
	}
}
