//go:build live

// Live big-row timings against BigQuery: the same synthetic results read
// over REST (getQueryResults pages) and over the Storage Read API, through
// the real Runner pipeline, fetching every row. Run with:
//
//	BQUI_LIVE_PROJECT=my-project BQUI_BIGROW=1 go test -tags live ./internal/app \
//	  -run 'LiveBigRow' -v -count=1 -timeout 60m
//
// BQUI_BIGROW_LIVE_MB sets the target result size per shape (default 256)
// and BQUI_BIGROW_LIVE_TRIALS the trials per path (default 3, ABBA order).
// BQUI_BIGROW_LIVE_SHAPES selects shapes (comma-separated names), and
// BQUI_BIGROW_LIVE_MODES paths or modes ("rest", "storage", "optional_1k", ...).
//
// The queries read no table (rows come from GENERATE_ARRAY and SHA256, so
// they bill the minimum), run once uncached, then hit the query cache, so
// every trial reads the same anonymous result table.
//
// TestLiveJobless covers results small enough for a jobless jobs.query
// (JOB_CREATION_OPTIONAL answering in its response body): per shape, a
// ladder of sizes up to and past the point where BigQuery creates a job,
// in three modes (optional with bqui's 1000-row first page, optional with
// a large first page, and a forced job). BQUI_BIGROW_LIVE_TRIALS sets the
// rounds (default 3; each round runs every mode, rotated).

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/option"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
)

// liveShape is a synthetic result: a query of n rows of about rowBytes.
type liveShape struct {
	name     string
	rowBytes int // estimated value bytes per row
	maxRows  int
	sql      func(n int) string
}

// hashStr is a deterministic, poorly compressible string of up to 44
// characters (base64 of SHA-256), unique per (row, k).
func hashStr(k string, size int) string {
	return fmt.Sprintf("SUBSTR(TO_BASE64(SHA256(CONCAT(CAST(id AS STRING), '-', %s))), 1, %d)", k, size)
}

func liveShapes() []liveShape {
	cols := func(prefix string, n, size int, k func(i int) string) string {
		var b strings.Builder

		for i := range n {
			if i > 0 {
				b.WriteString(", ")
			}

			fmt.Fprintf(&b, "%s AS %s%d", hashStr(k(i), size), prefix, i)
		}

		return b.String()
	}
	lit := func(i int) string { return "'" + strconv.Itoa(i) + "'" }
	at := func(off int) func(int) string {
		return func(i int) string { return fmt.Sprintf("CAST(x * 1000 + %d AS STRING)", off+i) }
	}
	from := func(n int) string { return fmt.Sprintf(" FROM UNNEST(GENERATE_ARRAY(1, %d)) AS id", n) }

	groups := make([]string, 10)
	for g := range groups {
		groups[g] = fmt.Sprintf("STRUCT(%s) AS g%d", cols("f", 20, 8, at(g*20)), g)
	}

	return []liveShape{
		{"typical", 110, 1_000_000, func(n int) string {
			return "SELECT id, " + cols("c", 10, 10, lit) + from(n)
		}},
		{"blob", 238_313 * 44, 1 << 20, func(n int) string {
			return "SELECT id, (SELECT STRING_AGG(TO_BASE64(SHA256(CONCAT(CAST(id AS STRING), '-', CAST(x AS STRING)))), '' ORDER BY x)" +
				" FROM UNNEST(GENERATE_ARRAY(1, 238313)) AS x) AS payload" + from(n)
		}},
		{"long_array", 100_000 * 5 * 20, 1 << 20, func(n int) string {
			return "SELECT id, ARRAY(SELECT AS STRUCT " + cols("f", 5, 20, at(0)) +
				" FROM UNNEST(GENERATE_ARRAY(1, 100000)) AS x ORDER BY x) AS items" + from(n)
		}},
		{"nested_wide", 5_000 * 200 * 8, 1 << 20, func(n int) string {
			return "SELECT id, ARRAY(SELECT AS STRUCT " + strings.Join(groups, ", ") +
				" FROM UNNEST(GENERATE_ARRAY(1, 5000)) AS x ORDER BY x) AS items" + from(n)
		}},
		{"wide_sparse", 500*8 + 10_000*8, 1 << 20, func(n int) string {
			return "SELECT id, " + cols("c", 500, 8, lit) +
				", ARRAY(SELECT " + hashStr("CAST(x AS STRING)", 8) + " FROM UNNEST(GENERATE_ARRAY(1, 10000)) AS x ORDER BY x) AS tags" + from(n)
		}},
	}
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}

	return def
}

