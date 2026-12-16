package results

import (
	"container/list"
	"sync"
	"time"
	"weak"
)

// lru is a least-recently-used cache bounded by an item count and a total
// cost. It evicts from the back while either bound is exceeded, but never
// below minItems entries.
//
// A standalone lru (b == nil) relies on its caller's lock. An lru that
// shares a budget is one shard of it: the budget's lock guards every
// shard, so the methods lock it themselves, and a put also evicts the
// least recently used entry of any shard while the budget's total is
// exceeded (again never below a shard's minItems).
//
// Values that implement refCounted (record chunks) are counted: the cache
// holds one reference per entry, released when the entry leaves (eviction,
// replacement, purge, release), and get and acquire hand the caller one
// more, which the caller releases after use.
type lru[K comparable, V any] struct {
	maxItems int
	maxCost  int64
	minItems int
	cost     int64
	ll       *list.List
	items    map[K]*list.Element

	b        *budget[K, V] // nil: standalone
	acct     *shardAcct    // the budget's view of this shard (shards only)
	released bool          // after release, puts are dropped
}

// shardAcct is what a budget knows of one shard without holding it: the
// budget keeps only a weak pointer to the shard, so an unreachable grid
// frees its cached data in the same GC as before budgets existed, and a
// cleanup then removes the shard's cost through its account. Once
// dropped, the account never counts toward the budget again, whatever
// the shard does afterwards.
type shardAcct struct {
	cost    int64
	entries int
	dropped bool
}

type lruEntry[K comparable, V any] struct {
	k    K
	v    V
	cost int64
	tick uint64 // budget clock at the last use (shared shards only)
}

func newLRU[K comparable, V any](maxItems int, maxCost int64, minItems int) *lru[K, V] {
	return &lru[K, V]{
		maxItems: maxItems, maxCost: maxCost, minItems: minItems,
		ll: list.New(), items: make(map[K]*list.Element),
	}
}

func (c *lru[K, V]) lock() {
	if c.b != nil {
		c.b.mu.Lock()
	}
}

func (c *lru[K, V]) unlock() {
	if c.b != nil {
		c.b.mu.Unlock()
	}
}

func (c *lru[K, V]) len() int { return c.ll.Len() }

// stats returns the cost and entry count.
func (c *lru[K, V]) stats() (cost int64, entries int) {
	c.lock()
	defer c.unlock()

	return c.cost, c.ll.Len()
}

// refCounted is a cached value holding a resource the cache must not drop
// while someone reads it (an Arrow record). retain and release are safe
// for concurrent use.
type refCounted interface {
	retain()
	release()
}

func retainValue[V any](v V) {
	if r, ok := any(v).(refCounted); ok {
		r.retain()
	}
}

func releaseValue[V any](v V) {
	if r, ok := any(v).(refCounted); ok {
		r.release()
	}
}

// get returns k's value and marks it most recently used. A refCounted
// value comes with a reference for the caller.
func (c *lru[K, V]) get(k K) (V, bool) {
	c.lock()
	defer c.unlock()

	if e, ok := c.items[k]; ok {
		c.ll.MoveToFront(e)
		c.stamp(entry[K, V](e))
		retainValue(entry[K, V](e).v)

		return entry[K, V](e).v, true
	}

	var zero V

	return zero, false
}

// peek returns k's value without marking it used. The value carries no
// reference (see refCounted): it must not be used to read a record chunk,
// which another grid may evict meanwhile; use acquire.
func (c *lru[K, V]) peek(k K) (V, bool) {
	c.lock()
	defer c.unlock()

	if e, ok := c.items[k]; ok {
		return entry[K, V](e).v, true
	}

	var zero V

	return zero, false
}

