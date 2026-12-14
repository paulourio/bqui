package lineageview

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/dag"
)

// stmtList is one build's statements.
type stmtList = []lsp.StatementInfo

func TestPipelineIdleWithoutRequest(t *testing.T) {
	p := NewPipeline()
	stmts := docStmts(controlFlow...)

	if allocs := testing.AllocsPerRun(10, func() {
		if p.Run(context.Background(), stmts) != nil {
			t.Fatal("result without a request")
		}
	}); allocs != 0 {
		t.Errorf("%v allocations without a request", allocs)
	}

	if p.Runs() != 0 || p.Parsed() != 0 {
		t.Errorf("runs %d, parsed %d without a request", p.Runs(), p.Parsed())
	}
}

func TestPipelineRun(t *testing.T) {
	p := NewPipeline()
	m := FixedMetrics(1)

	sc := scene(t, twoStatements...)
	tab, win := &View{Mag: 1}, &View{Mag: 1}
	win.Toggle(sc, sc.Key(find(t, sc, "2 · SELECT")))

	p.SetRequest(&Request{Gen: 7, Doc: "a.sql", Dir: dag.LeftToRight, Metrics: m, Tab: tab.Clone(), Win: win.Clone()})

	res := p.Run(context.Background(), docStmts(twoStatements...))
	if res == nil || res.Err != nil || res.Gen != 7 || res.Doc != "a.sql" || res.Scene == nil {
		t.Fatalf("result %+v", res)
	}

	if res.Tab == nil || res.Win == nil {
		t.Fatal("a visible surface got no layout")
	}

	daily := find(t, res.Scene, "daily")
	if res.Tab.Visible(daily) || !res.Win.Visible(daily) {
		t.Errorf("CTE visible in tab %v, window %v; want only the window, which expanded its box",
			res.Tab.Visible(daily), res.Win.Visible(daily))
	}

	if p.Runs() != 1 || p.Parsed() == 0 || p.CacheStats().Entries == 0 {
		t.Errorf("runs %d, parsed %d, cache %+v", p.Runs(), p.Parsed(), p.CacheStats())
	}

	// The tab hidden: only the window is laid out.
	p.SetRequest(&Request{Gen: 8, Metrics: m, Win: win.Clone()})

	if res := p.Run(context.Background(), docStmts(twoStatements...)); res == nil || res.Tab != nil || res.Win == nil {
		t.Errorf("window-only result %+v", res)
	}

	// A cancelled context gives nothing.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if res := p.Run(ctx, docStmts(controlFlow...)); res != nil {
		t.Errorf("cancelled run gave %+v", res)
	}
}

// A request published while Run builds (a toggle, a direction) does not
// reach that Run: the result says so, and the main thread lays the new
// scene out again.
func TestPipelineRequestChangesDuringRun(t *testing.T) {
	p := NewPipeline()
	stmts := docStmts(append(genScript(8), twoStatements...)...)
	old := &Request{Gen: 1, Doc: "a", Dir: dag.LeftToRight, Metrics: FixedMetrics(1), Tab: &View{Mag: 1}}
	p.SetRequest(old)

	done := make(chan *Result)

	go func() { done <- p.Run(context.Background(), stmts) }()

	time.Sleep(2 * time.Millisecond)

	cur := &Request{Gen: 1, Doc: "a", Dir: dag.TopToBottom, Metrics: FixedMetrics(1), Tab: &View{Mag: 1}}
	p.SetRequest(cur)

	res := <-done
	if res == nil || res.Req != old {
		t.Fatalf("result %+v: want the request Run started with", res)
	}

	if !NeedsRelayout(res, cur) {
		t.Error("a result for a replaced request does not ask for a relayout")
	}

	if NeedsRelayout(res, old) || NeedsRelayout(res, nil) || NeedsRelayout(nil, cur) {
		t.Error("NeedsRelayout without a change")
	}

	// The relayout the main thread runs uses the current direction.
	lay, err := p.Relayout(res.Scene, cur.Tab, cur.Dir, cur.Names, cur.Metrics)
	if err != nil || lay.Dir != dag.TopToBottom {
		t.Errorf("relayout: %v, direction %v", err, lay.Dir)
	}
}

