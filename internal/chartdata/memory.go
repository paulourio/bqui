package chartdata

import "sync"

// memBudget is chart memory shared by every table, build and chart of
// the process. Memory is reserved before it is allocated and returned
// when it is freed, so the reserved total bounds the live chart heap;
// nothing waits for memory: a request the budget cannot grant reads or
// charts fewer rows instead.
type memBudget struct {
	mu    sync.Mutex
	max   int64
	used  int64
	freed chan struct{} // closed when memory returns; nil until asked for
}

// freedChan is closed the next time memory returns to b.
func (b *memBudget) freedChan() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.freed == nil {
		b.freed = make(chan struct{})
	}

	return b.freed
}

// returned wakes the waiters of freedChan (lock held).
func (b *memBudget) returned() {
	if b.freed != nil {
		close(b.freed)
		b.freed = nil
	}
}

// MemoryFreed returns a channel that is closed the next time chart
// memory returns to the process budget: a table, chart or build released
// or shrunk. Ask again after it fires; one channel serves every waiter,
// so waiting costs nothing per waiter and nothing queues. A chart cut by
// memory (RowCount.MemoryCut) waits on it, then asks Table.CanChartMore.
func MemoryFreed() <-chan struct{} { return chartMemory.freedChan() }

// chartMemory is the process-wide budget of MaxChartBytes.
var chartMemory = &memBudget{max: MaxChartBytes}

// inUse is the memory reserved now.
func (b *memBudget) inUse() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.used
}

// available is the memory not reserved now.
func (b *memBudget) available() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()

	return max(b.max-b.used, 0)
}

// hold is one owner's reservation: a table, a build, or a chart.
// Dropping it twice is harmless, so an explicit Release and the GC
// cleanup of an owner dropped without Release can both run.
type hold struct {
	b       *memBudget
	bytes   int64 // guarded by b.mu
	dropped bool  // guarded by b.mu
}

func (b *memBudget) newHold() *hold { return &hold{b: b} }

// reserve adds bytes to h when at least room more bytes would stay free
// after it (room for what the owner will need next); false, and nothing
// reserved, when the budget is short or h was dropped.
func (h *hold) reserve(bytes, room int64) bool {
	b := h.b

	b.mu.Lock()
	defer b.mu.Unlock()

	if h.dropped || bytes < 0 || b.max-b.used < bytes+max(room, 0) {
		return false
	}

	b.used += bytes
	h.bytes += bytes

	return true
}

// resize sets h to bytes, returning or adding the difference whatever the
// budget holds: a build's estimate settling to what it made. A dropped
// hold stays empty.
func (h *hold) resize(bytes int64) {
	b := h.b

	b.mu.Lock()
	defer b.mu.Unlock()

	if h.dropped {
		return
	}

	if bytes < h.bytes {
		b.returned()
	}

	b.used += bytes - h.bytes
	h.bytes = bytes
}

// reserved is the bytes h holds.
func (h *hold) reserved() int64 {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()

	return h.bytes
}

// drop returns h's bytes to the budget.
func (h *hold) drop() {
	b := h.b

	b.mu.Lock()
	defer b.mu.Unlock()

	if h.dropped {
		return
	}

	h.dropped = true
	b.used -= h.bytes

	if h.bytes > 0 {
		b.returned()
	}

	h.bytes = 0
}
