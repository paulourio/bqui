//go:build darwin

package appkit

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// linesSrc serves short distinct texts and rules every third row, so the
// pictures hold text, row separators and their crossings with the lines.
type linesSrc struct{ rows int }

func (s linesSrc) NumberOfRows() int { return s.rows }

func (linesSrc) CellText(row int, column string) CellText {
	return CellText{Text: column + "·" + strconv.Itoa(row)}
}

func (linesSrc) RowSeparator(row int) bool { return row%3 == 2 }

// linesPair is a grid with its own lines view and the same grid drawn
// with AppKit's vertical grid lines (the control), in two windows.
type linesPair struct {
	ours, appkit       *Table
	oursWin, appkitWin objc.ID
}

func newLinesPair(rows, cols int) linesPair {
	make1 := func(control bool) (*Table, objc.ID) {
		tbl := NewTable(linesSrc{rows: rows}, TableOptions{})
		win := NewWindow("grid-lines", MakeRect(0, 0, 700, 360))
		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

		// No scrollers: overlay scrollers fade in and out on their own.
		objc.Msg(tbl.Scroll, "setHasVerticalScroller:", false)
		objc.Msg(tbl.Scroll, "setHasHorizontalScroller:", false)

		tc := make([]TableColumn, cols)
		for i := range tc {
			id := "c" + strconv.Itoa(i)
			tc[i] = TableColumn{ID: id, Title: id, Width: float64(60 + 7*(i%5))}
		}

		tbl.SetColumns(tc)
		tbl.Reload()

		if control {
			objc.Msg(tbl.View, "setGridStyleMask:", uint64(1)) // NSTableViewSolidVerticalGridLineMask
			objc.Msg(tbl.lines, "setHidden:", true)
		}

		objc.Msg(win, "orderFront:", objc.Nil)
		settleWindow(win)

		return tbl, win
	}

	var p linesPair
	p.ours, p.oursWin = make1(false)
	p.appkit, p.appkitWin = make1(true)

	return p
}

// settleWindow lays out and draws win: layer-backed views draw when
// Core Animation commits, which flush does at once.
func settleWindow(win objc.ID) {
	objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
	objc.Msg(win, "displayIfNeeded")
	objc.Msg(objc.Cls("CATransaction"), "flush")
}

func (p linesPair) close() {
	objc.Msg(p.oursWin, "close")
	objc.Msg(p.appkitWin, "close")
}

// both applies fn to each grid and lays out and draws its window, and
// reports whether our lines view was due to redraw before it drew.
func (p linesPair) both(fn func(t *Table)) (redraw bool) {
	fn(p.appkit)
	settleWindow(p.appkitWin)

	fn(p.ours)

	before := gridLinesDraws
	settleWindow(p.oursWin)

	return gridLinesDraws != before
}

// pixels renders the part r of view as the window would show it.
func pixels(view objc.ID, r Rect) (data []byte, w, h int) {
	rep := objc.Msg(view, "bitmapImageRepForCachingDisplayInRect:", r)
	if rep == objc.Nil {
		return nil, 0, 0
	}

	objc.Msg(view, "cacheDisplayInRect:toBitmapImageRep:", r, rep)

	w, h = int(objc.Send[int64](rep, "pixelsWide")), int(objc.Send[int64](rep, "pixelsHigh"))
	n := int(objc.Send[int64](rep, "bytesPerRow")) * h

	src := objc.Send[*byte](rep, "bitmapData")
	if src == nil || n <= 0 {
		return nil, 0, 0
	}

	return append([]byte(nil), unsafe.Slice(src, n)...), w, h
}

// diffPixels counts the bytes of a and b that differ by more than 2, and
// describes the first.
func diffPixels(a, b []byte, w, h int) (n int, first string) {
	if len(a) != len(b) {
		return -1, fmt.Sprintf("sizes %d and %d bytes", len(a), len(b))
	}

	row := len(a) / max(h, 1)
	for i := range a {
		if d := int(a[i]) - int(b[i]); d > 2 || d < -2 {
			if n == 0 {
				px := (i % row) / max(row/max(w, 1), 1)
				first = fmt.Sprintf("pixel (%d, %d) byte %d: %d vs %d", px, i/row, i%row, a[i], b[i])
			}

			n++
		}
	}

	return n, first
}

