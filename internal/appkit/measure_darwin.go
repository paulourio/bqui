//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// TextFont selects the font TextWidth measures with.
type TextFont int

// Fonts for TextWidth.
const (
	FontRegular TextFont = iota
	FontMono
	FontHeader
)

const headerFontSize = 11.0

// headerAttrs is the retained {NSFont: header font} dictionary TextWidth
// measures headers with (the header font never changes).
var headerAttrs objc.ID

// TextWidth returns the rendered single-line width of text in the grid's
// regular or mono cell font, or in the table header font.
func TextWidth(text string, font TextFont) float64 {
	if font != FontHeader {
		return MeasureGridTextWidth(text, font == FontMono)
	}

	if text == "" {
		return 0
	}

	var w float64

	objc.WithPool(func() {
		if headerAttrs == objc.Nil {
			headerAttrs = fontAttributes(objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", headerFontSize))
		}

		w = objc.Send[Size](objc.String(text), "sizeWithAttributes:", headerAttrs).Width
	})

	return w
}