// A fetch that read its statements for one document builds nothing once
// the editor moved to another, even when both share a path.
func TestPipelineRunForStaleDocument(t *testing.T) {
	p := NewPipeline()
	stmts := docStmts(twoStatements...)
	old := &Request{Gen: 1, Doc: "untitled:1", Metrics: FixedMetrics(1), Tab: &View{Mag: 1}}
	p.SetRequest(old)
	p.SetRequest(&Request{Gen: 2, Doc: "untitled:2", Metrics: FixedMetrics(1), Tab: &View{Mag: 1}})

	if res := p.RunFor(context.Background(), old, stmts); res != nil || p.Runs() != 0 {
		t.Errorf("a stale fetch built for %q (runs %d)", res.Doc, p.Runs())
	}

	// The same document with a newer view still builds, with its request.
	same := &Request{Gen: 2, Doc: "untitled:2", Metrics: FixedMetrics(1), Tab: &View{Mag: 1}}
	if res := p.RunFor(context.Background(), same, stmts); res == nil || res.Req != same || res.Doc != "untitled:2" {
		t.Errorf("result %+v for the current document", res)
	}

	if p.RunFor(context.Background(), nil, stmts) != nil {
		t.Error("a nil request built")
	}
}

// Disable during a build drops its result and leaves no request, memo or
// cache behind.
func TestPipelineDisableDuringBuild(t *testing.T) {
	p := NewPipeline()
	p.SetRequest(&Request{Gen: 1, Metrics: FixedMetrics(1), Tab: &View{Mag: 1}})

	stmts := docStmts(genScript(8)...)
	done := make(chan *Result)

	go func() { done <- p.Run(context.Background(), stmts) }()

	time.Sleep(time.Millisecond)
	p.Disable()

	<-done // nil when Disable landed mid-build; either way nothing is kept

	if p.Request() != nil || p.CacheStats().Entries != 0 {
		t.Errorf("after Disable: request %v, cache %+v", p.Request(), p.CacheStats())
	}

	// The memo is gone: a new request parses every statement again.
	p.SetRequest(&Request{Gen: 2, Metrics: FixedMetrics(1), Tab: &View{Mag: 1}})

	before := p.Parsed()
	if res := p.Run(context.Background(), stmts); res == nil || res.Scene.G.Notes.Parsed != 8 || p.Parsed()-before != 8 {
		t.Errorf("rebuild after Disable parsed %d", p.Parsed()-before)
	}
}

// Disable after the build, while the scene or the layouts run, leaves no
// cache: a warm memo makes the build short, so the Disable lands there.
func TestPipelineDisableAfterBuild(t *testing.T) {
	stmts := docStmts(genScript(4)...)

	for trial, delay := range []time.Duration{0, 100 * time.Microsecond, 400 * time.Microsecond, 1600 * time.Microsecond} {
		for range 3 {
			p := NewPipeline()
			p.SetRequest(&Request{Gen: 1, Metrics: FixedMetrics(1), Tab: &View{Mag: 1}, Win: &View{Mag: 1}})

			if p.Run(context.Background(), stmts) == nil { // warm the memo
				t.Fatal("no warm result")
			}

			p.Drop()

			done := make(chan *Result)

			go func() { done <- p.Run(context.Background(), stmts) }()

			time.Sleep(delay)
			p.Disable()
			<-done

			if st := p.CacheStats(); st.Entries > 0 {
				t.Fatalf("delay %d (%v): Disable left a cache of %d orderings", trial, delay, st.Entries)
			}
		}
	}
}

// Drop does not wait for a layout holding the cache.
func TestPipelineDropDoesNotWait(t *testing.T) {
	p := NewPipeline()
	p.SetRequest(&Request{Gen: 1, Metrics: FixedMetrics(1)})

	sc := scene(t, twoStatements...)
	if _, err := p.Relayout(sc, &View{Mag: 1}, dag.LeftToRight, NameFull, FixedMetrics(1)); err != nil {
		t.Fatal(err)
	}

	box := p.cache.Load()
	box.mu.Lock() // a layout in progress
	defer box.mu.Unlock()

	done := make(chan struct{})

	go func() { p.Drop(); close(done) }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Drop waited for the running layout")
	}

	// With no request, a layout keeps no cache.
	p.SetRequest(nil)

	if _, err := p.Relayout(sc, &View{Mag: 1}, dag.LeftToRight, NameFull, FixedMetrics(1)); err != nil || p.cache.Load() != nil {
		t.Errorf("a layout without a request made a cache (%v)", err)
	}
}

