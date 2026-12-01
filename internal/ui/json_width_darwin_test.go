//go:build darwin

package ui

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// widthFixture is a JSON pane in a window, built and used on the main
// thread.
type widthFixture struct {
	p   *JSONPane
	win objc.ID
}

func newWidthFixture(name string, height float64) widthFixture {
	f := widthFixture{p: newJSONPane(nil, nil, nil, nil), win: appkit.NewWindow(name, appkit.MakeRect(0, 0, 960, height))}
	appkit.AddFilling(objc.Msg(f.win, "contentView"), f.p.View, 0)

	return f
}

func (f widthFixture) close() { objc.Msg(f.win, "close") }

// show lays the window out and makes the cells of the rows in the
// visible rect, as a display pass does. It returns how many rows those
// are.
func (f widthFixture) show() int {
	objc.Msg(objc.Msg(f.win, "contentView"), "layoutSubtreeIfNeeded")

	tv := f.p.Table.View
	rng := objc.Send[objc.Range](tv, "rowsInRect:", objc.Send[appkit.Rect](tv, "visibleRect"))
	col := objc.Send[int64](tv, "columnWithIdentifier:", objc.String("json"))

	for r := rng.Location; r < rng.Location+rng.Length; r++ {
		objc.Msg(tv, "viewAtColumn:row:makeIfNecessary:", col, int64(r), true)
	}

	return int(rng.Length)
}

func (f widthFixture) width() float64 { return f.p.Table.ColumnWidth("json") }

// showJSONRow makes row's JSON cell, as a display pass does, and applies
// the width that posts right away, for tests that check within one turn
// of the main loop. It returns the cell view.
func showJSONRow(p *JSONPane, row int) objc.ID {
	col := objc.Send[int64](p.Table.View, "columnWithIdentifier:", objc.String("json"))
	cv := objc.Msg(p.Table.View, "viewAtColumn:row:makeIfNecessary:", col, int64(row), true)
	p.applyWidth()

	return cv
}

func resetJSONCounters() { jsonEncodes, jsonMeasures, jsonApplies = 0, 0, 0 }

// oneColumnGrid is a grid of one STRING column with these values.
func oneColumnGrid(values []string) *results.Grid {
	rows := make([][]any, len(values))
	for i, v := range values {
		rows[i] = []any{v}
	}

	store := &results.MemoryStore{}
	g := results.NewGrid([]results.Field{{Name: "s", Type: results.TypeString}}, store)
	results.AppendRows(g, store, rows)

	return g
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.5 }

// The arithmetic width matches CoreText for ASCII text and for ASCII text
// ending in the cut note, at every zoom size.
func TestJSONMonoWidthMatchesCoreText(t *testing.T) {
	onMain(t, func() {
		p := newJSONPane(nil, nil, nil, nil)
		keepView(p.View)

		texts := []string{
			"{", strings.Repeat("a", 100), strings.Repeat("x", jsonLineRunes),
			strings.Repeat(`{"k":"v"},`, 400) + app.LineCutNote(5944),
		}

		for _, size := range []float64{8, 11, 12, 20, 32} {
			p.SetFontSize(size)

			for _, text := range texts {
				w, exact := appkit.MonoWidth(text, p.w.m)
				if got := p.Table.MeasureTextWidth(text, true); !exact || !near(w, got) {
					t.Errorf("%v pt, %d bytes: MonoWidth %v (exact %v), CoreText %v", size, len(text), w, exact, got)
				}
			}
		}
	})
}

// Loading a million rows does no width work: only the rows drawn are
// encoded, and nothing is measured.
func TestJSONWidthNoLoadWork(t *testing.T) {
	const n = 1_000_000

	rows := make([][]any, n)
	for i := range rows {
		rows[i] = []any{int64(i)}
	}

	store := &results.MemoryStore{}
	g := results.NewGrid([]results.Field{{Name: "n", Type: results.TypeInt64}}, store)
	results.AppendRows(g, store, rows)

	var (
		f       widthFixture
		visible int
	)

	onMain(t, func() {
		f = newWidthFixture("ui-json-width-million", 480)
		resetJSONCounters()
		f.p.Update(app.RunSnapshot{State: app.RunDone, Grid: g})

		if jsonEncodes != 0 || jsonMeasures != 0 {
			t.Errorf("Update: %d encodes, %d measures; want 0, 0", jsonEncodes, jsonMeasures)
		}

		visible = f.show()
	})
	onMain(t, func() {
		defer f.close()

		if jsonEncodes > 2*visible || jsonMeasures != 0 || jsonApplies > 1 {
			t.Errorf("after one display of %d rows: %d encodes, %d measures, %d applies; want ≤ %d, 0, ≤ 1",
				visible, jsonEncodes, jsonMeasures, jsonApplies, 2*visible)
		}
	})
}

