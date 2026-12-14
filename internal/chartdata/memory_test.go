package chartdata

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

// pane is a chart view's worker as D runs it: one table, the shown
// chart, and the catch-up loop of CanChartMore's doc.
type pane struct {
	t     *Table
	r     Resolved
	shown *Chart

	mu       sync.Mutex
	catchUps int  // catch-up builds run
	shrank   int  // swaps that lowered the rows charted
	idle     bool // the catch-up loop waits for freed memory, or ended
}

func (p *pane) build(t *testing.T) {
	c, err := Build(context.Background(), p.t, p.r, Options{Loaded: MaxRows, Complete: true})
	if err != nil {
		t.Error(err)

		return
	}

	p.shown = c
}

// catchUp runs the catch-up loop until the chart is whole or stop.
func (p *pane) catchUp(t *testing.T, stop <-chan struct{}) (rebuilds int) {
	defer p.setIdle(true)

	for p.shown.Rows.MemoryCut {
		cu, freed := p.t.CanChartMore(p.shown)
		if cu == nil {
			p.setIdle(true)

			select {
			case <-freed:
				p.setIdle(false)

				continue
			case <-stop:
				return rebuilds
			}
		}

		c, err := cu.Build(context.Background(), p.r, Options{Loaded: MaxRows, Complete: true})
		if err != nil {
			t.Error(err)

			return rebuilds
		}

		p.mu.Lock()
		if c.Rows.Charted < p.shown.Rows.Charted {
			p.shrank++
		}

		p.shown = c
		p.catchUps++
		p.mu.Unlock()

		rebuilds++
	}

	return rebuilds
}

func (p *pane) setIdle(idle bool) {
	p.mu.Lock()
	p.idle = idle
	p.mu.Unlock()
}

// waitIdle waits until every pane's catch-up loop waits for freed memory
// or has ended, with no catch-up run between two consecutive polls, so a
// loop that is still gaining is never taken for settled. It fails after
// five seconds.
func waitIdle(t *testing.T, ps []*pane) {
	t.Helper()

	// snapshot is the catch-up counts, or nil while a loop is busy.
	snapshot := func() []int {
		counts := make([]int, len(ps))

		for i, p := range ps {
			p.mu.Lock()
			idle, n := p.idle, p.catchUps
			p.mu.Unlock()

			if !idle {
				return nil
			}

			counts[i] = n
		}

		return counts
	}

	deadline := time.Now().Add(5 * time.Second)

	var last []int

	for time.Now().Before(deadline) {
		cur := snapshot()
		if cur != nil && last != nil && slices.Equal(cur, last) {
			return
		}

		last = cur

		time.Sleep(20 * time.Millisecond)
	}

	t.Fatal("the catch-up loops did not settle in 5 s")
}

func (p *pane) state() (rows int64, catchUps, shrank int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.shown.Rows.Charted, p.catchUps, p.shrank
}

func newPane(t *testing.T, b *memBudget) *pane {
	g, p := lineGrid(4)
	r := resolved(t, p, g.Grid)

	return &pane{t: newTableIn(b, g.Grid, r), r: r}
}

