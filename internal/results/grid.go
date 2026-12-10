package results

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"sync"

	"github.com/apache/arrow-go/v18/arrow"
)

// ChunkRows is the chunk size for in-memory sources.
const ChunkRows = 1024

// Cache bounds. Each grid's caches hold at most their item count and byte
// budget, and all grids together at most the same byte budgets (one
// process-wide budget per kind, evicting the least recently used entry of
// any grid). Each cache always keeps its minimum entries: a viewport
// spanning a chunk boundary needs two chunks, and the row being read must
// stay cached even when it alone exceeds the budget.
//
// The chunk count cap is only a backstop: the byte budget is the limit.
// It binds only for chunks under 128 KiB (estimated), so a result of many
// small chunks (1024-row REST pages) uses the whole budget, where a cap of
// 32 held 32 small chunks and left most of it unused.
const (
	defaultChunkCache = 1024      // chunks kept in memory
	chunkCacheBytes   = 128 << 20 // estimated bytes of cached chunks (rows, records, blocks)
	minChunkCache     = 2
	defaultRowCache   = 512      // rendered rows kept in memory
	rowCacheBytes     = 32 << 20 // bytes of rendered cells
	minRowCache       = 2        // a screen spanning two big rows keeps both
)

// The process-wide cache budgets shared by every grid.
var (
	chunkBudget = newBudget[int, *chunk](chunkCacheBytes)
	rowBudget   = newBudget[int64, *renderedRow](rowCacheBytes)
)

// ErrOutOfRange is returned for lines or rows beyond the loaded data.
var ErrOutOfRange = errors.New("results: out of range")

// ChunkStore loads the rows of a chunk (from memory or a spill file).
type ChunkStore interface {
	Load(chunk int) ([][]any, error)
}

// residentStore marks stores whose chunks already live in memory: caching
// them frees nothing on eviction and Load costs nothing, so the grid
// bypasses its chunk cache for them.
type residentStore interface{ resident() }

// recordStore is a ChunkStore that also serves its chunks as Arrow records;
// the caller owns one reference to the returned record. A grid over it
// caches records instead of decoded rows (see chunk).
type recordStore interface {
	LoadRecord(chunk int) (arrow.RecordBatch, error)
}

// recordSource returns store as a recordStore when it serves records.
func recordSource(store ChunkStore) recordStore {
	rs, ok := store.(recordStore)
	if !ok {
		return nil
	}

	if h, ok := store.(interface{ hasRecords() bool }); ok && !h.hasRecords() {
		return nil
	}

	return rs
}

type chunkMeta struct {
	rows      int
	lines     int64
	startRow  int64
	startLine int64
	idx       *lineIndex // nil when every row takes one line
}

type renderedRow struct {
	cols  []column
	lines int
}

// Grid indexes a growing result as chunks of rows and answers visual-line
// queries for the console layout. Only per-chunk metadata is kept for the
// whole result, including each chunk's line index, so locating a line never
// loads rows; rows are loaded and rendered on demand through small LRU
// caches, so memory stays bounded for any result size.
//
// It is safe for concurrent use: an ingest goroutine appends chunks while the
// UI thread reads.
type Grid struct {
	fields   []Field
	leaves   []Column
	store    ChunkStore
	records  recordStore // store, when it serves Arrow records
	resident bool        // store keeps its chunks in memory (residentStore)

	mu         sync.Mutex
	chunks     []chunkMeta
	totalRows  int64
	totalLines int64
	maxRows    int64 // 0: no cap (SetMaxRows)
	complete   bool
	err        error
	chunkLoads int64 // load attempts on a non-resident store (ChunkLoads)

	chunkCache *lru[int, *chunk]
	rowCache   *lru[int64, *renderedRow]
}

// NewGrid creates an empty grid over store. Its caches share the process
// budgets; Release (or the grid becoming unreachable) returns their share.
func NewGrid(fields []Field, store ChunkStore) *Grid {
	return newGridIn(fields, store, chunkBudget, rowBudget)
}

