package results

import (
	"sync/atomic"

	"github.com/apache/arrow-go/v18/arrow"
)

// Rows of a record chunk are built in blocks of at most maxBlockRows rows
// and about blockBytes of record data, so a read materializes what the
// screen shows, not the whole batch: a block of the 10k-row fixture is 64
// rows, and a block of 1 MB rows is one row.
const (
	blockBytes   = 64 << 10
	maxBlockRows = 64
)

// chunk is one chunk in a grid's cache: rows decoded up front (REST spill
// pages), or an Arrow record whose rows are built one block at a time when
// first read (Storage batches). A record holds about a fifth of the heap
// of its decoded rows, so the cache budget keeps several times more
// batches, and a cold read decodes only the record and one block. Once
// every block is built the chunk drops its record, so a fully read chunk
// holds only its rows, as a decoded chunk does.
//
// A record chunk is reference counted (see refCounted): the cache holds
// one reference while it keeps the chunk and each reader holds one while
// it reads, so a chunk another grid evicts stays valid until its reader
// is done. The chunk owns one reference to its record, released when the
// last block is built or when the chunk's last reference goes, whichever
// comes first. Blocks are built, and the record dropped, under the owning
// grid's lock; a scan takes a reference of its own to the record (view).
type chunk struct {
	rows [][]any // decoded rows; nil for a record chunk

	record   bool              // a record chunk
	rec      arrow.RecordBatch // the record; nil once every block is built
	recBytes int64             // its bytes (recordBytes)
	get      []getter          // the record's column getters (recordGetters)
	n        int               // rows in the record
	block    int               // rows per block
	blocks   [][][]any         // built blocks, nil until read
	built    int               // blocks built
	cost     int64             // cache cost: rowsBytes, or record (until dropped) and table bytes plus built blocks
	refs     atomic.Int32      // references to a record chunk
}

// newRecordChunk checks rec against fields, failing exactly where
// RowsFromRecord would, and takes over the caller's reference to rec: the
// chunk starts with one reference, the caller's. On error the caller
// keeps its reference to rec.
func newRecordChunk(fields []Field, rec arrow.RecordBatch) (*chunk, error) {
	get, err := recordGetters(fields, rec)
	if err != nil {
		return nil, err
	}

	n := int(rec.NumRows())
	if n == 0 {
		rec.Release()

		return &chunk{rows: [][]any{}}, nil
	}

	bytes := recordBytes(rec)
	block := blockRows(bytes, n)
	blocks := make([][][]any, (n+block-1)/block)

	c := &chunk{
		record: true, rec: rec, recBytes: bytes, get: get, n: n, block: block, blocks: blocks,
		cost: bytes + sliceHeader*int64(len(blocks)),
	}
	c.refs.Store(1)

	return c, nil
}

// blockRows is the block size of a record of rows rows and bytes bytes:
// blockBytes of record data, at least 1 row and at most maxBlockRows or
// rows rows.
func blockRows(bytes int64, rows int) int {
	if rows == 0 {
		return 1
	}

	perRow := max(bytes/int64(rows), 1)

	return int(min(max(blockBytes/perRow, 1), maxBlockRows, int64(rows)))
}

// row returns row i, building its block when first read, and dropping
// the record when that was the last block; grew is the change of the
// chunk's cost (0 when the block was built already, negative when the
// drop frees more than the block adds). The caller holds the grid's lock
// and a reference to the chunk.
func (c *chunk) row(i int) (row []any, grew int64) {
	if !c.record {
		return c.rows[i], 0
	}

	b := i / c.block

	blk := c.blocks[b]
	if blk == nil {
		lo := b * c.block
		blk = buildRows(c.get, lo, min(lo+c.block, c.n))
		c.blocks[b] = blk
		c.built++
		grew = rowsBytes(blk)

		if c.built == len(c.blocks) {
			// Every row is built: the record is no longer needed. Readers
			// that still read it hold references of their own (view).
			c.rec.Release()
			c.rec, c.get = nil, nil
			grew -= c.recBytes
		}

		c.cost += grew
	}

	return blk[i-b*c.block], grew
}