func TestWorkerSingleFlight(t *testing.T) {
	var (
		mu      sync.Mutex
		applied []int
		posts   sync.WaitGroup
	)

	post := func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		fn()
		posts.Done()
	}

	w := NewWorker(post)

	var running, most, runs atomic.Int32

	release := make(chan struct{})

	for i := range 10 {
		w.Submit(func() func() {
			if n := running.Add(1); n > most.Load() {
				most.Store(n)
			}

			runs.Add(1)

			if i == 0 {
				<-release
			}

			running.Add(-1)
			posts.Add(1)

			return func() { applied = append(applied, i) }
		})
	}

	close(release)

	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(10 * time.Millisecond)
	posts.Wait()

	mu.Lock()
	defer mu.Unlock()

	if most.Load() != 1 || runs.Load() != 2 || len(applied) != 2 || applied[1] != 9 {
		t.Errorf("most %d at once, %d runs, applied %v; want 1, 2, [0 9]", most.Load(), runs.Load(), applied)
	}
}

func TestWorkerDropsStaleResults(t *testing.T) {
	applied := make(chan int, 2)
	w := NewWorker(func(fn func()) { fn() })
	started, release := make(chan struct{}), make(chan struct{})

	w.Submit(func() func() {
		close(started)
		<-release

		return func() { applied <- 1 }
	})
	<-started
	w.Bump()
	close(release)

	w.Submit(func() func() { return func() { applied <- 2 } })

	if got := <-applied; got != 2 {
		t.Errorf("applied %d, want only the job after Bump", got)
	}
}

func BenchmarkPipeline(b *testing.B) {
	m := FixedMetrics(1)
	typical := docStmts(controlFlow...)
	large := docStmts(genScript(40)...)
	edited := docStmts(append(genScript(39), genStatement(99, 10))...)

	run := func(b *testing.B, stmts func(i int) []stmtList) {
		p := NewPipeline()
		p.SetRequest(&Request{Gen: 1, Metrics: m, Tab: &View{Mag: 1}})

		i := 0
		for b.Loop() {
			for _, s := range stmts(i) {
				if res := p.Run(context.Background(), s); res == nil || res.Err != nil {
					b.Fatal("no result")
				}
			}
			i++
		}
	}

	b.Run("Typical", func(b *testing.B) { run(b, func(int) []stmtList { return []stmtList{typical} }) })
	b.Run("UnchangedL", func(b *testing.B) { run(b, func(int) []stmtList { return []stmtList{large} }) })
	b.Run("EditL", func(b *testing.B) {
		run(b, func(i int) []stmtList {
			if i%2 == 0 {
				return []stmtList{edited}
			}

			return []stmtList{large}
		})
	})
}

// TestWorkerKeepsJobSubmittedAfterBump: a job submitted after Bump, while another goroutine
// submits concurrently and a job runs, is applied, in every trial.
func TestWorkerKeepsJobSubmittedAfterBump(t *testing.T) {
	w := NewWorker(func(fn func()) { fn() })

	lost := 0
	const trials = 100
	for range trials {
		started := make(chan struct{})
		release := make(chan struct{})
		holderDone := make(chan struct{})
		w.Submit(func() func() {
			close(started)
			<-release
			close(holderDone)
			return nil
		})
		<-started

		var postBumpApplied atomic.Bool
		postDone := make(chan struct{})
		var closeOnce sync.Once
		markApplied := func() {
			postBumpApplied.Store(true)
			closeOnce.Do(func() { close(postDone) })
		}
		var wg sync.WaitGroup
		wg.Add(2)
		ready := make(chan struct{})

		go func() {
			defer wg.Done()
			<-ready
			w.Submit(func() func() {
				return markApplied
			})
		}()

		go func() {
			defer wg.Done()
			<-ready
			w.Bump()
			w.Submit(func() func() {
				return markApplied
			})
		}()

		close(ready)
		wg.Wait()
		close(release)
		<-holderDone

		// A sentinel job after the others marks the queue drained.
		drained := make(chan struct{})
		select {
		case <-postDone:
		case <-time.After(10 * time.Millisecond):
		}
		w.Submit(func() func() {
			return func() { close(drained) }
		})
		<-drained

		if !postBumpApplied.Load() {
			lost++
		}
	}

	if lost > 0 {
		t.Fatalf("Worker lost %d/%d jobs submitted AFTER Bump() due to unlocked epoch load in Submit()", lost, trials)
	}
}
