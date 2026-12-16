package results

import (
	"errors"
	"fmt"
	"math"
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

// ErrClosed is returned after Close.
var ErrClosed = errors.New("results: spill store closed")

// ErrSpillLimit means the next chunk would exceed the file size limit.
var ErrSpillLimit = errors.New("results: spill limit reached, increase the Spill Limit setting to load more rows")

// SpillStore keeps chunks as raw blobs in a temporary file and decodes them
// on demand. With Storage Read API batches the blobs are the LZ4-compressed
// bytes BigQuery sent, so disk usage stays near the wire size and nothing is
// re-encoded. Memory holds only offsets plus the Grid's small chunk cache.
type SpillStore struct {
	decode    DecodeFunc
	count     LineCountFunc    // nil: decode and count with Lines
	decodeRec RecordDecodeFunc // nil: no LoadRecord (see WithRecordDecoder)

	mu     sync.RWMutex
	f      *os.File
	offs   []int64 // per chunk (one blob each)
	lens   []int   // per chunk
	size   int64
	closed bool
	limit  func() int64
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

// SetByteLimit sets the live file size limit, before the first append.
// A change to the limit affects future writes only.
func (s *SpillStore) SetByteLimit(limit func() int64) {
	s.mu.Lock()
	s.limit = limit
	s.mu.Unlock()
}

// Append stores a blob as the next chunk and returns the line count of each
// of its rows under fields. A blob that fails to decode or count is not
// stored.
func (s *SpillStore) Append(fields []Field, data []byte) ([]int, error) {
	counts, err := s.lineCounts(fields, data)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil, ErrClosed
	}

	if s.limit != nil && int64(len(data)) > s.limit()-s.size {
		return nil, ErrSpillLimit
	}

	if _, err := s.f.WriteAt(data, s.size); err != nil {
		return nil, fmt.Errorf("results: spill write: %w", err)
	}

	s.offs = append(s.offs, s.size)
	s.lens = append(s.lens, len(data))
	s.size += int64(len(data))

	return counts, nil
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
	buf, err := s.read(i)
	if err != nil {
		return nil, err
	}

	return s.decode(buf)
}

// errNoRecords is returned by LoadRecord on a store built without
// WithRecordDecoder; grids never call it then (hasRecords).
var errNoRecords = errors.New("results: spill store has no record decoder")

// LoadRecord returns chunk i as an Arrow record (see WithRecordDecoder);
// the caller releases it.
func (s *SpillStore) LoadRecord(i int) (arrow.RecordBatch, error) {
	if s.decodeRec == nil {
		return nil, errNoRecords
	}

	buf, err := s.read(i)
	if err != nil {
		return nil, err
	}

	return s.decodeRec(buf)
}

func (s *SpillStore) hasRecords() bool { return s.decodeRec != nil }

// read returns a copy of chunk i's blob.
func (s *SpillStore) read(i int) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.closed {
		return nil, ErrClosed
	}

	if i < 0 || i >= len(s.offs) {
		return nil, fmt.Errorf("%w: chunk %d", ErrOutOfRange, i)
	}

	buf := make([]byte, s.lens[i])

	if _, err := s.f.ReadAt(buf, s.offs[i]); err != nil {
		return nil, fmt.Errorf("results: spill read: %w", err)
	}

	return buf, nil
}

// Remaining reports the current room for a final smaller chunk.
func (s *SpillStore) Remaining() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.limit == nil {
		return math.MaxInt64
	}
	return max(0, s.limit()-s.size)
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

// AppendSpilled stores a blob in the spill store and registers its chunk.
func AppendSpilled(g *Grid, s *SpillStore, data []byte) error {
	counts, err := s.Append(g.fields, data)
	if err != nil {
		return err
	}

	g.AddChunk(counts)

	return nil
}