// chunkView is what a scan reads of a chunk, taken under the grid's lock
// (or while the scan owns the chunk alone): built rows (a decoded chunk is
// one block, and a chunk whose record was dropped has every block built,
// so they no longer change), or the record with a reference of the
// scan's own, released by done.
type chunkView struct {
	blocks   [][][]any
	rec      arrow.RecordBatch
	get      []getter
	n, block int
}

func (c *chunk) view() chunkView {
	switch {
	case !c.record:
		return chunkView{blocks: [][][]any{c.rows}}
	case c.rec == nil:
		return chunkView{blocks: c.blocks}
	}

	c.rec.Retain()

	return chunkView{rec: c.rec, get: c.get, n: c.n, block: c.block}
}

// scan yields every row in order until yield returns false, and reports
// whether it got through. Rows of a record are built one block at a time
// and dropped after yield, so scan never writes to the chunk and needs no
// lock.
func (v chunkView) scan(yield func(row []any) bool) bool {
	for _, blk := range v.blocks {
		if !yieldRows(blk, yield) {
			return false
		}
	}

	for lo := 0; lo < v.n; lo += v.block {
		if !yieldRows(buildRows(v.get, lo, min(lo+v.block, v.n)), yield) {
			return false
		}
	}

	return true
}

func yieldRows(rows [][]any, yield func(row []any) bool) bool {
	for _, r := range rows {
		if !yield(r) {
			return false
		}
	}

	return true
}

// done releases the view's reference to the record.
func (v chunkView) done() {
	if v.rec != nil {
		v.rec.Release()
	}
}

// retain and release implement refCounted for record chunks; row chunks
// hold nothing to count, and a nil chunk is a row chunk. The last release
// frees the record unless the last block already did.
func (c *chunk) retain() {
	if c != nil && c.record {
		c.refs.Add(1)
	}
}

func (c *chunk) release() {
	if c == nil || !c.record || c.refs.Add(-1) != 0 {
		return
	}

	if c.rec != nil {
		c.rec.Release()
		c.rec, c.get = nil, nil
	}
}

// slabCells is the most cells one slab of buildRows holds: 32 KiB, Go's
// largest small size class, so a slab is never a large object. One slab
// for a whole 10k-row record (megabytes of pointers) made the concurrent
// GC cycle that runs while the record decodes last about twice as long on
// one P, and BenchmarkRetainedDecodedChunk ran over a quarter more
// instructions.
const slabCells = 32 << 10 / 16

// buildRows converts rows [lo, hi) of a record through its getters. The
// rows share slabs of at most slabCells cells (a wider row gets its own);
// each row is capped at its columns, so cap(row) stays what rowsBytes
// charges, and a row of no columns is non-nil and empty.
func buildRows(get []getter, lo, hi int) [][]any {
	cols := len(get)
	rows := make([][]any, hi-lo)
	perSlab := max(1, slabCells/max(cols, 1))

	var slab []any

	for r := range rows {
		if slab == nil || len(slab) < cols {
			slab = make([]any, min(len(rows)-r, perSlab)*cols)
		}

		row := slab[:cols:cols]
		slab = slab[cols:]
		for c, g := range get {
			row[c] = g(lo + r)
		}

		rows[r] = row
	}

	return rows
}

// recordBytes is the memory a record holds: the lengths of its buffers,
// walked through nested arrays. (BigQuery sends no dictionaries.)
func recordBytes(rec arrow.RecordBatch) int64 {
	var n int64
	for _, col := range rec.Columns() {
		n += dataBytes(col.Data())
	}

	return n
}

func dataBytes(d arrow.ArrayData) int64 {
	var n int64

	for _, b := range d.Buffers() {
		if b != nil {
			n += int64(b.Len())
		}
	}

	for _, ch := range d.Children() {
		n += dataBytes(ch)
	}

	return n
}
