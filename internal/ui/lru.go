package ui

import "slices"

// lru keeps at most max values by key, dropping the least recently used
// first; evict (nil: none) gets each value dropped, put over, or
// cleared. It is not safe for concurrent use: the UI uses it on the main
// thread.
type lru[V any] struct {
	max   int
	keys  []string // least recently used first
	vals  map[string]V
	evict func(V)
}

func newLRU[V any](maxEntries int, evict func(V)) lru[V] {
	return lru[V]{max: max(maxEntries, 1), vals: make(map[string]V), evict: evict}
}

// get returns key's value and marks it the most recently used.
func (c *lru[V]) get(key string) (V, bool) {
	v, ok := c.vals[key]
	if ok {
		c.touch(key)
	}

	return v, ok
}

// peek returns key's value without marking it used (the zero V if none).
func (c *lru[V]) peek(key string) V { return c.vals[key] }

// put stores v under key, the most recently used, dropping the least
// recently used value when the cache is full.
func (c *lru[V]) put(key string, v V) {
	if _, ok := c.vals[key]; ok {
		c.drop(key)
	}

	for len(c.keys) >= c.max {
		c.drop(c.keys[0])
	}

	c.vals[key] = v
	c.keys = append(c.keys, key)
}

// drop removes key, if held.
func (c *lru[V]) drop(key string) {
	v, ok := c.vals[key]
	if !ok {
		return
	}

	delete(c.vals, key)
	c.keys = slices.DeleteFunc(c.keys, func(k string) bool { return k == key })

	if c.evict != nil {
		c.evict(v)
	}
}

// dropWhere removes every key match accepts.
func (c *lru[V]) dropWhere(match func(key string) bool) {
	for _, k := range slices.Clone(c.keys) {
		if match(k) {
			c.drop(k)
		}
	}
}

// clear drops every value.
func (c *lru[V]) clear() {
	for len(c.keys) > 0 {
		c.drop(c.keys[0])
	}
}

func (c *lru[V]) touch(key string) {
	i := slices.Index(c.keys, key)
	c.keys = append(slices.Delete(c.keys, i, i+1), key)
}