// netRxBytes sums received bytes of every non-loopback interface (the
// whole host's traffic: an approximation of the wire bytes).
func netRxBytes() int64 {
	raw, err := os.ReadFile(filepath.Join("/proc", "net", "dev"))
	if err != nil {
		return -1
	}

	var total int64

	for line := range strings.SplitSeq(string(raw), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "lo" {
			continue
		}

		if f := strings.Fields(rest); len(f) > 0 {
			n, _ := strconv.ParseInt(f[0], 10, 64)
			total += n
		}
	}

	return total
}

// pageTimer times the Runner's jobs.query call and every getQueryResults
// page it fetches.
type pageTimer struct {
	*bq.Client

	mu    sync.Mutex
	times []time.Duration
	bytes int64
	rows  []int
	query *bigRowQueryStats
}

// rawRowCount counts the rows of a raw "rows" array (0 when absent).
func rawRowCount(raw []byte) int {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		return 0
	}

	return len(rows)
}

// bigRowQueryStats is what the Runner's jobs.query returned. Its latency
// includes the jobs.get bq.Client adds when a job exists; the inline rows
// are kept to be measured after the run, off the timed path.
type bigRowQueryStats struct {
	d       time.Duration
	res     *bq.QueryResult
	inline  []byte // the raw first page
	reqRows int64
	reqJob  bool
}

func (p *pageTimer) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	start := time.Now()
	res, err := p.Client.Query(ctx, req)
	d := time.Since(start)

	if res != nil {
		p.mu.Lock()
		p.query = &bigRowQueryStats{d: d, res: res, inline: res.RawRows, reqRows: req.MaxInlineRows, reqJob: req.RequireJob}
		p.mu.Unlock()
	}

	return res, err
}

func (p *pageTimer) ResultPageRaw(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bq.RawPage, error) {
	start := time.Now()
	page, err := p.Client.ResultPageRaw(ctx, job, token, maxRows)
	d := time.Since(start)

	if err == nil {
		_, n, serr := bq.SplitRows(page.Rows, 1<<30, 1<<62)
		if serr != nil {
			n = -1
		}

		p.mu.Lock()
		p.times = append(p.times, d)
		p.bytes += int64(len(page.Rows))
		p.rows = append(p.rows, n)
		p.mu.Unlock()
	}

	return page, err
}

// timedSession counts a Storage session's batches and their bytes (as
// sent: LZ4-compressed).
type timedSession struct {
	StorageSession

	batches, bytes atomic.Int64
	first          atomic.Int64 // ns from open to the first batch
	opened         time.Time
}

func (s *timedSession) RawBatches(ctx context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(yield func(bqstorage.RawBatch, error) bool) {
		for b, err := range s.StorageSession.RawBatches(ctx) {
			if err == nil {
				if s.batches.Add(1) == 1 {
					s.first.Store(int64(time.Since(s.opened)))
				}

				s.bytes.Add(int64(len(b.Data)))
			}

			if !yield(b, err) {
				return
			}
		}
	}
}

func (s *timedSession) LineCounts(fields []results.Field, raw []byte) ([]int, error) {
	lc, ok := s.StorageSession.(lineCounter)
	if !ok {
		rows, err := s.DecodeRows(fields, raw)
		if err != nil {
			return nil, err
		}

		return results.LineCounts(fields, rows), nil
	}

	return lc.LineCounts(fields, raw)
}

