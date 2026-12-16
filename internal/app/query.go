package app

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
)

// QueryBackend runs queries and pages their results.
type QueryBackend interface {
	Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error)
	CancelJob(ctx context.Context, ref bq.JobRef) error
	ResultPage(ctx context.Context, job bq.JobRef, pageToken string, maxRows int64) (*bigquery.GetQueryResultsResponse, error)
}

var _ QueryBackend = (*bq.Client)(nil)

// rawPager is an optional QueryBackend method: result pages whose rows
// stay raw JSON, so they decode without the generic map[string]any tree.
type rawPager interface {
	ResultPageRaw(ctx context.Context, job bq.JobRef, pageToken string, maxRows int64) (*bq.RawPage, error)
}

var _ rawPager = (*bq.Client)(nil)

// resultPage fetches a page with raw rows, re-encoding the decoded page
// of backends without raw access.
func (rn *Runner) resultPage(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bq.RawPage, error) {
	if rp, ok := rn.opts.Backend.(rawPager); ok {
		return rp.ResultPageRaw(ctx, job, token, maxRows)
	}

	page, err := rn.opts.Backend.ResultPage(ctx, job, token, maxRows)
	if err != nil {
		return nil, err
	}

	return bq.RawPageFrom(page)
}

// StorageSession streams a table through the Storage Read API.
type StorageSession interface {
	RawBatches(ctx context.Context) iter.Seq2[bqstorage.RawBatch, error]
	DecodeRows(fields []results.Field, raw []byte) ([][]any, error)
	// DecodeRecord returns the raw batch as an Arrow record (caller releases).
	DecodeRecord(raw []byte) (arrow.RecordBatch, error)
	Schema() *arrow.Schema
	EstimatedRows() int64
	EstimatedBytes() int64
}

// lineCounter is an optional StorageSession method: the visual line count
// of every row of a raw batch, read from Arrow without decoding the rows.
type lineCounter interface {
	LineCounts(fields []results.Field, raw []byte) ([]int, error)
}

// StorageOpener opens a read session for a table (nil when unavailable).
type StorageOpener func(ctx context.Context, ref bq.TableRef) (StorageSession, error)

// NewStorageOpener adapts a bqstorage client; billing returns the project
// that owns read sessions.
func NewStorageOpener(c *bqstorage.Client, billing func() string) StorageOpener {
	return NewStorageOpenerStreams(c, billing, 0)
}

// NewStorageOpenerStreams is NewStorageOpener with at most streams parallel
// streams per session (0 = bqstorage's default). Previews use one: they
// read one window, and more streams only read ahead.
func NewStorageOpenerStreams(c *bqstorage.Client, billing func() string, streams int) StorageOpener {
	return func(ctx context.Context, ref bq.TableRef) (StorageSession, error) {
		s, err := c.Open(ctx, bqstorage.Table{Project: ref.Project, Dataset: ref.Dataset, Table: ref.Table},
			bqstorage.ReadOptions{BillingProject: billing(), MaxStreams: streams})
		if err != nil {
			return nil, err
		}

		return storageSession{s}, nil
	}
}

type storageSession struct{ s *bqstorage.Session }

func (s storageSession) RawBatches(ctx context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return s.s.RawBatches(ctx)
}

func (s storageSession) DecodeRecord(raw []byte) (arrow.RecordBatch, error) { return s.s.Decode(raw) }
func (s storageSession) Schema() *arrow.Schema                              { return s.s.Schema() }
func (s storageSession) EstimatedRows() int64                               { return s.s.EstimatedRows() }

func (s storageSession) EstimatedBytes() int64 { return s.s.EstimatedBytes() }

func (s storageSession) DecodeRows(fields []results.Field, raw []byte) ([][]any, error) {
	rec, err := s.s.Decode(raw)
	if err != nil {
		return nil, err
	}
	defer rec.Release()

	return results.RowsFromRecord(fields, rec)
}

func (s storageSession) LineCounts(fields []results.Field, raw []byte) ([]int, error) {
	rec, err := s.s.Decode(raw)
	if err != nil {
		return nil, err
	}
	defer rec.Release()

	return results.RecordLines(fields, rec)
}

// newStorageSpill creates the spill store for a session's batches. A grid
// over it caches each batch as its Arrow record and builds rows a block
// at a time when they are read (results.WithRecordDecoder), so a cache
// miss decodes the record and one block, however large the batch. Ingest
// counts lines straight from Arrow when the session supports it, so a
// batch is decoded only on cache misses.
func newStorageSpill(dir string, sess StorageSession, fields []results.Field) (*results.SpillStore, error) {
	opts := []results.SpillOption{results.WithRecordDecoder(sess.DecodeRecord)}

	if lc, ok := sess.(lineCounter); ok {
		opts = append(opts, results.WithLineCounter(func(raw []byte) ([]int, error) {
			return lc.LineCounts(fields, raw)
		}))
	}

	return results.NewSpillStore(dir, func(raw []byte) ([][]any, error) {
		return sess.DecodeRows(fields, raw)
	}, opts...)
}

// RunState is the lifecycle of a run.
type RunState int

// Run states.
const (
	RunRunning RunState = iota
	RunFetching
	RunDone
	RunFailed
	RunCancelled
)

func (s RunState) String() string {
	return [...]string{"running", "fetching", "done", "failed", "cancelled"}[s]
}

// RunSnapshot is a consistent view of a run for the UI.
type RunSnapshot struct {
	ID    int
	Kind  string // RunKindQuery, RunKindPreview or RunKindJob
	Title string
	SQL   string // full query text (queries only)
	// CreatedSession: the run's request created a BigQuery session
	// (bq.QueryRequest.CreateSession), whose ID its result names.
	CreatedSession bool
	State          RunState
	Err            error
	Started        time.Time
	Elapsed        time.Duration
	Job            *bq.JobRef
	Result         *bq.QueryResult
	JobDetails     *bigquery.Job // latest job snapshot (plan, statistics)
	// ResultTable holds the full results (destination or previewed table).
	ResultTable *bq.TableRef
	Grid        *results.Grid
	Stages      int
	StagesDone  int
	SlotMs      int64
	Source      string // "inline", "rest", "storage"
	Truncated   bool   // stopped at a row or size limit
	// TotalRows is the result size when known (0 = unknown).
	TotalRows int64
	// More means rows remain to be fetched on demand (FetchMore);
	// LoadingMore that a window is being fetched now.
	More, LoadingMore bool
	// FetchErr is an error while fetching more rows after the first window.
	FetchErr error
	// Warnings holds bounded diagnostic messages reported by a successful job.
	Warnings []string
	// Note is a neutral message shown instead of rows (a preview of a table
	// without columns). It is plain text, never an error.
	Note string
	// Summary describes a finished statement that returns no rows (DDL,
	// DML, …), shown instead of a grid (Grid stays nil); nil otherwise.
	Summary *StatementSummary
	// LoadsRows marks a Load Rows run (LoadCreatedRows): it continues a
	// finished run, which the Runs history and the usage already count,
	// so Workspace.Finished and the UI's recording leave it out.
	LoadsRows bool
}

