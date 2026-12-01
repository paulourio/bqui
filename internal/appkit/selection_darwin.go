//go:build darwin

package appkit

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// selectionBatch is how many indexes Selection.Rows reads per message.
const selectionBatch = 4096

// Selection is a snapshot of a table's selected rows: an immutable
// NSIndexSet copied on the main thread, whose cost there depends on the
// number of selected ranges, not rows. Its methods may be called from
// any goroutine; Close releases it.
type Selection struct {
	mu    sync.Mutex
	set   objc.ID // retained immutable NSIndexSet; Nil once closed
	count int
	buf   []uint64 // getIndexes: buffer, on the heap
	rng   *nsRange // getIndexes: in-out range, on the heap
}

// Selection copies the table's selected rows (main thread). Close it when
// done.
func (t *Table) Selection() *Selection {
	set := objc.Msg(objc.Msg(t.View, "selectedRowIndexes"), "copy") // +1, immutable

	return &Selection{set: set, count: int(objc.Send[uint64](set, "count"))} //nolint:gosec // row counts fit in int
}

// Count is the number of selected rows.
func (s *Selection) Count() int { return s.count }

// Contains reports whether row is selected.
func (s *Selection) Contains(row int) bool {
	if row < 0 {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.set != objc.Nil && objc.Send[bool](s.set, "containsIndex:", uint64(row))
}

// Rows appends to buf[:0] the selected rows from row from on, ascending,
// at most cap(buf) of them (selectionBatch when buf has no capacity),
// and returns it; an empty result means no selected row is left. Page
// through a selection with Rows(last+1, buf).
func (s *Selection) Rows(from int, buf []int) []int {
	buf = buf[:0]
	if from < 0 {
		from = 0
	}

	limit := cap(buf)
	if limit == 0 {
		limit = selectionBatch
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.set == objc.Nil {
		return buf
	}

	if s.buf == nil {
		s.buf, s.rng = make([]uint64, selectionBatch), new(nsRange)
	}

	next := uint64(from)

	for len(buf) < limit {
		want := uint64(min(limit-len(buf), selectionBatch)) //nolint:gosec // positive
		*s.rng = nsRange{Location: next, Length: nsNotFound - next}

		var pin runtime.Pinner

		pin.Pin(&s.buf[0])
		pin.Pin(s.rng)

		n := objc.Send[uint64](s.set, "getIndexes:maxCount:inIndexRange:",
			uintptr(unsafe.Pointer(&s.buf[0])), want, uintptr(unsafe.Pointer(s.rng)))

		pin.Unpin()

		for _, i := range s.buf[:n] {
			buf = append(buf, int(i)) //nolint:gosec // row indexes fit in int
		}

		if n < want {
			break
		}

		next = s.buf[n-1] + 1
	}

	return buf
}

// Close releases the selection; later calls see no rows. Idempotent.
func (s *Selection) Close() {
	s.mu.Lock()
	set := s.set
	s.set = objc.Nil
	s.mu.Unlock()

	objc.Release(set)
}