// The column follows the rows shown: it widens when a long row comes into
// view, keeps that width when it scrolls away, and a new grid resets it.
func TestJSONWidthFollowsShownRows(t *testing.T) {
	values := make([]string, 3000)
	for i := range values {
		values[i] = "short"
	}

	values[2500] = strings.Repeat("wide-", 600)
	g := oneColumnGrid(values)

	var (
		f     widthFixture
		wantW float64
	)

	onMain(t, func() {
		f = newWidthFixture("ui-json-width-shown", 480)
		f.p.Update(app.RunSnapshot{State: app.RunDone, Grid: g})
		f.show()
	})
	onMain(t, func() {
		wantW = f.p.Table.MeasureTextWidth(f.p.Line(2500), true) + colPadding
		if w := f.width(); w >= wantW-0.5 {
			t.Errorf("before row 2500 is shown: width %v, want < %v", w, wantW)
		}

		objc.Msg(f.p.Table.View, "scrollRowToVisible:", int64(2500))
		f.show()
	})
	onMain(t, func() {
		if w := f.width(); w < wantW-0.5 {
			t.Errorf("row 2500 shown: width %v, want ≥ %v", w, wantW)
		}

		f.p.Table.ScrollToTop()
		f.show()
	})
	onMain(t, func() {
		defer f.close()

		if w := f.width(); w < wantW-0.5 {
			t.Errorf("scrolled back up: width %v, want it kept at ≥ %v", w, wantW)
		}

		f.p.Update(app.RunSnapshot{State: app.RunDone, Grid: oneColumnGrid([]string{"a"})})

		if w := f.width(); w != jsonMinWidth {
			t.Errorf("new grid: width %v, want %v", w, jsonMinWidth)
		}
	})
}

// A zoom step rescales the width to the stored line at the new size, and
// zooming back returns the first width; the same through the grid font
// size (a pane with no size of its own).
func TestJSONWidthFollowsZoom(t *testing.T) {
	long := strings.Repeat("zoom-", 400)
	g := oneColumnGrid([]string{"a", long, "b"})

	var (
		f        widthFixture
		w12, w20 float64
	)

	defer onMain(t, func() { appkit.SetGridFontSize(defaultGridFontSize) })

	onMain(t, func() {
		appkit.SetGridFontSize(defaultGridFontSize)
		f = newWidthFixture("ui-json-width-zoom", 480)
		f.p.Update(app.RunSnapshot{State: app.RunDone, Grid: g})
		f.show()
	})
	onMain(t, func() {
		w12 = f.width()
		if want := f.p.Table.MeasureTextWidth(f.p.Line(1), true) + colPadding; !near(w12, want) {
			t.Errorf("12 pt: width %v, want %v", w12, want)
		}

		resetJSONCounters()
		f.p.SetFontSize(20)
		w20 = f.width()

		if jsonEncodes != 0 {
			t.Errorf("SetFontSize encoded %d rows, want 0 (the reload draws the visible rows)", jsonEncodes)
		}

		if want := f.p.Table.MeasureTextWidth(f.p.Line(1), true) + colPadding; !near(w20, want) || w20 <= w12 {
			t.Errorf("20 pt: width %v, want %v (> %v)", w20, want, w12)
		}

		f.p.SetFontSize(defaultGridFontSize)

		if w := f.width(); !near(w, w12) {
			t.Errorf("back at 12 pt: width %v, want %v", w, w12)
		}

		// The grid font path: the table follows SetGridFontSize, and the
		// row count request on reload notices the change.
		f.p.SetFontSize(0)
		appkit.SetGridFontSize(20)
		f.p.Table.Reload()
	})
	onMain(t, func() {
		defer f.close()

		if w := f.width(); !near(w, w20) {
			t.Errorf("grid font 20 pt: width %v, want %v", w, w20)
		}
	})
}

