//go:build darwin

package appkit

import (
	"math"
	"slices"
	"testing"
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// imageTable is a table of rows rows and three 80 pt columns, filling a
// 400 × 300 pt window: narrower than the window, so VisibleImage cuts
// the space past the last column.
func imageTable(t *testing.T, rows int) (*Table, objc.ID) {
	t.Helper()

	tbl := NewTable(echoSrc{rows: rows}, TableOptions{})
	win := NewWindow("table-image-test", MakeRect(0, 0, 400, 300))

	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
	tbl.SetColumns([]TableColumn{{ID: "a", Title: "A", Width: 80}, {ID: "b", Title: "B", Width: 80}, {ID: "c", Title: "C", Width: 80}})
	tbl.Reload()
	objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

	return tbl, win
}

// tableGeometry is the header height, the row pitch and the right edge
// of the last column.
func tableGeometry(tbl *Table) (headerH, pitch, right float64) {
	headerH = objc.Send[Rect](objc.Msg(tbl.View, "headerView"), "bounds").Size.Height
	pitch = objc.Send[Rect](tbl.View, "rectOfRow:", int64(1)).Origin.Y - objc.Send[Rect](tbl.View, "rectOfRow:", int64(0)).Origin.Y
	right = maxX(objc.Send[Rect](tbl.View, "rectOfColumn:", int64(2)))

	return headerH, pitch, right
}

// The picture is the titles over whole rows, cut to the last column:
// a few rows give a short picture, many rows the rows in view, and a
// row half scrolled out is left out.
func TestTableVisibleImageArea(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		few, win := imageTable(t, 3)
		defer objc.Msg(win, "close")

		headerH, pitch, right := tableGeometry(few)
		if headerH <= 0 || pitch <= 0 || right < 240 {
			t.Fatalf("geometry: header %v, pitch %v, right %v", headerH, pitch, right)
		}

		size, _ := few.VisibleImage()
		if want := (Size{Width: right, Height: headerH + 3*pitch}); size != want {
			t.Errorf("3 rows: size %+v, want %+v (the titles over 3 rows, %v pt wide)", size, want, right)
		}

		many, win2 := imageTable(t, 500)
		defer objc.Msg(win2, "close")

		clip := objc.Msg(many.Scroll, "contentView")
		view := objc.Send[Rect](clip, "bounds").Size.Height

		check := func(step string) {
			t.Helper()

			size, _ := many.VisibleImage()
			a := many.visibleArea()
			rows := (size.Height - headerH) / pitch

			if size.Width != right || rows < 1 || math.Abs(rows-math.Round(rows)) > 1e-6 || size.Height > view+1 {
				t.Errorf("%s: size %+v, %v rows of %v pt; want %v wide, whole rows, at most the %v pt in view", step, size, rows, pitch, right, view)
			}

			first := objc.Send[Rect](many.View, "rectOfRow:", int64(a.first))
			if vis := objc.Send[Rect](many.View, "visibleRect"); first.Origin.Y < vis.Origin.Y-0.5 {
				t.Errorf("%s: first row %d starts at %v, above the visible top %v", step, a.first, first.Origin.Y, vis.Origin.Y)
			}

			if a.last-a.first+1 != int(math.Round(rows)) {
				t.Errorf("%s: rows %d–%d, but the picture holds %v", step, a.first, a.last, rows)
			}
		}

		check("top")

		top := objc.Send[Rect](clip, "bounds").Origin.Y
		objc.Msg(clip, "scrollToPoint:", Point{X: 0, Y: top + 10.5*pitch})
		objc.Msg(many.Scroll, "reflectScrolledClipView:", clip)

		if a := many.visibleArea(); a.first < 10 {
			t.Errorf("scrolled 10.5 rows: first row %d, want the first whole row (11 or after)", a.first)
		}

		check("half a row scrolled")
	})
}

// The picture leaves out the selection highlight and keeps the
// selection; drawing the selected rows as they show (the control)
// differs from the unselected picture.
func TestTableVisibleImageSelection(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		tbl, win := imageTable(t, 3)
		defer objc.Msg(win, "close")

		render := func() []byte {
			size, draw := tbl.VisibleImage()
			img := RenderImage(size, 1, draw)

			if img == objc.Nil {
				t.Fatal("no image")
			}

			defer objc.Release(img)

			return bytesOf(objc.Msg(img, "TIFFRepresentation"))
		}

		plain := render()

		tbl.SelectRows(0, 1)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		if got := render(); !slices.Equal(got, plain) {
			t.Error("the picture with rows 0–1 selected differs from the unselected one")
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{0, 1}) {
			t.Errorf("selection after the picture: %v, want [0 1]", got)
		}

		if rv := objc.Msg(tbl.View, "rowViewAtRow:makeIfNecessary:", int64(0), false); rv == objc.Nil || !objc.Send[bool](rv, "isSelected") {
			t.Error("row 0's view no longer shows selected")
		}

		// Control: the rows drawn without withoutSelection.
		a := tbl.visibleArea()
		img := RenderImage(Size{Width: a.width, Height: a.headerH + a.rows.Size.Height}, 1, func() {
			FillRect(MakeRect(0, 0, a.width, a.headerH+a.rows.Size.Height), objc.Msg(tbl.View, "backgroundColor"))
			drawViewPart(a.header, a.headerRect, MakeRect(0, 0, a.width, a.headerH))
			drawViewPart(tbl.View, a.rows, MakeRect(0, a.headerH, a.width, a.rows.Size.Height))
		})

		defer objc.Release(img)

		if slices.Equal(bytesOf(objc.Msg(img, "TIFFRepresentation")), plain) {
			t.Error("control: the selected rows drawn as shown match the unselected picture")
		}
	})
}

// An empty table has titles only; a table with no columns gives none.
func TestTableVisibleImageEmpty(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		tbl, win := imageTable(t, 0)
		defer objc.Msg(win, "close")

		headerH, _, _ := tableGeometry(tbl)
		if size, _ := tbl.VisibleImage(); size.Height != headerH || size.Width < 240 {
			t.Errorf("no rows: size %+v, want the %v pt titles", size, headerH)
		}

		tbl.SetColumns(nil)
		tbl.Reload()

		if size, _ := tbl.VisibleImage(); size != (Size{}) {
			t.Errorf("no columns: size %+v, want none", size)
		}
	})
}

// bytesOf copies an NSData's bytes.
func bytesOf(data objc.ID) []byte {
	n := objc.Send[uint64](data, "length")
	out := make([]byte, n)

	if n > 0 {
		objc.Msg(data, "getBytes:length:", uintptr(unsafe.Pointer(&out[0])), n)
	}

	return out
}
