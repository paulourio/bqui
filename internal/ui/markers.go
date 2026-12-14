package ui

import (
	"bytes"
	"cmp"
	"slices"
	"unicode/utf8"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/editor"
)

// markers converts a settings file's problems into the TOML view's
// markers. bqconfig counts a problem's column in UTF-8 bytes; Monaco
// counts it in UTF-16 code units, so each column is converted with the
// text of its line. The text is walked once, problems taken in line and
// column order, so a large file with many problems (one per unknown key)
// costs O(text + problems log problems), not O(text × problems).
func markers(text []byte, problems []bqconfig.Problem) []editor.Marker {
	out := make([]editor.Marker, len(problems))
	order := make([]int, len(problems))

	for i, pr := range problems {
		order[i] = i
		out[i] = editor.Marker{Line: pr.Line, Column: pr.Column, Message: pr.Message, Warning: pr.Warning}
	}

	slices.SortFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(problems[a].Line, problems[b].Line), cmp.Compare(problems[a].Column, problems[b].Column))
	})

	var (
		lineNo = 1    // the line rest starts
		rest   = text // the text from line lineNo on
		line   []byte // line lineNo, without its break
		have   bool   // line is set for lineNo
		pos    int    // bytes of line already counted
		units  int    // UTF-16 units of line[:pos]
	)

	for _, i := range order {
		want := problems[i].Line
		if want < 1 {
			continue
		}

		for lineNo < want {
			j := bytes.IndexByte(rest, '\n')
			if j < 0 {
				rest = nil

				break
			}

			rest, lineNo, have = rest[j+1:], lineNo+1, false
		}

		if lineNo != want {
			continue // past the last line: the column stays as bqconfig gave it
		}

		if !have {
			line = rest
			if j := bytes.IndexByte(line, '\n'); j >= 0 {
				line = line[:j]
			}

			line = bytes.TrimSuffix(line, []byte{'\r'})
			have, pos, units = true, 0, 0
		}

		end := min(max(problems[i].Column-1, 0), len(line))
		pos, units = advance16(line, pos, units, end)
		out[i].Column = units + 1
	}

	return out
}

// advance16 counts the UTF-16 units of line from byte pos, holding units
// units before it, up to byte end; it returns where the count stopped (at
// or past end, never inside a character) and the units up to there.
// Invalid UTF-8 counts one unit per byte, as the editor's text mirror
// does.
func advance16(line []byte, pos, units, end int) (int, int) {
	for pos < end {
		r, size := utf8.DecodeRune(line[pos:])
		pos += size

		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
	}

	return pos, units
}

// utf16Column converts a 1-based UTF-8 byte column on line into the 1-based
// UTF-16 column Monaco uses. A column past the line's end lands just after
// its last character; a column inside a character counts that character.
func utf16Column(line []byte, byteCol int) int {
	_, units := advance16(line, 0, 0, min(max(byteCol-1, 0), len(line)))

	return units + 1
}