// gridAccts lets a cleanup return a collected grid's share of the
// budgets. It holds only the shards' accounts, never the shards, so the
// cached data is freed with the grid.
type gridAccts struct {
	chunkB *budget[int, *chunk]
	chunks *shardAcct
	rowB   *budget[int64, *renderedRow]
	rows   *shardAcct
}

func (a gridAccts) drop() {
	a.chunkB.drop(a.chunks)
	a.rowB.drop(a.rows)
}

// newGridIn creates a grid whose caches share the given budgets.
func newGridIn(fields []Field, store ChunkStore, chunks *budget[int, *chunk], rows *budget[int64, *renderedRow]) *Grid {
	_, resident := store.(residentStore)
	g := &Grid{
		fields: fields, leaves: Leaves(fields), store: store, records: recordSource(store), resident: resident,
		chunkCache: chunks.shard(defaultChunkCache, chunkCacheBytes, minChunkCache),
		rowCache:   rows.shard(defaultRowCache, rowCacheBytes, minRowCache),
	}

	// Grids dropped without Release must not keep their share.
	runtime.AddCleanup(g, gridAccts.drop, gridAccts{chunkB: chunks, chunks: g.chunkCache.acct, rowB: rows, rows: g.rowCache.acct})

	return g
}

// Release drops the grid's cached chunks and rows and stops caching for
// it, returning its share of the process budgets at once. The grid still
// answers every query, loading from its store. It is idempotent.
func (g *Grid) Release() {
	g.chunkCache.release()
	g.rowCache.release()

	// Release may be the grid's last use (Run.Close): keep it reachable
	// until both shards are released, so its cleanup cannot run first.
	runtime.KeepAlive(g)
}

// PurgeCache drops the grid's cached chunks and rendered rows, returning
// their share of the process budgets while leaving caching enabled for
// later reads (e.g. when a parked run is shown again).
func (g *Grid) PurgeCache() {
	g.chunkCache.purge()
	g.rowCache.purge()
	runtime.KeepAlive(g)
}

// Fields returns the result schema.
func (g *Grid) Fields() []Field { return g.fields }

// Columns returns the flattened leaf columns.
func (g *Grid) Columns() []Column { return g.leaves }

// SetMaxRows caps the rows the grid holds at n (n <= 0: no cap), before
// any chunk is added. Rows past the cap are dropped as chunks arrive: the
// store may keep the rest of the chunk that reached it, which the grid
// never shows, scans or copies. Full reports when the cap is reached, so
// the fetcher can stop.
func (g *Grid) SetMaxRows(n int64) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.maxRows = max(n, 0)
}

// Full reports whether the grid holds SetMaxRows' cap of rows.
func (g *Grid) Full() bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.maxRows > 0 && g.totalRows >= g.maxRows
}

// AddChunk registers a chunk the store can now load (ingest side), given the
// visual line count of each of its rows (see Lines). Under a row cap
// (SetMaxRows) it keeps only the rows that fit, and ignores chunks that
// arrive once the grid is full.
func (g *Grid) AddChunk(lineCounts []int) {
	// One ingest goroutine adds chunks, so the room left cannot shrink
	// before the chunk is appended below. Once full, chunks are dropped:
	// chunk i of the grid stays chunk i of the store, as every chunk
	// before them was registered.
	g.mu.Lock()
	full := g.maxRows > 0 && g.totalRows >= g.maxRows

	if g.maxRows > 0 {
		lineCounts = lineCounts[:min(int64(len(lineCounts)), max(g.maxRows-g.totalRows, 0))]
	}
	g.mu.Unlock()

	if full {
		return
	}

	meta := chunkMeta{rows: len(lineCounts), lines: sumLines(lineCounts), idx: newLineIndex(lineCounts)}

	g.mu.Lock()
	defer g.mu.Unlock()

	meta.startRow, meta.startLine = g.totalRows, g.totalLines
	g.chunks = append(g.chunks, meta)
	g.totalRows += int64(meta.rows)
	g.totalLines += meta.lines
}

