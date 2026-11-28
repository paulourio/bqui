//go:build darwin

package smoke

import (
	"fmt"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// explorerScrollStep is how many outline rows one scroll op moves.
const explorerScrollStep = 20

// explorerFilters are the keystrokes the explorer-filter phase types.
var explorerFilters = []string{"t", "ta", "tab", "tabl", "table", "table_1", "table_19", "table_199", "", "s", "sh", "sha", ""}

// nsRange is NSRange (NSUInteger fields; row indexes fit in int64).
type nsRange struct {
	Location, Length int64
}

// expandScale expands the fake project and its 2000-table dataset through
// the outline (as a click does) and waits until both are loaded and
// shown. It returns the dataset node and the time the dataset expansion
// took on the main thread, or zero ids when the fixture is missing.
func expandScale(s *ui.Shell, ph *phaseRun) (demo, scale uint64, op time.Duration) {
	m := s.Explorer.Model
	out := s.Explorer.Outline

	onMain(func() { demo, _ = m.Find(app.FakeProject, "", "") })

	if demo == 0 {
		ph.fail("project %s not in the explorer", app.FakeProject)

		return 0, 0, 0
	}

	onMain(func() { m.Expand(demo); out.Expand(demo, false) })

	if !waitMain(loadTimeout, func() bool {
		id, ok := m.Find(app.FakeProject, app.FakeScaleDataset, "")
		scale = id

		return ok && m.Loaded(demo)
	}) {
		ph.fail("dataset %s did not load", app.FakeScaleDataset)

		return demo, 0, 0
	}

	op = timedMain(s, func() { m.Expand(scale); out.Expand(scale, false) })

	if !waitMain(loadTimeout, func() bool { return m.Loaded(scale) }) {
		ph.fail("dataset %s tables did not load", app.FakeScaleDataset)
	}

	// Loading reloads the item; make sure both stay expanded.
	onMain(func() {
		for _, id := range []uint64{demo, scale} {
			if !out.IsExpanded(id) {
				out.Expand(id, false)
			}
		}
	})

	return demo, scale, op
}

// expectedRows is the number of rows the outline must show: every visible
// child of the root and of each expanded node, as the model reports them.
func expectedRows(s *ui.Shell) int64 {
	m := s.Explorer.Model
	out := s.Explorer.Outline

	var walk func(id uint64) int64

	walk = func(id uint64) int64 {
		var n int64

		for _, k := range m.Children(id) {
			n++

			if out.IsExpanded(k) {
				n += walk(k)
			}
		}

		return n
	}

	var n int64

	onMain(func() { n = walk(app.RootID) })

	return n
}

// visibleRows returns the outline rows inside its visible rect.
func visibleRows(out *appkit.Outline) nsRange {
	var r nsRange

	onMain(func() {
		rect := objc.Send[appkit.Rect](out.View, "visibleRect")
		r = objc.Send[nsRange](out.View, "rowsInRect:", rect)
	})

	return r
}

// explorerPhase expands the 2000-table dataset and scrolls the whole
// outline, checking that every row is reachable.
func explorerPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	out := s.Explorer.Outline

	_, scale, op := expandScale(s, ph)
	if scale == 0 {
		return nil, "fixture missing"
	}

	ops := []time.Duration{op}

	var rows int64

	onMain(func() { rows = out.Rows() })

	want := expectedRows(s)
	ph.count("rows", rows)
	ph.count("expected_rows", want)

	if rows != want || rows < 2000 {
		ph.fail("outline shows %d rows, want %d (at least 2000)", rows, want)
	}

	for r := int64(0); r < rows; r += explorerScrollStep {
		ops = append(ops, timedMain(s, func() { objc.Msg(out.View, "scrollRowToVisible:", r) }))
	}

	ops = append(ops, timedMain(s, func() { objc.Msg(out.View, "scrollRowToVisible:", rows-1) }))

	vis := visibleRows(out)
	last := vis.Location + vis.Length

	ph.count("scroll_steps", int64(len(ops)-1))
	ph.count("first_visible", vis.Location)
	ph.count("last_visible", last-1)

	if last != rows {
		ph.fail("last visible row %d, want %d", last-1, rows-1)
	}

	return ops, fmt.Sprintf("outline rows=%d visible=%d..%d", rows, vis.Location, last-1)
}

// explorerFilterPhase types filters over the expanded outline, clears
// them, and re-expands the nodes the filter collapsed.
func explorerFilterPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	out := s.Explorer.Outline

	demo, scale, _ := expandScale(s, ph)
	if scale == 0 {
		return nil, "fixture missing"
	}

	want := expectedRows(s)
	ops := make([]time.Duration, 0, len(explorerFilters))

	for i, q := range explorerFilters {
		ops = append(ops, timedMain(s, func() { s.Explorer.SetFilter(q) }))

		var rows int64

		onMain(func() { rows = out.Rows() })
		ph.count(fmt.Sprintf("rows_after_%02d", i), rows)
	}

	// A filter that hides an expanded node makes the outline forget its
	// expansion, so clearing it shows the collapsed projects (recorded, not
	// asserted: see the report).
	var cleared int64

	onMain(func() { cleared = out.Rows() })
	ph.count("rows_after_clear", cleared)

	onMain(func() { out.Expand(demo, false); out.Expand(scale, false) })

	var rows int64

	onMain(func() { rows = out.Rows() })
	ph.count("rows_reexpanded", rows)
	ph.count("expected_rows", want)

	if rows != want {
		ph.fail("outline shows %d rows after re-expanding, want %d", rows, want)
	}

	return ops, fmt.Sprintf("%d filters; rows after clear=%d, re-expanded=%d", len(explorerFilters), cleared, rows)
}
