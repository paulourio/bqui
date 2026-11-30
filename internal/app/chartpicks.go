package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

const (
	// maxPendingChartPicks bounds the chart picks jobs queued or in
	// flight; past it a save fails with ErrChartPicksBacklog and other
	// jobs are dropped with a warning.
	maxPendingChartPicks = 16
	// chartPicksTouchEvery is how often a query's last-used time is
	// written at most.
	chartPicksTouchEvery = time.Hour
	// chartPicksCleanTimeout bounds the launch cleanup (library scan and
	// deletes).
	chartPicksCleanTimeout = 30 * time.Second
)

// ErrChartPicksBacklog is returned when picks are not kept because
// earlier chart picks writes are still pending.
var ErrChartPicksBacklog = fmt.Errorf("app: chart picks not kept: %d writes pending", maxPendingChartPicks)

type chartPicksOp int

const (
	picksSave chartPicksOp = iota
	picksForget
	picksTouch
	picksCopy
	picksClean
	picksReset
)

func (o chartPicksOp) String() string {
	return [...]string{"save", "forget", "touch", "copy", "clean", "reset"}[o]
}

// chartPicksJob is one queued chart picks write.
type chartPicksJob struct {
	op       chartPicksOp
	fileID   string // save, forget, touch
	data     []byte // save
	from, to string // copy: query file paths
	lib      *store.Library
	at       time.Time
}

// ChartPicks keeps chart picks in the store off the caller's goroutine:
// one queue for the whole app, at most maxPendingChartPicks jobs, a drain
// goroutine only while jobs are queued, jobs applied in order. A nil
// *ChartPicks (no database) does nothing and loads nothing.
type ChartPicks struct {
	db      *store.DB
	library string // "": nothing is saved
	log     *slog.Logger
	// apply runs one job; tests replace it to hold the writer.
	apply func(chartPicksJob) error

	mu      sync.Mutex
	queue   []chartPicksJob
	current *chartPicksJob // the job being applied, nil when none
	pending int            // queued or being applied
	done    chan struct{}  // closed when the running drain exits; nil when idle
}

// NewChartPicks returns the writer for library's picks (library is
// Library.Name; "" saves nothing), or nil without a database.
func NewChartPicks(db *store.DB, library string, log *slog.Logger) *ChartPicks {
	if db == nil {
		return nil
	}

	if log == nil {
		log = slog.Default()
	}

	c := &ChartPicks{db: db, library: library, log: log}
	c.apply = c.run

	return c
}

// Load returns fileID's picks: a queued save of fileID if any (reads
// see writes), else the store's record, even one marked gone (the file
// is open, so it is present; the next Touch clears the mark). It reads
// the database: call it off the main thread.
func (c *ChartPicks) Load(ctx context.Context, fileID string) (data []byte, ok bool, err error) {
	return c.load(ctx, fileID, false)
}

// load is Load; withoutGone also hides a record marked gone.
func (c *ChartPicks) load(ctx context.Context, fileID string, withoutGone bool) ([]byte, bool, error) {
	if c == nil || fileID == "" {
		return nil, false, nil
	}

	if d, found, queued := c.queued(fileID); queued {
		return d, found, nil
	}

	p, ok, err := c.db.LoadChartPicks(ctx, fileID)
	if err != nil || !ok || withoutGone && !p.GoneSince.IsZero() {
		return nil, false, err
	}

	return p.Data, true, nil
}

// queued looks for fileID's newest pending state: a save (its data), a
// forget or a reset (none). queued is false when the store decides.
func (c *ChartPicks) queued(fileID string) (data []byte, ok, queued bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	jobs := c.queue
	if c.current != nil {
		jobs = append([]chartPicksJob{*c.current}, jobs...)
	}

	for _, j := range slices.Backward(jobs) {
		switch {
		case j.op == picksReset:
			return nil, false, true
		case j.fileID != fileID:
		case j.op == picksSave:
			return bytes.Clone(j.data), true, true
		case j.op == picksForget:
			return nil, false, true
		}
	}

	return nil, false, false
}

