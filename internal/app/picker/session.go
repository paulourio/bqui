package picker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// Options binds a picker to its invoking window and History scope.
type Options struct {
	Workspace *app.Workspace
	Catalog   *catalog.Store
	Jobs      app.JobsBackend
	Filter    bq.JobFilter
	Loaded    []app.JobRow
}

// Update is an immutable result snapshot for one search generation.
type Update struct {
	Generation uint64
	Hits       []Hit
	Note       string
	Done       bool
}

type work struct {
	q          Request
	generation uint64
	ctx        context.Context
}

// libraryState is owned exclusively by the single active searchFiles scan
// running sequentially inside Session.loop; background listFiles writes only
// to filePages until closed.
type libraryState struct {
	files      []fileName
	filePages  chan filePage
	fileErr    error
	idsCursor  int
	idsBytes   int64
	filesReady bool
	filesCut   bool
	ids        map[string]int
	idsReady   bool
	idsCut     bool
}

// jobState holds loaded and remote History data. loadedSQL is immutable after
// New; remote fields are written once by fetchJobs before closing remoteDone.
type jobState struct {
	remoteOnce    sync.Once
	remoteDone    chan struct{}
	remote        []app.JobRow
	remoteErr     error
	remotePartial bool
	loadedSQL     map[bq.JobRef]string
	remoteSQL     map[bq.JobRef]string
}

// Session owns workers, readers and candidate data until its panel closes.
type Session struct {
	opts        Options
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	cancelQuery context.CancelFunc
	generation  uint64
	pending     chan work
	ready       chan struct{}
	done        chan struct{}
	publish     func(Update)

	// reader and catalog are published once before ready closes, and closed in
	// loop cleanup only after tasks and active readMu/reads calls have exited.
	reader   *store.PickerReader
	catalog  *catalog.PickerReader
	openNote string
	readMu   sync.Mutex
	closing  bool
	reads    sync.WaitGroup

	tasks sync.WaitGroup

	library libraryState
	jobs    jobState
	fields  fieldCache
}

// New starts a session. publish runs off the UI thread.
func New(opts Options, publish func(Update)) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	opts.Loaded = slices.Clone(opts.Loaded)
	s := &Session{
		opts:    opts,
		ctx:     ctx,
		cancel:  cancel,
		pending: make(chan work, 1),
		ready:   make(chan struct{}),
		done:    make(chan struct{}),
		publish: publish,
		jobs: jobState{
			remoteDone: make(chan struct{}),
			loadedSQL:  jobTexts(opts.Loaded),
		},
	}
	s.fields.changed = make(chan struct{})
	go s.loop()
	return s
}

// Search supersedes the previous request and returns its generation.
func (s *Session) Search(q Request) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelQuery != nil {
		s.cancelQuery()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.cancelQuery = cancel
	s.generation++
	select {
	case <-s.pending:
	default:
	}
	s.pending <- work{q, s.generation, ctx}
	return s.generation
}

// Close cancels pending work without blocking the UI.
func (s *Session) Close() { s.cancel() }

// Done closes after workers have exited and readers have been released.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) beginRead(ctx context.Context) bool {
	select {
	case <-s.ready:
	case <-ctx.Done():
		return false
	case <-s.ctx.Done():
		return false
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if s.closing || s.ctx.Err() != nil || ctx.Err() != nil {
		return false
	}
	s.reads.Add(1)
	return true
}

func (s *Session) endRead() { s.reads.Done() }

func (s *Session) readErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

func (s *Session) loop() {
	defer func() {
		s.tasks.Wait()
		s.readMu.Lock()
		s.closing = true
		s.readMu.Unlock()
		s.reads.Wait()
		if s.catalog != nil {
			_ = s.catalog.Close()
		}
		if s.reader != nil {
			_ = s.reader.Close()
		}
		close(s.done)
	}()

	var openErrs []string
	if s.opts.Workspace != nil {
		var err error
		s.reader, err = s.opts.Workspace.OpenPickerReader(s.ctx)
		if err != nil {
			openErrs = append(openErrs, err.Error())
		}
	}
	if s.opts.Catalog != nil {
		var err error
		s.catalog, err = s.opts.Catalog.OpenPickerReader(s.ctx)
		if err != nil {
			openErrs = append(openErrs, err.Error())
		}
	}
	s.openNote = strings.Join(openErrs, " · ")
	close(s.ready)

	for s.ctx.Err() == nil {
		select {
		case <-s.ctx.Done():
			return
		case w := <-s.pending:
			if w.ctx.Err() == nil {
				s.search(w)
			}
		}
	}
}

type batch struct {
	hits []Hit
	note string
}

type sendHits struct {
	ctx  context.Context
	out  chan<- batch
	hits []Hit
	last time.Time
}

func (e *sendHits) flush(note string) {
	if len(e.hits) == 0 && note == "" {
		return
	}
	select {
	case e.out <- batch{e.hits, note}:
	case <-e.ctx.Done():
	}
	e.hits = nil
	e.last = time.Now()
}

func (e *sendHits) add(h Hit) {
	e.hits = append(e.hits, h)
	if len(e.hits) >= 32 || time.Since(e.last) >= 16*time.Millisecond {
		e.flush("")
	}
}

func (s *Session) search(w work) {
	m, err := compile(w.q)
	if err != nil {
		s.publish(Update{Generation: w.generation, Done: true, Note: err.Error()})
		return
	}
	ch := make(chan batch, 4)
	var wg sync.WaitGroup
	start := func(scan func(context.Context, *matcher, *sendHits) error) {
		wg.Go(func() {
			out := &sendHits{ctx: w.ctx, out: ch}
			err := scan(w.ctx, &m, out)
			note := ""
			if err != nil && !errors.Is(err, context.Canceled) {
				note = err.Error()
			}
			out.flush(note)
		})
	}
	if m.Sources&Catalog != 0 && m.Mode != SQL {
		start(s.searchCatalog)
	}
	if m.Sources&(Queries|Snapshots) != 0 {
		start(s.searchFiles)
	}
	if m.Sources&Jobs != 0 {
		start(s.searchJobs)
	}
	go func() { wg.Wait(); close(ch) }()
	s.collect(w, ch)
}

func (s *Session) collect(w work, ch <-chan batch) {
	rank := newRanked(resultLimit)
	notes := []string{}
	if s.openNote != "" {
		notes = append(notes, s.openNote)
	}
	ticker := time.NewTicker(16 * time.Millisecond)
	defer ticker.Stop()
	dirty := false
	publish := func(done bool) {
		if w.ctx.Err() == nil {
			s.publish(Update{w.generation, rank.sorted(), strings.Join(notes, " · "), done})
		}
		dirty = false
	}
	for {
		select {
		case b, ok := <-ch:
			if !ok {
				publish(true)
				return
			}
			for i := range b.hits {
				rank.offerLimit(&b.hits[i], resultLimit)
			}
			if b.note != "" && !slices.Contains(notes, b.note) {
				notes = append(notes, b.note)
			}
			dirty = true
		case <-ticker.C:
			if dirty {
				publish(false)
			}
		}
	}
}
