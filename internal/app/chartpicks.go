package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

const (
	// maxPendingChartPicks bounds the saves and touches queued or in
	// flight; past it a save fails with ErrChartPicksBacklog and a touch
	// is dropped with a warning. Forgets, copies and resets (the user's
	// explicit actions) have their own bound of the same size, so a queue
	// full of saves never drops them.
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
	picksReset
)

func (o chartPicksOp) String() string {
	return [...]string{"save", "forget", "touch", "copy", "reset"}[o]
}

// chartPicksJob is one queued chart picks write.
type chartPicksJob struct {
	op       chartPicksOp
	fileID   string // save, forget, touch
	path     string // save, touch: the query file ("" unknown: the record keeps its library)
	data     []byte // save
	from, to string // copy: query file paths
	at       time.Time
}

// ChartPicks keeps chart picks in the store off the caller's goroutine:
// one queue for the whole app, at most maxPendingChartPicks saves and
// touches plus as many forgets, copies and resets, a drain goroutine only
// while jobs are queued, jobs applied in order. The launch cleanup runs
// beside the queue, one at a time, so its library scan holds no slot and
// delays no save. A nil *ChartPicks (no database) does nothing and loads
// nothing.
type ChartPicks struct {
	db  *store.DB
	lib *store.Library // nil: nothing is saved
	log *slog.Logger
	// apply runs one job; tests replace it to hold the writer.
	apply func(chartPicksJob) error
	// cleanRun runs the launch cleanup; tests replace it to hold it.
	cleanRun func(lib *store.Library, at time.Time)

	mu         sync.Mutex
	queue      []chartPicksJob
	current    *chartPicksJob // the job being applied, nil when none
	pending    int            // saves and touches queued or being applied
	pendingCtl int            // forgets, copies and resets queued or being applied
	done       chan struct{}  // closed when the running drain exits; nil when idle
	cleaning   chan struct{}  // closed when the running cleanup exits; nil when idle
}