// TestChartCatchesUpAfterMemoryFreed: the old chart of a re-run is shown
// while the new one loads, so the new one is cut by memory; once the old
// one is released, the catch-up loop makes it whole.
func TestChartCatchesUpAfterMemoryFreed(t *testing.T) {
	b := privateBudget()
	old := newPane(t, b)
	extend(t, old.t)
	old.build(t)
	old.t.Release() // the run was replaced; its chart still shows

	p := newPane(t, b)
	extend(t, p.t)
	p.build(t)

	if !p.shown.Rows.MemoryCut || p.shown.Rows.Charted >= MaxRows {
		t.Fatalf("new chart: %d rows, memory cut %v", p.shown.Rows.Charted, p.shown.Rows.MemoryCut)
	}

	// Control for the catch-up rule: a build beside the shown cut chart
	// charts no more than it.
	before := p.shown
	p.build(t)

	if p.shown.Rows.Charted > before.Rows.Charted {
		t.Fatalf("a build beside the shown chart charted %d > %d", p.shown.Rows.Charted, before.Rows.Charted)
	}

	p.shown.Release()
	p.shown = before

	old.shown.Release() // swapped out

	rebuilds := p.catchUp(t, nil)

	hasRows := slices.ContainsFunc(p.shown.Notes, func(n Note) bool { return n.Kind == NoteRows })
	if p.shown.Rows.Charted != MaxRows || p.shown.Rows.MemoryCut || hasRows {
		t.Fatalf("after %d rebuilds: %d rows, memory cut %v, notes %v", rebuilds, p.shown.Rows.Charted, p.shown.Rows.MemoryCut, p.shown.Notes)
	}

	if cu, _ := p.t.CanChartMore(p.shown); cu != nil {
		t.Fatal("a whole chart can chart more")
	}

	t.Logf("whole after %d rebuilds", rebuilds)
	p.shown.Release()
	p.t.Release()
}

// TestPanesShareTheBudget: two panes (two windows) extend and build at
// the same time on one budget. Each reserves the room to chart what it
// read, so both chart rows; once one closes, the other catches up to a
// whole chart (run with -race).
func TestPanesShareTheBudget(t *testing.T) {
	for round := range 3 {
		b := privateBudget()
		ps := []*pane{newPane(t, b), newPane(t, b)}

		var wg sync.WaitGroup

		for _, p := range ps {
			wg.Go(func() {
				extend(t, p.t)
				p.build(t)
			})
		}

		wg.Wait()

		for i, p := range ps {
			if p.shown.Rows.Charted == 0 || p.shown.Rows.Charted != p.t.Rows() {
				t.Fatalf("round %d, pane %d: charted %d of the %d rows read", round, i, p.shown.Rows.Charted, p.t.Rows())
			}
		}

		if b.inUse() > b.max {
			t.Fatalf("budget %d over %d", b.inUse(), b.max)
		}

		// Both panes wait; the first window closes; the second catches up.
		stop := make(chan struct{})
		done := make(chan int, 1)

		go func() { done <- ps[1].catchUp(t, stop) }()

		ps[0].shown.Release()
		ps[0].t.Release()

		select {
		case n := <-done:
			if ps[1].shown.Rows.Charted != MaxRows {
				t.Fatalf("round %d: survivor at %d rows after %d catch-ups", round, ps[1].shown.Rows.Charted, n)
			}
		case <-time.After(30 * time.Second):
			close(stop)
			t.Fatalf("round %d: no catch-up after the other window closed", round)
		}

		ps[1].shown.Release()
		ps[1].t.Release()
	}
}

// TestBuildTakesTheTableRoom: room reserved while reading is the build's,
// so a build charts every row read although others took the rest.
func TestBuildTakesTheTableRoom(t *testing.T) {
	b := privateBudget()
	g := numberGrid(100_000)
	r := resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid)
	tb := newTableIn(b, g.Grid, r)
	extend(t, tb)

	// The room covers the rows of every block reserved.
	if want := tb.room((tb.Rows() + blockMask) / blockRows * blockRows); tb.roomHeld != want {
		t.Fatalf("room held %d, want %d", tb.roomHeld, want)
	}

	other := b.newHold()
	other.reserve(b.available())

	c, err := Build(t.Context(), tb, r, Options{Loaded: 100_000, Complete: true})
	if err != nil || c.Rows.Charted != tb.Rows() || c.Rows.MemoryCut || b.inUse() > b.max {
		t.Fatalf("charted %d of %d, cut %v, budget %d of %d (%v)", c.Rows.Charted, tb.Rows(), c.Rows.MemoryCut, b.inUse(), b.max, err)
	}
}

