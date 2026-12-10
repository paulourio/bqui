package store

import (
	"os"
	"strings"
	"time"
)

// maxCachedListings is the most folder listings a Library keeps for
// CachedQueries; the least recently used goes first.
const maxCachedListings = 16

// listing is a cached Queries result.
type listing struct {
	queries   []Query
	truncated bool
	modified  time.Time // the folder's, taken before the read
	treeMod   time.Time // tree.json's mtime (zero when absent)
	used      uint64    // cache.tick when last returned
}

// listingCache holds the CachedQueries listings of a Library. The zero
// value is empty and ready.
type listingCache struct {
	gen      uint64 // bumped by Invalidate
	tick     uint64
	listings map[string]*listing
}

// CachedQueries is Queries served from memory, without Query.Modified
// (left zero): a folder is read once, then again when its modification time or
// <anchor>/.bqlang/bqui/tree.json's modification time moves, or after Invalidate.
func (l *Library) CachedQueries(workbook string) ([]Query, bool, error) {
	if err := ValidRelDir(workbook); err != nil {
		return nil, false, err
	}

	key := cleanSlashRel(strings.TrimSpace(workbook))
	dir := l.dirOf(key)

	// Before the read: a write between this stat and the read leaves an
	// older time with the listing, which the next call then rereads.
	info, statErr := os.Stat(dir)

	var treeMod time.Time
	if a := l.AnchorStore(); a != nil {
		if ti, terr := os.Stat(a.TreePath()); terr == nil {
			treeMod = ti.ModTime()
		}
	}

	l.mu.Lock()
	c := &l.cache
	c.tick++

	if e, ok := c.listings[key]; ok {
		if statErr == nil && info.ModTime().Equal(e.modified) && treeMod.Equal(e.treeMod) {
			e.used = c.tick
			l.mu.Unlock()

			return e.queries, e.truncated, nil
		}

		delete(c.listings, key)
	}

	gen := c.gen
	l.mu.Unlock()

	ls, err := l.list(key, false)
	if err != nil {
		return nil, false, err
	}

	qs, truncated := ls.Queries, ls.Truncated

	l.mu.Lock()
	defer l.mu.Unlock()

	if c.gen != gen || statErr != nil {
		return qs, truncated, nil
	}

	if c.listings == nil {
		c.listings = map[string]*listing{}
	}

	if len(c.listings) >= maxCachedListings {
		c.evictOldest()
	}

	c.tick++
	c.listings[key] = &listing{
		queries:   qs,
		truncated: truncated,
		modified:  info.ModTime(),
		treeMod:   treeMod,
		used:      c.tick,
	}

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

// Invalidate forgets every cached listing (no I/O): the next CachedQueries
// reads the folder and tree.json again.
func (l *Library) Invalidate() {
	if l == nil {
		return
	}

	if l.anchor != nil {
		l.anchor.Invalidate()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.cache.gen++
	l.cache.listings = nil
}
