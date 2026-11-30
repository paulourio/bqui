package results

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/apache/arrow-go/v18/arrow"
)

// DecodeFunc turns one stored blob (e.g. a raw Arrow batch) into rows.
type DecodeFunc func(data []byte) ([][]any, error)

// LineCountFunc returns the visual line count of every row of a blob (see
// Lines), ideally without materializing the rows (see RecordLines).
type LineCountFunc func(data []byte) ([]int, error)

// SpillOption configures a SpillStore.
type SpillOption func(*SpillStore)

// WithLineCounter makes Append count lines with count instead of decoding
// the blob into rows.
func WithLineCounter(count LineCountFunc) SpillOption {
	return func(s *SpillStore) { s.count = count }
}

// RecordDecodeFunc turns one stored blob into an Arrow record; the caller
// releases it.
type RecordDecodeFunc func(data []byte) (arrow.RecordBatch, error)

// WithRecordDecoder makes the store serve its chunks as Arrow records too
// (LoadRecord). A grid over such a store caches records, which hold about
// a fifth of the heap of their decoded rows, and builds rows a block at a
// time when they are read. Load keeps decoding rows.
func WithRecordDecoder(decode RecordDecodeFunc) SpillOption {
	return func(s *SpillStore) { s.decodeRec = decode }
}

// RangeDecodeFunc decodes rows [lo, hi) of one stored blob.
type RangeDecodeFunc func(data []byte, lo, hi int) ([][]any, error)

// WithRowSplit makes AppendSpilled register a blob of more than maxRows
// rows as ceil(rows/maxRows) chunks of equal size (within one row), each
// loaded with decodeRange, so a cache miss decodes at most maxRows rows
// and the grid's cache holds smaller entries. Append never splits. It
// panics if maxRows is not positive or decodeRange is nil.
func WithRowSplit(maxRows int, decodeRange RangeDecodeFunc) SpillOption {
	if maxRows <= 0 || decodeRange == nil {
		panic("results: WithRowSplit needs maxRows > 0 and a range decoder")
	}

	return func(s *SpillStore) { s.maxRows, s.decodeRange = maxRows, decodeRange }
}

// ErrClosed is returned after Close.
var ErrClosed = errors.New("results: spill store closed")

// SpillStore keeps chunks as raw blobs in a temporary file and decodes them
// on demand. With Storage Read API batches the blobs are the LZ4-compressed
// bytes BigQuery sent, so disk usage stays near the wire size and nothing is
// re-encoded. Memory holds only offsets plus the Grid's small chunk cache.
type SpillStore struct {
	decode      DecodeFunc
	count       LineCountFunc // nil: decode and count with Lines
	maxRows     int           // 0: never split (see WithRowSplit)
	decodeRange RangeDecodeFunc
	decodeRec   RecordDecodeFunc // nil: no LoadRecord (see WithRecordDecoder)

	mu     sync.RWMutex
	f      *os.File
	offs   []int64 // per blob
	lens   []int   // per blob
	chunks []span  // per chunk
	size   int64
	closed bool
}

// span is a chunk: rows [lo, hi) of a blob, or the whole blob.
type span struct {
	blob   int
	lo, hi int
	whole  bool
}

// NewSpillStore creates a spill file in dir ("" = the OS temp dir).
func NewSpillStore(dir string, decode DecodeFunc, opts ...SpillOption) (*SpillStore, error) {
	f, err := os.CreateTemp(dir, "bqui-result-*.spill")
	if err != nil {
		return nil, fmt.Errorf("results: create spill: %w", err)
	}

	s := &SpillStore{decode: decode, f: f}
	for _, o := range opts {
		o(s)
	}

	return s, nil
}

// Append stores a blob as the next chunk and returns the line count of each
// of its rows under fields. A blob that fails to decode or count is not
// stored.
func (s *SpillStore) Append(fields []Field, data []byte) ([]int, error) {
	parts, err := s.store(fields, data, false)
	if err != nil {
		return nil, err
	}

	return parts[0], nil
}