// Run is one query execution or table preview.
type Run struct {
	runner *Runner
	cancel context.CancelFunc

	mu    sync.Mutex
	snap  RunSnapshot
	spill *results.SpillStore
	done  chan struct{}
	pager *pager
	// Under mu: stopped, Cancel came while the query ran, so its job is
	// cancelled whenever BigQuery names it; jobCancelSent, that cancel
	// was sent.
	stopped, jobCancelSent bool
	ownsJob                bool // only a query submitted by execute may be remotely cancelled
	// maxRows caps a preview's rows ([ui.preview] rows when it started;
	// 0 for other runs): its grid stops there (Grid.SetMaxRows).
	maxRows int64
	// queried, if set, runs when the query has returned (before its rows
	// load); set before the run starts.
	queried func()
	// restRows reads the result over REST, never through a Storage read
	// session: a partitions listing's few small rows, which a session
	// (about 1.2 s to open) would only slow.
	restRows bool

	// Holds (hold.go), under mu: open readers, Close begun, the fetcher
	// drained, and the results freed.
	holds                   int
	closing, drained, freed bool

	// Owners (owners.go), under mu: the count, whether the creator has
	// released, and the one share's watcher. closed is closed when Close
	// returns.
	owners      int
	creatorGone bool
	share       *watcher
	closed      chan struct{}
	closeOnce   sync.Once
}

// Snapshot returns the run's current state.
func (r *Run) Snapshot() RunSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()

	s := r.snap
	if s.State == RunRunning || s.State == RunFetching {
		s.Elapsed = time.Since(s.Started)
	}

	return s
}

// Done is closed when the run reaches a final state.
func (r *Run) Done() <-chan struct{} { return r.done }

// Cancel stops local work and asks BigQuery to cancel an owned job, now or,
// when BigQuery names the job later, as soon as it does: also after the
// run ended or was closed.
func (r *Run) Cancel() {
	// stopped is set before the context is cancelled: once it is, the run
	// may end at once and leave RunRunning.
	r.mu.Lock()
	first := r.snap.State == RunRunning && !r.stopped
	if first {
		r.stopped = true
	}

	job := r.snap.Job
	r.mu.Unlock()

	if first {
		// Until the query returns, it may still hand its request over to
		// a detached one (execute's OnDetached): the stop is under way.
		r.runner.opts.Stops.holdUntil(r, r.done)
	}

	r.cancel()

	if job != nil {
		r.cancelJob(*job)
	}
}

// noteJob records the job BigQuery named for the run and cancels it when
// the run was stopped. A job named after the run ended (bq.Client.Query
// reports a late job after Stop) is recorded in the snapshot too, but
// reaches the UI only through OnLateJob, which touches no results (they
// may be gone), and it is still cancelled.
func (r *Run) noteJob(ref bq.JobRef) {
	r.mu.Lock()
	live := r.snap.State == RunRunning || r.snap.State == RunFetching
	late := !live && r.snap.Job == nil
	if live || late {
		r.snap.Job = &ref
	}

	snap := r.snap
	r.mu.Unlock()

	switch {
	case live:
		r.runner.notify(r)
	case late && r.runner.opts.OnLateJob != nil:
		post, hear := r.runner.opts.Post, r.runner.opts.OnLateJob
		post(func() { hear(snap) })
	}

	r.cancelJob(ref)
}

// cancelJob asks BigQuery, once, to cancel job when the run was stopped
// while it ran. Cancel calls it with the job known then, and noteJob with
// a job named later; both read and write stopped and the job under mu, so
// whichever runs second sends the cancel. The call runs on its own
// bounded context and needs only the runner, which outlives Close.
func (r *Run) cancelJob(job bq.JobRef) {
	r.mu.Lock()
	send := r.ownsJob && r.stopped && !r.jobCancelSent

	if send {
		r.jobCancelSent = true
	}
	r.mu.Unlock()

	if !send {
		return
	}

	backend, log := r.runner.opts.Backend, r.runner.log
	release := r.runner.opts.Stops.hold(r)

	go func() {
		defer release()

		ctx, cancel := context.WithTimeout(context.Background(), cancelTimeout)
		defer cancel()

		if err := backend.CancelJob(ctx, job); err != nil {
			log.Warn("cancel job", slog.String("job", job.JobID), slog.Any("error", err))
		}
	}()
}

// Close discards the run's results: it cancels the run and, once no
// reader holds them (Hold), deletes the spill file and releases the
// grid's caches. Holds are refused from the start of Close. Safe to call
// more than once. It discards the results whoever owns them: UI code
// releases its ownership instead (Release, Share's release).
func (r *Run) Close() {
	r.mu.Lock()
	r.closing = true
	r.mu.Unlock()

	r.Cancel()
	<-r.done
	r.pager.wg.Wait() // the fetcher may still be appending to the spill file

	// A release that came while the fetcher drained left the freeing to
	// this point (drained was false), so the file was never deleted under
	// a writer.
	r.mu.Lock()
	r.drained = true
	free := r.holds == 0 && !r.freed
	if free {
		r.freed = true
	}
	r.mu.Unlock()

	if free {
		r.free()
	}

	r.closeOnce.Do(func() { close(r.closed) })
}

func (r *Run) update(fn func(s *RunSnapshot)) {
	r.mu.Lock()
	fn(&r.snap)
	r.mu.Unlock()

	r.runner.notify(r)
}

// RunnerOptions configures a Runner.
type RunnerOptions struct {
	Backend  QueryBackend
	Metadata Backend // table schemas for previews
	// Partitions finds the most recent partition of a view whose tables
	// require a partition filter (nil: only their partitions lookups).
	Partitions PartitionFinder
	Jobs       JobsBackend // past jobs (OpenJob)
	// JobCache keeps the DONE jobs OpenJob fetched and serves them again
	// without a request (nil: every OpenJob asks BigQuery).
	JobCache *JobCache
	Storage  StorageOpener // nil disables the Storage Read API path
	// PreviewStorage opens table previews' read sessions (nil: Storage);
	// the app gives it a single stream, as a preview reads one window.
	PreviewStorage StorageOpener
	// PreviewWindowBytes bounds a preview's window by fetched bytes
	// (0 = DefaultPreviewWindowBytes).
	PreviewWindowBytes int64
	// Post runs fn on the UI thread; OnUpdate is called there.
	Post     func(fn func())
	OnUpdate func(*Run)
	// OnLateJob, if set, hears (through Post) the snapshot of a stopped
	// run whose job BigQuery named only after the run ended; the run gets
	// no other update for it.
	OnLateJob func(RunSnapshot)
	SpillDir  string
	// FetchWindow is how many rows load before pausing for demand
	// (0 = DefaultFetchWindow), FetchWindowBytes how many fetched bytes
	// (0 = DefaultFetchWindowBytes); whichever comes first.
	FetchWindow      int64
	FetchWindowBytes int64
	// MaxRESTRows caps rows paged over REST when storage is unavailable.
	MaxRESTRows int64
	// MaxSpillBytes caps the spill file per run.
	MaxSpillBytes int64
	// StorageStartTimeout bounds opening a Storage Read session and
	// receiving its first batch (0 = DefaultStorageStartTimeout).
	StorageStartTimeout time.Duration
	// StorageCooldown is how long Runner skips Storage Read after a
	// connectivity or startup failure (0 = DefaultStorageCooldown).
	StorageCooldown time.Duration
	Logger          *slog.Logger
	// Stops tracks stops not yet known to BigQuery (nil: ProcessStops).
	Stops *StopTracker
}

const (
	cancelTimeout        = 15 * time.Second
	updateEvery          = 150 * time.Millisecond
	defaultMaxRESTRows   = 1_000_000
	defaultMaxSpillBytes = 8 << 30
	restPageRows         = 10_000
)

