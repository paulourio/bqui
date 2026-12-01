package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

// A view's preview runs its query, and LIMIT does not reduce what the
// view reads: a dry run of the same SQL tells how much it scans, free of
// charge. Its bounds:
const (
	// PreviewEstimateTimeout bounds one dry run.
	PreviewEstimateTimeout = 10 * time.Second
	// maxPreviewEstimates is how many (billing project, view) estimates
	// are kept; the least recently used one is evicted past it.
	maxPreviewEstimates = 64
	// previewEstimateTTL is how long an estimate is reused before the
	// view is asked again (its definition or tables may change).
	previewEstimateTTL = 10 * time.Minute
)

// estimateWait is PreviewEstimateTimeout in words, such as "10 seconds".
var estimateWait = strconv.Itoa(int(PreviewEstimateTimeout.Seconds())) + " seconds"

// PreviewEstimates dry-runs view previews and keeps their scan sizes for
// a while. Failures are not kept. Safe for concurrent use.
type PreviewEstimates struct {
	be      QueryBackend
	now     func() time.Time
	timeout time.Duration // PreviewEstimateTimeout (tests shorten it)

	mu      sync.Mutex
	entries map[estimateKey]estimate // at most maxPreviewEstimates
	uses    uint64                   // ticks on every hit or store
}

type estimateKey struct{ project, ref string }

type estimate struct {
	bytes int64
	at    time.Time // when the dry run answered
	used  uint64    // the uses tick of the last hit or store
}

// NewPreviewEstimates dry-runs through be; now is the clock (nil:
// time.Now).
func NewPreviewEstimates(be QueryBackend, now func() time.Time) *PreviewEstimates {
	if now == nil {
		now = time.Now
	}

	return &PreviewEstimates{be: be, now: now, timeout: PreviewEstimateTimeout, entries: make(map[estimateKey]estimate)}
}

// Estimate returns the bytes the preview of ref (rows rows; LIMIT does
// not change a view's scan, so the cache ignores it), billed to project,
// would scan: from the cache when a fresh estimate is there, else from a
// dry run of previewSQL(ref, rows) bounded by PreviewEstimateTimeout. A dry run
// past it fails with an error naming the bound that wraps
// context.DeadlineExceeded.
func (e *PreviewEstimates) Estimate(ctx context.Context, ref bq.TableRef, project string, rows int64) (int64, error) {
	key := estimateKey{project, ref.String()}

	if n, ok := e.cached(key); ok {
		return n, nil
	}

	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	res, err := e.be.Query(ctx, bq.QueryRequest{SQL: previewSQL(ref, rows), Project: project, DryRun: true})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 0, fmt.Errorf("app: the dry run took longer than %s: %w", e.timeout, context.DeadlineExceeded)
		}

		return 0, err
	}

	e.store(key, res.BytesProc)

	return res.BytesProc, nil
}

func (e *PreviewEstimates) cached(key estimateKey) (int64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	est, ok := e.entries[key]
	if !ok {
		return 0, false
	}

	if e.now().Sub(est.at) >= previewEstimateTTL {
		delete(e.entries, key)

		return 0, false
	}

	e.uses++
	est.used = e.uses
	e.entries[key] = est

	return est.bytes, true
}

// store keeps an estimate, evicting the least recently used one past
// maxPreviewEstimates (a scan of at most 64 entries).
func (e *PreviewEstimates) store(key estimateKey, bytes int64) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.uses++
	e.entries[key] = estimate{bytes: bytes, at: e.now(), used: e.uses}

	if len(e.entries) <= maxPreviewEstimates {
		return
	}

	var (
		oldest estimateKey
		least  = e.uses
	)

	for k, v := range e.entries {
		if v.used < least {
			oldest, least = k, v.used
		}
	}

	delete(e.entries, oldest)
}