// compare reports where our grid's picture differs from AppKit's.
func (p linesPair) compare(t *testing.T, step string) {
	t.Helper()

	r := objc.Send[Rect](p.ours.Scroll, "bounds")
	ours, w, h := pixels(p.ours.Scroll, r)
	theirs, _, _ := pixels(p.appkit.Scroll, r)

	if ours == nil || theirs == nil {
		t.Errorf("%s: no picture", step)

		return
	}

	if n, first := diffPixels(ours, theirs, w, h); n != 0 {
		t.Errorf("%s: our grid lines differ from AppKit's in %d bytes; first %s", step, n, first)

		if dir := os.Getenv("BQUI_LINES_PNG"); dir != "" {
			name := strings.ReplaceAll(step, " ", "-")
			_ = WritePNG(p.ours.Scroll, filepath.Join(dir, name+"-ours.png"))
			_ = WritePNG(p.appkit.Scroll, filepath.Join(dir, name+"-appkit.png"))
		}
	}
}

// TestGridLinesMatchAppKit: the lines view draws what AppKit's vertical
// grid lines draw, pixel for pixel, where they move: a short table (the
// lines run on below the rows), scrolled down and sideways, after a
// column resize and a column move, in a narrow and a virtualized wide
// grid, and in VisibleImage's picture. It redraws when the lines move and
// not when the grid only scrolls down. Controls: without the lines the
// pictures differ, and the lines view takes no click.
func TestGridLinesMatchAppKit(t *testing.T) {
	onMain(t, func() {
		SharedApplication()

		for _, shape := range []struct {
			name       string
			rows, cols int
		}{
			{"short", 3, 6},
			{"narrow", 400, 14},
			{"wide", 400, wideColThreshold + 20},
		} {
			p := newLinesPair(shape.rows, shape.cols)

			p.compare(t, shape.name+" initial")

			if shape.rows > 10 {
				// The first scroll moves the table's top out from under the
				// header, where the lines start; the next ones move nothing.
				p.both(func(tbl *Table) { ScrollDocumentTo(tbl.Scroll, Point{Y: 1234}) })

				if p.both(func(tbl *Table) { ScrollDocumentTo(tbl.Scroll, Point{Y: 2345}) }) {
					t.Errorf("%s: a vertical scroll redraws the lines", shape.name)
				}

				p.compare(t, shape.name+" scrolled down")
			}

			if shape.cols > 10 {
				if !p.both(func(tbl *Table) { ScrollDocumentTo(tbl.Scroll, Point{X: 333, Y: 1234}) }) {
					t.Errorf("%s: a sideways scroll leaves the lines as they were", shape.name)
				}

				p.compare(t, shape.name+" scrolled sideways")
			}

			if !p.both(func(tbl *Table) { tbl.SetColumnWidth("c4", 141) }) {
				t.Errorf("%s: a column resize leaves the lines as they were", shape.name)
			}

			p.compare(t, shape.name+" column resized")

			if !p.both(func(tbl *Table) { objc.Msg(tbl.View, "moveColumn:toColumn:", int64(1), int64(4)) }) {
				t.Errorf("%s: a column move leaves the lines as they were", shape.name)
			}

			p.compare(t, shape.name+" column moved")

			// VisibleImage draws the lines as the grid shows them. (AppKit's
			// separators came out about twice as dark in the picture as on
			// screen: the control's numbers are logged, not checked.)
			screen, image, ok := lineContrast(p.ours)
			if !ok || maxAbs3(screen) < 3.0/255 || maxDiff3(screen, image) > 2.0/255 {
				t.Errorf("%s: a line in VisibleImage stands out %v from its row, on screen %v (found %v)", shape.name, image, screen, ok)
			}

			if cs, ci, ok := lineContrast(p.appkit); ok {
				t.Logf("%s: AppKit's lines stand out %v on screen, %v in VisibleImage", shape.name, cs, ci)
			}

			p.close()
		}

		// Control: without our lines the pictures differ, so compare sees them.
		p := newLinesPair(30, 6)
		defer p.close()

		objc.Msg(p.ours.lines, "setHidden:", true)
		settleWindow(p.oursWin)

		r := objc.Send[Rect](p.ours.Scroll, "bounds")
		ours, w, h := pixels(p.ours.Scroll, r)
		theirs, _, _ := pixels(p.appkit.Scroll, r)

		if n, _ := diffPixels(ours, theirs, w, h); n == 0 {
			t.Error("control: a grid without lines matches AppKit's lines")
		}

		objc.Msg(p.ours.lines, "setHidden:", false)

		// A click on a line reaches the table.
		x := objc.Send[Rect](p.ours.View, "rectOfColumn:", int64(2)).Origin.X - 1
		pt := objc.Send[Point](p.ours.View, "convertPoint:toView:", Point{X: x + 0.5, Y: 30}, objc.Nil)
		hit := objc.Msg(objc.Msg(p.oursWin, "contentView"), "hitTest:", pt)

		if hit == objc.Nil || !objc.Send[bool](hit, "isDescendantOf:", p.ours.View) {
			t.Errorf("a click on a grid line hits %s, not the table",
				objc.GoString(objc.Msg(objc.Msg(hit, "class"), "description")))
		}
	})
}