// Finish marks the result complete (err != nil if ingestion failed).
func (g *Grid) Finish(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.complete, g.err = true, err
}

// Size returns loaded rows and visual lines, and whether loading finished.
func (g *Grid) Size() (rows, lines int64, complete bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.totalRows, g.totalLines, g.complete
}

// Err returns the ingestion error, if any.
func (g *Grid) Err() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.err
}

// Pos locates a visual line.
type Pos struct {
	Row   int64 // logical row (0-based)
	Sub   int   // line within the row
	Lines int   // lines the row occupies
}

// First reports whether this is the row's first line.
func (p Pos) First() bool { return p.Sub == 0 }

// Last reports whether this is the row's last line.
func (p Pos) Last() bool { return p.Sub == p.Lines-1 }

// Cell returns the cell at a visual line and leaf column.
func (g *Grid) Cell(line int64, col int) (Cell, Pos, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pos, rr, err := g.renderLocked(line)
	if err != nil {
		return Cell{}, Pos{}, err
	}

	if col < 0 || col >= len(rr.cols) {
		return Cell{}, pos, fmt.Errorf("%w: column %d", ErrOutOfRange, col)
	}

	return rr.cols[col].at(pos.Sub), pos, nil
}

// cellAt returns the cell on line sub of a rendered column. Line counts
// come from ingest (RecordLines) and cells from Render; should the two ever
// disagree, the extra lines read as blank instead of panicking.
func cellAt(col []Cell, sub int) Cell {
	if sub < 0 || sub >= len(col) {
		return Cell{Kind: Blank}
	}

	return col[sub]
}

// LineCells appends the cells of every leaf column at a visual line to
// dst[:0]: Cell for each column, with one lock and one lookup for the
// whole line. Reusing dst across lines avoids allocations.
func (g *Grid) LineCells(line int64, dst []Cell) ([]Cell, Pos, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	dst = dst[:0]

	pos, rr, err := g.renderLocked(line)
	if err != nil {
		return dst, Pos{}, err
	}

	for i := range rr.cols {
		dst = append(dst, rr.cols[i].at(pos.Sub))
	}

	return dst, pos, nil
}

// LineRules appends to dst[:0], for every leaf column, whether the grid
// rules the cell at a visual line: a line inside its row (the row's last
// line has the row's own separator) that the column's nested table covers
// (column.extent). Single-line rows rule nothing and load nothing.
func (g *Grid) LineRules(line int64, dst []bool) ([]bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	dst = dst[:0]

	pos, _, err := g.locateLocked(line)
	if err != nil || pos.Last() {
		for range g.leaves {
			dst = append(dst, false)
		}

		return dst, err
	}

	pos, rr, err := g.renderLocked(line)
	if err != nil {
		return dst, err
	}

	for i := range rr.cols {
		dst = append(dst, int32(pos.Sub) < rr.cols[i].extent) //nolint:gosec // Sub < Lines ≤ MaxLinesPerRow
	}

	return dst, nil
}

// Locate maps a visual line to its row. It reads only chunk metadata, so it
// never loads rows and fails only for lines out of range.
func (g *Grid) Locate(line int64) (Pos, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pos, _, err := g.locateLocked(line)

	return pos, err
}

// Row returns a logical row's values.
func (g *Grid) Row(row int64) ([]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ci, err := g.rowChunkLocked(row)
	if err != nil {
		return nil, err
	}

	return g.rowLocked(ci, int(row-g.chunks[ci].startRow))
}

// FirstLine returns the first visual line of a logical row. Like Locate it
// reads only chunk metadata.
func (g *Grid) FirstLine(row int64) (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ci, err := g.rowChunkLocked(row)
	if err != nil {
		return 0, err
	}

	meta := g.chunks[ci]

	return meta.startLine + meta.idx.firstLine(int(row-meta.startRow)), nil
}

