package appkit

import "unicode/utf8"

// MonoMetrics are the advances of a monospaced cell font at one size.
type MonoMetrics struct {
	// Advance is the width of one ASCII character.
	Advance float64
	// Ellipsis is the width of "…".
	Ellipsis float64
	// Other bounds the width of any other rune from above (CJK, emoji,
	// fallback fonts).
	Other float64
}

// MonoWidth returns text's width in a font with metrics m. It is exact
// when text is ASCII apart from "…", and an upper bound otherwise.
func MonoWidth(text string, m MonoMetrics) (w float64, exact bool) {
	var ascii, ellipsis, other int

	for i := 0; i < len(text); {
		if text[i] < utf8.RuneSelf {
			ascii++
			i++

			continue
		}

		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '…' {
			ellipsis++
		} else {
			other++
		}

		i += size
	}

	w = float64(ascii)*m.Advance + float64(ellipsis)*m.Ellipsis + float64(other)*m.Other

	return w, other == 0
}
