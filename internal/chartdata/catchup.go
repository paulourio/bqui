package chartdata

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sort"
)

// minGainBytes is the least chart memory a catch-up must add, unless it
// makes the chart whole: smaller gains are not worth a rebuild.
const minGainBytes = 4 << 20

// CatchUp is a catch-up rebuild the chart budget already holds the room
// for: CanChartMore reserved it, so no other pane can count the same
// bytes. Run it with Build, or give its room back with Cancel. Its table
// owns it: Table.Release, a newer CanChartMore and an Extend outside the
// catch-up cancel it, so an abandoned catch-up never keeps its room past
// its table. A catch-up dropped while its table lives is cancelled when
// collected, with a warning: that is a missing Cancel.
type CatchUp struct {
	t     *Table
	shown *Chart
	room  *hold // the extra room reserved for the gain
	rows  int64 // rows the catch-up charts
	done  bool
}

// Rows is how many rows the catch-up will chart (more than the shown
// chart does).
func (cu *CatchUp) Rows() int64 { return cu.rows }

// errCatchUpUsed reports a catch-up built or cancelled already.
var errCatchUpUsed = errors.New("chartdata: the catch-up was used already")

// Build runs the catch-up: it takes over the shown chart's memory and the
// room CanChartMore reserved, extends the table and builds r (the shown
// chart's picks) into them. The shown chart's memory moves to the new
// chart without returning to the budget, so a catch-up neither wakes
// other panes nor frees memory for them. The shown chart must not be
// hovered from here on (keep only its lines until the swap); releasing
// it afterwards is a no-op. Off the main thread, like Extend and Build.
func (cu *CatchUp) Build(ctx context.Context, r Resolved, o Options) (*Chart, error) {
	if cu.done || !cu.t.pending.CompareAndSwap(cu.room, nil) {
		return nil, errCatchUpUsed // used, cancelled, or superseded
	}

	cu.done = true
	t := cu.t

	var lent int64 // the shown chart's memory, lent to the build

	if cu.shown != nil && cu.shown.mem != nil {
		lent = cu.shown.mem.reserved()
		cu.shown.mem.move(t.mem, lent)
		t.spare += lent
	}

	n := cu.room.reserved()
	cu.room.move(t.mem, n)
	cu.room.drop()
	t.spare += n

	c, err := cu.extendAndBuild(ctx, r, o)
	if err != nil {
		cu.giveBack(lent)

		return nil, err
	}

	if cu.shown != nil && cu.shown.mem != nil {
		cu.shown.mem.drop() // holds nothing now: returns nothing, wakes no one
	}

	t.returnSpare()

	return c, nil
}

func (cu *CatchUp) extendAndBuild(ctx context.Context, r Resolved, o Options) (*Chart, error) {
	if err := cu.t.extend(ctx); err != nil {
		return nil, err
	}

	return Build(ctx, cu.t, r, o)
}

// giveBack returns the lent memory to the shown chart after a failed
// build: the chart stays on screen, so its memory stays counted. What
// the table spent of it on rows is counted again over the budget's top
// until the pane drops one of them.
func (cu *CatchUp) giveBack(lent int64) {
	t := cu.t

	if cu.shown != nil && cu.shown.mem != nil && lent > 0 {
		back := min(t.spare, lent)
		t.mem.move(cu.shown.mem, back)
		t.spare -= back

		if back < lent {
			cu.shown.mem.resize(lent)
		}
	}

	t.returnSpare()
}

// Cancel gives the catch-up's reserved room back to the budget. It is
// idempotent.
func (cu *CatchUp) Cancel() {
	if !cu.done {
		cu.done = true
		cu.t.pending.CompareAndSwap(cu.room, nil)
		cu.room.drop()
	}
}

// cancelPending drops the room of t's outstanding catch-up, if any. Safe
// from any goroutine.
func (t *Table) cancelPending() {
	if h := t.pending.Swap(nil); h != nil {
		h.drop()
	}
}

// leakedCatchUp is the GC backstop of a catch-up dropped without Build
// or Cancel.
func leakedCatchUp(h *hold) {
	if h.reserved() > 0 {
		slog.Default().Warn("chartdata: a catch-up was dropped without Cancel; its room returns now", "bytes", h.reserved())
	}

	h.drop()
}

// blocks is the number of row blocks t holds.
func (t *Table) blocks() int64 { return (t.n + blockMask) / blockRows }

