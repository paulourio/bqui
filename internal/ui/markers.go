package ui

import (
	"bytes"
	"unicode/utf8"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/editor"
)

// markers converts a settings file's problems into the TOML view's
// markers. bqconfig counts a problem's column in UTF-8 bytes; Monaco
// counts it in UTF-16 code units, so each column is converted with the
// text of its line.
func markers(text []byte, problems []bqconfig.Problem) []editor.Marker {
	out := make([]editor.Marker, 0, len(problems))
	for _, pr := range problems {
		col := pr.Column
		if line, ok := lineText(text, pr.Line); ok {
			col = utf16Column(line, pr.Column)
		}

		out = append(out, editor.Marker{Line: pr.Line, Column: col, Message: pr.Message, Warning: pr.Warning})
	}

	return out
}

// lineText returns the 1-based line n of text, without its line break.
func lineText(text []byte, n int) ([]byte, bool) {
	if n < 1 {
		return nil, false
	}

	for ; n > 1; n-- {
		i := bytes.IndexByte(text, '\n')
		if i < 0 {
			return nil, false
		}

		text = text[i+1:]
	}

	if i := bytes.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}

	return bytes.TrimSuffix(text, []byte{'\r'}), true
}

// utf16Column converts a 1-based UTF-8 byte column on line into the 1-based
// UTF-16 column Monaco uses. A column past the line's end lands just after
// its last character; a column inside a character counts that character.
// Invalid UTF-8 counts one unit per byte, as the editor's text mirror does.
func utf16Column(line []byte, byteCol int) int {
	end := min(max(byteCol-1, 0), len(line))
	units := 0

	for i := 0; i < end; {
		r, size := utf8.DecodeRune(line[i:])
		i += size

		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
	}

	return units + 1
}
