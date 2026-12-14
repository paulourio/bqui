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
	"github.com/paulourio/bqui/internal/search"
	"github.com/paulourio/bqui/internal/store"
)

// Options binds a picker to its invoking window and History scope.
type Options struct {
	Workspace *app.Workspace
	Catalog   *catalog.Store
	Explorer  app.ExplorerSnapshot
	Jobs      app.JobsBackend
	Filter    bq.JobFilter
	Loaded    []app.JobRow
	// Now is the clock time windows resolve against; nil means time.Now.
	Now func() time.Time
	// RefreshTimes, when set, runs once per session, as it opens, to read
	// newer catalog modification times (catalog.Store.RefreshObjectTimes).
	// Its ctx ends when the session closes; no search calls it.
	RefreshTimes func(ctx context.Context)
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
	// labelBytes counts the header bytes read for l: (readLabels), within
	// store.DefaultFindLimits.MaxBytes; labelsCut records reaching it.
	labelBytes int64
	labelsCut  bool
	// editor is the open tab's file as last searched (editorFile).
	editor *fileName
}

// jobState holds loaded and remote History data. loadedSQL is immutable after
// New. cur is the jobs.list fetch for the current time window, prev the one
// before it and zero the zero window's, whose SQL texts stay available for
// previews; made records that the session fetched once. mu guards them and
// each fetch's started and cancelled.
type jobState struct {
	mu              sync.Mutex
	cur, prev, zero *remoteFetch
	made            bool
	loadedSQL       map[bq.JobRef]string
}

// remoteKey identifies a distinct jobs.list query for Telescope: its time
// window, canonical stateFilter, allUsers scope, and whether no job can match.
type remoteKey struct {
	window     search.Window
	states     string // comma-joined BigQuery stateFilter values
	allUsers   bool
	impossible bool
}

func (k remoteKey) isDefault(baseAllUsers bool) bool {
	return k.window.IsZero() && k.states == "" && !k.impossible && k.allUsers == baseAllUsers
}

// remoteFetch is one jobs.list fetch for a remoteKey resolved at at. Its
// result fields are written once by fetchJobs before done closes.
type remoteFetch struct {
	key    remoteKey
	at     time.Time
	done   chan struct{}
	cancel context.CancelFunc
	// delayed fetches wait remoteDelay before calling jobs.list. started
	// and cancelled are guarded by jobState.mu.
	delayed            bool
	started, cancelled bool

	rows    []app.JobRow
	sql     map[bq.JobRef]string
	err     error
	partial bool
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

	// explorerTimesByKey is explorerTimes' map, built once.
	explorerTimesOnce  sync.Once
	explorerTimesByKey map[objectKey]objectTimes

	priorityProjects map[string]struct{}
	priorityDatasets map[catalog.DatasetRef]struct{}
	liveDelay        time.Duration
}

// New starts a session. publish runs off the UI thread.
func New(opts Options, publish func(Update)) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	opts.Loaded = slices.Clone(opts.Loaded)
	opts.Explorer.Objects = slices.Clone(opts.Explorer.Objects)
	opts.Explorer.PriorityProjects = slices.Clone(opts.Explorer.PriorityProjects)
	opts.Explorer.PriorityDatasets = slices.Clone(opts.Explorer.PriorityDatasets)
	s := &Session{
		opts:             opts,
		ctx:              ctx,
		cancel:           cancel,
		pending:          make(chan work, 1),
		ready:            make(chan struct{}),
		done:             make(chan struct{}),
		publish:          publish,
		priorityProjects: buildPriorityProjects(opts.Explorer.PriorityProjects),
		priorityDatasets: buildPriorityDatasets(opts.Explorer.PriorityDatasets),
		liveDelay:        catalogLiveDelay,
		jobs:             jobState{loadedSQL: jobTexts(opts.Loaded)},
	}
	if s.opts.Now == nil {
		s.opts.Now = time.Now
	}
	s.fields.changed = make(chan struct{})
	if opts.RefreshTimes != nil {
		s.tasks.Go(func() { opts.RefreshTimes(s.ctx) })
	}
	go s.loop()
	return s
}

func buildPriorityProjects(projects []string) map[string]struct{} {
	if len(projects) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(projects))
	for _, p := range projects {
		if lp := strings.ToLower(strings.TrimSpace(p)); lp != "" {
			out[lp] = struct{}{}
		}
	}
	return out
}