// acquire is peek for a refCounted value: it also hands the caller a
// reference, taken under the lock so an eviction cannot drop the value
// first.
func (c *lru[K, V]) acquire(k K) (V, bool) {
	c.lock()
	defer c.unlock()

	if e, ok := c.items[k]; ok {
		retainValue(entry[K, V](e).v)

		return entry[K, V](e).v, true
	}

	var zero V

	return zero, false
}

// entry unwraps a list element; only *lruEntry values are ever stored.
func entry[K comparable, V any](e *list.Element) *lruEntry[K, V] {
	en, _ := e.Value.(*lruEntry[K, V])

	return en
}

func (c *lru[K, V]) stamp(en *lruEntry[K, V]) {
	if c.b != nil {
		c.b.tick++
		en.tick = c.b.tick
	}
}

func (c *lru[K, V]) put(k K, v V, cost int64) {
	c.lock()
	defer c.unlock()

	if c.released {
		return
	}

	var en *lruEntry[K, V]

	retainValue(v)

	if e, ok := c.items[k]; ok {
		en = entry[K, V](e)
		releaseValue(en.v)
		c.addCost(cost - en.cost)
		en.v, en.cost = v, cost
		c.ll.MoveToFront(e)
	} else {
		en = &lruEntry[K, V]{k: k, v: v, cost: cost}
		c.items[k] = c.ll.PushFront(en)
		c.addCost(cost)

		if c.counted() {
			c.acct.entries++
			if c.ll.Len() == 1 {
				c.b.shards[c.acct] = weak.Make(c)
			}
		}
	}

	c.stamp(en)
	c.evictLocked()
}

// resize sets the cost of k's entry after its value v grew in place, and
// evicts as put does. It does nothing when k no longer holds v (evicted
// or replaced meanwhile) or after release. V must be comparable at run
// time (a pointer).
func (c *lru[K, V]) resize(k K, v V, cost int64) {
	c.lock()
	defer c.unlock()

	e, ok := c.items[k]
	if !ok || any(entry[K, V](e).v) != any(v) {
		return
	}

	en := entry[K, V](e)
	c.addCost(cost - en.cost)
	en.cost = cost
	c.evictLocked()
}

// evictLocked evicts while the shard's caps or the budget are exceeded
// (lock held).
func (c *lru[K, V]) evictLocked() {
	for (c.ll.Len() > c.maxItems || c.cost > c.maxCost) && c.ll.Len() > c.minItems {
		c.removeBack()
	}

	if c.b != nil {
		c.b.evict()
	}
}

// counted reports whether the shard's entries count toward its budget
// (lock held).
func (c *lru[K, V]) counted() bool { return c.b != nil && !c.acct.dropped }

func (c *lru[K, V]) addCost(d int64) {
	c.cost += d
	if c.counted() {
		c.b.cost += d
		c.acct.cost += d
	}
}

// removeBack evicts the least recently used entry (lock held).
func (c *lru[K, V]) removeBack() {
	old := c.ll.Back()
	en := entry[K, V](old)
	c.ll.Remove(old)
	delete(c.items, en.k)
	c.addCost(-en.cost)
	releaseValue(en.v)

	if c.counted() {
		c.acct.entries--
		if c.ll.Len() == 0 {
			delete(c.b.shards, c.acct)
		}
	}
}

// purge drops every entry.
func (c *lru[K, V]) purge() {
	c.lock()
	defer c.unlock()

	c.purgeLocked()
}

func (c *lru[K, V]) purgeLocked() {
	for c.ll.Len() > 0 {
		c.removeBack()
	}
}

// release drops every entry and every later put: the shard leaves its
// budget for good. It is idempotent.
func (c *lru[K, V]) release() {
	c.lock()
	defer c.unlock()

	c.purgeLocked()
	c.released = true
}