// liveClients connects to BQUI_LIVE_PROJECT (skipping without it) and
// returns the shapes BQUI_BIGROW_LIVE_SHAPES selects.
func liveClients(t *testing.T) (*bq.Client, *bqstorage.Client, string, []liveShape) {
	t.Helper()

	project := os.Getenv("BQUI_LIVE_PROJECT")
	if project == "" {
		t.Skip("BQUI_LIVE_PROJECT not set")
	}

	needBigRowProbes(t)

	ctx := context.Background()

	client, err := bq.New(ctx, bq.Options{Project: project})
	if err != nil {
		t.Fatal(err)
	}

	sc, err := bqstorage.New(ctx, option.WithTokenSource(client.Tokens()))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = sc.Close() })

	shapes := liveShapes()
	if v := os.Getenv("BQUI_BIGROW_LIVE_SHAPES"); v != "" {
		only := strings.Split(v, ",")
		shapes = slices.DeleteFunc(shapes, func(s liveShape) bool { return !slices.Contains(only, s.name) })
	}

	return client, sc, project, shapes
}

// liveModeOn reports whether BQUI_BIGROW_LIVE_MODES (comma-separated; empty
// for all) selects the path or mode name.
func liveModeOn(name string) bool {
	v := os.Getenv("BQUI_BIGROW_LIVE_MODES")

	return v == "" || slices.Contains(strings.Split(v, ","), name)
}

// TestLiveBigRowPaths times, per shape, a full read of the same cached
// result over REST and over the Storage Read API.
func TestLiveBigRowPaths(t *testing.T) {
	client, sc, project, shapes := liveClients(t)

	target := envInt("BQUI_BIGROW_LIVE_MB", 256) << 20
	trials := envInt("BQUI_BIGROW_LIVE_TRIALS", 3)

	for _, s := range shapes {
		n := min(s.maxRows, max(1, target/s.rowBytes))
		req := bq.QueryRequest{SQL: s.sql(n)}

		// Warm-up: executes the query (or finds it cached) via REST, so
		// the trials read a cached result.
		warm := "rest"
		if !liveModeOn(warm) {
			warm = "storage"
		}

		logProbe(t, liveRun(t, client, sc, project, s.name, "warmup", warm, req, n, warm == "storage"))

		order := []bool{false, true, true, false} // ABBA
		for i := range trials * 2 {
			path := "rest"
			if order[i%4] {
				path = "storage"
			}

			if !liveModeOn(path) {
				continue
			}

			logProbe(t, liveRun(t, client, sc, project, s.name, "trial", path, req, n, order[i%4]))
		}
	}
}

// joblessSizes are the row counts TestLiveJobless tries per shape: from
// well inside one response to past BigQuery's response size limit.
var joblessSizes = map[string][]int{
	"typical":     {10, 1000, 2000, 10_000, 50_000, 100_000},
	"blob":        {1},
	"long_array":  {1},
	"nested_wide": {1},
	"wide_sparse": {1, 10, 100},
}

// joblessMaxRows is the "large first page" request: more rows than any
// response can hold, so only BigQuery's own size limit applies.
const joblessMaxRows = 1_000_000

// TestLiveJobless times each size and jobs.query mode over a cached
// result, through the Runner as the app runs it (Storage available).
func TestLiveJobless(t *testing.T) {
	client, sc, project, shapes := liveClients(t)

	trials := envInt("BQUI_BIGROW_LIVE_TRIALS", 3)
	modes := []struct {
		name string
		req  func(sql string) bq.QueryRequest
	}{
		{"optional_1k", func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql} }},
		{"optional_max", func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, MaxInlineRows: joblessMaxRows} }},
		{"required", func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, RequireJob: true} }},
	}

	for _, s := range shapes {
		for _, n := range joblessSizes[s.name] {
			sql := s.sql(n)
			shape := fmt.Sprintf("%s/%d", s.name, n)

			logProbe(t, liveRun(t, client, sc, project, shape, "warmup", modes[0].name, modes[0].req(sql), n, true))

			for i := range trials {
				for j := range modes {
					m := modes[(i+j)%len(modes)]
					if !liveModeOn(m.name) {
						continue
					}

					logProbe(t, liveRun(t, client, sc, project, shape, "trial", m.name, m.req(sql), n, true))
				}
			}
		}
	}
}

