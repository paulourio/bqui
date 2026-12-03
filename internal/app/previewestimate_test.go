package app

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

// dryRunBackend answers dry runs with bytes per view and records them.
// With block set, it waits for the request's context instead.
type dryRunBackend struct {
	FakeBackend

	block bool

	mu   sync.Mutex
	reqs []bq.QueryRequest
}

func (b *dryRunBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	b.mu.Lock()
	b.reqs = append(b.reqs, req)
	b.mu.Unlock()

	if b.block {
		<-ctx.Done()

		return nil, ctx.Err()
	}

	if !req.DryRun {
		return b.FakeBackend.Query(ctx, req)
	}

	return &bq.QueryResult{DryRun: true, BytesProc: int64(len(req.SQL))}, nil
}

func (b *dryRunBackend) calls() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	return len(b.reqs)
}

func viewRef(i int) bq.TableRef {
	return bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "v_" + strconv.Itoa(i)}
}

// The estimate dry-runs the exact SQL the preview runs, billed to the
// same project, and a second ask is served from the cache.
func TestPreviewEstimateSameSQLAndCache(t *testing.T) {
	be := &dryRunBackend{}
	ref := viewRef(1)

	rn := NewRunner(RunnerOptions{Backend: be, SpillDir: t.TempDir(), Post: func(fn func()) { fn() }})

	run := rn.PreviewQuery(ref, bq.QueryRequest{Project: "bill"}, time.Minute)
	<-run.Done()
	run.Close()

	n, err := rn.EstimatePreview(context.Background(), ref, bq.QueryRequest{Project: "bill"}, nil)
	if err != nil || n.Bytes == 0 {
		t.Fatalf("estimate = %d, %v", n.Bytes, err)
	}

	if _, err := rn.EstimatePreview(context.Background(), ref, bq.QueryRequest{Project: "bill"}, nil); err != nil {
		t.Fatal(err)
	}

	be.mu.Lock()
	defer be.mu.Unlock()

	if len(be.reqs) != 2 {
		t.Fatalf("backend calls = %d, want the preview and one dry run", len(be.reqs))
	}

	preview, dry := be.reqs[0], be.reqs[1]
	if preview.DryRun || !dry.DryRun || preview.SQL != dry.SQL || dry.Project != "bill" || preview.Project != "bill" {
		t.Errorf("preview %+v\ndry run %+v", preview, dry)
	}
}

// At most maxPreviewEstimates entries stay; the least recently used one
// goes first. The control at the cap keeps every entry.
func TestPreviewEstimateEviction(t *testing.T) {
	ctx := context.Background()

	for _, n := range []int{maxPreviewEstimates, maxPreviewEstimates + 1} {
		be := &dryRunBackend{}
		e := NewPreviewEstimates(be, nil, nil)

		for i := range n {
			if _, err := e.Estimate(ctx, viewRef(i), bq.QueryRequest{Project: "p"}, 128, nil); err != nil {
				t.Fatal(err)
			}

			if i == 0 {
				continue
			}

			// Entry 0 is used again after each new one: it stays.
			if _, err := e.Estimate(ctx, viewRef(0), bq.QueryRequest{Project: "p"}, 128, nil); err != nil {
				t.Fatal(err)
			}
		}

		before := be.calls()

		for i := range n {
			if _, err := e.Estimate(ctx, viewRef(i), bq.QueryRequest{Project: "p"}, 128, nil); err != nil {
				t.Fatal(err)
			}
		}

		asked := be.calls() - before

		switch {
		case n == maxPreviewEstimates && asked != 0:
			t.Errorf("%d entries: %d asked again, want none", n, asked)
		case n > maxPreviewEstimates && asked == 0:
			t.Errorf("%d entries: none asked again, want entry 1 evicted", n)
		}

		if len(e.entries) > maxPreviewEstimates {
			t.Errorf("%d entries kept", len(e.entries))
		}
	}
}

// An estimate is reused for less than previewEstimateTTL, then asked again.
func TestPreviewEstimateExpiry(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	be := &dryRunBackend{}
	e := NewPreviewEstimates(be, nil, clock.now)

	if _, err := e.Estimate(ctx, viewRef(1), bq.QueryRequest{Project: "p"}, 128, nil); err != nil {
		t.Fatal(err)
	}

	clock.t = clock.t.Add(previewEstimateTTL - time.Second)

	if _, err := e.Estimate(ctx, viewRef(1), bq.QueryRequest{Project: "p"}, 128, nil); err != nil || be.calls() != 1 {
		t.Fatalf("just under the TTL: %d calls, %v; want the cached one", be.calls(), err)
	}

	clock.t = clock.t.Add(time.Second)

	if _, err := e.Estimate(ctx, viewRef(1), bq.QueryRequest{Project: "p"}, 128, nil); err != nil || be.calls() != 2 {
		t.Fatalf("at the TTL: %d calls, %v; want a new dry run", be.calls(), err)
	}
}

// A dry run past the timeout fails within it, naming the bound, and is
// not cached; a cancelled context returns at once.
func TestPreviewEstimateTimeoutAndCancel(t *testing.T) {
	be := &dryRunBackend{block: true}
	e := NewPreviewEstimates(be, nil, nil)
	e.timeout = 50 * time.Millisecond

	start := time.Now()

	_, err := e.Estimate(context.Background(), viewRef(1), bq.QueryRequest{Project: "p"}, 128, nil)
	if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 5*time.Second {
		t.Fatalf("err %v after %s", err, took)
	}

	if want := "50ms"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v does not name the bound %s", err, want)
	}

	be.block = false

	if _, err := e.Estimate(context.Background(), viewRef(1), bq.QueryRequest{Project: "p"}, 128, nil); err != nil || be.calls() != 2 {
		t.Errorf("after a failure: %d calls, %v; want a new dry run", be.calls(), err)
	}

	be.block = true
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start = time.Now()

	if _, err := e.Estimate(ctx, viewRef(2), bq.QueryRequest{Project: "p"}, 128, nil); !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Errorf("cancelled: %v after %s", err, time.Since(start))
	}
}
