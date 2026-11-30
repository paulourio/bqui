//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

const headerFontSize = 11.0

// headerAttrs is the retained {NSFont: header font} dictionary TextWidth
// measures headers with (dropped when the interface size changes).
var headerAttrs objc.ID

// TextWidth returns the rendered single-line width of text in the grid's
// regular or mono cell font, or in the table header font.
func TextWidth(text string, font TextFont) float64 {
	return textWidthAt(gridFontSize, text, font)
}

// textWidthAt is TextWidth with cell fonts of the given size.
func textWidthAt(size float64, text string, font TextFont) float64 {
	if font != FontHeader {
		return measureAt(size, text, font == FontMono)
	}

	if text == "" {
		return 0
	}

	var w float64

	objc.WithPool(func() {
		if headerAttrs == objc.Nil {
			headerAttrs = fontAttributes(objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", UISize(headerFontSize)))
		}

		w = objc.Send[Size](objc.String(text), "sizeWithAttributes:", headerAttrs).Width
	})

	return w
}