// cutPane is a pane of a 4-Y line over 1M rows, built while other holds
// all but free bytes of b, so its chart is cut by memory.
func cutPane(t *testing.T, b *memBudget, free int64) (*pane, *hold) {
	t.Helper()

	other := b.newHold()
	if !other.reserve(b.available() - free) {
		t.Fatal("cannot take the budget")
	}

	p := newPane(t, b)
	extend(t, p.t)
	p.build(t)

	if !p.shown.Rows.MemoryCut || p.shown.Rows.Charted == 0 {
		t.Fatalf("pane: %d rows, cut %v", p.shown.Rows.Charted, p.shown.Rows.MemoryCut)
	}

	return p, other
}

// TestCatchUpOffersOnlyWorthwhileGains: with room for a gain below
// max(1/16 of the rows, 4 MiB) no catch-up is offered; with room for the
// whole chart one is, it reserves its room, and it gives every row
// without lowering the rows on the way.
func TestCatchUpOffersOnlyWorthwhileGains(t *testing.T) {
	b := privateBudget()
	p, other := cutPane(t, b, 40<<20)
	shown := p.shown.Rows.Charted

	// Free 2 MiB: some rows could be added, but fewer than the minimum
	// gain (the rule, not the room, says no).
	other.resize(other.reserved() + b.available() - 2<<20)

	if rows, _ := p.t.catchUpTarget(p.shown, b.available()+p.shown.mem.reserved()); rows <= shown || rows-shown >= shown/16 {
		t.Fatalf("set-up: 2 MiB would chart %d rows beside %d", rows, shown)
	}

	cu, freed := p.t.CanChartMore(p.shown)
	if cu != nil {
		t.Fatalf("offered %d rows for a %d-row chart with 2 MiB free", cu.Rows(), shown)
	}

	// Control: the same check with room enough to finish.
	other.drop()

	select {
	case <-freed:
	default:
		t.Fatal("no wakeup after the other holder's release")
	}

	cu, _ = p.t.CanChartMore(p.shown)
	if cu == nil || cu.Rows() <= shown {
		t.Fatal("no catch-up offered with the budget free")
	}

	// The shown chart's memory counts as the catch-up's own: with free
	// memory of exactly what it reserved beyond that, the whole chart is
	// still offered.
	extra := cu.room.reserved()
	cu.Cancel()

	exact := b.newHold()
	exact.reserve(b.available() - extra)

	if cu, _ = p.t.CanChartMore(p.shown); cu == nil || cu.Rows() != MaxRows {
		t.Fatalf("free = the catch-up's extra %d: offered %v", extra, cu)
	}

	cu.Cancel()
	exact.drop()

	cu, _ = p.t.CanChartMore(p.shown)
	if cu == nil {
		t.Fatal("no catch-up after the cancel")
	}

	used := b.inUse()
	if cu.room.reserved() == 0 || used <= p.t.Bytes()+p.shown.mem.reserved() {
		t.Fatalf("the catch-up reserved nothing (budget %d)", used)
	}

	c, err := cu.Build(t.Context(), p.r, Options{Loaded: MaxRows, Complete: true})
	if err != nil || c.Rows.Charted < cu.Rows() || c.Rows.Charted != MaxRows || b.inUse() > b.max {
		t.Fatalf("catch-up charted %d (offered %d): %v; budget %d", c.Rows.Charted, cu.Rows(), err, b.inUse())
	}

	if p.shown.mem.reserved() != 0 {
		t.Fatal("the shown chart kept its memory after the catch-up took it over")
	}

	if _, err := cu.Build(t.Context(), p.r, Options{}); err == nil {
		t.Fatal("a catch-up built twice")
	}
}

