package lineageview

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// Request says what the visible surfaces need: the document, the
// direction, the fonts and each visible surface's view (copies, so the
// build goroutine never reads the main thread's state). A nil view is a
// surface that is not visible.
type Request struct {
	Gen      uint64
	Doc      string
	Dir      dag.Dir
	Metrics  Metrics
	Tab, Win *View
}

// Durations time one Run's stages.
type Durations struct{ Build, Scene, Layout time.Duration }

// Result is one Run's output, for the main thread to apply.
type Result struct {
	Gen uint64
	Doc string
	// Req is the request Run laid the result out for. The main thread may
	// have published another since (a toggle, a direction, a rescale
	// while the build ran): see NeedsRelayout.
	Req      *Request
	Scene    *Scene
	Tab, Win *dag.Layout // nil for a surface that is not visible
	Err      error
	Dur      Durations
}

// Pipeline builds and lays out lineage off the main thread. Run is called
// by the Workbooks tables fetch (one goroutine at a time) after each
// diagnostics push; it does nothing while no surface is visible. Relayout
// serves expand/collapse, direction and rescale through a Worker, with
// the kept Scene and no rebuild. Safe for concurrent use.
type Pipeline struct {
	b     lineage.Builder
	req   atomic.Pointer[Request]
	epoch atomic.Uint64 // bumped by Disable: results started before drop
	runs  atomic.Int64  // builds started
	parse atomic.Int64  // statements parsed, summed over builds

	mu    sync.Mutex // guards cache
	cache *dag.Cache
	now   func() time.Time
}

// NewPipeline makes an idle pipeline.
func NewPipeline() *Pipeline { return &Pipeline{now: time.Now} }

// SetRequest sets what the next Run builds; nil (nothing visible) makes
// Run a no-op. Any goroutine.
func (p *Pipeline) SetRequest(r *Request) { p.req.Store(r) }

// Request is the current request, nil when nothing is visible.
func (p *Pipeline) Request() *Request { return p.req.Load() }

// Run builds the graph of stmts for the current request and lays it out
// for each visible surface. It returns nil when there is no request, when
// ctx ends, or when Disable ran meanwhile. A lineage error comes back in
// Result.Err; it never fails the caller's own work.
func (p *Pipeline) Run(ctx context.Context, stmts []lsp.StatementInfo) *Result {
	r := p.req.Load()
	if r == nil {
		return nil
	}

	epoch := p.epoch.Load()
	p.runs.Add(1)

	t0 := time.Now()

	g, err := p.b.Build(ctx, stmts)
	if ctx.Err() != nil || p.epoch.Load() != epoch {
		return nil
	}

	res := &Result{Gen: r.Gen, Doc: r.Doc, Req: r}
	res.Dur.Build = time.Since(t0)

	if err != nil {
		res.Err = err

		return res
	}

	p.parse.Add(int64(g.Notes.Parsed))

	t1 := time.Now()

	sc, err := NewScene(g, p.now(), r.Gen)
	if err != nil {
		res.Err = err

		return res
	}

	res.Scene = sc
	res.Dur.Scene = time.Since(t1)
	t2 := time.Now()

	for _, s := range []struct {
		v   *View
		out **dag.Layout
	}{{r.Tab, &res.Tab}, {r.Win, &res.Win}} {
		if s.v == nil {
			continue
		}

		lay, err := p.Relayout(sc, s.v, r.Dir, r.Metrics)
		if err != nil {
			res.Err = err

			return res
		}

		*s.out = &lay
	}

	res.Dur.Layout = time.Since(t2)

	if p.epoch.Load() != epoch {
		return nil
	}

	return res
}

// NeedsRelayout reports whether res was laid out for an older request
// than cur: the view, the direction or the fonts changed while it was
// built, so the scene must be laid out again before it is right.
func NeedsRelayout(res *Result, cur *Request) bool {
	return res != nil && cur != nil && res.Req != cur
}

// Relayout lays sc out for view v, through the shared ordering cache.
// Any goroutine.
func (p *Pipeline) Relayout(sc *Scene, v *View, dir dag.Dir, m Metrics) (dag.Layout, error) {
	in := Input(sc, v, dir, m)

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cache == nil {
		p.cache = dag.NewCache()
	}

	return sc.D.Layout(in, p.cache)
}

// Drop forgets the layout cache (nothing visible; the memo stays).
func (p *Pipeline) Drop() {
	p.mu.Lock()
	p.cache = nil
	p.mu.Unlock()
}

// Disable forgets everything (lineage switched off): the request, the
// builder's memo and the cache. A Run in flight returns nil. It never
// waits for that Run.
func (p *Pipeline) Disable() {
	p.req.Store(nil)
	p.epoch.Add(1)
	p.b.Reset()
	p.Drop()
}

// Runs counts the builds started (smoke and profile checks).
func (p *Pipeline) Runs() int64 { return p.runs.Load() }

// Parsed counts the statements parsed over every build (smoke and
// profile checks).
func (p *Pipeline) Parsed() int64 { return p.parse.Load() }

// CacheStats reports the layout cache, zero when there is none.
func (p *Pipeline) CacheStats() dag.CacheStats {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cache == nil {
		return dag.CacheStats{}
	}

	return p.cache.Stats()
}
