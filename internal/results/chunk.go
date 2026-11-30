package results

import "github.com/apache/arrow-go/v18/arrow"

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
// batches, and a cold read decodes only the record and one block.
//
// A record chunk is reference counted (see refCounted): the cache holds
// one reference while it keeps the chunk and each reader holds one while
// it reads, so a chunk another grid evicts stays valid until its reader
// is done. Its blocks are built and read under the owning grid's lock.
type chunk struct {
	rows [][]any // decoded rows; nil for a record chunk

	rec    arrow.RecordBatch // nil for decoded rows
	get    []getter          // the record's column getters (recordGetters)
	block  int               // rows per block
	blocks [][][]any         // built blocks, nil until read
	cost   int64             // cache cost: rowsBytes, or record and table bytes plus built blocks
}

// newRecordChunk checks rec against fields, failing exactly where
// RowsFromRecord would, and takes over the caller's reference to rec.
// On error the caller keeps it.
func newRecordChunk(fields []Field, rec arrow.RecordBatch) (*chunk, error) {
	get, err := recordGetters(fields, rec)
	if err != nil {
		return nil, err
	}

	n, bytes := int(rec.NumRows()), recordBytes(rec)
	block := blockRows(bytes, n)
	blocks := make([][][]any, (n+block-1)/block)

	return &chunk{rec: rec, get: get, block: block, blocks: blocks, cost: bytes + sliceHeader*int64(len(blocks))}, nil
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

// row returns row i, building its block when first read; grew is the
// cost the build added (0 when the block was built already).
func (c *chunk) row(i int) (row []any, grew int64) {
	if c.rec == nil {
		return c.rows[i], 0
	}

	b := i / c.block

	blk := c.blocks[b]
	if blk == nil {
		lo := b * c.block
		blk = buildRows(c.get, lo, min(lo+c.block, int(c.rec.NumRows())))
		c.blocks[b] = blk
		grew = rowsBytes(blk)
		c.cost += grew
	}

	return blk[i-b*c.block], grew
}

// scan yields every row in order until yield returns false, and reports
// whether it got through. A record chunk's rows are built one block at a
// time and dropped after yield, so scan never reads or grows the blocks
// (nor needs the grid's lock).
func (c *chunk) scan(yield func(row []any) bool) bool {
	if c.rec == nil {
		for _, r := range c.rows {
			if !yield(r) {
				return false
			}
		}

		return true
	}

	n := int(c.rec.NumRows())

	for lo := 0; lo < n; lo += c.block {
		for _, r := range buildRows(c.get, lo, min(lo+c.block, n)) {
			if !yield(r) {
				return false
			}
		}
	}

	return true
}

// retain and release implement refCounted. Row chunks hold nothing to
// count; a nil chunk is a row chunk.
func (c *chunk) retain() {
	if c != nil && c.rec != nil {
		c.rec.Retain()
	}
}

func (c *chunk) release() {
	if c != nil && c.rec != nil {
		c.rec.Release()
	}
}

// buildRows converts rows [lo, hi) of a record through its getters.
func buildRows(get []getter, lo, hi int) [][]any {
	rows := make([][]any, hi-lo)

	for r := range rows {
		row := make([]any, len(get))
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
