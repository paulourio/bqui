//go:build darwin

package appkit

import "testing"

// BatchRowHeights runs the row-height passes asked for inside it as one;
// the control without it runs one per request.
func TestOutlineBatchRowHeights(t *testing.T) {
	onMain(t, func() {
		o := NewOutline(&manyRowsSrc{n: 20}, OutlineOptions{
			Columns:             []Column{{ID: "main", Title: "Name"}},
			AutomaticRowHeights: true,
		})
		o.Reload(0)

		steps := func() {
			o.Expand(0, true)        // invalidates the heights
			o.RemeasureRowHeights()  // as a column refit does
			o.InvalidateRowHeights() // as showing the tab does
		}

		before := o.HeightPasses()
		steps()

		if got := o.HeightPasses() - before; got != 3 {
			t.Errorf("control: %d passes, want 3", got)
		}

		before = o.HeightPasses()
		o.BatchRowHeights(steps)

		if got := o.HeightPasses() - before; got != 1 {
			t.Errorf("batched: %d passes, want 1", got)
		}

		// Nested batches join the outer one; a batch with no request
		// runs no pass.
		before = o.HeightPasses()
		o.BatchRowHeights(func() { o.BatchRowHeights(steps); o.InvalidateRowHeights() })
		o.BatchRowHeights(func() {})

		if got := o.HeightPasses() - before; got != 1 {
			t.Errorf("nested and empty batches: %d passes, want 1", got)
		}
	})
}
