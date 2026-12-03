package store

import (
	"os"
	"path/filepath"
	"time"
)

// maxCachedListings is the most workbook listings a Library keeps for
// CachedQueries; the least recently used goes first.
const maxCachedListings = 16

// listing is a cached Queries result.
type listing struct {
	queries   []Query
	truncated bool
	modified  time.Time // the folder's, taken before the read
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
// (left zero): a workbook's folder is read
// once, then again when its modification time moves or after Invalidate.
// A hit costs one stat of the folder. A failed read is not kept, so a
// passing error (too many open files, a network volume waking up) lasts
// one call. The slice is shared between callers, who must not modify it.
//
// The modification time catches adds, removes and renames by any program,
// but some file systems keep it to the second or coarser, so the
// Library's own writes also invalidate the cache, and callers that write
// to the library by other means should call Invalidate.
func (l *Library) CachedQueries(workbook string) ([]Query, bool, error) {
	// Before the read: a write between this stat and the read leaves an
	// older time with the listing, which the next call then rereads.
	info, statErr := os.Stat(filepath.Join(l.Root, workbook))

	l.mu.Lock()
	c := &l.cache
	c.tick++

	if e, ok := c.listings[workbook]; ok {
		if statErr == nil && info.ModTime().Equal(e.modified) {
			e.used = c.tick
			l.mu.Unlock()

			return e.queries, e.truncated, nil
		}

		delete(c.listings, workbook)
	}

	gen := c.gen
	l.mu.Unlock()

	// No modification times: the slots need names and paths only, and a
	// miss then costs one folder read, not one lstat per query as well.
	ls, err := l.list(workbook, false)
	if err != nil {
		return nil, false, err
	}

	qs, truncated := ls.Queries, ls.Truncated

	l.mu.Lock()
	defer l.mu.Unlock()

	// A concurrent Invalidate wins: the listing may predate its write.
	// Without a folder time there is nothing to check a hit against.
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
	c.listings[workbook] = &listing{queries: qs, truncated: truncated, modified: info.ModTime(), used: c.tick}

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