// TestCatchUpsDoNotShareRoom: two cut panes look at the same free
// memory; the first catch-up reserves it, so the second is not offered
// the same bytes.
func TestCatchUpsDoNotShareRoom(t *testing.T) {
	b := privateBudget()
	other := b.newHold()
	other.reserve(b.available() - 60<<20)

	a, c := newPane(t, b), newPane(t, b)
	for _, p := range []*pane{a, c} {
		extend(t, p.t)
		p.build(t)
	}

	if !a.shown.Rows.MemoryCut || !c.shown.Rows.MemoryCut {
		t.Fatalf("panes not cut: %d and %d rows", a.shown.Rows.Charted, c.shown.Rows.Charted)
	}

	other.resize(other.reserved() + b.available() - 30<<20) // room for one gain

	first, _ := a.t.CanChartMore(a.shown)
	if first == nil {
		t.Fatal("no catch-up offered with 30 MiB free")
	}

	if second, _ := c.t.CanChartMore(c.shown); second != nil {
		t.Fatalf("both catch-ups count the same bytes: %d and %d rows offered", first.Rows(), second.Rows())
	}

	// Control: cancelled, the room is free for the second pane again.
	first.Cancel()

	if second, _ := c.t.CanChartMore(c.shown); second == nil {
		t.Fatal("the room of a cancelled catch-up did not return")
	}
}

// TestHandOverWakesNoOne: moving a hold's bytes to another and dropping
// the empty hold returns nothing to the budget and closes no channel.
func TestHandOverWakesNoOne(t *testing.T) {
	b := privateBudget()
	from, to := b.newHold(), b.newHold()
	from.reserve(1 << 20)

	freed := b.freedChan()

	from.move(to, from.reserved())
	from.drop()

	select {
	case <-freed:
		t.Fatal("a hand-over woke the waiters")
	default:
	}

	if b.inUse() != 1<<20 || to.reserved() != 1<<20 {
		t.Fatalf("budget %d, receiver %d", b.inUse(), to.reserved())
	}

	to.drop() // control: a real release wakes them

	select {
	case <-freed:
	default:
		t.Fatal("a release did not wake the waiters")
	}
}

// TestCatchUpsSettleUnderContention: two panes in two windows, each a
// 4-Y line over 1M rows on the real budget, run the catch-up loop at the
// same time. Each catch-up must gain at least 1/16 of the rows (or 4 MiB,
// or finish), so a pane makes at most catchUpBound of them while both
// are open; no swap ever lowers the rows; once one window closes, the
// other is whole after at most 2 more (run with -race).
func TestCatchUpsSettleUnderContention(t *testing.T) {
	const catchUpBound = 8

	if used := chartMemory.inUse(); used != 0 {
		t.Fatalf("chart memory in use before the test: %d", used)
	}

	ps := []*pane{newPane(t, chartMemory), newPane(t, chartMemory)}

	var wg sync.WaitGroup

	for _, p := range ps {
		wg.Go(func() {
			extend(t, p.t)
			p.build(t)
		})
	}

	wg.Wait()

	stops := []chan struct{}{make(chan struct{}), make(chan struct{})}
	done := []chan int{make(chan int, 1), make(chan int, 1)}

	for i, p := range ps {
		go func() { done[i] <- p.catchUp(t, stops[i]) }()
	}

	waitIdle(t, ps) // both open, contending until neither can gain

	var during [2]int

	for i, p := range ps {
		rows, n, shrank := p.state()
		during[i] = n
		t.Logf("pane %d: %d rows after %d catch-ups while both are open", i, rows, n)

		if n > catchUpBound || shrank > 0 {
			t.Errorf("pane %d: %d catch-ups (bound %d), %d lowered the rows", i, n, catchUpBound, shrank)
		}
	}

	// The first window closes: its loop stops, its memory returns.
	close(stops[0])
	<-done[0]

	ps[0].shown.Release()
	ps[0].t.Release()

	select {
	case <-done[1]:
	case <-time.After(30 * time.Second):
		close(stops[1])
		t.Fatal("the survivor did not become whole")
	}

	rows, n, shrank := ps[1].state()
	if rows != MaxRows || n-during[1] > 2 || shrank > 0 {
		t.Fatalf("survivor: %d rows after %d more catch-ups, %d lowered the rows", rows, n-during[1], shrank)
	}

	ps[1].shown.Release()
	ps[1].t.Release()
}