// Runner executes queries and previews and streams their results into grids.
type Runner struct {
	opts RunnerOptions
	log  *slog.Logger

	maxSpill         atomic.Int64
	storageDownUntil atomic.Int64 // UnixNano deadline for Storage Read cool-down (0 = active)
	previewRows      atomic.Int64 // [ui.preview] rows (SetPreviewRows)
	previewBase      atomic.Pointer[PreviewBase]
	estimates        *PreviewEstimates

	mu      sync.Mutex
	nextID  int
	loads   rowLoads // CTAS jobs whose rows were asked for
	lastUI  map[int]time.Time
	trailer map[int]bool // a throttled update is scheduled

	// exportGate, when set by tests, runs after the temporary partial file
	// is created and before rows are written.
	exportGate atomic.Pointer[func(ctx context.Context, tmp string) error]

	// partitionsTimeout bounds a partitions listing and a lookup of its
	// copy: PartitionsQueryTimeout, shorter in tests.
	partitionsTimeout time.Duration
}

// StopAll stops every run of this runner not yet finished (Run.Cancel):
// their jobs' cancels enter the stop tracker (PendingStops).
func (rn *Runner) StopAll() { rn.opts.Stops.stopRuns(rn) }

// Busy reports a run of this runner not yet finished.
func (rn *Runner) Busy() bool { return len(rn.opts.Stops.liveRuns(rn)) > 0 }

// PendingStops returns how many runs still have a stop under way: the
// runner's tracker (RunnerOptions.Stops), which other runners may share.
func (rn *Runner) PendingStops() int { return rn.opts.Stops.Pending() }

// FinishStops waits until BigQuery has every stop the tracker holds (a
// request left running to name its job, then the job's cancel), or ctx
// ends first, whose error it returns.
func (rn *Runner) FinishStops(ctx context.Context) error { return rn.opts.Stops.Wait(ctx) }

// SetMaxSpillBytes changes the per-run spill cap (<= 0 restores the default).
func (rn *Runner) SetMaxSpillBytes(n int64) {
	if n <= 0 {
		n = defaultMaxSpillBytes
	}

	rn.maxSpill.Store(n)
}

// SetExportGate installs a test hook that runs after an export creates
// its temporary partial file and before rows are written. Pass nil to
// clear it.
func (rn *Runner) SetExportGate(fn func(ctx context.Context, tmp string) error) {
	if fn == nil {
		rn.exportGate.Store(nil)

		return
	}

	rn.exportGate.Store(&fn)
}

// NewRunner creates a Runner.
func NewRunner(opts RunnerOptions) *Runner {
	if opts.MaxRESTRows <= 0 {
		opts.MaxRESTRows = defaultMaxRESTRows
	}

	if opts.MaxSpillBytes <= 0 {
		opts.MaxSpillBytes = defaultMaxSpillBytes
	}

	if opts.FetchWindow <= 0 {
		opts.FetchWindow = DefaultFetchWindow
	}

	if opts.FetchWindowBytes <= 0 {
		opts.FetchWindowBytes = DefaultFetchWindowBytes
	}

	if opts.PreviewWindowBytes <= 0 {
		opts.PreviewWindowBytes = DefaultPreviewWindowBytes
	}

	if opts.PreviewStorage == nil {
		opts.PreviewStorage = opts.Storage
	}

	if opts.Stops == nil {
		opts.Stops = ProcessStops()
	}

	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	rn := &Runner{
		opts: opts, log: log, lastUI: make(map[int]time.Time), trailer: make(map[int]bool),
		estimates:         NewPreviewEstimates(opts.Backend, opts.Metadata, nil),
		partitionsTimeout: PartitionsQueryTimeout,
	}
	rn.estimates.finder = opts.Partitions
	rn.maxSpill.Store(opts.MaxSpillBytes)
	rn.previewRows.Store(results.DefaultPreviewRows)

	return rn
}

// SetPreviewRows sets how many rows table and view previews show ([ui.preview]
// rows), clamped to results.MinPreviewRows..MaxPreviewRows. Previews
// started afterwards stop there.
func (rn *Runner) SetPreviewRows(n int) {
	rn.previewRows.Store(int64(min(max(n, results.MinPreviewRows), results.MaxPreviewRows)))
}

// PreviewBase returns the request a table preview's LIMIT query starts
// from (billing project, byte limit, the user's labels), for the table
// ref; an error fails the preview.
type PreviewBase func(ref bq.TableRef) (bq.QueryRequest, error)

// SetPreviewBase sets the request table previews without the Storage Read
// API start from (nil: an empty one). View previews get theirs from
// PreviewQuery's caller.
func (rn *Runner) SetPreviewBase(f PreviewBase) { rn.previewBase.Store(&f) }

// PreviewRows returns how many rows a preview shows.
func (rn *Runner) PreviewRows() int64 { return rn.previewRows.Load() }

func (rn *Runner) newRun(kind, title string) (*Run, context.Context) {
	windowBytes := rn.opts.FetchWindowBytes
	if kind == RunKindPreview {
		windowBytes = rn.opts.PreviewWindowBytes // a preview shows a screen or two
	}

	rn.mu.Lock()
	rn.nextID++
	id := rn.nextID
	rn.mu.Unlock()

	ctx, cancel := context.WithCancelCause(context.Background())
	r := &Run{
		runner: rn, cancel: func() { cancel(context.Canceled) }, done: make(chan struct{}), closed: make(chan struct{}),
		pager: newPager(rn.opts.FetchWindow, windowBytes), owners: 1,
	}
	r.snap = RunSnapshot{ID: id, Kind: kind, Title: title, State: RunRunning, Started: time.Now()}

	if !rn.opts.Stops.admit(r) {
		cancel(ErrQuitting) // the run ends at once, failed with ErrQuitting (finish)
	}

	if kind == RunKindPreview {
		r.maxRows = rn.previewRows.Load()
		r.pager.want.Store(min(r.pager.want.Load(), r.maxRows))
	}

	return r, ctx
}

// notify posts the run to the UI, throttled while results stream in. A
// throttled update is delivered when the interval ends, so the UI always
// ends up with the latest state (the last rows, a pause for demand).
func (rn *Runner) notify(r *Run) {
	s := r.Snapshot()
	final := s.State == RunDone || s.State == RunFailed || s.State == RunCancelled

	rn.mu.Lock()
	last := rn.lastUI[s.ID]
	wait := updateEvery - time.Since(last)
	throttled := !final && s.State == RunFetching && wait > 0

	if !throttled {
		rn.lastUI[s.ID] = time.Now()
	} else if !rn.trailer[s.ID] {
		rn.trailer[s.ID] = true

		time.AfterFunc(wait, func() {
			rn.mu.Lock()
			delete(rn.trailer, s.ID)
			rn.mu.Unlock()

			rn.notify(r)
		})
	}

	if final {
		delete(rn.lastUI, s.ID)
	}
	rn.mu.Unlock()

	if throttled {
		return
	}

	if rn.opts.OnUpdate != nil {
		rn.opts.Post(func() { rn.opts.OnUpdate(r) })
	}

	if w := r.shareWatcher(); w != nil {
		w.post(func() {
			if r.shareWatcher() == w { // not released since
				w.fn(r)
			}
		})
	}
}

