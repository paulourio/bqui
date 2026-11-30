package results

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

// splitSpillGrid is a grid over a spill store that splits blobs of 1 to
// 50 rows into chunks of at most 7, with a chunk cache of budgetBytes.
func splitSpillGrid(t *testing.T, budgetBytes int64) (*Grid, *SpillStore, int64) {
	t.Helper()

	fields := []Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}
	decodeRange := func(data []byte, lo, hi int) ([][]any, error) {
		rows, err := jsonDecode(data)
		if err != nil {
			return nil, err
		}

		return rows[lo:hi:hi], nil
	}

	sp, err := NewSpillStore(t.TempDir(), jsonDecode, WithRowSplit(7, decodeRange))
	if err != nil {
		t.Fatal(err)
	}

	g := newGridIn(fields, sp, newBudget[int, [][]any](budgetBytes), newBudget[int64, *renderedRow](1<<40))
	first := 0

	for _, n := range []int{1, 7, 8, 20, 50, 3, 0, 33} {
		if n == 0 {
			continue
		}

		if err := AppendSpilled(g, sp, jsonBlob(t, first, n)); err != nil {
			t.Fatal(err)
		}

		first += n
	}

	g.Finish(nil)

	return g, sp, int64(first)
}

// TestScanRowsMatchesRowOverSplitSpill: every row a scan visits, from
// every fifth start, equals Row's, with a cache that holds everything and
// one that thrashes.
func TestScanRowsMatchesRowOverSplitSpill(t *testing.T) {
	for _, budget := range []int64{1 << 40, 600} { // all cached / thrashing cache
		g, sp, n := splitSpillGrid(t, budget)

		// Warm some chunks so the scan mixes cached and uncached ones.
		for _, r := range []int64{0, 9, 40} {
			if _, err := g.Row(r); err != nil {
				t.Fatal(err)
			}
		}

		for from := int64(0); from < n; from += 5 {
			var got [][]any

			visited, err := g.ScanRows(t.Context(), from, n, func(row []any) bool {
				got = append(got, row)

				return true
			})
			if err != nil || visited != n-from {
				t.Fatalf("budget %d from %d: visited %d of %d (%v)", budget, from, visited, n-from, err)
			}

			for i, row := range got {
				want, err := g.Row(from + int64(i))
				if err != nil || !reflect.DeepEqual(row, want) {
					t.Fatalf("budget %d: row %d scan %v Row %v (%v)", budget, from+int64(i), row, want, err)
				}
			}
		}

		_ = sp.Close()
	}
}

// TestScanRowsWhileClosing: the results pane closes an old run (spill
// Close and grid Release) while a chart build scans it and the grid
// reads it: the scan reads every row or ends with ErrClosed.
func TestScanRowsWhileClosing(t *testing.T) {
	for range 50 {
		g, sp, n := splitSpillGrid(t, 1<<40)

		if _, err := g.Row(0); err != nil { // chunk 0 cached
			t.Fatal(err)
		}

		var wg sync.WaitGroup

		start := make(chan struct{})

		wg.Add(3)

		go func() {
			defer wg.Done()
			<-start

			_ = sp.Close()
			g.Release()
		}()

		go func() { // a reader on the UI side
			defer wg.Done()
			<-start

			for r := range n {
				_, _ = g.Row(r)
			}
		}()

		var visited int64

		var scanErr error

		go func() {
			defer wg.Done()
			<-start

			visited, scanErr = g.ScanRows(context.Background(), 0, n, func([]any) bool { return true })
		}()

		close(start)
		wg.Wait()

		if scanErr != nil && !errors.Is(scanErr, ErrClosed) {
			t.Fatalf("scan error %v", scanErr)
		}

		if scanErr == nil && visited != n {
			t.Fatalf("no error but visited %d of %d", visited, n)
		}
	}
}

// TestScanRowsDuringIngest scans while chunks are appended: each row is
// read once, in order.
func TestScanRowsDuringIngest(t *testing.T) {
	fields := []Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}

	sp, err := NewSpillStore(t.TempDir(), jsonDecode)
	if err != nil {
		t.Fatal(err)
	}
	defer sp.Close()

	g := NewGrid(fields, sp)
	done := make(chan struct{})

	go func() {
		defer close(done)

		first := 0
		for range 200 {
			if err := AppendSpilled(g, sp, jsonBlob(t, first, 13)); err != nil {
				t.Error(err)

				return
			}

			first += 13
		}
	}()

	var next int64

	for {
		select {
		case <-done:
		default:
		}

		rows, _, _ := g.Size()

		_, err := g.ScanRows(t.Context(), next, rows, func(row []any) bool {
			if int64(row[0].(float64)) != next {
				t.Fatalf("row %d holds id %v", next, row[0])
			}

			next++

			return true
		})
		if err != nil {
			t.Fatal(err)
		}

		select {
		case <-done:
			if rows, _, _ := g.Size(); next == rows {
				return
			}
		default:
		}
	}
}