// rowChunkLocked returns the chunk holding a logical row.
func (g *Grid) rowChunkLocked(row int64) (int, error) {
	ci := sort.Search(len(g.chunks), func(i int) bool { return g.chunks[i].startRow+int64(g.chunks[i].rows) > row })
	if row < 0 || ci == len(g.chunks) {
		return 0, fmt.Errorf("%w: row %d", ErrOutOfRange, row)
	}

	return ci, nil
}

// locateLocked maps a line to its position and chunk from metadata alone.
func (g *Grid) locateLocked(line int64) (Pos, int, error) {
	if line < 0 || line >= g.totalLines {
		return Pos{}, 0, fmt.Errorf("%w: line %d of %d", ErrOutOfRange, line, g.totalLines)
	}

	ci := sort.Search(len(g.chunks), func(i int) bool { return g.chunks[i].startLine+g.chunks[i].lines > line })
	meta := g.chunks[ci]
	row, sub, lines := meta.idx.locate(line - meta.startLine)

	return Pos{Row: meta.startRow + int64(row), Sub: sub, Lines: lines}, ci, nil
}

// renderLocked returns a line's rendered row, loading its chunk only when
// the row is not cached.
func (g *Grid) renderLocked(line int64) (Pos, *renderedRow, error) {
	pos, ci, err := g.locateLocked(line)
	if err != nil {
		return Pos{}, nil, err
	}

	if rr, ok := g.rowCache.get(pos.Row); ok {
		return pos, rr, nil
	}

	row, err := g.rowLocked(ci, int(pos.Row-g.chunks[ci].startRow))
	if err != nil {
		return Pos{}, nil, err
	}

	rr := &renderedRow{cols: renderColumns(g.fields, row), lines: pos.Lines}
	g.rowCache.put(pos.Row, rr, rr.bytes())

	return pos, rr, nil
}

// rowLocked returns row r of chunk ci.
func (g *Grid) rowLocked(ci, r int) ([]any, error) {
	if g.resident {
		rows, err := g.store.Load(ci)
		if err != nil {
			return nil, fmt.Errorf("results: load chunk %d: %w", ci, err)
		}

		return rows[r], nil
	}

	c, err := g.chunkLocked(ci)
	if err != nil {
		return nil, err
	}
	defer c.release()

	row, grew := c.row(r)
	if grew != 0 {
		g.chunkCache.resize(ci, c, c.cost)
	}

	return row, nil
}

// chunkLocked returns chunk ci of a non-resident store from the cache, or
// loads and caches it. The caller releases the chunk after use.
func (g *Grid) chunkLocked(ci int) (*chunk, error) {
	if c, ok := g.chunkCache.get(ci); ok {
		return c, nil
	}

	g.chunkLoads++

	c, err := g.loadChunk(ci)
	if err != nil {
		return nil, err
	}

	if !c.record {
		c.cost = rowsBytes(c.rows)
	}

	g.chunkCache.put(ci, c, c.cost)

	return c, nil
}

// loadChunk loads chunk ci from the store: as a record chunk when the
// store serves records, else as rows (without their cost, which only the
// cache needs). The caller owns the chunk's reference. It reads only
// fields set at creation, so it needs no lock.
func (g *Grid) loadChunk(ci int) (*chunk, error) {
	if g.records == nil {
		rows, err := g.store.Load(ci)
		if err != nil {
			return nil, fmt.Errorf("results: load chunk %d: %w", ci, err)
		}

		return &chunk{rows: rows}, nil
	}

	rec, err := g.records.LoadRecord(ci)
	if err != nil {
		return nil, fmt.Errorf("results: load chunk %d: %w", ci, err)
	}

	c, err := newRecordChunk(g.fields, rec)
	if err != nil {
		rec.Release()

		return nil, fmt.Errorf("results: load chunk %d: %w", ci, err)
	}

	return c, nil
}