// ForJob finds the query file a job ran from (local runs) and its picks
// (History). Picks marked gone are not returned: the query left the
// library, so the result uses the automatic choice.
func (c *ChartPicks) ForJob(ctx context.Context, project, jobID string) (fileID string, data []byte, ok bool, err error) {
	if c == nil {
		return "", nil, false, nil
	}

	if fileID, err = c.db.JobFileID(ctx, project, jobID); err != nil || fileID == "" {
		return "", nil, false, err
	}

	data, ok, err = c.load(ctx, fileID, true)

	return fileID, data, ok, err
}

// Save queues data as fileID's picks; O(1). Over MaxChartPicksBytes →
// store.ErrChartPicksTooLarge at once; a full queue → ErrChartPicksBacklog.
// A queued, unstarted save of the same file is superseded. Without a
// library nothing is saved (previews and unlinked buffers keep picks in
// memory only).
func (c *ChartPicks) Save(fileID string, data []byte) error {
	if c == nil || c.library == "" || fileID == "" {
		return nil
	}

	if len(data) > store.MaxChartPicksBytes {
		return store.ErrChartPicksTooLarge
	}

	return c.enqueue(chartPicksJob{op: picksSave, fileID: fileID, data: bytes.Clone(data)})
}

// Forget deletes fileID's record (Use automatic choice). A queued,
// unstarted save of the same file is superseded.
func (c *ChartPicks) Forget(fileID string) {
	if c == nil || fileID == "" {
		return
	}

	c.warn(c.enqueue(chartPicksJob{op: picksForget, fileID: fileID}), "forget", fileID)
}

// Touch marks fileID's picks used now, after a final build; the store
// writes it at most hourly per file.
func (c *ChartPicks) Touch(fileID string) {
	if c == nil || fileID == "" {
		return
	}

	c.warn(c.enqueue(chartPicksJob{op: picksTouch, fileID: fileID}), "touch", fileID)
}

// Copy copies the picks of the query at fromPath to the one at toPath
// (Duplicate). Both IDs are read from the files on the drain goroutine.
func (c *ChartPicks) Copy(fromPath, toPath string) {
	if c == nil || c.library == "" {
		return
	}

	c.warn(c.enqueue(chartPicksJob{op: picksCopy, from: fromPath, to: toPath}), "copy", fromPath)
}

// Clean queues the launch cleanup: lib's query IDs are scanned, then the
// store deletes unused and gone picks.
func (c *ChartPicks) Clean(lib *store.Library) {
	if c == nil || lib == nil {
		return
	}

	c.warn(c.enqueue(chartPicksJob{op: picksClean, lib: lib}), "clean", lib.Name)
}

// Reset drops every queued job, then clears the table
// (Reset Interface to Defaults). A job already being applied finishes
// first; the clear follows it.
func (c *ChartPicks) Reset() {
	if c == nil {
		return
	}

	c.mu.Lock()
	c.pending -= len(c.queue)
	c.queue = nil
	c.mu.Unlock()

	c.warn(c.enqueue(chartPicksJob{op: picksReset}), "reset", "")
}

// Wait waits up to d for queued jobs (quit, tests). It reports whether
// they all finished.
func (c *ChartPicks) Wait(d time.Duration) bool {
	if c == nil {
		return true
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		c.mu.Lock()
		done := c.done
		c.mu.Unlock()

		if done == nil {
			return true
		}

		select {
		case <-done:
		case <-timer.C:
			return false
		}
	}
}

func (c *ChartPicks) warn(err error, op, subject string) {
	if err != nil {
		c.log.Warn("chart picks job dropped", "op", op, "file", subject, "err", err)
	}
}

// enqueue queues j (O(queue), at most maxPendingChartPicks). A save or
// forget supersedes the newest unstarted save or forget of the same file
// unless a copy, clean or reset is queued after it; a touch already
// queued for the file absorbs a new one.
func (c *ChartPicks) enqueue(j chartPicksJob) error {
	j.at = time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	if i := c.supersedes(j); i >= 0 {
		c.queue[i] = j

		return nil
	}

	if j.op == picksTouch {
		for _, q := range c.queue {
			if q.op == picksTouch && q.fileID == j.fileID {
				return nil
			}
		}
	}

	if c.pending >= maxPendingChartPicks {
		return ErrChartPicksBacklog
	}

	c.queue = append(c.queue, j)
	c.pending++

	if c.done == nil {
		c.done = make(chan struct{})
		go c.drain(c.done)
	}

	return nil
}

