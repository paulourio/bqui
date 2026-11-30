package chartdata

import "sync"

// memBudget is chart memory shared by every table and chart of the
// process. A table reserves its rows before it reads them and gets fewer
// when others hold the budget; nothing waits for memory.
type memBudget struct {
	mu   sync.Mutex
	max  int64
	used int64
}

// chartMemory is the process-wide budget of MaxBuildBytes.
var chartMemory = &memBudget{max: MaxBuildBytes}

// inUse is the memory reserved now.
func (b *memBudget) inUse() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.used
}

// lease is one table's reservation, shared by the charts built from it
// (their points are part of the table's per-row cost). It returns to the
// budget when its last hold is dropped. Guarded by b.mu.
type lease struct {
	b     *memBudget
	bytes int64
	holds int
}

// hold is one owner's reference to a lease: a table, or a chart built
// from it. Dropping it twice is harmless, so an explicit Release and the
// GC cleanup of an owner dropped without Release can both run.
type hold struct {
	l       *lease
	dropped bool // guarded by l.b.mu
}

func (b *memBudget) newHold() *hold {
	return &hold{l: &lease{b: b, holds: 1}}
}

// share is a new hold on h's lease.
func (h *hold) share() *hold {
	b := h.l.b

	b.mu.Lock()
	defer b.mu.Unlock()

	if h.dropped {
		return &hold{l: h.l, dropped: true}
	}

	h.l.holds++

	return &hold{l: h.l}
}

// grow reserves up to n units of unit bytes and returns how many it got:
// fewer, or none, when the budget is short or h was dropped.
func (h *hold) grow(unit, n int64) int64 {
	b := h.l.b

	b.mu.Lock()
	defer b.mu.Unlock()

	if h.dropped || unit <= 0 || n <= 0 {
		return 0
	}

	n = min(n, (b.max-b.used)/unit)
	if n <= 0 {
		return 0
	}

	b.used += n * unit
	h.l.bytes += n * unit

	return n
}

// shrink returns bytes of h's lease to the budget.
func (h *hold) shrink(bytes int64) {
	b := h.l.b

	b.mu.Lock()
	defer b.mu.Unlock()

	if h.dropped {
		return
	}

	bytes = min(bytes, h.l.bytes)
	b.used -= bytes
	h.l.bytes -= bytes
}

// reserved is the bytes of h's lease.
func (h *hold) reserved() int64 {
	h.l.b.mu.Lock()
	defer h.l.b.mu.Unlock()

	return h.l.bytes
}

// drop releases h; the last hold of a lease returns its bytes.
func (h *hold) drop() {
	b := h.l.b

	b.mu.Lock()
	defer b.mu.Unlock()

	if h.dropped {
		return
	}

	h.dropped = true

	if h.l.holds--; h.l.holds == 0 {
		b.used -= h.l.bytes
		h.l.bytes = 0
	}
}
