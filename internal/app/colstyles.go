package app

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/store"
)

const (
	// maxPendingStyleKeys bounds the keys whose column style writes are
	// queued or in flight; past it a save is refused (the style still
	// applies for the session).
	maxPendingStyleKeys = 16
	// maxStyleKeysInMemory bounds the keys whose styles are kept in
	// memory, least recently used evicted first.
	maxStyleKeysInMemory = 64
	// styleTouchEvery is how often a key's last use is written while it is
	// being used.
	styleTouchEvery = time.Hour
	// styleCleanTimeout bounds the launch cleanup of unused records.
	styleCleanTimeout = 30 * time.Second
)

// ErrColumnStylesBacklog is returned when a column style is not saved
// because earlier writes are still pending.
var ErrColumnStylesBacklog = fmt.Errorf("column style not saved: %d writes pending", maxPendingStyleKeys)

type styleOp uint8

const (
	styleSave styleOp = iota
	styleForget
	styleTouch
	styleClear
)

// styleJob is one queued write; data is the encoded record of a save.
type styleJob struct {
	op   styleOp
	key  string
	data []byte
	at   time.Time
}

type styleEntry struct {
	key     string
	styles  colstyle.Styles
	touched time.Time
}

// ColumnStyles keeps the result column styles of queries and table
// previews. A query's (keyed by its file ID) are in its sidecar, kept by
// Sidecars. A preview's (store.ColumnStylesTableKey) are in the
// database: loads read through a small memory cache and the writes still
// queued, and saves are written off the caller's goroutine in order,
// coalesced by key. A drain goroutine runs only while writes are queued.
// Without a database or sidecars styles live in memory only.
type ColumnStyles struct {
	db   *store.DB
	side *Sidecars // queries' styles; nil: kept as previews' are
	log  *slog.Logger
	now  func() time.Time
	// apply runs one write; tests replace it to hold the writer.
	apply func(styleJob) error

	mu      sync.Mutex
	mem     map[string]*list.Element // of *styleEntry
	order   *list.List               // front is the most recently used
	queue   []styleJob
	writing bool          // a job is being applied
	done    chan struct{} // closed when the running drain exits; nil when idle
	// resetGen counts Resets: a Load that read the database under an
	// older generation neither keeps nor returns what it read.
	resetGen int
	// clearing counts the clears (Reset) queued or being written; while
	// one is, keys with no later write read as unstyled, whatever the
	// database still holds.
	clearing int
}

// NewColumnStyles returns the column style keeper; db and side may be
// nil.
func NewColumnStyles(db *store.DB, side *Sidecars, log *slog.Logger) *ColumnStyles {
	if log == nil {
		log = slog.Default()
	}

	c := &ColumnStyles{db: db, side: side, log: log, now: time.Now, mem: map[string]*list.Element{}, order: list.New()}
	c.apply = c.write

	return c
}

func (c *ColumnStyles) write(j styleJob) error {
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	switch j.op {
	case styleSave:
		return c.db.SaveColumnStyles(ctx, j.key, j.data, j.at)
	case styleForget:
		return c.db.ForgetColumnStyles(ctx, j.key)
	case styleTouch:
		return c.db.TouchColumnStyles(ctx, j.key, j.at)
	default:
		return c.db.ClearTableColumnStyles(ctx)
	}
}

// inSidecar reports whether key's styles are kept in a query's sidecar.
func (c *ColumnStyles) inSidecar(key string) bool {
	return c.side != nil && key != "" && !store.IsColumnStylesTableKey(key)
}