// scanChunkRows yields the rows of chunk ci in order, each equal to what
// Row returns, for whole-result scans that must not disturb the caches or
// hold the grid's lock while decoding.
//
//   - The lock is held only to check ci and look the chunk up in the
//     cache; loading, decoding and yield run without it.
//   - A cached chunk is read without refreshing its recency, and an
//     uncached one is loaded (counting in ChunkLoads) but never cached.
//   - An uncached chunk holds its rows, or its Arrow record plus one block
//     of at most maxBlockRows rows, only until scanChunkRows returns. A
//     record chunk's blocks are built afresh, never memoized; a cached
//     chunk whose record was dropped yields its built blocks.
//   - ctx is checked once, before the chunk is read.
//
// It returns false when yield returned false, true when every row was
// yielded, and an error (ctx's, out of range, or the load's) before any
// row is yielded.
func (g *Grid) scanChunkRows(ctx context.Context, ci int, yield func(row []any) bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}

	g.mu.Lock()

	if ci < 0 || ci >= len(g.chunks) {
		g.mu.Unlock()

		return false, fmt.Errorf("%w: chunk %d", ErrOutOfRange, ci)
	}

	var (
		c      *chunk
		v      chunkView
		cached bool
	)

	if !g.resident {
		if c, cached = g.chunkCache.acquire(ci); cached {
			v = c.view() // under the lock: blocks and record are stable
		} else {
			g.chunkLoads++
		}
	}

	g.mu.Unlock()

	if !cached {
		var err error
		if c, err = g.loadChunk(ci); err != nil {
			return false, err
		}

		v = c.view() // the scan owns the chunk alone
	}

	defer c.release()
	defer v.done()

	return v.scan(yield), nil
}

// CacheStats reports what a grid's caches hold.
type CacheStats struct {
	ChunkBytes   int64 // estimated bytes of cached chunks: rows, or records (until fully read) and their built blocks
	ChunkEntries int
	RowBytes     int64 // bytes of cached rendered rows
	RowEntries   int
}

// CacheStats returns the current cache occupancy.
func (g *Grid) CacheStats() CacheStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	var st CacheStats

	st.ChunkBytes, st.ChunkEntries = g.chunkCache.stats()
	st.RowBytes, st.RowEntries = g.rowCache.stats()

	return st
}

// ChunkLoads returns how many times the grid has loaded a chunk from a
// store that does not keep chunks in memory: every chunk cache miss, every
// read after Release, and every uncached chunk a scan (scanChunkRows)
// reads. A failed load counts too, so a store's own
// decode count never exceeds it. Reads of a MemoryStore never count.
func (g *Grid) ChunkLoads() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.chunkLoads
}

// totals returns what the caches of all grids in the budgets hold.
func totals(chunks *budget[int, *chunk], rows *budget[int64, *renderedRow]) CacheStats {
	var st CacheStats

	st.ChunkBytes, st.ChunkEntries = chunks.totals()
	st.RowBytes, st.RowEntries = rows.totals()

	return st
}

// MemoryStore keeps decoded rows in memory (REST results).
type MemoryStore struct {
	mu     sync.RWMutex
	chunks [][][]any
}

func (*MemoryStore) resident() {}

// Load implements ChunkStore.
func (m *MemoryStore) Load(i int) ([][]any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if i < 0 || i >= len(m.chunks) {
		return nil, fmt.Errorf("%w: chunk %d", ErrOutOfRange, i)
	}

	return m.chunks[i], nil
}

// AppendRows stores rows in ChunkRows-sized chunks and registers them.
func AppendRows(g *Grid, m *MemoryStore, rows [][]any) {
	for len(rows) > 0 {
		n := min(len(rows), ChunkRows)
		chunk := rows[:n]
		rows = rows[n:]

		m.mu.Lock()
		m.chunks = append(m.chunks, chunk)
		m.mu.Unlock()

		g.AddChunk(LineCounts(g.fields, chunk))
	}
}

// LineCounts returns Lines for every row.
func LineCounts(fields []Field, rows [][]any) []int {
	counts := make([]int, len(rows))
	for i, r := range rows {
		counts[i] = Lines(fields, r)
	}

	return counts
}
