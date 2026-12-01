package app

import (
	"log/slog"
	"sync"
	"time"
)

// MetadataCache holds fetched object metadata (tables, datasets,
// routines, models) by key for TTL, with at most Max entries. Each Put
// first drops the expired entries, then the oldest while the cache is
// full, so a long session that visits many objects keeps Max of them
// and refetches the others. It is safe for concurrent use.
type MetadataCache struct {
	ttl time.Duration
	max int
	now func() time.Time

	mu      sync.Mutex
	entries map[string]metaEntry
}

type metaEntry struct {
	v  any
	at time.Time
}

// NewMetadataCache returns an empty cache whose entries expire after ttl
// and that holds at most maxEntries (at least 1).
func NewMetadataCache(ttl time.Duration, maxEntries int) *MetadataCache {
	return &MetadataCache{ttl: ttl, max: max(maxEntries, 1), now: time.Now, entries: make(map[string]metaEntry)}
}

// Get returns the value stored under key, unless it is missing or
// older than the TTL.
func (c *MetadataCache) Get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.entries[key]
	if !ok || c.now().Sub(e.at) > c.ttl {
		return nil, false
	}

	return e.v, true
}

// Put stores v under key. It drops the expired entries, then, when the
// cache is still full, the oldest ones (logged at debug level: the cost
// is a refetch).
func (c *MetadataCache) Put(key string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()

	for k, e := range c.entries {
		if now.Sub(e.at) > c.ttl {
			delete(c.entries, k)
		}
	}

	delete(c.entries, key) // a refresh does not count against the cap

	for len(c.entries) >= c.max {
		oldest, first := "", true

		for k, e := range c.entries {
			if first || e.at.Before(c.entries[oldest].at) {
				oldest, first = k, false
			}
		}

		delete(c.entries, oldest)
		slog.Default().Debug("metadata cache full: dropped the oldest entry", "key", oldest, "max", c.max)
	}

	c.entries[key] = metaEntry{v: v, at: now}
}

// Delete drops the entry stored under key, if any (a refresh).
func (c *MetadataCache) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.entries, key)
}

// Clear drops every entry (a refresh of all metadata).
func (c *MetadataCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	clear(c.entries)
}

// Len returns how many entries the cache holds, expired ones included.
func (c *MetadataCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.entries)
}
