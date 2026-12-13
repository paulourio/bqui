package appkit

import (
	"strings"
	"unicode/utf8"
)

// cleanSpanText is a span's text as the text views show it, and its UTF-16
// length (0 for an empty span, which they skip). Each byte that is not
// valid UTF-8, each NUL and each U+FEFF becomes one U+FFFD, so the text
// keeps one UTF-16 unit for each of them, as sqlmap counts the SQL text
// (Doc.utf16) when it places StatementPane boxes, and NSString neither ends
// the text at the NUL nor drops a leading U+FEFF. Text without them is
// returned as is, without allocating.
func cleanSpanText(t string) (string, uint64) {
	var n uint64

	for i := 0; i < len(t); {
		c := t[i]
		if c < utf8.RuneSelf {
			if c == 0 {
				return replaceSpanText(t, i, n)
			}

			n++
			i++

			continue
		}

		r, size := utf8.DecodeRuneInString(t[i:])
		if size == 1 || r == byteOrderMark { // an invalid byte, or the byte order mark
			return replaceSpanText(t, i, n)
		}

		n += units16(r)
		i += size
	}

	return t, n
}

// replaceSpanText finishes cleanSpanText from byte i of t, n UTF-16 units
// in, writing U+FFFD for each byte or character it replaces.
func replaceSpanText(t string, i int, n uint64) (string, uint64) {
	var b strings.Builder

	b.Grow(len(t) + 2)
	b.WriteString(t[:i])

	for i < len(t) {
		r, size := utf8.DecodeRuneInString(t[i:])
		if r == 0 || r == byteOrderMark {
			r = utf8.RuneError
		}

		b.WriteRune(r) // an invalid byte decodes as RuneError, size 1
		n += units16(r)
		i += size
	}

	return b.String(), n
}

// byteOrderMark is U+FEFF, which NSString drops when it leads UTF-8 text.
const byteOrderMark = 0xFEFF

// units16 is r's UTF-16 length.
func units16(r rune) uint64 {
	if r >= 0x10000 {
		return 2
	}

	return 1
}
