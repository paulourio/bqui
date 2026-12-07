//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
)

// fitCanvas sizes a graph canvas to fill its scroll view, so the
// background past a small graph takes clicks and right clicks, and
// centres a w × h drawing across its layers (horizontally top to
// bottom, vertically left to right; lineageview.Fit) by moving the
// canvas's bounds origin: layout coordinates stay the canvas's own, for
// drawing, clicks, scrolling and the minimap. Lineage and Exec Graph
// call it on each layout and, through appkit.OnScrollChange, whenever
// the view resizes or zooms.
func fitCanvas(scroll, canvas objc.ID, w, h float64, dir dag.Dir) {
	clip := objc.Send[appkit.Rect](objc.Msg(scroll, "contentView"), "bounds").Size
	size, off := lineageview.Fit(w, h, clip.Width, clip.Height, dir)

	if f := objc.Send[appkit.Rect](canvas, "frame").Size; f.Width != size.W || f.Height != size.H {
		appkit.SetFrameSize(canvas, size.W, size.H)
	}

	appkit.SetBoundsOrigin(canvas, appkit.Point{X: -off.X, Y: -off.Y})
}
