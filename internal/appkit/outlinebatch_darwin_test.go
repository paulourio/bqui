//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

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

// TestOutlineColumnResizeSuppressedBySameTurnRemeasure verifies that a
// deferred onColumnDidResize invalidation is suppressed when Fit calls
// RemeasureRowHeights in the same turn, while a standalone resize still runs
// one deferred invalidation.
func TestOutlineColumnResizeSuppressedBySameTurnRemeasure(t *testing.T) {
	var o *Outline

	var before int

	onMain(t, func() {
		o = NewOutline(&manyRowsSrc{n: 20}, OutlineOptions{
			Columns:             []Column{{ID: "main", Title: "Name"}},
			AutomaticRowHeights: true,
		})
		objc.Retain(o.Scroll)
		o.Reload(0)

		before = o.HeightPasses()
		o.onColumnDidResize(0)
		o.RemeasureRowHeights()
	})
	defer onMain(t, func() { objc.Release(o.Scroll) })

	// Run a subsequent main-loop turn so any deferred o.later callback fires.
	var afterSuppressed int

	onMain(t, func() {
		afterSuppressed = o.HeightPasses() - before
		before = o.HeightPasses()
		o.onColumnDidResize(0)
	})

	var afterStandalone int

	onMain(t, func() {
		afterStandalone = o.HeightPasses() - before
	})

	if afterSuppressed != 1 {
		t.Errorf("same-turn resize + remeasure ran %d passes, want 1", afterSuppressed)
	}

	if afterStandalone != 1 {
		t.Errorf("standalone resize ran %d deferred passes, want 1", afterStandalone)
	}
}
