package results

import (
	"context"
	"fmt"
	"sort"
)

// ScanRows calls fn with each of rows [from, to) that the grid holds, in
// order, and returns how many it visited; fn returning false stops the
// scan. The grid's lock is held only to find each chunk: a chunk already
// in the grid's cache is used without refreshing its recency, any other
// is loaded from the store outside the lock and not cached, so a scan
// neither blocks readers during a decode nor evicts the rows on screen.
// At most one uncached chunk is held at a time. ctx is checked before
// each chunk. Rows are shared: fn must not keep or modify them. It is
// proportional to to-from: call it off the main thread.
//
// The one uncached chunk is in neither the grid's cache budget nor any
// caller's: at most one decoded chunk (a store's chunk size, 16,384
// rows for Storage Read API results) per scan in progress.
//
// A store error is returned wrapped with the chunk number; the rows
// visited before it stay visited and are counted.
func (g *Grid) ScanRows(ctx context.Context, from, to int64, fn func(row []any) bool) (int64, error) {
	from = max(from, 0)

	var visited int64

	for from < to {
		if err := ctx.Err(); err != nil {
			return visited, err
		}

		rows, start, ok, err := g.scanChunk(from)
		if err != nil || !ok {
			return visited, err
		}

		end := min(to, start+int64(len(rows)))
		for i := from; i < end; i++ {
			visited++

			if !fn(rows[i-start]) {
				return visited, nil
			}
		}

		from = end
	}

	return visited, nil
}

// scanChunk returns the rows of the chunk holding row, as many as the
// grid registered for it, and the chunk's first row; ok is false when the
// grid does not hold row. The lock covers only the lookup; an uncached
// chunk is loaded after it is released.
func (g *Grid) scanChunk(row int64) (rows [][]any, start int64, ok bool, err error) {
	g.mu.Lock()

	if row >= g.totalRows {
		g.mu.Unlock()

		return nil, 0, false, nil // the end of the loaded rows ends the scan
	}

	ci := sort.Search(len(g.chunks), func(i int) bool { return g.chunks[i].startRow+int64(g.chunks[i].rows) > row })

	start, n := g.chunks[ci].startRow, g.chunks[ci].rows
	rows, cached := g.chunkCache.peek(ci)
	g.mu.Unlock()

	if !cached {
		if rows, err = g.store.Load(ci); err != nil {
			return nil, 0, false, fmt.Errorf("results: scan chunk %d: %w", ci, err)
		}
	}

	if len(rows) < n {
		return nil, 0, false, fmt.Errorf("%w: chunk %d has %d of its %d rows", ErrOutOfRange, ci, len(rows), n)
	}

	return rows[:n], start, true, nil
}

// LeafValue is the value of leaf column c in a top-level row (from Row or
// ScanRows), following c.Path through STRUCT values: nil when the value
// or an ancestor STRUCT is NULL. ok is false for a repeated column or a
// path the row does not have.
func LeafValue(row []any, c Column) (v any, ok bool) {
	if c.Repeated || len(c.Path) == 0 {
		return nil, false
	}

	cur := row

	for depth, i := range c.Path {
		if i < 0 || i >= len(cur) {
			return nil, false
		}

		v = cur[i]
		if depth == len(c.Path)-1 {
			return v, true
		}

		if v == nil {
			return nil, true // a NULL STRUCT: every leaf under it is NULL
		}

		next, isStruct := v.([]any)
		if !isStruct {
			return nil, false
		}

		cur = next
	}

	return nil, false
}