// Start runs a query asynchronously.
func (rn *Runner) Start(req bq.QueryRequest) *Run {
	r, ctx := rn.newRun(RunKindQuery, firstLine(req.SQL))
	r.snap.SQL, r.snap.CreatedSession = req.SQL, req.CreateSession

	go func() {
		defer close(r.done)

		r.finish(ctx, rn.execute(ctx, r, req))
	}()

	rn.notify(r)

	return r
}

// Preview reads the first rows of a table through the Storage Read API
// (free of query cost), or runs a LIMIT query when storage is unavailable.
func (rn *Runner) Preview(ref bq.TableRef) *Run { return rn.PreviewTable(ref, nil) }

// PreviewTable previews a table whose metadata the caller already has
// (nil: looked up), saving that round trip.
func (rn *Runner) PreviewTable(ref bq.TableRef, t *bigquery.Table) *Run {
	r, ctx := rn.newRun(RunKindPreview, "Preview of "+ref.String())

	go func() {
		defer close(r.done)

		r.finish(ctx, rn.preview(ctx, r, ref, t))
	}()

	rn.notify(r)

	return r
}

func (r *Run) finish(ctx context.Context, err error) {
	defer r.runner.opts.Stops.retire(r)

	r.update(func(s *RunSnapshot) {
		s.Elapsed = time.Since(s.Started)

		switch {
		case errors.Is(context.Cause(ctx), ErrQuitting):
			s.State, s.Err = RunFailed, ErrQuitting
		case err == nil:
			s.State = RunDone
		case ctx.Err() != nil:
			s.State = RunCancelled
		default:
			s.State, s.Err = RunFailed, err
		}

		if s.Grid != nil {
			if s.State == RunFailed {
				s.Grid.Finish(err)
			} else {
				s.Grid.Finish(nil)
			}
		}
	})
}

func (rn *Runner) execute(ctx context.Context, r *Run, req bq.QueryRequest) error {
	r.mu.Lock()
	r.ownsJob = true
	r.mu.Unlock()

	req.OnJob = r.noteJob
	req.OnDetached = func(done <-chan struct{}) { rn.opts.Stops.holdUntil(r, done) }
	req.OnProgress = func(j *bigquery.Job) {
		r.update(func(s *RunSnapshot) { s.progress(j) })
	}
	useStorage := rn.opts.Storage != nil && !r.restRows && !rn.storageCoolingDown()
	// A job's rows are read from its destination table: inline rows only
	// stay when they are the whole result and arrive quickly.
	req.SkipJobRows = useStorage

	res, err := rn.opts.Backend.Query(ctx, req)
	if err != nil {
		return err
	}

	if r.queried != nil {
		r.queried()
	}

	// Publish the result without its first page: the rows are decoded
	// below and kept by the grid, so the raw JSON would only stay alive
	// as long as the run.
	pub := *res
	pub.RawRows = nil

	// A statement without rows has no result table: a CTAS's schema and
	// destination describe the table it created, not a result set (its
	// rows are read only on demand: LoadCreatedRows).
	sum := statementSummary(res, res.JobDetails)
	warnings := bq.WarningMessages(res.Warnings)

	if len(warnings) > 0 {
		rn.log.Warn("bigquery query returned warnings",
			slog.Int("count", len(res.Warnings)),
			slog.String("first", warnings[0]))
	}

	r.update(func(s *RunSnapshot) {
		s.Result = &pub
		s.Summary = sum
		s.Warnings = warnings

		if sum == nil {
			s.ResultTable = res.Destination
		}

		if res.Job != nil {
			s.Job = res.Job
		}

		if res.JobDetails != nil {
			s.progress(res.JobDetails)
		}
	})

	if sum != nil {
		return nil
	}

	if res.Schema == nil || len(res.Schema.Fields) == 0 {
		return nil // DDL/DML/script without a final result set
	}

	fields := results.FieldsFromREST(res.Schema.Fields)

	// Count the first page without decoding it: only an inline result
	// shows these rows. Storage results read the destination table, and
	// the REST sink checks the page as it counts its lines.
	inline, err := bq.CountRows(res.RawRows)
	if err != nil {
		return err
	}

	r.update(func(s *RunSnapshot) { s.TotalRows = int64(res.TotalRows) }) //nolint:gosec // row counts fit int64

	switch {
	case !res.RowsSkipped && wholeInline(res, inline):
		return rn.inlineResult(r, fields, res)
	case useStorage && res.Destination != nil:
		err := rn.storageResult(ctx, r, fields, *res.Destination, 0)
		if err != nil && r.Snapshot().Grid == nil && ctx.Err() == nil && res.Job != nil && rn.noteStorageFailure(err, *res.Destination) {
			return rn.jobRestResult(ctx, r, fields, res)
		}

		return err
	case res.Job != nil:
		return rn.jobRestResult(ctx, r, fields, res)
	default:
		return rn.inlineResult(r, fields, res)
	}
}

// jobRestResult pages a finished query job's rows over REST (getQueryResults).
func (rn *Runner) jobRestResult(ctx context.Context, r *Run, fields []results.Field, res *bq.QueryResult) error {
	if res.RowsSkipped {
		page, err := rn.resultPage(ctx, *res.Job, "", restPageRows)
		if err != nil {
			return err
		}

		if page.TotalRows > 0 {
			r.update(func(s *RunSnapshot) {
				if s.TotalRows == 0 {
					s.TotalRows = int64(min(page.TotalRows, math.MaxInt64))
				}
			})
		}

		return rn.restResult(ctx, r, fields, res.Schema.Fields, rn.jobPages(*res.Job), page.Rows, page.PageToken)
	}

	return rn.restResult(ctx, r, fields, res.Schema.Fields, rn.jobPages(*res.Job), res.RawRows, res.PageToken)
}

// wholeInline reports whether the first page's inline rows are the
// whole result. An answer that leaves totalRows out but names a next
// page is not.
func wholeInline(res *bq.QueryResult, inline int) bool {
	return uint64(inline) >= res.TotalRows && (res.TotalRows > 0 || res.PageToken == "") //nolint:gosec // a count is never negative
}

// inlineSpillBytes is the largest raw JSON payload an inline result keeps in
// an unbudgeted MemoryStore. Larger inline answers (such as LIMIT 5000 on wide
// or nested tables, or jobless responses up to bq.MaxResponseBytes) spill to
// disk so parked runs share the process chunkBudget instead of retaining
// decoded rows outside any byte bound.
const inlineSpillBytes = 64 << 10

// inlineResult shows the first page as the whole result.
func (rn *Runner) inlineResult(r *Run, fields []results.Field, res *bq.QueryResult) error {
	if len(res.RawRows) > inlineSpillBytes {
		return rn.spilledInlineResult(r, fields, res)
	}

	rows, err := bq.NewRowDecoder(res.Schema.Fields).Decode(res.RawRows)
	if err != nil {
		return err
	}

	return rn.memoryResult(r, fields, rows, "inline")
}

func (rn *Runner) spilledInlineResult(r *Run, fields []results.Field, res *bq.QueryResult) error {
	sink := rn.restSink(fields, res.Schema.Fields)
	sink.g.SetMaxRows(r.maxRows)

	_, err := sink.appendPage(res.RawRows)
	truncated := errors.Is(err, results.ErrSpillLimit)
	if err != nil && !truncated {
		if sink.spill != nil {
			_ = sink.spill.Close()
		}

		return err
	}

	if sink.spill != nil {
		r.mu.Lock()
		r.spill = sink.spill
		r.mu.Unlock()
	}

	r.update(func(s *RunSnapshot) {
		s.Grid, s.Source = sink.g, "inline"
		if truncated {
			s.spillStopped()
		}
	})

	return nil
}

