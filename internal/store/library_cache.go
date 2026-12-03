package store

// maxCachedListings is the most workbook listings a Library keeps for
// CachedQueries; the least recently used goes first.
const maxCachedListings = 16

// listing is a cached Queries result.
type listing struct {
	queries   []Query
	truncated bool
	used      uint64 // cache.tick when last returned
}

// listingCache holds the CachedQueries listings of a Library. The zero
// value is empty and ready.
type listingCache struct {
	gen      uint64 // bumped by Invalidate
	tick     uint64
	listings map[string]*listing
}

// CachedQueries is Queries served from memory: a workbook's folder is read
// once, then again only after Invalidate. A failed read is not kept, so a
// passing error (too many open files, a network volume waking up) lasts
// one call. The slice is shared between callers, who must not modify it.
//
// The Library's own writes invalidate the cache; writes it cannot see
// (another program, a file the app trashes or saves elsewhere) need a call
// to Invalidate.
func (l *Library) CachedQueries(workbook string) ([]Query, bool, error) {
	l.mu.Lock()
	c := &l.cache
	c.tick++

	if e, ok := c.listings[workbook]; ok {
		e.used = c.tick
		l.mu.Unlock()

		return e.queries, e.truncated, nil
	}

	gen := c.gen
	l.mu.Unlock()

	qs, truncated, err := l.Queries(workbook)
	if err != nil {
		return nil, false, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	// A concurrent Invalidate wins: the listing may predate its write.
	if c.gen != gen {
		return qs, truncated, nil
	}

	if c.listings == nil {
		c.listings = map[string]*listing{}
	}

	if len(c.listings) >= maxCachedListings {
		c.evictOldest()
	}

	c.tick++
	c.listings[workbook] = &listing{queries: qs, truncated: truncated, used: c.tick}

	return qs, truncated, nil
}

// evictOldest drops the least recently used listing.
func (c *listingCache) evictOldest() {
	var (
		oldest string
		used   uint64
		found  bool
	)

	for k, e := range c.listings {
		if !found || e.used < used {
			oldest, used, found = k, e.used, true
		}
	}

	delete(c.listings, oldest)
}

// Invalidate forgets every cached listing (no I/O): the next
// CachedQueries reads the folder again.
func (l *Library) Invalidate() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.cache.gen++
	l.cache.listings = nil
}
