//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

const headerFontSize = 11.0

// TextWidth returns the rendered single-line width of text in the grid's
// regular or mono cell font, or in the table header font.
func TextWidth(text string, font TextFont) float64 {
	return textWidthAt("", gridFontSize, text, font)
}

// FontTextWidth returns the rendered single-line width of text in font
// (an NSFont), as DrawText draws it.
func FontTextWidth(text string, font objc.ID) float64 {
	if text == "" || font == objc.Nil {
		return 0
	}

	var w float64

	objc.WithPool(func() {
		fontKey, _ := attributeKeys()
		attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", font, fontKey)
		w = objc.Send[Size](objc.String(text), "sizeWithAttributes:", attrs).Width
	})

	return w
}

// textWidthAt is TextWidth with cell fonts of family at size, and the
// header font at the title size of cells that size (titleSizeFor).
func textWidthAt(family string, size float64, text string, font TextFont) float64 {
	if font != FontHeader {
		return measureAt(family, size, text, font == FontMono)
	}

	if text == "" {
		return 0
	}

	var w float64

	objc.WithPool(func() {
		w = objc.Send[Size](objc.String(text), "sizeWithAttributes:", headerAttrsAt(titleSizeFor(size))).Width
	})

	return w
}

// maxMeasureFonts bounds the fonts TextSize keeps attributes for; past it
// the cache starts over (a chart uses a handful of fonts).
const maxMeasureFonts = 32

// measureFonts maps a retained font to its retained {NSFont: font}
// dictionary (main thread only).
var measureFonts = map[objc.ID]objc.ID{}

// TextSize returns the rendered single-line size of text in font. Main
// thread only.
func TextSize(text string, font objc.ID) Size {
	if text == "" || font == objc.Nil {
		return Size{}
	}

	var sz Size

	objc.WithPool(func() {
		attrs, ok := measureFonts[font]
		if !ok {
			if len(measureFonts) >= maxMeasureFonts {
				for f, a := range measureFonts {
					objc.Release(a)
					objc.Release(f)
				}

				clear(measureFonts)
			}

			attrs = fontAttributes(font)
			measureFonts[objc.Retain(font)] = attrs
		}

		sz = objc.Send[Size](objc.String(text), "sizeWithAttributes:", attrs)
	})

	return sz
}

// MeasureFonts is how many fonts TextSize caches (tests).
func MeasureFonts() int { return len(measureFonts) }
