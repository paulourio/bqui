//go:build live

// Live preview timings: what the inspector's Preview tab waits for.
// Table previews (Runner.Preview: table metadata, then a Storage read of
// the first window) and query previews (Runner.PreviewQuery: the LIMIT
// query views get), over the cached result tables of the big-row shapes
// and some public tables. Run with:
//
//	BQUI_LIVE_PROJECT=my-project BQUI_BIGROW=1 go test -tags live ./internal/app \
//	  -run 'LivePreview' -v -count=1 -timeout 60m
//
// BQUI_BIGROW_LIVE_MB sizes the shape tables (default 64, the size earlier
// runs cached), BQUI_BIGROW_LIVE_TRIALS sets the rounds (default 3; each
// round previews every target in every mode) and BQUI_BIGROW_LIVE_MODES
// selects modes: "table" (no metadata, as from the explorer), "table_known"
// (metadata in hand, as from the inspector) and "query". Query previews of public tables bill
// a full scan once (then hit the cache), so only small ones are queried.

package app

import (
	"context"
	"sync"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
)

// previewTarget is a table to preview; query marks it for query previews
// too (cheap to scan).
type previewTarget struct {
	name  string
	ref   bq.TableRef
	query bool
}

// metaTimer times the Runner's table metadata lookups.
type metaTimer struct {
	*bq.Client

	mu sync.Mutex
	d  time.Duration
}

func (m *metaTimer) GetTable(ctx context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	start := time.Now()
	t, err := m.Client.GetTable(ctx, ref)

	m.mu.Lock()
	m.d += time.Since(start)
	m.mu.Unlock()

	return t, err
}

func TestLivePreview(t *testing.T) {
	client, sc, project, shapes := liveClients(t)
	ctx := context.Background()

	var targets []previewTarget

	target := envInt("BQUI_BIGROW_LIVE_MB", 64) << 20
	for _, s := range shapes {
		n := min(s.maxRows, max(1, target/s.rowBytes))

		res, err := client.Query(ctx, bq.QueryRequest{SQL: s.sql(n), RequireJob: true})
		if err != nil || res.Destination == nil {
			t.Fatalf("%s: result table: %v", s.name, err)
		}

		targets = append(targets, previewTarget{name: s.name, ref: *res.Destination, query: true})
	}

	pub := func(ds, tbl string) bq.TableRef {
		return bq.TableRef{Project: "bigquery-public-data", Dataset: ds, Table: tbl}
	}
	targets = append(targets,
		previewTarget{name: "shakespeare", ref: pub("samples", "shakespeare"), query: true},
		previewTarget{name: "github_nested", ref: pub("samples", "github_nested"), query: true},
		previewTarget{name: "wikipedia", ref: pub("samples", "wikipedia")},                  // 313M rows
		previewTarget{name: "sample_contents", ref: pub("github_repos", "sample_contents")}, // file contents
	)

	trials := envInt("BQUI_BIGROW_LIVE_TRIALS", 3)
	for i := range trials {
		for _, tg := range targets {
			for _, mode := range []string{"table", "table_known", "query"} {
				if mode == "query" && !tg.query || !liveModeOn(mode) {
					continue
				}

				kind := "trial"
				if i == 0 {
					kind = "first" // cold metadata/caches; reported, not compared
				}

				logProbe(t, previewRun(t, client, sc, project, tg, mode, kind))
			}
		}
	}
}