// smallSizes are TestLiveSmallPaths' row counts: micro results, small
// ones around BigQuery's jobless limit (~0.4–1.7 MB of first page), and
// wide_sparse rows (~174 KB of JSON each) to place that limit.
var smallSizes = map[string][]int{
	"typical":     {1, 10, 100, 500, 1000, 1500, 2000, 3000, 5000, 10_000, 20_000},
	"wide_sparse": {1, 2, 3, 5},
}

// TestLiveSmallPaths compares, for micro and small results, a jobless
// query with every way of reading a job's result: bqui today (optional
// mode, 1000-row first page), an unbounded or a 1-row first page in
// optional mode, and a forced job with a 1-row first page read over REST
// or Storage (so the paging path, not the first page, carries the rows).
func TestLiveSmallPaths(t *testing.T) {
	client, sc, project, shapes := liveClients(t)

	trials := envInt("BQUI_BIGROW_LIVE_TRIALS", 3)
	modes := []struct {
		name    string
		storage bool
		req     func(sql string) bq.QueryRequest
	}{
		{"optional_1k", true, func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql} }},
		{"optional_2k", true, func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, MaxInlineRows: 2000} }},
		{"optional_3k", true, func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, MaxInlineRows: 3000} }},
		{"optional_max", true, func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, MaxInlineRows: joblessMaxRows} }},
		{"optional_1", true, func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, MaxInlineRows: 1} }},
		{"job_rest", false, func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, MaxInlineRows: 1, RequireJob: true} }},
		{"job_storage", true, func(sql string) bq.QueryRequest { return bq.QueryRequest{SQL: sql, MaxInlineRows: 1, RequireJob: true} }},
	}

	for _, s := range shapes {
		for _, n := range smallSizes[s.name] {
			sql := s.sql(n)
			shape := fmt.Sprintf("%s/%d", s.name, n)

			// Warm both cache entries (jobless and job-required runs were
			// seen to miss each other's cache).
			for _, m := range []int{0, len(modes) - 1} {
				logProbe(t, liveRun(t, client, sc, project, shape, "warmup", modes[m].name, modes[m].req(sql), n, modes[m].storage))
			}

			for i := range trials {
				for j := range modes {
					m := modes[(i+j)%len(modes)]
					if !liveModeOn(m.name) {
						continue
					}

					logProbe(t, liveRun(t, client, sc, project, shape, "trial", m.name, m.req(sql), n, m.storage))
				}
			}
		}
	}
}

