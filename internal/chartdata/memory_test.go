package chartdata

import (
	"slices"
	"testing"
	"time"
)

// TestChartCatchesUpAfterMemoryFreed: the old chart of a re-run is shown
// while the new one builds, so the new one is cut by memory; once the old
// one is released, the pane catches up as MemoryFreed and CanChartMore
// tell it to (releasing the shown chart before each catch-up build),
// until the chart is whole.
func TestChartCatchesUpAfterMemoryFreed(t *testing.T) {
	b := privateBudget()
	g1, p := lineGrid(4)
	old, t1 := buildIn(t, b, g1.Grid, p)
	t1.Release() // the run was replaced; its chart still shows

	g2, _ := lineGrid(4)
	r := resolved(t, p, g2.Grid)
	t2 := newTableIn(b, g2.Grid, r)
	extend(t, t2)

	build := func() *Chart {
		c, err := Build(t.Context(), t2, r, Options{Loaded: MaxRows, Complete: true})
		if err != nil {
			t.Fatal(err)
		}

		return c
	}

	shown := build()
	if !shown.Rows.MemoryCut || shown.Rows.Charted >= MaxRows {
		t.Fatalf("new chart: %d rows, memory cut %v", shown.Rows.Charted, shown.Rows.MemoryCut)
	}

	freed := b.freedChan()

	// Control: nothing was freed yet, and there is no room for more.
	select {
	case <-freed:
		t.Fatal("freed before any release")
	default:
	}

	if t2.CanChartMore(shown) {
		t.Fatal("room to chart more before the old chart is released")
	}

	// Control for the catch-up rule: building while the cut chart is
	// still held charts no more than it.
	if again := build(); again.Rows.Charted > shown.Rows.Charted {
		t.Fatalf("a build beside the shown chart charted %d > %d", again.Rows.Charted, shown.Rows.Charted)
	} else {
		again.Release()
	}

	freed = b.freedChan() // the control's build and release fired the last one

	old.Release() // swapped out
	old = shown

	rebuilds := 0

	for ; rebuilds < 10; rebuilds++ {
		select {
		case <-freed:
		default:
			t.Fatalf("rebuild %d: no MemoryFreed after a release", rebuilds)
		}

		freed = b.freedChan()

		if !t2.CanChartMore(old) {
			break
		}

		old.Release() // keep drawing its lines; hover pauses
		extend(t, t2)

		shown = build()
		old = shown
	}

	hasRows := slices.ContainsFunc(shown.Notes, func(n Note) bool { return n.Kind == NoteRows })
	if shown.Rows.Charted != MaxRows || shown.Rows.MemoryCut || hasRows {
		t.Fatalf("after %d rebuilds: %d rows, memory cut %v, notes %v", rebuilds, shown.Rows.Charted, shown.Rows.MemoryCut, shown.Notes)
	}

	if t2.CanChartMore(shown) {
		t.Fatal("a whole chart can chart more")
	}

	t.Logf("whole after %d rebuilds", rebuilds)
	shown.Release()
	t2.Release()
}

func TestMemoryFreedFiresOnRelease(t *testing.T) {
	freed := MemoryFreed()

	g := numberGrid(10)
	tb := NewTable(g.Grid, resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid))
	extend(t, tb)

	select {
	case <-freed:
		t.Fatal("fired before a release")
	default:
	}

	tb.Release()

	select {
	case <-freed:
	case <-time.After(5 * time.Second):
		t.Fatal("no MemoryFreed after a release")
	}

	if again := MemoryFreed(); again == freed {
		t.Fatal("the fired channel is handed out again")
	}
}

// TestCanChartMoreCountsTheShownChart: a catch-up releases the shown
// chart before it builds, so its memory counts as free; the budget is
// set to exactly the next block's need (control) and one byte under.
func TestCanChartMoreCountsTheShownChart(t *testing.T) {
	b := privateBudget()
	g := numberGrid(100_000)
	r := resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid)
	tb := newTableIn(b, g.Grid, r)
	extend(t, tb)

	other := b.newHold()
	other.reserve(b.available()-1_000_000, 0)

	c, err := Build(t.Context(), tb, r, Options{Loaded: 100_000, Complete: true})
	if err != nil || c.Rows.Charted >= tb.Rows() {
		t.Fatalf("charted %d of %d (%v)", c.Rows.Charted, tb.Rows(), err)
	}

	next := min(c.Rows.Charted+blockRows, tb.Rows())
	need := tb.need(next, tb.groupsFor(next), c.Kind, c.X.Class, c.agg)

	for _, short := range []int64{0, 1} {
		other.resize(other.reserved() + b.available() - (need - c.mem.reserved() - short))

		if got := tb.CanChartMore(c); got != (short == 0) {
			t.Fatalf("short by %d: CanChartMore = %v", short, got)
		}
	}
}

// TestTableCutByMemoryCatchesUp: a table cut while another held the
// budget reads on once it is free.
func TestTableCutByMemoryCatchesUp(t *testing.T) {
	const rows = 5 * blockRows

	a, c, _, _ := twoTables(t, rows, fullPair(t, rows)-1)
	if !c.MemoryCut() || c.CanChartMore(nil) {
		t.Fatalf("cut %v, can chart more %v", c.MemoryCut(), c.CanChartMore(nil))
	}

	a.Release()

	if !c.CanChartMore(nil) {
		t.Fatal("no room after the other table's release")
	}

	extend(t, c)

	if c.Rows() != rows || c.MemoryCut() || c.CanChartMore(nil) {
		t.Fatalf("after: %d rows, cut %v", c.Rows(), c.MemoryCut())
	}
}
