package results

import (
	"container/list"
	"time"
)

// lru is a least-recently-used cache bounded by an item count and a total
// cost (callers hold their own lock). It evicts from the back while either
// bound is exceeded, but never below minItems entries.
type lru[K comparable, V any] struct {
	maxItems int
	maxCost  int64
	minItems int
	cost     int64
	ll       *list.List
	items    map[K]*list.Element
}

type lruEntry[K comparable, V any] struct {
	k    K
	v    V
	cost int64
}

func newLRU[K comparable, V any](maxItems int, maxCost int64, minItems int) *lru[K, V] {
	return &lru[K, V]{
		maxItems: maxItems, maxCost: maxCost, minItems: minItems,
		ll: list.New(), items: make(map[K]*list.Element),
	}
}

func (c *lru[K, V]) len() int { return c.ll.Len() }

func (c *lru[K, V]) get(k K) (V, bool) {
	if e, ok := c.items[k]; ok {
		c.ll.MoveToFront(e)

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

func (c *lru[K, V]) put(k K, v V, cost int64) {
	if e, ok := c.items[k]; ok {
		en := entry[K, V](e)
		c.cost += cost - en.cost
		en.v, en.cost = v, cost
		c.ll.MoveToFront(e)
	} else {
		c.items[k] = c.ll.PushFront(&lruEntry[K, V]{k: k, v: v, cost: cost})
		c.cost += cost
	}

	for (c.ll.Len() > c.maxItems || c.cost > c.maxCost) && c.ll.Len() > c.minItems {
		old := c.ll.Back()
		en := entry[K, V](old)
		c.ll.Remove(old)
		delete(c.items, en.k)
		c.cost -= en.cost
	}
}

// Sizes, in bytes, used by the deterministic memory estimates (64-bit).
const (
	sliceHeader  = 24
	ifaceSize    = 16
	stringHeader = 16
	cellSize     = 24 // Cell{Kind, V}
)

// bytes is the memory a rendered row holds: its cells, the per-column
// slice headers and the struct itself with its cache entry.
func (r *renderedRow) bytes() int64 {
	n := int64(0)
	for _, c := range r.cells {
		n += int64(len(c))
	}

	return cellSize*n + sliceHeader*int64(len(r.cells)) + 48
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