func liveRun(t *testing.T, client *bq.Client, sc *bqstorage.Client, project, shape, kind, path string, req bq.QueryRequest, n int, storage bool) map[string]any {
	t.Helper()

	pt := &pageTimer{Client: client}

	var (
		sess   *timedSession
		openD  time.Duration
		mu     sync.Mutex
		resD   time.Duration
		gridD  time.Duration // first update with lines (catches inline results the poll misses)
		start  time.Time
		opener = NewStorageOpener(sc, func() string { return project })
	)

	opts := RunnerOptions{
		Backend: pt, SpillDir: t.TempDir(), Post: func(fn func()) { fn() },
		FetchWindow: 1 << 50, FetchWindowBytes: 1 << 50, MaxSpillBytes: 1 << 40, MaxRESTRows: 1 << 50,
		OnUpdate: func(r *Run) {
			mu.Lock()
			defer mu.Unlock()

			snap := r.Snapshot()
			if resD == 0 && snap.Result != nil {
				resD = time.Since(start)
			}

			if gridD == 0 && snap.Grid != nil {
				if _, lines, _ := snap.Grid.Size(); lines > 0 {
					gridD = time.Since(start)
				}
			}
		},
	}
	if storage {
		opts.Storage = func(ctx context.Context, ref bq.TableRef) (StorageSession, error) {
			t0 := time.Now()

			ss, err := opener(ctx, ref)
			if err != nil {
				return nil, err
			}

			openD = time.Since(t0)
			sess = &timedSession{StorageSession: ss, opened: time.Now()}

			return sess, nil
		}
	}

	rx0 := netRxBytes()
	start = time.Now()

	r := NewRunner(opts).Start(req)

	var firstRows, firstPaint, firstWindow time.Duration

	timeout := time.After(30 * time.Minute)

poll:
	for {
		select {
		case <-r.Done():
			break poll
		case <-timeout:
			r.Cancel()
			<-r.Done()

			break poll
		case <-time.After(2 * time.Millisecond):
		}

		g := r.Snapshot().Grid
		if g == nil {
			continue
		}

		rows, lines, _ := g.Size()

		if firstRows == 0 && lines > 0 {
			firstRows = time.Since(start)

			var dst []results.Cell
			for line := range min(lines, frameLines) {
				dst, _, _ = g.LineCells(line, dst)
			}

			firstPaint = time.Since(start)
		}

		if firstWindow == 0 && (rows >= DefaultFetchWindow || rows >= int64(n)) {
			firstWindow = time.Since(start)
		}
	}

	total := time.Since(start)

	mu.Lock()
	if firstRows == 0 || gridD > 0 && gridD < firstRows {
		firstRows = gridD
	}
	mu.Unlock()
	rx := netRxBytes() - rx0
	s := r.Snapshot()

	out := map[string]any{
		"probe": "live", "shape": shape, "kind": kind, "path": path, "rows_wanted": n,
		"source": s.Source, "state": s.State.String(), "total_ms": millis(total),
		"result_ms": millis(resD), "first_rows_ms": millis(firstRows), "first_paint_ms": millis(firstPaint),
		"first_window_ms": millis(firstWindow), "net_rx_bytes": rx,
	}

	if s.Err != nil {
		out["error"] = s.Err.Error()
	}

	if s.FetchErr != nil {
		out["fetch_error"] = s.FetchErr.Error()
	}

	if s.Result != nil {
		out["cache_hit"], out["total_rows"] = s.Result.CacheHit, s.Result.TotalRows
		out["inline_rows"] = rawRowCount(s.Result.RawRows)
	}

	if s.Grid != nil {
		rows, _, _ := s.Grid.Size()
		out["rows_loaded"] = rows
	}

	r.mu.Lock()
	if r.spill != nil {
		out["spill_bytes"] = r.spill.Bytes()
	}
	r.mu.Unlock()

	pt.mu.Lock()
	if len(pt.times) > 0 {
		out["pages"], out["page_bytes"] = len(pt.times), pt.bytes
		out["page_latency"] = latencyStats(pt.times)
		out["page_rows_min"], out["page_rows_max"] = slices.Min(pt.rows), slices.Max(pt.rows)
	}
	pt.mu.Unlock()

	if q := pt.query; q != nil {
		out["query_ms"], out["job_created"], out["creation_reason"] = millis(q.d), q.res.Job != nil, q.res.CreationReason
		out["query_inline_rows"], out["query_page_token"] = rawRowCount(q.inline), q.res.PageToken != ""
		out["req_max_rows"], out["req_job"] = q.reqRows, q.reqJob
		out["query_inline_bytes"] = len(q.inline)

		if q.res.Job != nil {
			// What the jobs.get bq.Client adds to a job's query costs.
			start := time.Now()
			if _, err := client.GetJob(context.Background(), *q.res.Job); err == nil {
				out["jobs_get_ms"] = millis(time.Since(start))
			}
		}
	}

	if sess != nil {
		out["session_open_ms"], out["batches"], out["batch_bytes"] = millis(openD), sess.batches.Load(), sess.bytes.Load()
		out["first_batch_ms"] = millis(time.Duration(sess.first.Load()))
	}

	r.Close()

	return out
}
