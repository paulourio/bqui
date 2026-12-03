//go:build darwin

package smoke

import (
	"math"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// resultsImageSQL gives two one-line rows, far shorter than the results
// pane, so the picture must leave out the space below them. The fake
// orders' columns are wider than the pane: the picture ends at its edge
// (TestTableVisibleImageArea covers columns narrower than the pane).
const (
	resultsImageSQL  = "SELECT order_id, total FROM orders LIMIT 2"
	resultsImageRows = 2
	copyTableImage   = "Copy ▸ Visible Rows as Image" // a menu path (appkit.FindMenuItem)
)

// resultsImageResult is what Copy as Image on the results grid copied.
type resultsImageResult struct {
	Copy     imageCopy
	Size     appkit.Size // the picture, in points
	Area     appkit.Size // the grid's scroll view
	VisibleW float64     // the table's width in view
	HeaderH  float64     // the column titles' height
	Pitch    float64     // a row's height, spacing included
	Right    float64     // the last column's right edge
	Selected []int       // the grid's selection after the copy
	// Row0 and Row1 are the picture's pixels near the left edge of row 0
	// (selected) and row 1: the same colour when the selection is left
	// out.
	Row0, Row1 [3]uint32
}

// resultsImageFlow selects the first row of a small result and copies
// the grid as an image from its context menu.
func resultsImageFlow(s *ui.Shell, dir string) resultsImageResult {
	var r resultsImageResult

	waitRun(s, func() { s.SelectTab(ui.TabResults); s.RunSQL(resultsImageSQL) })
	waitMain(loadTimeout, func() bool { return s.Results.Table.Rows() == resultsImageRows })

	onMain(func() {
		t := s.Results.Table
		t.SelectRows(0, 0)

		r.Size, _ = t.VisibleImage()
		r.Area = appkit.ViewBounds(t.Scroll).Size
		r.VisibleW = objc.Send[appkit.Rect](t.View, "visibleRect").Size.Width
		r.HeaderH = objc.Send[appkit.Rect](objc.Msg(t.View, "headerView"), "bounds").Size.Height
		r.Pitch = objc.Send[appkit.Rect](t.View, "rectOfRow:", int64(1)).Origin.Y -
			objc.Send[appkit.Rect](t.View, "rectOfRow:", int64(0)).Origin.Y

		for i := range objc.Send[int64](t.View, "numberOfColumns") {
			c := objc.Send[appkit.Rect](t.View, "rectOfColumn:", i)
			r.Right = max(r.Right, c.Origin.X+c.Size.Width)
		}

		r.Copy.Dark = appearanceDark(t.View)
		r.Copy.Want = wantPixels(t.View, r.Size)

		if _, ok := appkit.FindMenuItem(s.Results.MenuItems(1, ""), copyTableImage); ok {
			r.Copy.Menu = append(r.Copy.Menu, copyTableImage)
		}

		r.Copy.Enabled = len(r.Copy.Menu) > 0 // the menu item stands for the button
	})

	pasteImage(s, dir, "copied-table.png", &r.Copy, func() { s.Results.RunMenuItem(copyTableImage, 1, "") })
	onMain(func() { r.Selected = s.Results.Table.SelectedRows() })

	if m := r.Copy.img; m != nil && r.Size.Height > 0 {
		px := float64(m.Bounds().Dy()) / r.Size.Height
		at := func(row float64) [3]uint32 {
			c, g, b, _ := m.At(int(2*px), int((r.HeaderH+(row+0.5)*r.Pitch)*px)).RGBA()

			return [3]uint32{c >> 8, g >> 8, b >> 8}
		}
		r.Row0, r.Row1 = at(0), at(1)
	}

	return r
}

func resultsImageChecks(rep *Report, r resultsImageResult) {
	c := r.Copy
	darkOK := (c.CornerLum < 0.5) == c.Dark

	rep.check("results-copy-image", c.Err == "" && c.Got == c.Want && c.TIFF > 0 && c.Colors > 2 && darkOK &&
		slices.Equal(c.Menu, []string{copyTableImage}) && strings.HasPrefix(c.Status, "Copied the table as an image"),
		"%s", c)

	wantH := r.HeaderH + resultsImageRows*r.Pitch
	wantW := min(r.Right, r.VisibleW)
	rep.check("results-copy-image-trim", r.Size.Width == wantW && math.Abs(r.Size.Height-wantH) < 0.5 &&
		r.Size.Height < r.Area.Height,
		"picture %.1f × %.1f pt, want %.1f × %.1f (columns end at %.1f, %.1f in view; titles %.1f + %d rows of %.1f) inside the %.1f × %.1f pt grid",
		r.Size.Width, r.Size.Height, wantW, wantH, r.Right, r.VisibleW, r.HeaderH, resultsImageRows, r.Pitch, r.Area.Width, r.Area.Height)

	near := true
	for i := range 3 {
		near = near && math.Abs(float64(r.Row0[i])-float64(r.Row1[i])) <= 8
	}

	rep.check("results-copy-image-selection", near && slices.Equal(r.Selected, []int{0}),
		"row 0 (selected) %v, row 1 %v; selection after %v, want [0]", r.Row0, r.Row1, r.Selected)
}
