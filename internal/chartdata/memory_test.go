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
	for p.shown.Rows.MemoryCut {
		more, freed := p.t.CanChartMore(p.shown)
		if !more {
			select {
			case <-freed:
				continue
			case <-stop:
				return rebuilds
			}
		}

		p.shown.Release()

		if err := p.t.Extend(context.Background()); err != nil {
			t.Error(err)

			return rebuilds
		}

		p.build(t)
		rebuilds++
	}

	return rebuilds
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

	if more, _ := p.t.CanChartMore(p.shown); more {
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

// TestCanChartMoreHandsTheWakeup: the channel CanChartMore returns is
// taken before it reads the budget, so a release right after a false
// answer still wakes the waiter.
func TestCanChartMoreHandsTheWakeup(t *testing.T) {
	const rows = 5 * blockRows

	for range 100 {
		a, c, _, _ := twoTables(t, rows, fullPair(t, rows)-1)

		more, freed := c.CanChartMore(nil)
		if more || !c.MemoryCut() {
			t.Fatalf("cut %v, can chart more %v", c.MemoryCut(), more)
		}

		a.Release() // between the answer and the wait

		select {
		case <-freed:
		case <-time.After(5 * time.Second):
			t.Fatal("a release after the answer did not wake the waiter")
		}

		if more, _ := c.CanChartMore(nil); !more {
			t.Fatal("no room after the other table's release")
		}

		extend(t, c)

		if c.Rows() != rows || c.MemoryCut() {
			t.Fatalf("after: %d rows, cut %v", c.Rows(), c.MemoryCut())
		}

		c.Release()
	}
}

// TestCanChartMoreCountsTheShownChart: a catch-up releases the shown
// chart before it builds, so its memory counts as free. The table was
// read for a bar chart; the user switched to a line, whose points need
// more than the table's room. The budget is set to exactly the next
// block's need (control) and one byte under.
func TestCanChartMoreCountsTheShownChart(t *testing.T) {
	b := privateBudget()
	g := numberGrid(1_000_000)
	tb := newTableIn(b, g.Grid, resolved(t, Picks{Kind: Bar, X: "x", Y: []string{"y"}}, g.Grid))
	extend(t, tb)

	other := b.newHold()
	other.reserve(b.available() - 100_000)

	line := resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid)

	c, err := Build(t.Context(), tb, line, Options{Loaded: 1_000_000, Complete: true})
	if err != nil || c.Rows.Charted >= tb.Rows() || !c.Rows.MemoryCut {
		t.Fatalf("charted %d of %d, cut %v (%v)", c.Rows.Charted, tb.Rows(), c.Rows.MemoryCut, err)
	}

	next := min(c.Rows.Charted+blockRows, tb.Rows())
	need := tb.need(next, tb.groupsFor(next), c.Kind, c.X.Class, c.agg)

	for _, short := range []int64{0, 1} {
		other.resize(other.reserved() + b.available() - (need - c.mem.reserved() - tb.roomHeld - short))

		if more, _ := tb.CanChartMore(c); more != (short == 0) {
			t.Fatalf("short by %d: CanChartMore = %v", short, more)
		}
	}
}

// TestCanChartMoreEitherWay: the table is cut by memory with more rows
// loaded, and its chart charts fewer rows than it holds. With room for
// the chart's next block but not for the table's, a catch-up still
// charts more, so CanChartMore says yes.
func TestCanChartMoreEitherWay(t *testing.T) {
	b := privateBudget()
	g := numberGrid(1_000_000)
	tb := newTableIn(b, g.Grid, resolved(t, Picks{Kind: Bar, X: "x", Y: []string{"y"}}, g.Grid))

	other := b.newHold()
	other.reserve(b.max - 10<<20)
	extend(t, tb)

	if !tb.MemoryCut() || tb.Rows() >= 1_000_000 {
		t.Fatalf("table: %d rows, cut %v", tb.Rows(), tb.MemoryCut())
	}

	line := resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid)

	c, err := Build(t.Context(), tb, line, Options{Loaded: 1_000_000, Complete: true})
	if err != nil || c.Rows.Charted >= tb.Rows() {
		t.Fatalf("charted %d of %d (%v)", c.Rows.Charted, tb.Rows(), err)
	}

	next := min(c.Rows.Charted+blockRows, tb.Rows())
	need := tb.need(next, tb.groupsFor(next), c.Kind, c.X.Class, c.agg)
	other.resize(other.reserved() + b.available() - (need - c.mem.reserved() - tb.roomHeld))

	if table := tb.blockCost + max(tb.room(tb.Rows()+blockRows)-tb.roomHeld, 0); b.available()+c.mem.reserved() >= table {
		t.Fatalf("set-up: room for the table's next block too (%d ≥ %d)", b.available()+c.mem.reserved(), table)
	}

	if more, _ := tb.CanChartMore(c); !more {
		t.Fatal("room to chart the next block, but CanChartMore says no")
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