func previewRun(t *testing.T, client *bq.Client, sc *bqstorage.Client, project string, tg previewTarget, mode, kind string) map[string]any {
	t.Helper()

	var (
		mu       sync.Mutex
		start    time.Time
		uiRows   time.Duration
		openD    time.Duration
		sess     *timedSession
		meta     = &metaTimer{Client: client}
		pt       = &pageTimer{Client: client}
		firstRow time.Duration
		screen   time.Duration
	)

	var known *bigquery.Table // the inspector's metadata, fetched untimed

	if mode == "table_known" {
		var err error
		if known, err = client.GetTable(context.Background(), tg.ref); err != nil {
			t.Fatal(err)
		}
	}

	// timed adds session timing to an opener.
	timed := func(open StorageOpener) StorageOpener {
		return func(ctx context.Context, ref bq.TableRef) (StorageSession, error) {
			t0 := time.Now()

			ss, err := open(ctx, ref)
			if err != nil {
				return nil, err
			}

			mu.Lock()
			openD = time.Since(t0)
			sess = &timedSession{StorageSession: ss, opened: time.Now()}
			mu.Unlock()

			return sess, nil
		}
	}

	opts := RunnerOptions{
		Backend: pt, Metadata: meta, SpillDir: t.TempDir(), Post: func(fn func()) { fn() },
		Storage: timed(NewStorageOpener(sc, func() string { return project })),
		OnUpdate: func(r *Run) {
			mu.Lock()
			defer mu.Unlock()

			if g := r.Snapshot().Grid; uiRows == 0 && g != nil {
				if _, lines, _ := g.Size(); lines > 0 {
					uiRows = time.Since(start)
				}
			}
		},
	}
	previewOptions(&opts, sc, project, timed)

	rn := NewRunner(opts)

	rx0 := netRxBytes()
	start = time.Now()

	r := previewStart(rn, mode, tg.ref, known, project)

	// First rows and the first screen (frameLines lines, or every line of a
	// smaller result), as the grid has them.
	deadline := time.After(2 * time.Minute)

poll:
	for {
		select {
		case <-r.Done():
			break poll
		case <-deadline:
			r.Cancel()
			<-r.Done()

			break poll
		case <-time.After(2 * time.Millisecond):
		}

		if g := r.Snapshot().Grid; g != nil {
			if _, lines, _ := g.Size(); lines > 0 && firstRow == 0 {
				firstRow = time.Since(start)
			}

			if _, lines, done := g.Size(); screen == 0 && (lines >= frameLines || done && lines > 0) {
				screen = time.Since(start)
			}
		}
	}

	window := time.Since(start) // Done: the first window is loaded
	s := r.Snapshot()

	// Rows that arrived within the last poll count as arriving at Done.
	if g := s.Grid; g != nil {
		if _, lines, _ := g.Size(); lines > 0 {
			if firstRow == 0 {
				firstRow = window
			}

			if screen == 0 {
				screen = window
			}
		}
	}

	r.mu.Lock()
	spillAtWindow := int64(0)
	if r.spill != nil {
		spillAtWindow = r.spill.Bytes()
	}
	r.mu.Unlock()

	// What keeps arriving after the window (stream readers buffer ahead).
	time.Sleep(2 * time.Second)

	rx := netRxBytes() - rx0

	out := map[string]any{
		"probe": "preview", "target": tg.name, "mode": mode, "kind": kind,
		"state": s.State.String(), "source": s.Source,
		"first_rows_ms": millis(firstRow), "first_screen_ms": millis(screen), "window_ms": millis(window),
		"ui_rows_ms": millis(uiRows), "get_table_ms": millis(meta.d),
		"spill_bytes_at_window": spillAtWindow, "net_rx_bytes_2s_after": rx,
	}

	if s.Err != nil {
		out["error"] = s.Err.Error()
	}

	if g := s.Grid; g != nil {
		rows, lines, _ := g.Size()
		out["rows_at_window"], out["lines_at_window"] = rows, lines
	}

	mu.Lock()
	if sess != nil {
		out["session_open_ms"], out["batches"], out["batch_bytes"] = millis(openD), sess.batches.Load(), sess.bytes.Load()
		out["first_batch_ms"] = millis(time.Duration(sess.first.Load()))
	}
	mu.Unlock()

	pt.mu.Lock()
	if q := pt.query; q != nil {
		out["query_ms"], out["job_created"], out["query_inline_rows"] = millis(q.d), q.res.Job != nil, len(q.inline)
	}

	if len(pt.times) > 0 {
		out["pages"], out["page_bytes"] = len(pt.times), pt.bytes
	}
	pt.mu.Unlock()

	r.Close()

	return out
}
