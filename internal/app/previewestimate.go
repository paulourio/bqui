package app

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

// A view's preview runs its query, and LIMIT does not reduce what the
// view reads: a dry run of the same SQL tells how much it scans, free of
// charge. A view that reads tables requiring a partition filter gets
// filters first (planFilters), kept with the estimate. Its bounds:
const (
	// PreviewEstimateTimeout bounds each dry run of an estimate and each
	// lookup of a table's partitions (PartitionSearchTimeout bounds the
	// search through the view).
	PreviewEstimateTimeout = 10 * time.Second
	// maxPreviewEstimates is how many (billing project, view) estimates
	// are kept; the least recently used one is evicted past it.
	maxPreviewEstimates = 64
	// previewEstimateTTL is how long an estimate is reused before the
	// view is asked again (its definition or tables may change).
	previewEstimateTTL = 10 * time.Minute
)

// estimateWait and searchWait are PreviewEstimateTimeout and
// PartitionSearchTimeout in words, such as "10 seconds".
var (
	estimateWait = strconv.Itoa(int(PreviewEstimateTimeout.Seconds())) + " seconds"
	searchWait   = strconv.Itoa(int(PartitionSearchTimeout.Seconds())) + " seconds"
)

// PreviewEstimates dry-runs view previews and keeps their plans (scan
// size and partition filters) for a while. Failures are not kept. Safe
// for concurrent use.
type PreviewEstimates struct {
	be      QueryBackend
	tables  tableGetter     // metadata for partition filters (nil: none)
	finder  PartitionFinder // searches through views (nil: none)
	now     func() time.Time
	timeout time.Duration // PreviewEstimateTimeout (tests shorten it)
	// searchTimeout is PartitionSearchTimeout (tests shorten it).
	searchTimeout time.Duration

	mu      sync.Mutex
	entries map[estimateKey]estimate // at most maxPreviewEstimates
	uses    uint64                   // ticks on every hit or store
}

type estimateKey struct{ project, ref string }

type estimate struct {
	plan PreviewPlan
	at   time.Time // when the dry run answered
	used uint64    // the uses tick of the last hit or store
}

// PreviewPlan is how a view preview runs: the bytes its query scans
// (dry run) and the partition filters it adds, if any.
type PreviewPlan struct {
	Bytes   int64
	Filters []PartitionFilter
}

// NewPreviewEstimates dry-runs through be and looks up tables through
// tables (nil: no partition filters); now is the clock (nil: time.Now).
func NewPreviewEstimates(be QueryBackend, tables tableGetter, now func() time.Time) *PreviewEstimates {
	if now == nil {
		now = time.Now
	}

	return &PreviewEstimates{
		be: be, tables: tables, now: now, timeout: PreviewEstimateTimeout, searchTimeout: PartitionSearchTimeout,
		entries: make(map[estimateKey]estimate),
	}
}

// Estimate returns the plan of the preview of ref (rows rows; LIMIT
// does not change a view's scan, so the cache ignores it), billed to
// base's project: from the cache when a fresh plan is there, else from
// planFilters (base's location, labels and byte limit apply to its
// partitions lookups and search), which hands progress (nil: none)
// FindingPartitionText when it searches. Past a step's bound, it fails
// with an error naming the bound that wraps context.DeadlineExceeded.
func (e *PreviewEstimates) Estimate(ctx context.Context, ref bq.TableRef, base bq.QueryRequest, rows int64,
	progress func(string),
) (PreviewPlan, error) {
	key := estimateKey{base.Project, ref.String()}

	if p, ok := e.cached(key); ok {
		return p, nil
	}

	n, filters, err := e.planFilters(ctx, ref, base, rows, progress)
	if err != nil {
		return PreviewPlan{}, err
	}

	p := PreviewPlan{Bytes: n, Filters: filters}
	e.store(key, p)

	return p, nil
}

func (e *PreviewEstimates) cached(key estimateKey) (PreviewPlan, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	est, ok := e.entries[key]
	if !ok {
		return PreviewPlan{}, false
	}

	if e.now().Sub(est.at) >= previewEstimateTTL {
		delete(e.entries, key)

		return PreviewPlan{}, false
	}

	e.uses++
	est.used = e.uses
	e.entries[key] = est

	return est.plan, true
}

// forget drops key's plan (BigQuery said it no longer holds).
func (e *PreviewEstimates) forget(key estimateKey) {
	e.mu.Lock()
	delete(e.entries, key)
	e.mu.Unlock()
}

// store keeps a plan, evicting the least recently used one past
// maxPreviewEstimates (a scan of at most 64 entries).
func (e *PreviewEstimates) store(key estimateKey, p PreviewPlan) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.uses++
	e.entries[key] = estimate{plan: p, at: e.now(), used: e.uses}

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