func (rn *Runner) memoryResult(r *Run, fields []results.Field, rows [][]any, source string) error {
	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)
	g.SetMaxRows(r.maxRows)
	results.AppendRows(g, m, rows)

	r.update(func(s *RunSnapshot) {
		s.Grid, s.Source = g, source
	})

	return nil
}

// restChunkRows and restChunkBytes bound one spilled REST chunk (rows,
// and raw JSON bytes, 1 KiB per row, so wide rows make shorter chunks).
// The chunk cache is bounded by bytes, so small chunks cache as many rows
// as large ones and a cache miss decodes a tenth of a 10k-row page.
const (
	restChunkRows  = results.ChunkRows
	restChunkBytes = restChunkRows << 10
)

// restSink stores REST pages in a grid: as raw JSON chunks in a spill
// file, decoded on demand, or decoded into memory when no spill file
// could be created.
type restSink struct {
	g     *results.Grid
	spill *results.SpillStore // nil: mem
	mem   *results.MemoryStore
	dec   *bq.RowDecoder

	chunkRows, chunkBytes int
}

func (rn *Runner) restSink(fields []results.Field, schema []*bigquery.TableFieldSchema) restSink {
	sink := newRESTSink(rn.opts.SpillDir, fields, schema, rn.log)
	if sink.spill != nil {
		sink.spill.SetByteLimit(rn.maxSpill.Load)
	}
	return sink
}

func newRESTSink(dir string, fields []results.Field, schema []*bigquery.TableFieldSchema, log *slog.Logger) restSink {
	dec := bq.NewRowDecoder(schema)

	// Ingest counts lines from the JSON without decoding rows; a chunk is
	// decoded only on a cache miss.
	spill, err := results.NewSpillStore(dir, dec.Decode, results.WithLineCounter(func(raw []byte) ([]int, error) {
		return dec.LineCounts(raw, results.MaxLinesPerRow)
	}))
	if err != nil {
		log.Warn("REST results stay in memory", slog.Any("error", err))

		m := &results.MemoryStore{}

		return restSink{g: results.NewGrid(fields, m), mem: m, dec: dec}
	}

	return restSink{g: results.NewGrid(fields, spill), spill: spill, dec: dec, chunkRows: restChunkRows, chunkBytes: restChunkBytes}
}

// appendPage stores a page's "rows" array and returns its row count.
func (k restSink) appendPage(raw []byte) (int64, error) {
	if k.spill == nil {
		rows, err := k.dec.Decode(raw)
		if err != nil {
			return 0, err
		}

		results.AppendRows(k.g, k.mem, rows)

		return int64(len(rows)), nil
	}

	chunks, n, err := bq.SplitRows(raw, k.chunkRows, k.chunkBytes)
	if err != nil {
		return 0, err
	}

	for _, c := range chunks {
		if err := results.AppendSpilled(k.g, k.spill, c); err != nil {
			if errors.Is(err, results.ErrSpillLimit) {
				return 0, k.appendPrefix(c)
			}
			return 0, err
		}
	}

	return int64(n), nil
}

// appendPrefix fills the remaining space with as many whole rows of the
// rejected chunk as fit. A single oversized row cannot be split.
func (k restSink) appendPrefix(chunk []byte) error {
	left := k.spill.Remaining()
	if left > 0 && left < int64(len(chunk)) {
		parts, _, err := bq.SplitRows(chunk, k.chunkRows, int(left))
		if err != nil {
			return err
		}
		if len(parts) > 0 && int64(len(parts[0])) <= left {
			if err := results.AppendSpilled(k.g, k.spill, parts[0]); err != nil {
				return err
			}
		}
	}
	return results.ErrSpillLimit
}

// full reports whether the spill file reached max bytes.
func (k restSink) full(maxBytes int64) bool {
	return k.spill != nil && k.spill.Bytes() >= maxBytes
}

// restResult pages getQueryResults (used when storage is unavailable, e.g.
// script results without a destination table). first is the first page's
// "rows" array.
func (rn *Runner) restResult(ctx context.Context, r *Run, fields []results.Field, schema []*bigquery.TableFieldSchema,
	next pageFunc, first []byte, token string,
) error {
	sink := rn.restSink(fields, schema)
	sink.g.SetMaxRows(r.maxRows)

	if sink.spill != nil {
		r.mu.Lock()
		r.spill = sink.spill
		r.mu.Unlock()
	}

	loaded, err := sink.appendPage(first)
	truncated := errors.Is(err, results.ErrSpillLimit)
	if err != nil && !truncated {
		return err
	}

	r.update(func(s *RunSnapshot) {
		s.Grid, s.Source, s.State = sink.g, "rest", RunFetching
		if truncated {
			s.spillStopped()
		}
	})
	if truncated {
		return nil
	}

	return r.fetchInBackground(func(ready func()) error {
		return rn.pageREST(ctx, r, sink, next, token, loaded, ready)
	})
}

// spillStopped marks even a partially loaded first window as a sample.
// When no row fits, explain the empty grid rather than implying no matches.
func (s *RunSnapshot) spillStopped() {
	s.Truncated = true
	if rows, _, _ := s.Grid.Size(); rows == 0 {
		s.FetchErr = results.ErrSpillLimit
	}
}

// pageFunc reads the REST page at token, of at most maxRows rows.
type pageFunc func(ctx context.Context, token string, maxRows int64) (*bq.RawPage, error)

// jobPages pages a job's results (getQueryResults).
func (rn *Runner) jobPages(job bq.JobRef) pageFunc {
	return func(ctx context.Context, token string, maxRows int64) (*bq.RawPage, error) {
		return rn.resultPage(ctx, job, token, maxRows)
	}
}

// pageREST appends the pages after token, pausing after each window
// until more rows are wanted. A page asks for the rest of the window, at
// most restPageRows rows.
func (rn *Runner) pageREST(ctx context.Context, r *Run, sink restSink, next pageFunc, token string, loaded int64, ready func()) error {
	var fetched int64 // raw JSON bytes of the pages after the first

	for token != "" && !sink.g.Full() { // a full preview ends complete
		if loaded >= rn.opts.MaxRESTRows || sink.full(rn.maxSpill.Load()) {
			r.update(func(s *RunSnapshot) { s.Truncated = true })

			return nil
		}

		if !r.waitDemand(ctx, loaded, fetched, ready) {
			return nil
		}

		page, err := next(ctx, token, min(restPageRows, max(1, r.pager.want.Load()-loaded)))
		if err != nil {
			return err
		}

		n, err := sink.appendPage(page.Rows)
		if errors.Is(err, results.ErrSpillLimit) {
			r.update((*RunSnapshot).spillStopped)
			return nil
		}
		if err != nil {
			return err
		}

		loaded += n
		fetched += int64(len(page.Rows))
		token = page.PageToken

		r.update(func(*RunSnapshot) {})
	}

	return nil
}

// storageResult streams a table into a spill-backed grid, a window at a
// time. window > 0 overrides the first window (previews and Load Rows).
func (rn *Runner) storageResult(ctx context.Context, r *Run, fields []results.Field, ref bq.TableRef, window int64) error {
	return rn.storageResultWith(ctx, r, fields, rn.opts.Storage, ref, window)
}

