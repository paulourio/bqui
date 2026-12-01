package results

import (
	"context"
	"fmt"
	"sort"
)

// ScanRows calls fn with each of rows [from, to) that the grid holds, in
// order, and returns how many it visited; fn returning false stops the
// scan. Each chunk is read through scanChunkRows: the grid's lock is held
// only to find it, a chunk already in the grid's cache is used without
// refreshing its recency, and any other is loaded outside the lock and
// not cached, so a scan neither blocks readers during a decode nor evicts
// the rows on screen. At most one uncached chunk is held at a time. ctx is checked before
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

		ci, start, n, ok := g.chunkOf(from)
		if !ok {
			return visited, nil // the end of the loaded rows ends the scan
		}

		end := min(to, start+int64(n))
		at, stopped := start, false

		_, err := g.scanChunkRows(ctx, ci, func(row []any) bool {
			i := at
			at++

			switch {
			case i < from:
				return true
			case i >= end:
				return false
			}

			visited++

			if !fn(row) {
				stopped = true

				return false
			}

			return true
		})

		switch {
		case err != nil:
			return visited, fmt.Errorf("results: scan chunk %d: %w", ci, err)
		case stopped:
			return visited, nil
		case at < end:
			return visited, fmt.Errorf("%w: chunk %d has %d of its %d rows", ErrOutOfRange, ci, at-start, n)
		}

		from = end
	}

	return visited, nil
}

// chunkOf finds the chunk holding row: its index, first row and row
// count; ok is false when the grid does not hold row.
func (g *Grid) chunkOf(row int64) (ci int, start int64, n int, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if row >= g.totalRows {
		return 0, 0, 0, false
	}

	ci = sort.Search(len(g.chunks), func(i int) bool { return g.chunks[i].startRow+int64(g.chunks[i].rows) > row })

	return ci, g.chunks[ci].startRow, g.chunks[ci].rows, true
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