// returnSpare gives the catch-up memory the build did not use back to the
// budget.
func (t *Table) returnSpare() {
	if t.spare > 0 {
		t.mem.resize(t.mem.reserved() - t.spare)
		t.spare = 0
	}
}

// CanChartMore offers a catch-up rebuild for c, the chart built from t
// and shown now (nil for none), and returns the channel to wait on when
// it offers none.
//
// A catch-up is offered only when it gains enough: more rows than c
// charts, and at least max(1/16 of c's rows, the rows 4 MiB of chart
// memory holds), unless it makes the chart whole (every row loaded, up
// to Cap). Counting c's memory as the catch-up's own (Build takes it
// over), it reserves the rest of what the gain needs now, so two panes
// never count the same free bytes and a catch-up never gives fewer rows
// than c.
//
// The channel is taken before the budget is read and is closed by the
// next return of chart memory to the budget, so a release that happens
// after the answer always wakes the waiter.
//
// The catch-up loop for a chart cut by memory (RowCount.MemoryCut), on
// the worker that owns t:
//
//	for shown.Rows.MemoryCut {
//		cu, freed := t.CanChartMore(shown)
//		if cu == nil {
//			<-freed // or the pane's stop signal
//			continue
//		}
//		c, err := cu.Build(ctx, r, o) // hover pauses; keep shown's lines
//		shown = swap(c)               // no Release of the old one needed
//	}
//
// O(log rows) need estimates plus the budget's lock.
func (t *Table) CanChartMore(c *Chart) (*CatchUp, <-chan struct{}) {
	b := t.mem.b
	t.cancelPending() // a newer question supersedes the last offer
	freed := b.freedChan()

	if t.released.Load() || t.limit == 0 || c == nil {
		return nil, freed
	}

	own := int64(0)
	if c.mem != nil {
		own = c.mem.reserved()
	}

	rows, extra := t.catchUpTarget(c, b.available()+own)
	if rows <= c.Rows.Charted || !t.worthIt(c, rows) {
		return nil, freed
	}

	cu := &CatchUp{t: t, shown: c, room: b.newHold(), rows: rows}
	if !cu.room.reserve(max(extra-own, 0)) {
		return nil, freed // another pane took the room meanwhile
	}

	t.pending.Store(cu.room)
	runtime.AddCleanup(cu, leakedCatchUp, cu.room)

	if t.released.Load() { // released meanwhile: Release may have missed it
		t.cancelPending()

		return nil, freed
	}

	return cu, freed
}

// catchUpTarget is the most rows a catch-up of c can chart with free
// bytes beside what t holds, and the bytes it needs beyond t's room.
func (t *Table) catchUpTarget(c *Chart, free int64) (rows, extra int64) {
	loaded, _, _ := t.g.Size()
	top := min(loaded, t.limit)

	need := func(m int64) int64 { return t.need(m, t.groupsFor(m), c.Kind, c.X.Class, c.agg) }

	// Extending: read up to n′ rows (whole blocks, or every loaded row),
	// reserving their blocks and room, then chart them all.
	ext := func(n2 int64) int64 {
		blocks := (n2+blockMask)/blockRows - t.blocks()
		room := max(t.room(n2), t.roomHeld)

		return blocks*t.blockCost + room - t.roomHeld + max(need(n2)-room, 0)
	}

	if t.n < top {
		steps := (top - t.n + blockMask) / blockRows
		k := int64(sort.Search(int(steps), func(k int) bool {
			return ext(min(t.n+int64(k+1)*blockRows, top)) > free
		}))

		if k > 0 {
			n2 := min(t.n+k*blockRows, top)

			return n2, ext(n2)
		}
	}

	// Charting more of the rows held.
	m := int64(sort.Search(int(t.n), func(k int) bool { return need(int64(k)+1) > t.roomHeld+free }))

	return m, max(need(m)-t.roomHeld, 0)
}

// worthIt reports whether charting rows instead of c's is a gain worth a
// rebuild.
func (t *Table) worthIt(c *Chart, rows int64) bool {
	loaded, _, _ := t.g.Size()
	if rows >= min(loaded, t.limit) {
		return true // whole
	}

	n := max(c.Rows.Charted, 1)
	perRow := (t.blockCost + t.need(n+blockRows, t.groupsFor(n+blockRows), c.Kind, c.X.Class, c.agg) -
		t.need(n, t.groupsFor(n), c.Kind, c.X.Class, c.agg)) / blockRows

	return rows-c.Rows.Charted >= max(c.Rows.Charted/16, minGainBytes/max(perRow, 1))
}