func (rn *Runner) storageResultWith(ctx context.Context, r *Run, fields []results.Field, opener StorageOpener,
	ref bq.TableRef, window int64,
) error {
	sess, err := rn.openStorage(ctx, opener, ref)
	if err != nil {
		return err
	}

	return rn.sessionResult(ctx, r, fields, sess, window)
}

// sessionResult streams an open read session like storageResult. The grid is
// published only once the first batch arrives (or the empty stream ends), so a
// stalled or failing session leaves Grid nil for a clean REST fallback.
func (rn *Runner) sessionResult(ctx context.Context, r *Run, fields []results.Field, sess StorageSession, window int64) error {
	if sc := sess.Schema(); sc != nil {
		if err := results.CheckArrowSchema(fields, sc); err != nil {
			return err
		}
	}

	if window > 0 {
		r.pager.want.Store(window)
	}

	spill, err := newStorageSpill(rn.opts.SpillDir, sess, fields)
	if err != nil {
		return err
	}

	spill.SetByteLimit(rn.maxSpill.Load)
	g := results.NewGrid(fields, spill)
	g.SetMaxRows(r.maxRows)

	fromEst := false
	publish := func() {
		r.mu.Lock()
		r.spill = spill
		r.mu.Unlock()

		est := sess.EstimatedRows()
		r.update(func(s *RunSnapshot) {
			if est > 0 && s.TotalRows == 0 {
				s.TotalRows = est
				fromEst = true
			}

			s.Grid, s.Source, s.State = g, "storage", RunFetching
		})
	}

	return r.fetchInBackground(func(ready func()) error {
		err := rn.streamBatches(ctx, r, sess, g, spill, publish, ready)
		if err == nil && ctx.Err() == nil && fromEst && !g.Full() {
			r.update(func(s *RunSnapshot) {
				if !s.Truncated && s.FetchErr == nil {
					s.TotalRows, _, _ = g.Size()
				}
			})
		}

		return err
	})
}

// firstBatchGuard bounds waiting for the first Storage Read batch (or EOF on
// an empty table) and ensures the timeout timer never cancels a stream after
// the first batch has arrived.
type firstBatchGuard struct {
	published bool
	done      atomic.Bool
	timedOut  atomic.Bool
	timer     *time.Timer
}

func newFirstBatchGuard(timeout time.Duration, stop context.CancelFunc) *firstBatchGuard {
	g := &firstBatchGuard{}
	g.timer = time.AfterFunc(timeout, func() {
		if g.done.CompareAndSwap(false, true) {
			g.timedOut.Store(true)
			stop()
		}
	})

	return g
}

func (g *firstBatchGuard) stop() { g.timer.Stop() }

// claim settles the first-batch race; it returns ErrStorageTimeout if the
// startup timer won before ctx was cancelled.
func (g *firstBatchGuard) claim(ctx context.Context) error {
	if g.published {
		return nil
	}

	if !g.done.CompareAndSwap(false, true) {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		return ErrStorageTimeout
	}

	g.timer.Stop()

	return nil
}

// fail translates a stream error before publication, closing the empty spill.
func (g *firstBatchGuard) fail(ctx context.Context, spill *results.SpillStore, err error) error {
	if g.published {
		return err
	}

	_ = spill.Close()

	if g.timedOut.Load() && ctx.Err() == nil {
		return ErrStorageTimeout
	}

	return err
}

// streamBatches appends Storage Read batches to the grid, pausing after
// each window until more rows are wanted. Waiting for the first batch is
// bounded by StorageStartTimeout so a stalled ReadRows stream falls back.
func (rn *Runner) streamBatches(ctx context.Context, r *Run, sess StorageSession, g *results.Grid,
	spill *results.SpillStore, publish, ready func(),
) error {
	sctx, stop := context.WithCancel(ctx)
	defer stop()

	guard := newFirstBatchGuard(rn.storageStartTimeout(), stop)
	defer guard.stop()

	for b, err := range sess.RawBatches(sctx) {
		if err != nil {
			return guard.fail(ctx, spill, err)
		}

		if err := guard.claim(ctx); err != nil {
			_ = spill.Close()

			return err
		}

		appendErr := results.AppendSpilled(g, spill, b.Data)
		limited := errors.Is(appendErr, results.ErrSpillLimit)
		if appendErr != nil && !limited {
			return guard.fail(ctx, spill, appendErr)
		}

		if !guard.published {
			guard.published = true
			publish()
		} else {
			r.update(func(*RunSnapshot) {})
		}

		if g.Full() {
			return nil // a preview's rows: the run ends complete
		}

		// A final batch can fit exactly. Only a rejected batch proves truncation.
		if limited {
			r.update((*RunSnapshot).spillStopped)

			return nil
		}

		if rows, _, _ := g.Size(); !r.waitDemand(ctx, rows, spill.Bytes(), ready) {
			return nil
		}
	}

	if !guard.published {
		if err := guard.claim(ctx); err != nil {
			_ = spill.Close()

			return err
		}

		publish()
	}

	return nil
}

// OpenJob shows a finished job's results: its destination table through the
// Storage Read API, or getQueryResults pages when storage is unavailable.
func (rn *Runner) OpenJob(ref bq.JobRef) *Run {
	r, ctx := rn.newRun(RunKindJob, "Results of "+ref.JobID)

	go func() {
		defer close(r.done)

		r.finish(ctx, rn.openJob(ctx, r, ref))
	}()

	rn.notify(r)

	return r
}

func (rn *Runner) openJob(ctx context.Context, r *Run, ref bq.JobRef) error {
	if rn.opts.Jobs == nil {
		return errors.New("app: job history is unavailable")
	}

	job, cached := rn.opts.JobCache.Get(ref)
	if !cached {
		var err error
		if job, err = rn.opts.Jobs.GetJob(ctx, ref); err != nil {
			return err
		}

		rn.opts.JobCache.Put(ref, job)
	}

	res := jobResult(job)

	r.update(func(s *RunSnapshot) {
		s.Job = &ref
		s.progress(job)
		s.Result = res
		s.Warnings = bq.WarningMessages(res.Warnings)
	})

	if job.Status != nil && job.Status.ErrorResult != nil {
		return bq.JobError(job.Status.ErrorResult)
	}

	if sum := statementSummary(res, job); sum != nil {
		r.update(func(s *RunSnapshot) { s.Summary = sum })

		// Never read a DDL job's destination as its results. A CTAS
		// shows the rows of the table it created only once they were
		// asked for (LoadCreatedRows remembers the job).
		if t := sum.Rows; t != nil && rn.rowsLoaded(ref) {
			return rn.createdRows(ctx, r, *t)
		}

		return nil
	}

	dest := Destination(job)
	if dest == nil {
		return nil // no result set (DDL, DML, scripts)
	}

	r.update(func(s *RunSnapshot) { s.ResultTable = dest })

	if handled, err := rn.openJobStorage(ctx, r, ref, *dest); handled {
		return err
	}

	page, err := rn.resultPage(ctx, ref, "", restPageRows)
	if err != nil {
		return err
	}

	if page.Schema == nil {
		return nil
	}

	r.update(func(s *RunSnapshot) { s.TotalRows = int64(min(page.TotalRows, math.MaxInt64)) })
	return rn.restResult(ctx, r, results.FieldsFromREST(page.Schema.Fields), page.Schema.Fields, rn.jobPages(ref), page.Rows, page.PageToken)
}