// A non-ASCII line widens the column to at least its CoreText width, and
// the cell's label is as wide as its text (no ellipsis).
func TestJSONWidthNonASCIIAndNoEllipsis(t *testing.T) {
	g := oneColumnGrid([]string{strings.Repeat("日本語", 400), strings.Repeat("ascii-", 300)})

	var f widthFixture

	onMain(t, func() {
		f = newWidthFixture("ui-json-width-cjk", 480)
		f.p.Update(app.RunSnapshot{State: app.RunDone, Grid: g})
		f.show()
	})
	onMain(t, func() {
		defer f.close()

		objc.Msg(objc.Msg(f.win, "contentView"), "layoutSubtreeIfNeeded")

		col := objc.Send[int64](f.p.Table.View, "columnWithIdentifier:", objc.String("json"))

		for row := range 2 {
			text := f.p.Line(row)
			need := f.p.Table.MeasureTextWidth(text, true)

			if w := f.width(); w < need+colPadding-0.5 {
				t.Errorf("row %d: width %v, want ≥ %v", row, w, need+colPadding)
			}

			cv := objc.Msg(f.p.Table.View, "viewAtColumn:row:makeIfNecessary:", col, int64(row), true)
			if fw := objc.Send[appkit.Rect](objc.Msg(cv, "textField"), "frame").Size.Width; fw < need-0.5 {
				t.Errorf("row %d: label %v wide, text %v: AppKit would cut it with an ellipsis", row, fw, need)
			}
		}
	})
}

// A display pass that widens the column on many rows applies the width
// once.
func TestJSONWidthCoalescesApplies(t *testing.T) {
	values := make([]string, 100)
	for i := range values {
		values[i] = strings.Repeat("c", 1000+10*i)
	}

	g := oneColumnGrid(values)

	var f widthFixture

	onMain(t, func() {
		f = newWidthFixture("ui-json-width-coalesce", 2400)
		f.p.Update(app.RunSnapshot{State: app.RunDone, Grid: g})
		resetJSONCounters()

		col := objc.Send[int64](f.p.Table.View, "columnWithIdentifier:", objc.String("json"))
		for row := range int64(len(values)) {
			objc.Msg(f.p.Table.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)
		}
	})
	onMain(t, func() {
		defer f.close()

		if jsonApplies > 2 {
			t.Errorf("100 widening rows: %d applies, want ≤ 2", jsonApplies)
		}

		if want := f.p.Table.MeasureTextWidth(f.p.Line(99), true) + colPadding; !near(f.width(), want) {
			t.Errorf("width %v, want the widest row's %v", f.width(), want)
		}
	})
}

// For information: what one cell request costs on a 4,096-character CJK
// line at 32 pt, when the line is new (one CoreText measure, as its bound
// is not exact) and when it is the stored widest line (none).
func TestJSONWidthCJKCellCost(t *testing.T) {
	g := oneColumnGrid([]string{strings.Repeat("語", 5000), strings.Repeat("語", 4999)})

	median := func(fn func()) (time.Duration, []time.Duration) {
		times := make([]time.Duration, 5)
		for i := range times {
			start := time.Now()

			fn()

			times[i] = time.Since(start)
		}

		slices.Sort(times)

		return times[2], times
	}

	onMain(t, func() {
		p := newJSONPane(nil, nil, nil, nil)
		keepView(p.View)
		p.Update(app.RunSnapshot{State: app.RunDone, Grid: g})
		p.SetFontSize(32)

		src := jsonSource{p: p}
		src.CellText(0, "json")

		stored, st := median(func() { src.CellText(0, "json") })
		// Row 1 is as wide, so it never becomes the stored line: each
		// request measures it.
		other, ot := median(func() { src.CellText(1, "json") })

		t.Logf("CellText on a 4,096-character CJK line at 32 pt: stored line median %v of %v; other line median %v of %v",
			stored, st, other, ot)
	})
}
