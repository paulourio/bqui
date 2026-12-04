//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

// Column titles zoom with their table: a table drawn at its own cell size
// (SetFontSize) sets its titles in the header font scaled by that size
// over the grid size, and its header row grows when they no longer fit.

// headerTitlePad is the room the header row keeps above and below a
// title line, in points: the default 28-point row holds system-font titles
// up to about 18 points.
const headerTitlePad = 3.0

// TitleFontSize returns the size of the table's column titles: the header
// font at the interface size, scaled by the table's cell size over the
// grid size, so a zoomed table's titles zoom with its cells.
func (t *Table) TitleFontSize() float64 { return titleSizeFor(t.FontSize()) }

// titleSizeFor is the column-title size of a table whose cells are drawn
// at cell points.
func titleSizeFor(cell float64) float64 {
	size := uiTitleSize()
	if cell <= 0 || gridFontSize <= 0 || cell == gridFontSize {
		return size
	}

	return size * cell / gridFontSize
}

// HeaderHeight returns the height of the table's header row (0: none).
func (t *Table) HeaderHeight() float64 {
	header := objc.Msg(t.View, "headerView")
	if header == objc.Nil {
		return 0
	}

	return objc.Send[Rect](header, "frame").Size.Height
}

// TitleFont returns the point size of column id's title as its header
// cell draws it (0: no such column).
func (t *Table) TitleFont(id string) float64 {
	col, ok := t.colByID[id]
	if !ok {
		return 0
	}

	var size float64

	objc.WithPool(func() {
		cell := objc.Msg(col, "headerCell")
		fontKey, _ := attributeKeys()

		str := objc.Msg(cell, "attributedStringValue")
		if objc.Send[uint64](str, "length") > 0 {
			if font := objc.Msg(str, "attribute:atIndex:effectiveRange:", fontKey, uint64(0), objc.Nil); font != objc.Nil {
				size = objc.Send[float64](font, "pointSize")

				return
			}
		}

		size = objc.Send[float64](objc.Msg(cell, "font"), "pointSize")
	})

	return size
}

// fitHeaderHeight makes the header row tall enough for titles at
// TitleFontSize: its own height, or the title line plus headerTitlePad
// above and below when that is taller. It records the size applied.
func (t *Table) fitHeaderHeight() {
	t.titleSize = t.TitleFontSize()

	header := objc.Msg(t.View, "headerView")
	if header == objc.Nil {
		return
	}

	frame := objc.Send[Rect](header, "frame")
	if t.headerH0 == 0 {
		t.headerH0 = frame.Size.Height
	}

	var line float64

	objc.WithPool(func() {
		font := objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", t.titleSize)
		line = objc.Send[float64](font, "ascender") - objc.Send[float64](font, "descender") + objc.Send[float64](font, "leading")
	})

	h := max(t.headerH0, math.Ceil(line+2*headerTitlePad))
	if h == frame.Size.Height {
		return
	}

	objc.Msg(header, "setFrameSize:", Size{Width: frame.Size.Width, Height: h})

	if corner := objc.Msg(t.View, "cornerView"); corner != objc.Nil {
		w := objc.Send[Rect](corner, "frame").Size.Width
		objc.Msg(corner, "setFrameSize:", Size{Width: w, Height: h})
	}

	if scroll := objc.Msg(t.View, "enclosingScrollView"); scroll != objc.Nil {
		objc.Msg(scroll, "tile")
	}
}

// Header measurement (TextWidth, textWidthAt): headerAttrs holds the
// retained {NSFont: header font} at the interface size, and
// scaledHeaderAttrs the last other size measured (one zoomed table fits
// its titles at one size).
var (
	headerAttrs       objc.ID
	scaledHeaderAttrs objc.ID
	scaledHeaderSize  float64
)

// headerAttrsAt returns the retained attributes of the header font at size
// (owned by the cache).
func headerAttrsAt(size float64) objc.ID {
	if size == uiTitleSize() {
		if headerAttrs == objc.Nil {
			headerAttrs = fontAttributes(objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", size))
		}

		return headerAttrs
	}

	if scaledHeaderAttrs == objc.Nil || scaledHeaderSize != size {
		if scaledHeaderAttrs != objc.Nil {
			objc.Release(scaledHeaderAttrs)
		}

		scaledHeaderAttrs = fontAttributes(objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", size))
		scaledHeaderSize = size
	}

	return scaledHeaderAttrs
}

// releaseHeaderAttrs drops the cached header attributes (the interface
// size changed).
func releaseHeaderAttrs() {
	for _, a := range []*objc.ID{&headerAttrs, &scaledHeaderAttrs} {
		if *a != objc.Nil {
			objc.Release(*a)
			*a = objc.Nil
		}
	}

	scaledHeaderSize = 0
}