// openJobStorage tries to read a reopened job's destination table over the
// Storage Read API; handled is false when Storage is unavailable or falls
// back to getQueryResults.
func (rn *Runner) openJobStorage(ctx context.Context, r *Run, ref bq.JobRef, dest bq.TableRef) (bool, error) {
	if rn.opts.Storage == nil || rn.opts.Metadata == nil || rn.storageCoolingDown() {
		return false, nil
	}

	t, err := rn.opts.Metadata.GetTable(ctx, dest)
	if err != nil {
		return true, fmt.Errorf("results of %s are no longer available (temporary tables expire after about 24 hours): %w", ref.JobID, err)
	}

	if t.Schema == nil {
		return false, nil
	}

	if t.NumRows > 0 {
		r.update(func(s *RunSnapshot) { s.TotalRows = int64(min(t.NumRows, math.MaxInt64)) })
	}

	err = rn.storageResult(ctx, r, results.FieldsFromREST(t.Schema.Fields), dest, 0)
	if err != nil && r.Snapshot().Grid == nil && ctx.Err() == nil && rn.noteStorageFailure(err, dest) {
		r.update(func(s *RunSnapshot) { s.TotalRows = 0 })

		return false, nil
	}

	return true, err
}

// jobResult summarizes a finished job for the status line.
func jobResult(j *bigquery.Job) *bq.QueryResult {
	res := &bq.QueryResult{}

	if j.Status != nil && j.Status.ErrorResult == nil {
		res.Warnings = j.Status.Errors
	}

	if st := j.Statistics; st != nil {
		res.SlotMs = st.TotalSlotMs

		if q := st.Query; q != nil {
			res.Statement, res.BytesProc, res.BytesBilled = q.StatementType, q.TotalBytesProcessed, q.TotalBytesBilled
			res.CacheHit, res.DMLAffected = q.CacheHit, q.NumDmlAffectedRows
		}
	}

	return res
}

// tableLister reads a table's rows over REST (tabledata.list).
type tableLister interface {
	ListRowsRaw(ctx context.Context, ref bq.TableRef, pageToken string, maxRows int64) (*bq.RawPage, error)
}

// opened is a read session being opened ahead of the table lookup.
type opened struct {
	sess StorageSession
	err  error
}

func (rn *Runner) preview(ctx context.Context, r *Run, ref bq.TableRef, t *bigquery.Table) error {
	if rn.opts.Storage == nil {
		return rn.previewQuery(ctx, r, ref, t)
	}

	if rn.opts.Metadata == nil {
		return errors.New("app: preview needs table metadata")
	}

	// Unknown metadata: open the read session while the table is looked
	// up (each takes ~0.3-0.6 s); it is cancelled if the rows come over REST.
	var early chan opened

	if t == nil {
		if !rn.storageCoolingDown() {
			earlyCtx, cancelEarly := context.WithCancel(ctx)
			defer cancelEarly()

			early = make(chan opened, 1)

			go func() {
				sess, err := rn.openStorage(earlyCtx, rn.opts.PreviewStorage, ref)
				early <- opened{sess, err}
			}()
		}

		var err error
		if t, err = rn.opts.Metadata.GetTable(ctx, ref); err != nil {
			return err
		}
	}

	if t.Type == "VIEW" || t.Type == "MATERIALIZED_VIEW" {
		return fmt.Errorf("preview is not available for %s; run a query instead", lowerType(t.Type))
	}

	// An early session opened for a table without columns is dropped, as
	// it is for views and REST previews.
	if !hasColumns(t) {
		return noColumns(r, t)
	}

	r.update(func(s *RunSnapshot) { s.ResultTable = &ref })

	fields := results.FieldsFromREST(t.Schema.Fields)

	lister, canList := rn.opts.Metadata.(tableLister)
	if canList && (previewOverREST(t) || rn.storageCoolingDown()) {
		return rn.tableDataResult(ctx, r, fields, t.Schema.Fields, lister, ref)
	}

	var o opened
	if early != nil {
		o = <-early
	} else {
		o.sess, o.err = rn.openStorage(ctx, rn.opts.PreviewStorage, ref)
	}

	if o.err == nil {
		o.err = rn.sessionResult(ctx, r, fields, o.sess, min(PreviewWindow, r.maxRows))
	}

	// Fall back to tabledata.list when Storage Read requires a partition
	// filter or cannot start (timeout, unavailable proxy/gRPC).
	if o.err != nil && r.Snapshot().Grid == nil && ctx.Err() == nil && canList && rn.noteStorageFailure(o.err, ref) {
		return rn.tableDataResult(ctx, r, fields, t.Schema.Fields, lister, ref)
	}

	return o.err
}

// previewQuery previews without Storage (fake backend) through a LIMIT
// query, unless the table has no columns to select. The query starts
// from SetPreviewBase's request and carries bqui's preview labels.
func (rn *Runner) previewQuery(ctx context.Context, r *Run, ref bq.TableRef, t *bigquery.Table) error {
	if t == nil && rn.opts.Metadata != nil {
		if got, err := rn.opts.Metadata.GetTable(ctx, ref); err == nil {
			t = got
		}
	}

	if t != nil && !hasColumns(t) {
		return noColumns(r, t)
	}

	var req bq.QueryRequest

	if f := rn.previewBase.Load(); f != nil && *f != nil {
		var err error
		if req, err = (*f)(ref); err != nil {
			return err
		}
	}

	req.SQL, req.MaxInlineRows, req.Labels = previewSQL(ref, r.maxRows), r.maxRows, PreviewLabels(req.Labels, ref)

	return rn.execute(ctx, r, req)
}

// Notes a preview of a table without columns shows instead of rows.
const (
	NoteEmptyNoSchema = "This table is empty and has no schema."
	NoteNoSchema      = "This table has no schema, so there are no columns to preview."
)

// ErrNoColumns means a table has no schema or no fields, so there is
// nothing to read from it.
var ErrNoColumns = errors.New("table has no columns")

// hasColumns reports whether a table's schema has at least one field.
func hasColumns(t *bigquery.Table) bool { return t.Schema != nil && len(t.Schema.Fields) > 0 }

// noColumns ends a preview of a table without columns with a neutral note:
// the run is done, with no rows and no result table.
func noColumns(r *Run, t *bigquery.Table) error {
	note := NoteNoSchema
	if t.NumRows == 0 {
		note = NoteEmptyNoSchema
	}

	r.update(func(s *RunSnapshot) { s.Note = note })

	return nil
}

// Table previews of small rows read tabledata.list: live, a first page of
// 50-100 rows took 0.4-0.7 s and 1000 rows of 128 B 0.66 s, where a Storage
// session and its first batch took 1.1-1.3 s. Wider rows go to Storage:
// tabledata.list sent 50 rows of 8.9 KB in 1.2 s and 1000 in 10.7 s.
const (
	previewRESTRowBytes = 1 << 10 // average stored row size (numBytes / numRows)
	previewFirstPage    = 100     // rows of the first page: the first screen
)

// previewOverREST reports whether a table's rows are small enough to
// preview over REST. Tables BigQuery reports no rows for (streaming
// buffers, external data) use Storage.
func previewOverREST(t *bigquery.Table) bool {
	return t.Type == "TABLE" && t.NumRows > 0 && uint64(max(0, t.NumBytes))/t.NumRows <= previewRESTRowBytes
}

