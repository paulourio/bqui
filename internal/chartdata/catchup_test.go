package chartdata

import (
	"context"
	"runtime"
	"testing"
	"time"
)

// offer is a cut pane's catch-up offer with the budget made free, so the
// offer reserves room.
func offer(t *testing.T) (*memBudget, *pane, *CatchUp) {
	t.Helper()

	b := privateBudget()
	p, other := cutPane(t, b, 40<<20)
	other.drop()

	cu, _ := p.t.CanChartMore(p.shown)
	if cu == nil || cu.room.reserved() == 0 {
		t.Fatal("no catch-up offered with the budget free")
	}

	return b, p, cu
}

// TestAbandonedCatchUpEndsWithItsTable: a catch-up left without Build or
// Cancel returns its room when its table is released, at once (no GC).
func TestAbandonedCatchUpEndsWithItsTable(t *testing.T) {
	b, p, cu := offer(t)

	p.t.Release()
	p.shown.Release()

	if b.inUse() != 0 {
		t.Fatalf("budget holds %d after the table and chart were released", b.inUse())
	}

	if _, err := cu.Build(t.Context(), p.r, Options{}); err == nil {
		t.Fatal("a catch-up of a released table built")
	}

	runtime.KeepAlive(cu) // not collected: the release alone returned the room
}

// TestNewerOfferAndExtendSupersede: a newer CanChartMore or an Extend
// outside the catch-up cancels the outstanding offer and returns its room.
func TestNewerOfferAndExtendSupersede(t *testing.T) {
	b, p, cu := offer(t)
	room, before := cu.room.reserved(), b.inUse()

	next, _ := p.t.CanChartMore(p.shown)
	if next == nil || cu.room.reserved() != 0 || b.inUse() != before-room+next.room.reserved() {
		t.Fatalf("budget %d after a newer offer (was %d, old room %d)", b.inUse(), before, room)
	}

	if _, err := cu.Build(t.Context(), p.r, Options{}); err == nil {
		t.Fatal("a superseded catch-up built")
	}

	if err := p.t.Extend(t.Context()); err != nil {
		t.Fatal(err)
	}

	if next.room.reserved() != 0 {
		t.Fatalf("offer room %d after an Extend outside it", next.room.reserved())
	}

	if _, err := next.Build(t.Context(), p.r, Options{}); err == nil {
		t.Fatal("a catch-up superseded by Extend built")
	}
}

// TestDroppedCatchUpBackstop: a catch-up dropped while its table lives
// returns its room when collected (the backstop; it logs a warning).
func TestDroppedCatchUpBackstop(t *testing.T) {
	b, p, cu := offer(t)
	want := b.inUse() - cu.room.reserved()
	cu = nil //nolint:wastedassign // drop the only reference

	for range 50 {
		runtime.GC()

		if b.inUse() == want {
			break
		}

		time.Sleep(10 * time.Millisecond)
	}

	if b.inUse() != want {
		t.Fatalf("budget %d after GC, want %d", b.inUse(), want)
	}

	runtime.KeepAlive(p)
}

// TestFailedCatchUpKeepsTheShownChart: a catch-up whose build fails (ctx
// cancelled) leaves the shown chart's memory with it and returns only
// the room it reserved.
func TestFailedCatchUpKeepsTheShownChart(t *testing.T) {
	b, p, cu := offer(t)
	shownBytes, before, room := p.shown.mem.reserved(), b.inUse(), cu.room.reserved()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := cu.Build(ctx, p.r, Options{Loaded: MaxRows, Complete: true}); err == nil {
		t.Fatal("a cancelled catch-up built")
	}

	if p.shown.mem.reserved() != shownBytes || b.inUse() != before-room {
		t.Fatalf("shown chart holds %d (was %d); budget %d, want %d", p.shown.mem.reserved(), shownBytes, b.inUse(), before-room)
	}

	// Control: a catch-up that builds takes the shown chart's memory over.
	cu, _ = p.t.CanChartMore(p.shown)

	c, err := cu.Build(t.Context(), p.r, Options{Loaded: MaxRows, Complete: true})
	if err != nil || p.shown.mem.reserved() != 0 || c.Rows.Charted != MaxRows {
		t.Fatalf("catch-up: %v; shown holds %d", err, p.shown.mem.reserved())
	}
}