// NewChartPicks returns the writer of chart picks for the app's library
// (nil: nothing is saved), or nil without a database. A file the
// library's tree shows is stored under lib.Name; any other file under ""
// (outside every library: never marked gone, still subject to the unused
// rule and the record cap).
func NewChartPicks(db *store.DB, lib *store.Library, log *slog.Logger) *ChartPicks {
	if db == nil {
		return nil
	}

	if log == nil {
		log = slog.Default()
	}

	c := &ChartPicks{db: db, lib: lib, log: log}
	c.apply = c.run
	c.cleanRun = c.clean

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

// Save queues data as the picks of fileID, the query file at path; O(1).
// Over MaxChartPicksBytes → store.ErrChartPicksTooLarge at once; a full
// queue → ErrChartPicksBacklog. A queued, unstarted save of the same file
// is superseded. Without a library nothing is saved (previews and
// unlinked buffers keep picks in memory only). Whether path is in the
// library's tree is decided on the drain goroutine. An empty path (the
// file's place is unknown, as for a result opened from History) keeps
// the library of the record it replaces, or "" without one.
func (c *ChartPicks) Save(fileID, path string, data []byte) error {
	if c == nil || c.lib == nil || fileID == "" {
		return nil
	}

	if len(data) > store.MaxChartPicksBytes {
		return store.ErrChartPicksTooLarge
	}

	return c.enqueue(chartPicksJob{op: picksSave, fileID: fileID, path: path, data: bytes.Clone(data)})
}

// Forget deletes fileID's record (Use automatic choice). A queued,
// unstarted save of the same file is superseded.
func (c *ChartPicks) Forget(fileID string) {
	if c == nil || fileID == "" {
		return
	}

	c.warn(c.enqueue(chartPicksJob{op: picksForget, fileID: fileID}), "forget", fileID)
}

// Touch marks the picks of fileID, the query file at path, used now,
// after a final build; the store writes it at most hourly per file, or
// when the file moved into or out of the library. An empty path (the
// file's place is unknown, as for a result opened from History) keeps
// the record's library.
func (c *ChartPicks) Touch(fileID, path string) {
	if c == nil || fileID == "" {
		return
	}

	c.warn(c.enqueue(chartPicksJob{op: picksTouch, fileID: fileID, path: path}), "touch", fileID)
}

// Copy copies the picks of the query at fromPath to the one at toPath
// (Duplicate). Both IDs are read from the files on the drain goroutine.
func (c *ChartPicks) Copy(fromPath, toPath string) {
	if c == nil || c.lib == nil {
		return
	}

	c.warn(c.enqueue(chartPicksJob{op: picksCopy, from: fromPath, to: toPath}), "copy", fromPath)
}

// Clean starts the launch cleanup on its own goroutine: lib's query IDs
// are scanned, then the store deletes unused and gone picks. It takes no
// queue slot; while one runs, another Clean is skipped with a warning.
func (c *ChartPicks) Clean(lib *store.Library) {
	if c == nil || lib == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cleaning != nil {
		c.log.Warn("chart picks cleanup already running; skipped", "library", lib.Name)

		return
	}

	done := make(chan struct{})
	c.cleaning = done

	go func() {
		defer func() {
			c.mu.Lock()
			c.cleaning = nil
			c.mu.Unlock()
			close(done)
		}()

		c.cleanRun(lib, time.Now())
	}()
}

// Reset drops every queued job, then clears the table
// (Reset Interface to Defaults). A job already being applied finishes
// first; the clear follows it.
func (c *ChartPicks) Reset() {
	if c == nil {
		return
	}

	c.mu.Lock()
	for _, q := range c.queue {
		*c.counter(q.op)--
	}

	c.queue = nil
	c.mu.Unlock()

	c.warn(c.enqueue(chartPicksJob{op: picksReset}), "reset", "")
}

// Wait waits up to d for queued jobs and a running cleanup (quit,
// tests). It reports whether they all finished.
func (c *ChartPicks) Wait(d time.Duration) bool {
	if c == nil {
		return true
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		c.mu.Lock()
		done := c.done
		if done == nil {
			done = c.cleaning
		}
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

// counter is the pending count j's kind of job counts against.
func (c *ChartPicks) counter(op chartPicksOp) *int {
	if op == picksSave || op == picksTouch {
		return &c.pending
	}

	return &c.pendingCtl
}

// enqueue queues j (O(queue), at most maxPendingChartPicks of its kind).
// A save or forget supersedes the newest unstarted save or forget of the
// same file unless a copy or reset is queued after it; a touch already
// queued for the file absorbs a new one.
func (c *ChartPicks) enqueue(j chartPicksJob) error {
	j.at = time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	if j.op == picksTouch {
		for _, q := range c.queue {
			if q.op == picksTouch && q.fileID == j.fileID {
				return nil
			}
		}
	}

	n := c.counter(j.op)
	i := c.supersedes(j)

	switch {
	case i >= 0 && c.counter(c.queue[i].op) == n:
		c.queue[i] = j

		return nil
	case *n >= maxPendingChartPicks:
		return ErrChartPicksBacklog
	case i >= 0: // a forget over a save, or a save over a forget: move the slot
		*c.counter(c.queue[i].op)--
		c.queue[i] = j
		*n++

		return nil
	}

	c.queue = append(c.queue, j)
	*n++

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
		case q.op == picksCopy || q.op == picksReset:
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
		*c.counter(j.op)--
		c.mu.Unlock()
	}
}

// run applies one job to the store.
func (c *ChartPicks) run(j chartPicksJob) error {
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	lim := store.DefaultChartPicksLimits

	switch j.op {
	case picksSave:
		library, err := c.knownLibrary(ctx, j)
		if err != nil {
			return err
		}

		return c.db.SaveChartPicks(ctx, j.fileID, library, j.data, j.at, lim)
	case picksForget:
		return c.db.DeleteChartPicks(ctx, j.fileID)
	case picksTouch:
		return c.touch(ctx, j)
	case picksCopy:
		return c.copyFiles(ctx, j)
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

	_, err = c.db.CopyChartPicks(ctx, from, to, c.libraryOf(j.to), j.at, store.DefaultChartPicksLimits)

	return err
}

// touch applies a touch. Without a path (a result opened from History)
// the file's place is unknown, not outside: the record keeps its library.
func (c *ChartPicks) touch(ctx context.Context, j chartPicksJob) error {
	if j.path == "" {
		if _, ok, err := c.db.LoadChartPicks(ctx, j.fileID); err != nil || !ok {
			return err // a touch never creates a record
		}
	}

	library, err := c.knownLibrary(ctx, j)
	if err != nil {
		return err
	}

	return c.db.TouchChartPicks(ctx, j.fileID, library, j.at, chartPicksTouchEvery)
}

// knownLibrary is the library a save or touch keeps j's record under:
// the one of its path, or, without a path, the record's own ("" when it
// has none).
func (c *ChartPicks) knownLibrary(ctx context.Context, j chartPicksJob) (string, error) {
	if j.path != "" {
		return c.libraryOf(j.path), nil
	}

	p, ok, err := c.db.LoadChartPicks(ctx, j.fileID)
	if err != nil || !ok {
		return "", err
	}

	return p.Library, nil
}

// libraryOf is the library name a record of the file at path is kept
// under: c.lib's name when its tree shows the file (as QueryIDs reads
// it: a non-hidden .sql file directly in a non-hidden workbook folder
// that is not a link), else "". It may stat the workbook folder: call it
// on the drain goroutine.
func (c *ChartPicks) libraryOf(path string) string {
	if path == "" {
		return ""
	}

	q, ok := c.lib.Find(path)
	if !ok || strings.HasPrefix(q.Workbook, ".") || strings.HasPrefix(q.Name, ".") {
		return ""
	}

	info, err := os.Lstat(filepath.Join(c.lib.Root, q.Workbook))
	if err != nil || !info.IsDir() {
		return ""
	}

	return c.lib.Name
}

// clean is the launch cleanup of lib at time at, within
// chartPicksCleanTimeout; it logs what it did and any error.
func (c *ChartPicks) clean(lib *store.Library, at time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), chartPicksCleanTimeout)
	defer cancel()

	scan, err := lib.QueryIDs(ctx, store.DefaultFindLimits)
	if err != nil {
		c.log.WarnContext(ctx, "chart picks cleanup: library scan failed; nothing cleaned", "library", lib.Name, "err", err)

		return
	}

	if scan.Truncated {
		c.log.WarnContext(ctx, "chart picks cleanup: library scan cut; gone queries are kept",
			"library", lib.Name, "limit", scan.Limit, "read", scan.Read)
	}

	res, err := c.db.CleanChartPicks(ctx, lib.Name, scan.IDs, !scan.Truncated, at, store.DefaultChartPicksLimits)
	if err != nil {
		c.log.WarnContext(ctx, "chart picks cleanup failed", "library", lib.Name, "err", err)

		return
	}

	if res.ClockBack {
		c.log.WarnContext(ctx, "chart picks cleanup: times after now (the clock went back) set to now; nothing deleted",
			"library", lib.Name)
	}

	if res.Skipped && !scan.Truncated {
		c.log.WarnContext(ctx, "chart picks cleanup: the library holds none of its recorded queries; gone queries are kept",
			"library", lib.Name, "root", lib.Root)
	}

	c.log.InfoContext(ctx, "chart picks cleanup", "library", lib.Name, "unused", res.Unused, "gone", res.Gone,
		"marked", res.Marked, "returned", res.Returned, "skipped", res.Skipped, "queries", len(scan.IDs))
}