// lineContrast is how much the first vertical line in view stands out
// from its row (line minus row, per sRGB channel), on screen and in the
// table's VisibleImage as Copy as Image renders it: in the table's
// appearance, at the window's scale.
func lineContrast(tbl *Table) (screen, image [3]float64, ok bool) {
	a := tbl.visibleArea()
	if a.last < a.first {
		return screen, image, false
	}

	rng := objc.Send[nsRange](tbl.View, "columnsInRect:", a.rows)
	x := objc.Send[Rect](tbl.View, "rectOfColumn:", int64(rng.Location+1)).Origin.X - 1
	row := objc.Send[Rect](tbl.View, "rectOfRow:", int64(a.first))
	y := row.Origin.Y + row.Size.Height/2
	scale := objc.Send[float64](objc.Msg(tbl.View, "window"), "backingScaleFactor")

	// On screen: the scroll view as the window draws it.
	bounds := objc.Send[Rect](tbl.Scroll, "bounds")
	rep := objc.Msg(tbl.Scroll, "bitmapImageRepForCachingDisplayInRect:", bounds)
	objc.Msg(tbl.Scroll, "cacheDisplayInRect:toBitmapImageRep:", bounds, rep)

	at := func(p Point) Point { return objc.Send[Point](tbl.Scroll, "convertPoint:fromView:", p, tbl.View) }
	screen = contrastAt(rep, at(Point{X: x + 0.5, Y: y}), at(Point{X: x - 4, Y: y}), scale)

	size, draw := tbl.VisibleImage()

	var img objc.ID

	DrawAs(tbl.View, func() { img = RenderImage(size, scale, draw) })

	if img == objc.Nil {
		return screen, image, false
	}

	defer objc.Release(img)

	in := func(p Point) Point {
		return Point{X: p.X - a.rows.Origin.X, Y: p.Y - a.rows.Origin.Y + a.headerH}
	}
	image = contrastAt(objc.Msg(objc.Msg(img, "representations"), "firstObject"),
		in(Point{X: x + 0.5, Y: y}), in(Point{X: x - 4, Y: y}), scale)

	return screen, image, true
}

// contrastAt is the sRGB colour of rep at point line minus at point bg,
// both in points from its top-left corner.
func contrastAt(rep objc.ID, line, bg Point, scale float64) [3]float64 {
	srgb := objc.Msg(objc.Cls("NSColorSpace"), "sRGBColorSpace")
	rgb := func(p Point) [3]float64 {
		c := objc.Msg(rep, "colorAtX:y:", int64(p.X*scale), int64(p.Y*scale))
		c = objc.Msg(c, "colorUsingColorSpace:", srgb)

		if c == objc.Nil {
			return [3]float64{}
		}

		return [3]float64{
			objc.Send[float64](c, "redComponent"), objc.Send[float64](c, "greenComponent"), objc.Send[float64](c, "blueComponent"),
		}
	}

	l, b := rgb(line), rgb(bg)

	return [3]float64{l[0] - b[0], l[1] - b[1], l[2] - b[2]}
}

func maxAbs3(v [3]float64) float64 { return max(abs(v[0]), abs(v[1]), abs(v[2])) }

func maxDiff3(a, b [3]float64) float64 {
	return maxAbs3([3]float64{a[0] - b[0], a[1] - b[1], a[2] - b[2]})
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}

	return f
}