// Load returns key's styles: a query's from its sidecar; a preview's
// from memory, from a write still queued, or from the database. Call it
// off the main thread: it may read a file or wait for the database up to
// ctx. Records it cannot fully read are logged.
func (c *ColumnStyles) Load(ctx context.Context, key string) (colstyle.Styles, error) {
	if c.inSidecar(key) {
		sc, err := c.side.Load(ctx, key)
		if err != nil {
			return colstyle.Styles{}, err
		}

		return c.decode(ctx, key, sc.Styles), nil
	}

	c.mu.Lock()
	if s, ok := c.cachedLocked(key); ok {
		c.mu.Unlock()

		return s, nil
	}

	gen := c.resetGen
	c.mu.Unlock()

	if c.db == nil {
		return colstyle.Styles{}, nil
	}

	data, err := c.db.ColumnStyles(ctx, key)
	if err != nil {
		return colstyle.Styles{}, err
	}

	s := c.decode(ctx, key, data)

	c.mu.Lock()
	defer c.mu.Unlock()

	// A save while the database was read wins over what was read, and a
	// Reset since makes it stale.
	if newer, ok := c.cachedLocked(key); ok {
		return newer, nil
	}

	if c.resetGen != gen {
		return colstyle.Styles{}, nil
	}

	e := c.rememberLocked(key, s)
	if data != nil {
		c.touchLocked(e)
	}

	return s, nil
}

// decode reads a saved record (nil: none), logging what it cannot read.
func (c *ColumnStyles) decode(ctx context.Context, key string, data []byte) colstyle.Styles {
	if data == nil {
		return colstyle.Styles{}
	}

	s, notes, err := colstyle.Decode(data)
	if err != nil {
		c.log.WarnContext(ctx, "column styles not read", "key", key, "err", err)
	}

	for _, n := range notes {
		c.log.WarnContext(ctx, "column styles", "key", key, "note", n)
	}

	return s
}

// cachedLocked finds key's styles in a queued write or in memory.
func (c *ColumnStyles) cachedLocked(key string) (colstyle.Styles, bool) {
	if i := c.queuedLocked(key); i >= 0 && c.queue[i].op != styleTouch {
		j := c.queue[i]
		if j.op == styleForget {
			return colstyle.Styles{}, true
		}

		s, _, err := colstyle.Decode(j.data)

		return s, err == nil
	}

	el, ok := c.mem[key]
	if !ok {
		// The database may still hold a record a queued clear removes.
		return colstyle.Styles{}, c.clearing > 0
	}

	c.order.MoveToFront(el)
	e, _ := el.Value.(*styleEntry)
	c.touchLocked(e)

	return e.styles, true
}

func (c *ColumnStyles) queuedLocked(key string) int {
	return slices.IndexFunc(c.queue, func(j styleJob) bool { return j.key == key && j.op != styleClear })
}

func (c *ColumnStyles) rememberLocked(key string, s colstyle.Styles) *styleEntry {
	if el, ok := c.mem[key]; ok {
		e, _ := el.Value.(*styleEntry)
		e.styles = s
		c.order.MoveToFront(el)

		return e
	}

	e := &styleEntry{key: key, styles: s}
	c.mem[key] = c.order.PushFront(e)

	for c.order.Len() > maxStyleKeysInMemory {
		old := c.order.Back()
		oe, _ := old.Value.(*styleEntry)
		delete(c.mem, oe.key)
		c.order.Remove(old)
	}

	return e
}

// touchLocked queues a write of e's last use at most every
// styleTouchEvery; it is skipped when writes are backed up.
func (c *ColumnStyles) touchLocked(e *styleEntry) {
	now := c.now()
	if c.db == nil || now.Sub(e.touched) < styleTouchEvery || c.queuedLocked(e.key) >= 0 {
		return
	}

	if c.pendingLocked() >= maxPendingStyleKeys {
		return
	}

	e.touched = now
	c.enqueueLocked(styleJob{op: styleTouch, key: e.key, at: now})
}

func (c *ColumnStyles) pendingLocked() int {
	n := len(c.queue)
	if c.writing {
		n++
	}

	return n
}