// budget bounds the total cost of the lru shards that share it, so all
// open grids together hold at most one budget of cached data. Evicting
// another grid's entry never affects rows that grid already handed out:
// rows are immutable once built, and a record chunk stays valid while its
// reader holds a reference (refCounted).
//
// Lock order: a grid's lock, then the budget's. The budget never calls
// back into a grid, so the reverse never happens.
type budget[K comparable, V any] struct {
	mu     sync.Mutex
	max    int64
	cost   int64
	tick   uint64                                 // use clock: global recency across shards
	shards map[*shardAcct]weak.Pointer[lru[K, V]] // shards holding entries
}

func newBudget[K comparable, V any](maxCost int64) *budget[K, V] {
	return &budget[K, V]{max: maxCost, shards: make(map[*shardAcct]weak.Pointer[lru[K, V]])}
}

// shard returns a new lru bounded by its own caps and by the budget.
func (b *budget[K, V]) shard(maxItems int, maxCost int64, minItems int) *lru[K, V] {
	c := newLRU[K, V](maxItems, maxCost, minItems)
	c.b, c.acct = b, &shardAcct{}

	return c
}

// drop removes the cost of a shard that was collected without release.
// The account stays dropped, so a late release or put of the same shard
// cannot subtract or add its cost again.
func (b *budget[K, V]) drop(acct *shardAcct) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.shards[acct]; ok {
		b.cost -= acct.cost
		delete(b.shards, acct)
	}

	acct.dropped = true
}

// evict removes the globally least recently used entries, among shards
// above their minimum, while the budget is exceeded (lock held). Each
// eviction scans the shards holding entries: one per open grid.
func (b *budget[K, V]) evict() {
	for b.cost > b.max {
		var victim *lru[K, V]

		var oldest uint64

		for _, wp := range b.shards {
			s := wp.Value()
			if s == nil || s.ll.Len() <= s.minItems {
				continue // collected (its cleanup drops it) or at its floor
			}

			if t := entry[K, V](s.ll.Back()).tick; victim == nil || t < oldest {
				victim, oldest = s, t
			}
		}

		if victim == nil {
			return
		}

		victim.removeBack()
	}
}

// totals returns the budget's cost and entry count over all shards.
func (b *budget[K, V]) totals() (cost int64, entries int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for acct := range b.shards {
		entries += acct.entries
	}

	return b.cost, entries
}

// Sizes, in bytes, used by the deterministic memory estimates (64-bit).
const (
	sliceHeader  = 24
	ifaceSize    = 16
	stringHeader = 16
	cellSize     = 24 // Cell{Kind, V}
)

// bytes is the memory a rendered row holds: its cells (with the unused
// ones of its line-0 slab) and line indexes,
// the column headers and the struct itself with its cache entry.
// Charge the payload too: the row can outlive the chunk it came from.
func (r *renderedRow) bytes() int64 {
	n, idx, payload := int64(r.slack), int64(0), int64(0)
	for i := range r.cols {
		n += int64(len(r.cols[i].cells))
		idx += int64(len(r.cols[i].lines))
		payload += r.cols[i].payload
	}

	return payload + cellSize*n + 4*idx + (2*sliceHeader+16)*int64(len(r.cols)) + 48
}

// rowsBytes estimates the heap a decoded chunk holds, from a deterministic
// walk of its values (allocator rounding is ignored).
func rowsBytes(rows [][]any) int64 {
	n := int64(sliceHeader * cap(rows))
	for _, r := range rows {
		n += valuesBytes(r)
	}

	return n
}

func valuesBytes(vs []any) int64 {
	n := int64(ifaceSize * cap(vs))
	for _, v := range vs {
		n += valueBytes(v)
	}

	return n
}

// valueBytes is the heap behind one boxed value, beyond its interface slot.
func valueBytes(v any) int64 {
	switch x := v.(type) {
	case nil, bool:
		return 0
	case int64, float64:
		return 8
	case string:
		return stringHeader + int64(len(x))
	case []byte:
		return sliceHeader + int64(cap(x))
	case time.Time:
		return 24
	case []any:
		return sliceHeader + valuesBytes(x)
	}

	return 16
}