func buildPriorityDatasets(datasets []catalog.DatasetRef) map[catalog.DatasetRef]struct{} {
	if len(datasets) == 0 {
		return nil
	}
	out := make(map[catalog.DatasetRef]struct{}, len(datasets))
	for _, d := range datasets {
		k := datasetKey(d.Project, d.Dataset)
		if k.Project != "" && k.Dataset != "" {
			out[k] = struct{}{}
		}
	}
	return out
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

// prepareMatcher compiles q, after Telescope's own grammar when q's mode
// reads it, and returns the request the matcher was compiled from.
func prepareMatcher(q Request) (matcher, Request, error) {
	var g grammar
	if (q.Mode == All || q.Mode == Names) && len(q.Prompt) <= maxPromptBytes {
		var rest string
		rest, g = parseGrammar(q.Prompt)
		q = g.apply(q, rest)
	}
	m, err := compile(q)
	m.g = g
	return m, q, err
}

func (s *Session) search(w work) {
	m, q, err := prepareMatcher(w.q)
	if err != nil {
		s.publish(Update{Generation: w.generation, Done: true, Note: err.Error()})
		return
	}
	window := m.g.window()
	var fetch *remoteFetch
	if m.Sources&Jobs != 0 {
		// Loaded rows, local runs, files and the jobs.list bounds share the
		// instant the filter key was first seen.
		fetch = s.remoteFor(s.jobRemoteKey(&m.g))
		m.g.now = fetch.at
	} else {
		m.g.now = s.opts.Now()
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
	s.startCatalog(&m, window, start)
	bm := bareMatcher(&m, q)
	if m.Sources&(Queries|Snapshots) != 0 {
		start(func(ctx context.Context, _ *matcher, out *sendHits) error { return s.searchFiles(ctx, bm, out) })
	}
	if m.Sources&Jobs != 0 {
		start(func(ctx context.Context, _ *matcher, out *sendHits) error { return s.searchJobs(ctx, bm, fetch, out) })
	}
	go func() { wg.Wait(); close(ch) }()
	s.collect(w, m.g.note(), ch)
}

// startCatalog starts the catalog scans m asks for. A window alone lists
// the catalog objects in it by name; a window no time fits finds none.
func (s *Session) startCatalog(m *matcher, window search.Window, start func(func(context.Context, *matcher, *sendHits) error)) {
	if m.Sources&Catalog == 0 || m.Mode == SQL || m.Prompt == "" && window.IsZero() || window.Empty() {
		return
	}
	if (m.Mode == All || m.Mode == Names) &&
		(s.catalog != nil || s.opts.Explorer.CatalogSearch != nil || len(s.opts.Explorer.Objects) > 0) {
		start(s.searchCatalogNames)
	}
	if (m.Mode == All || m.Mode == Metadata) && s.catalog != nil && m.Prompt != "" {
		start(s.searchFields)
	}
}

// bareMatcher is the matcher the job and file searches read for request q:
// m, or one without any qualifier when q has some (grammar.bareRequest).
func bareMatcher(m *matcher, q Request) *matcher {
	br, ok := m.g.bareRequest(q)
	if !ok {
		return m
	}
	b, err := compile(br)
	if err != nil {
		return m
	}
	b.g = m.g
	return &b
}

// collect publishes the ranked hits of one search, with note (the grammar's)
// first among the notes.
func (s *Session) collect(w work, note string, ch <-chan batch) {
	catalogRank := newRanked()
	otherRank := newRanked()
	notes := []string{}
	if note != "" {
		notes = append(notes, note)
	}
	if s.openNote != "" {
		notes = append(notes, s.openNote)
	}
	ticker := time.NewTicker(16 * time.Millisecond)
	defer ticker.Stop()
	dirty := false
	publish := func(done bool) {
		if w.ctx.Err() == nil {
			s.publish(Update{w.generation, mergeRanked(&catalogRank, &otherRank), strings.Join(notes, " · "), done})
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
			offerBatch(&catalogRank, &otherRank, b.hits)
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

func offerBatch(catalogRank, otherRank *ranked, hits []Hit) {
	for i := range hits {
		if hits[i].Key.Source == Catalog {
			catalogRank.offerLimit(&hits[i], resultLimit)
		} else {
			otherRank.offerLimit(&hits[i], resultLimit)
		}
	}
}

func mergeRanked(a, b *ranked) []Hit {
	if len(b.hits) == 0 {
		return a.sorted()
	}
	if len(a.hits) == 0 {
		return b.sorted()
	}
	sa, sb := a.sorted(), b.sorted()
	out := make([]Hit, 0, len(sa)+len(sb))
	i, j := 0, 0
	for i < len(sa) && j < len(sb) {
		if better(&sa[i], &sb[j]) <= 0 {
			out = append(out, sa[i])
			i++
		} else {
			out = append(out, sb[j])
			j++
		}
	}
	out = append(out, sa[i:]...)
	return append(out, sb[j:]...)
}