// Save sets key's styles; empty styles forget the key. The styles apply
// at once (Load returns them); the write is queued. It returns
// ErrColumnStylesBacklog when 16 keys' writes are pending,
// colstyle.ErrTooLarge for a record over colstyle.MaxBytes, and
// store.ErrColumnStylesTooLarge for a key over the store's key limit; in
// each case the saved record stays as it was. A query's styles also fail
// with the errors of Sidecars.Set.
func (c *ColumnStyles) Save(key string, s colstyle.Styles) error {
	if c.inSidecar(key) {
		return c.saveSidecar(key, s)
	}

	if len(key) > store.MaxColumnStyleKeyBytes {
		// The store would refuse it later, out of sight: say so now.
		return fmt.Errorf("%w: the key of %d bytes exceeds the %d-byte key limit",
			store.ErrColumnStylesTooLarge, len(key), store.MaxColumnStyleKeyBytes)
	}

	job := styleJob{op: styleForget, key: key, at: c.now()}

	if s.Len() > 0 {
		data, err := colstyle.Encode(s)
		if err != nil {
			c.mu.Lock()
			c.rememberLocked(key, s)
			c.mu.Unlock()

			return err
		}

		job = styleJob{op: styleSave, key: key, data: data, at: job.at}
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	e := c.rememberLocked(key, s)
	e.touched = job.at

	if c.db == nil {
		return nil
	}

	// A queued, not yet started write of the same key is replaced in
	// place: repeated changes neither grow the queue nor reorder it.
	if i := c.queuedLocked(key); i >= 0 {
		c.queue[i] = job

		return nil
	}

	if c.pendingLocked() >= maxPendingStyleKeys {
		return ErrColumnStylesBacklog
	}

	c.enqueueLocked(job)

	return nil
}

func (c *ColumnStyles) saveSidecar(key string, s colstyle.Styles) error {
	var data []byte

	if s.Len() > 0 {
		var err error
		if data, err = colstyle.Encode(s); err != nil {
			return err
		}
	}

	err := c.side.Set(key, SectionStyles, data)
	if errors.Is(err, ErrSidecarBacklog) {
		return ErrColumnStylesBacklog
	}

	return err
}

func (c *ColumnStyles) enqueueLocked(j styleJob) {
	c.queue = append(c.queue, j)

	if c.done == nil {
		c.done = make(chan struct{})
		go c.drain(c.done)
	}
}

func (c *ColumnStyles) drain(done chan struct{}) {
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
		c.writing = true
		c.mu.Unlock()

		if err := c.apply(j); err != nil && !errors.Is(err, context.Canceled) {
			c.log.Warn("column styles not saved", "key", j.key, "err", err)
		}

		c.mu.Lock()
		c.writing = false

		if j.op == styleClear {
			c.clearing--
		}
		c.mu.Unlock()
	}
}

// Reset forgets the styles of table previews, in memory and (queued
// after any write in flight, so none lands after it) on disk. Queries'
// stay in their sidecars; the copies kept in memory are dropped, so they
// are read again.
func (c *ColumnStyles) Reset() {
	c.side.Forget()

	c.mu.Lock()
	defer c.mu.Unlock()

	c.mem, c.order, c.queue = map[string]*list.Element{}, list.New(), nil
	c.resetGen++

	if c.db != nil {
		c.clearing++
		c.enqueueLocked(styleJob{op: styleClear})
	}
}

// CleanUnused deletes, in the background, the records unused for
// store.ColumnStylesUnused; it gives up after 30 s. Saves queue as
// usual meanwhile. The returned channel closes when it ends.
func (c *ColumnStyles) CleanUnused() <-chan struct{} {
	done := make(chan struct{})
	if c.db == nil {
		close(done)

		return done
	}

	go func() {
		defer close(done)

		ctx, cancel := context.WithTimeout(context.Background(), styleCleanTimeout)
		defer cancel()

		n, err := c.db.CleanColumnStyles(ctx, c.now())
		if err != nil {
			c.log.Warn("unused column styles not cleaned", "err", err)
		} else if n > 0 {
			c.log.Info("unused column styles cleaned", "records", n)
		}
	}()

	return done
}

// Wait waits up to d for the queued writes; it reports whether none are
// left.
func (c *ColumnStyles) Wait(d time.Duration) bool {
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