// tableDataResult previews a table over tabledata.list: a short first page,
// then the rest of the window.
func (rn *Runner) tableDataResult(ctx context.Context, r *Run, fields []results.Field, schema []*bigquery.TableFieldSchema,
	lister tableLister, ref bq.TableRef,
) error {
	r.pager.want.Store(min(PreviewWindow, r.maxRows))

	page, err := lister.ListRowsRaw(ctx, ref, "", min(previewFirstPage, r.maxRows))
	if err != nil {
		return err
	}

	r.update(func(s *RunSnapshot) { s.TotalRows = int64(min(page.TotalRows, math.MaxInt64)) })

	next := func(ctx context.Context, token string, maxRows int64) (*bq.RawPage, error) {
		return lister.ListRowsRaw(ctx, ref, token, maxRows)
	}

	return rn.restResult(ctx, r, fields, schema, next, page.Rows, page.PageToken)
}

func (s *RunSnapshot) progress(j *bigquery.Job) {
	if j == nil || j.Statistics == nil {
		return
	}

	s.JobDetails = j

	s.SlotMs = j.Statistics.TotalSlotMs

	if q := j.Statistics.Query; q != nil {
		s.Stages, s.StagesDone = len(q.QueryPlan), 0

		for _, st := range q.QueryPlan {
			if st.Status == "COMPLETE" {
				s.StagesDone++
			}
		}
	}
}

func firstLine(sql string) string {
	for i, c := range sql {
		if c == '\n' {
			return sql[:i]
		}
	}

	return sql
}

func lowerType(t string) string {
	b := []byte(t)
	for i, c := range b {
		switch {
		case c == '_':
			b[i] = ' '
		case c >= 'A' && c <= 'Z':
			b[i] = c + 'a' - 'A'
		}
	}

	return string(b)
}

// PreviewQueryTimeout bounds a view preview's query (its rows are
// bounded by [ui.preview] rows, as every preview's).
const PreviewQueryTimeout = 10 * time.Second

// previewSQL is the query a preview of rows rows runs: a view's, its dry
// run's (the same SQL), and a table's without the Storage Read API.
func previewSQL(ref bq.TableRef, rows int64) string {
	//nolint:unqueryvet // previews show every column, like the console
	return fmt.Sprintf("SELECT * FROM %s LIMIT %d", ref.SQL(), rows)
}

// EstimatePreview returns the plan of the preview of view ref sent as
// base (its billing project, location, byte limit and labels): the bytes
// it would scan and the partition filters it adds (cached or new; see
// PreviewEstimates). progress (nil: none) hears FindingPartitionText,
// from the calling goroutine, when it searches for a partition.
func (rn *Runner) EstimatePreview(ctx context.Context, ref bq.TableRef, base bq.QueryRequest,
	progress func(string),
) (PreviewPlan, error) {
	return rn.estimates.Estimate(ctx, ref, base, rn.previewRows.Load(), progress)
}

// PrefetchView starts loading view ref's metadata in the catalog, which
// finds its partition column in the background (once per view), so a
// later preview searches less. It returns at once: the catalog's disk
// cache is read on another goroutine.
func (rn *Runner) PrefetchView(ref bq.TableRef) {
	if rn.opts.Partitions != nil {
		go rn.opts.Partitions.Prefetch(ref)
	}
}

// ViewLayout returns view ref with the partitioning and clustering the
// catalog found for it, waiting up to PartitionSearchTimeout (or until
// ctx ends). It reports false without a catalog, an answer or a layout
// for t's columns. It blocks: call it off the main thread.
func (rn *Runner) ViewLayout(ctx context.Context, ref bq.TableRef, t *bigquery.Table) (ViewTable, bool) {
	if rn.opts.Partitions == nil {
		return ViewTable{}, false
	}

	meta, ok := rn.opts.Partitions.ViewLayout(ctx, ref)
	if !ok {
		return ViewTable{}, false
	}

	return MergeViewLayout(t, meta)
}

// ErrPreviewTimeout means a view preview query did not finish in time; its
// job was cancelled.
var ErrPreviewTimeout = errors.New("app: preview query did not finish in time")

// PreviewQuery previews a view (or any table) with a LIMIT query sent as
// req (its billing project, location, byte limit and labels; the SQL,
// first page and bqui's preview labels are set here). It keeps the
// partition filters of a fresh plan (EstimatePreview); without one, when
// BigQuery answers that a table the view reads requires a partition
// filter, it plans them (dropping any stale plan) and runs again. The
// timeout bounds each preview query alone, never the planning (bounded by
// PreviewEstimateTimeout): if a query takes longer, its job is cancelled
// and the run fails with ErrPreviewTimeout.
func (rn *Runner) PreviewQuery(ref bq.TableRef, req bq.QueryRequest, timeout time.Duration) *Run {
	r, ctx := rn.newRun(RunKindPreview, "Preview of "+ref.String())

	go func() {
		defer close(r.done)

		req.MaxInlineRows, req.Labels = r.maxRows, PreviewLabels(req.Labels, ref)
		base := req

		plan, _ := rn.estimates.cached(estimateKey{req.Project, ref.String()})
		err := rn.previewOnce(ctx, r, ref, req, plan.Filters, timeout)

		if _, _, ok := requiredPartitionFilter(err); ok && ctx.Err() == nil {
			rn.estimates.forget(estimateKey{req.Project, ref.String()})

			searching := func(text string) {
				r.update(func(s *RunSnapshot) { s.Title = "Preview of " + ref.String() + ": " + text })
			}

			if plan, err = rn.estimates.Estimate(ctx, ref, base, r.maxRows, searching); err == nil {
				err = rn.previewOnce(ctx, r, ref, req, plan.Filters, timeout)
			}
		}

		if errors.Is(err, ErrPreviewTimeout) {
			r.finish(context.Background(), err)

			return
		}

		r.finish(ctx, err)
	}()

	rn.notify(r)

	return r
}

// previewOnce runs the preview query of ref with filters, cancelled
// (ErrPreviewTimeout) if it takes longer than timeout.
func (rn *Runner) previewOnce(ctx context.Context, r *Run, ref bq.TableRef, req bq.QueryRequest,
	filters []PartitionFilter, timeout time.Duration,
) error {
	if len(filters) > 0 {
		r.update(func(s *RunSnapshot) { s.Title = PreviewFilteredTitle(ref, filters) })
	}

	req.SQL = previewFilteredSQL(ref, r.maxRows, filters)

	return rn.queryWithin(ctx, r, req, timeout, ErrPreviewTimeout, false)
}

// queryWithin runs req as r's query, cancelling its job (and failing with
// timedOutErr) if it has not returned after timeout. Its rows then load
// like any run's, unless withRows: then the timeout also bounds the wait
// for the first rows.
func (rn *Runner) queryWithin(ctx context.Context, r *Run, req bq.QueryRequest, timeout time.Duration,
	timedOutErr error, withRows bool,
) error {
	var timedOut atomic.Bool

	timer := time.AfterFunc(timeout, func() {
		timedOut.Store(true)
		r.Cancel() // stops local work and cancels the BigQuery job
	})

	// The timeout bounds the query; its rows then load like any
	// preview's (a slow window used to cancel rows already shown).
	if !withRows {
		r.queried = func() { timer.Stop() }
	}

	err := rn.execute(ctx, r, req)

	timer.Stop()

	if timedOut.Load() {
		return fmt.Errorf("%w (%s)", timedOutErr, timeout)
	}

	return err
}
