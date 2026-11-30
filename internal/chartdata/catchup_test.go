package chartdata

import (
	"context"
	"math"
	"math/rand/v2"
	"runtime"
	"strconv"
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

// TestInt64BandsSortExactly: INT64 X past 2^53 sorts exactly both ways,
// also on inputs large enough that ties in float64 would reorder.
func TestInt64BandsSortExactly(t *testing.T) {
	big := int64(1) << 53

	var rows [][]any
	for _, k := range rand.Perm(900) {
		rows = append(rows, []any{big + int64(k), 1.0})
	}

	rows = append(rows, []any{int64(math.MaxInt64), 1.0}, []any{int64(math.MaxInt64 - 1), 1.0})
	g := memGrid(fields("x:INT64", "v:FLOAT64"), rows)

	for _, o := range []Order{XAsc, XDesc} {
		c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"v"}, Order: o})
		if len(c.Groups) != 902 {
			t.Fatalf("%v: %d groups", o, len(c.Groups))
		}

		for i, gr := range c.Groups {
			k := i
			if o == XDesc {
				k = 901 - i
			}

			want := big + int64(k)

			switch k {
			case 900:
				want = math.MaxInt64 - 1
			case 901:
				want = math.MaxInt64
			}

			if got := digitsOnly(gr.Label); got != strconv.FormatInt(want, 10) {
				t.Fatalf("%v: group %d is %s, want %d", o, i, gr.Label, want)
			}
		}
	}
}

func digitsOnly(s string) string {
	out := []rune{}

	for _, r := range s {
		if r >= '0' && r <= '9' {
			out = append(out, r)
		}
	}

	return string(out)
}

// TestFormatXOfLargeInt64: a line over INT64 X past 2^53 sits on a float
// axis, so its hover header says "≈"; smaller values stay exact.
func TestFormatXOfLargeInt64(t *testing.T) {
	g := memGrid(fields("x:INT64", "v:FLOAT64"), [][]any{{int64(1)<<53 + 1, 1.0}, {int64(12345), 2.0}})
	c := build(t, g, Picks{X: "x", Y: []string{"v"}})

	if got := c.FormatX(c.Series[0].Points[1].X); got != "≈9,007,199,254,740,990" {
		t.Fatalf("FormatX past 2^53 = %q", got)
	}

	if got := c.FormatX(12345); got != "12,345" {
		t.Fatalf("FormatX(12345) = %q", got)
	}
}