// supersedes returns the index of the queued job j replaces, or -1.
func (c *ChartPicks) supersedes(j chartPicksJob) int {
	if j.op != picksSave && j.op != picksForget {
		return -1
	}

	for i, q := range slices.Backward(c.queue) {
		switch {
		case q.op == picksCopy || q.op == picksClean || q.op == picksReset:
			return -1
		case q.fileID == j.fileID && (q.op == picksSave || q.op == picksForget):
			return i
		}
	}

	return -1
}

func (c *ChartPicks) drain(done chan struct{}) {
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			c.done = nil
			c.mu.Unlock()
			close(done)

			return
		}

		j := c.queue[0]
		c.queue = c.queue[1:]
		c.current = &j
		c.mu.Unlock()

		if err := c.apply(j); err != nil && !errors.Is(err, context.Canceled) {
			c.log.Warn("chart picks not kept", "op", j.op.String(), "file", j.fileID+j.from, "err", err)
		}

		c.mu.Lock()
		c.current = nil
		c.pending--
		c.mu.Unlock()
	}
}

// run applies one job to the store.
func (c *ChartPicks) run(j chartPicksJob) error {
	timeout := dbTimeout
	if j.op == picksClean {
		timeout = chartPicksCleanTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	lim := store.DefaultChartPicksLimits

	switch j.op {
	case picksSave:
		return c.db.SaveChartPicks(ctx, j.fileID, c.library, j.data, j.at, lim)
	case picksForget:
		return c.db.DeleteChartPicks(ctx, j.fileID)
	case picksTouch:
		return c.db.TouchChartPicks(ctx, j.fileID, j.at, chartPicksTouchEvery)
	case picksCopy:
		return c.copyFiles(ctx, j)
	case picksClean:
		return c.clean(ctx, j)
	case picksReset:
		return c.db.ClearChartPicks(ctx)
	}

	return nil
}

func (c *ChartPicks) copyFiles(ctx context.Context, j chartPicksJob) error {
	from, err := store.QueryID(j.from)
	if err != nil {
		return err
	}

	to, err := store.QueryID(j.to)
	if err != nil {
		return err
	}

	if from == "" || to == "" || from == to {
		return nil
	}

	_, err = c.db.CopyChartPicks(ctx, from, to, c.library, j.at, store.DefaultChartPicksLimits)

	return err
}

func (c *ChartPicks) clean(ctx context.Context, j chartPicksJob) error {
	scan, err := j.lib.QueryIDs(ctx, store.DefaultFindLimits)
	if err != nil {
		return err
	}

	if scan.Truncated {
		c.log.WarnContext(ctx, "chart picks cleanup: library scan cut; gone queries are kept",
			"library", j.lib.Name, "limit", scan.Limit, "read", scan.Read)
	}

	res, err := c.db.CleanChartPicks(ctx, j.lib.Name, scan.IDs, !scan.Truncated, j.at, store.DefaultChartPicksLimits)
	if err != nil {
		return err
	}

	if res.ClockBack {
		c.log.WarnContext(ctx, "chart picks cleanup: times after now (the clock went back) set to now; nothing deleted",
			"library", j.lib.Name)
	}

	if res.Skipped && !scan.Truncated {
		c.log.WarnContext(ctx, "chart picks cleanup: the library holds no query; gone queries are kept",
			"library", j.lib.Name, "root", j.lib.Root)
	}

	c.log.InfoContext(ctx, "chart picks cleanup", "library", j.lib.Name, "unused", res.Unused, "gone", res.Gone,
		"marked", res.Marked, "returned", res.Returned, "skipped", res.Skipped, "queries", len(scan.IDs))

	return nil
}
