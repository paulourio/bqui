//go:build darwin

package appkit

import (
	"strconv"
	"testing"
	"time"
)

// TestSetColumnAlignScales aligns every title of a 10,000-column table:
// finding a column is O(1), so the pass costs about 10 times the
// 1,000-column one, not 100 times as a search per column would.
func TestSetColumnAlignScales(t *testing.T) {
	onMain(t, func() {
		pass := func(n int) time.Duration {
			cols := make([]TableColumn, n)
			for i := range cols {
				cols[i] = TableColumn{ID: "c" + strconv.Itoa(i), Title: "c", Width: 40}
			}

			tbl := NewTable(&stubTableSrc{}, TableOptions{})
			tbl.SetColumns(cols)

			best := time.Duration(1 << 62)

			for round := range 3 {
				a := []CellAlign{AlignCenter, AlignRight, AlignLeft}[round]
				start := time.Now()

				for i := range n {
					tbl.SetColumnAlign(cols[i].ID, a)
				}

				best = min(best, time.Since(start))
			}

			return best
		}

		small, large := pass(1_000), pass(10_000)
		t.Logf("aligning every title: 1,000 columns %v, 10,000 columns %v (%.1fx)", small, large, float64(large)/float64(small))

		if large > 30*small {
			t.Errorf("10,000 columns took %v, %.1fx the 1,000-column %v", large, float64(large)/float64(small), small)
		}
	})
}