// store writes a blob and registers its chunks: one, or several when
// split is set and the blob has more than maxRows rows. It returns the
// line counts of each chunk's rows.
func (s *SpillStore) store(fields []Field, data []byte, split bool) ([][]int, error) {
	counts, err := s.lineCounts(fields, data)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil, ErrClosed
	}

	if _, err := s.f.WriteAt(data, s.size); err != nil {
		return nil, fmt.Errorf("results: spill write: %w", err)
	}

	blob := len(s.offs)
	s.offs = append(s.offs, s.size)
	s.lens = append(s.lens, len(data))
	s.size += int64(len(data))

	if !split || s.maxRows <= 0 || len(counts) <= s.maxRows {
		s.chunks = append(s.chunks, span{blob: blob, whole: true})

		return [][]int{counts}, nil
	}

	k := (len(counts) + s.maxRows - 1) / s.maxRows
	parts := make([][]int, 0, k)

	for i, lo := 0, 0; i < k; i++ {
		hi := lo + len(counts)/k
		if i < len(counts)%k {
			hi++
		}

		s.chunks = append(s.chunks, span{blob: blob, lo: lo, hi: hi})
		parts = append(parts, counts[lo:hi:hi])
		lo = hi
	}

	return parts, nil
}

func (s *SpillStore) lineCounts(fields []Field, data []byte) ([]int, error) {
	if s.count != nil {
		return s.count(data)
	}

	rows, err := s.decode(data)
	if err != nil {
		return nil, err
	}

	return LineCounts(fields, rows), nil
}

// Load implements ChunkStore.
func (s *SpillStore) Load(i int) ([][]any, error) {
	c, buf, err := s.read(i)
	if err != nil {
		return nil, err
	}

	if c.whole {
		return s.decode(buf)
	}

	return s.decodeRange(buf, c.lo, c.hi)
}

// errNoRecords is returned by LoadRecord on a store built without
// WithRecordDecoder; grids never call it then (hasRecords).
var errNoRecords = errors.New("results: spill store has no record decoder")

// LoadRecord returns chunk i as an Arrow record (see WithRecordDecoder);
// the caller releases it. A chunk split from a larger blob is a slice of
// the blob's record.
func (s *SpillStore) LoadRecord(i int) (arrow.RecordBatch, error) {
	if s.decodeRec == nil {
		return nil, errNoRecords
	}

	c, buf, err := s.read(i)
	if err != nil {
		return nil, err
	}

	rec, err := s.decodeRec(buf)
	if err != nil || c.whole {
		return rec, err
	}
	defer rec.Release()

	return rec.NewSlice(int64(c.lo), int64(c.hi)), nil
}

func (s *SpillStore) hasRecords() bool { return s.decodeRec != nil }

// read returns chunk i's span and a copy of its blob.
func (s *SpillStore) read(i int) (span, []byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.closed {
		return span{}, nil, ErrClosed
	}

	if i < 0 || i >= len(s.chunks) {
		return span{}, nil, fmt.Errorf("%w: chunk %d", ErrOutOfRange, i)
	}

	c := s.chunks[i]
	buf := make([]byte, s.lens[c.blob])

	if _, err := s.f.ReadAt(buf, s.offs[c.blob]); err != nil {
		return span{}, nil, fmt.Errorf("results: spill read: %w", err)
	}

	return c, buf, nil
}

// Bytes reports the spill file size.
func (s *SpillStore) Bytes() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.size
}

// Close deletes the spill file.
func (s *SpillStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil
	}

	s.closed = true
	name := s.f.Name()

	return errors.Join(s.f.Close(), os.Remove(name))
}

// AppendSpilled stores a blob in the spill store and registers its chunk
// (its chunks, when the store splits large blobs: see WithRowSplit).
func AppendSpilled(g *Grid, s *SpillStore, data []byte) error {
	parts, err := s.store(g.fields, data, true)
	if err != nil {
		return err
	}

	for _, counts := range parts {
		g.AddChunk(counts)
	}

	return nil
}
