package dag

import "sync"

// Cache caps.
const (
	MaxCacheEntries = 256     // cached level orderings
	MaxCacheInts    = 1 << 16 // int32 values held by all cached orderings (256 KiB)
)

// Cache keeps level orderings between Layout calls, the expensive part of
// a layout. A level's ordering depends only on its members' keys, its
// lifted edges and its Lanes flag, never on direction, sizes, spacing or
// whether member groups are collapsed, so a direction switch, a new
// interface size or a collapsed box hits every entry, and an edit inside
// one group misses only that group.
//
// Entries are keyed by the group's Key and a 64-bit FNV-1a hash of the
// level's content, guarded by its member and edge counts: a false hit
// needs a hash collision. Entries never go stale, since a changed level
// gets another key; the least recently used entry goes first when
// MaxCacheEntries or MaxCacheInts would be crossed.
//
// A Cache is safe for concurrent use. Layout output never depends on
// whether a lookup hit.
type Cache struct {
	mu    sync.Mutex
	index map[cacheKey]int32 // slot in ents
	ents  []cacheEnt
	head  int32 // most recently used, -1 when empty
	tail  int32 // least recently used
	free  int32 // head of the free slot list, through next
	ints  int
	stats CacheStats
}

// CacheStats counts a Cache's traffic and holdings.
type CacheStats struct {
	Hits, Misses, Evictions int
	Entries                 int // orderings held
	Ints                    int // int32 values held
}

type cacheKey struct{ group, topo uint64 }

type cacheEnt struct {
	key         cacheKey
	k, e        int32 // collision guard: member and level-edge counts
	lay, lstart []int32
	crossings   int
	prev, next  int32
}

// NewCache returns an empty cache.
func NewCache() *Cache {
	return &Cache{index: make(map[cacheKey]int32), head: -1, tail: -1, free: -1}
}

// Stats returns the cache's counters.
func (c *Cache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	s := c.stats
	s.Entries, s.Ints = len(c.index), c.ints

	return s
}

// get copies a cached ordering into o's buffers.
func (c *Cache) get(key cacheKey, k, e int, o *orderer) (ordering, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	i, ok := c.index[key]
	if !ok || int(c.ents[i].k) != k || int(c.ents[i].e) != e {
		c.stats.Misses++

		return ordering{}, false
	}

	c.stats.Hits++
	c.unlink(i)
	c.pushFront(i)

	ent := &c.ents[i]
	lay, ls := o.lay[:len(ent.lay)], o.lstart[:len(ent.lstart)]
	copy(lay, ent.lay)
	copy(ls, ent.lstart)

	return ordering{lay: lay, lstart: ls, crossings: ent.crossings}, true
}

// put stores a copy of ord, evicting least recently used entries first.
func (c *Cache) put(key cacheKey, k, e int, ord ordering) {
	need := len(ord.lay) + len(ord.lstart)
	if need > MaxCacheInts {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if i, ok := c.index[key]; ok {
		if int(c.ents[i].k) == k && int(c.ents[i].e) == e {
			return // another goroutine got there first
		}

		c.drop(i) // a level with the same key and other counts: replace it
	}

	for len(c.index) == MaxCacheEntries || c.ints+need > MaxCacheInts {
		c.evict()
	}

	i := c.free
	if i >= 0 {
		c.free = c.ents[i].next
	} else {
		i = i32(len(c.ents))
		c.ents = append(c.ents, cacheEnt{})
	}

	ent := &c.ents[i]
	ent.key, ent.k, ent.e, ent.crossings = key, i32(k), i32(e), ord.crossings
	ent.lay = append(ent.lay[:0], ord.lay...)
	ent.lstart = append(ent.lstart[:0], ord.lstart...)
	c.ints += need
	c.index[key] = i
	c.pushFront(i)
}

// evict drops the least recently used entry and keeps its slot for reuse.
// Its buffers go, so that MaxCacheInts bounds the memory held.
func (c *Cache) evict() {
	c.drop(c.tail)
	c.stats.Evictions++
}

// drop removes entry i and frees its slot and buffers.
func (c *Cache) drop(i int32) {
	ent := &c.ents[i]
	c.unlink(i)
	delete(c.index, ent.key)
	c.ints -= len(ent.lay) + len(ent.lstart)
	ent.lay, ent.lstart = nil, nil
	ent.next, c.free = c.free, i
}

func (c *Cache) unlink(i int32) {
	ent := &c.ents[i]

	if ent.prev >= 0 {
		c.ents[ent.prev].next = ent.next
	} else {
		c.head = ent.next
	}

	if ent.next >= 0 {
		c.ents[ent.next].prev = ent.prev
	} else {
		c.tail = ent.prev
	}
}

func (c *Cache) pushFront(i int32) {
	ent := &c.ents[i]
	ent.prev, ent.next = -1, c.head

	if c.head >= 0 {
		c.ents[c.head].prev = i
	} else {
		c.tail = i
	}

	c.head = i
}

// FNV-1a, 64 bits.
const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

// mix folds the 8 little-endian bytes of v into h.
func mix(h, v uint64) uint64 {
	for range 8 {
		h ^= v & 0xff
		h *= fnvPrime
		v >>= 8
	}

	return h
}

// hashLevels computes each slot's topology hash: its flags, member count,
// member keys, level-edge count and local edge pairs, in order.
func (g *Graph) hashLevels() {
	g.hash = make([]uint64, g.n+1)

	for s := range g.n + 1 {
		h := uint64(fnvOffset)
		if s < g.n {
			h = mix(h, uint64(g.flags[s]))
		}

		kids, edges := g.kidsOf(s), g.edgesOf(s)
		h = mix(h, uint64(len(kids)))

		for _, k := range kids {
			h = mix(h, g.key[k])
			// Tight moves members, so it is part of the level's topology.
			h = mix(h, uint64(g.flags[k]&Tight))
		}

		h = mix(h, uint64(len(edges)/2))
		for _, v := range edges {
			h = mix(h, uint64(v)) //nolint:gosec // local member indices are in [0, MaxNodes)
		}

		g.hash[s] = h
	}
}

// cacheKeyOf is slot s's key in a Cache.
func (g *Graph) cacheKeyOf(s int32) cacheKey {
	key := cacheKey{topo: g.hash[s]}
	if s < g.n {
		key.group = g.key[s]
	}

	return key
}
