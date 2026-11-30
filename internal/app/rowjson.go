package app

import (
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/settings"
)

// MaxRowJSONBytes caps a row's indented JSON in the inspector: the same
// 64 KiB as job SQL (MaxShownSQLBytes) and a single inspector value
// (results.MaxInspectorRunes). The text is set in one piece on the main
// thread, and 64 KiB is about 2,600 lines; Copy Row as JSON and the
// value tree still reach the whole row.
const MaxRowJSONBytes = 64 << 10

// maxRowJSONLabel is MaxRowJSONBytes as the cut note names it.
const maxRowJSONLabel = "64 KiB"

// JSONWidth reads [ui.results] json_width from the user file's [ui]
// table: the line width of a row's JSON in the inspector and in Copy Row
// as JSON. A missing or invalid value gives results.DefaultColumns; the
// table's warnings come with SpillLimit, which reads it too.
func JSONWidth(ui map[string]any) int {
	values, _ := settings.ReadUI(ui, "results")
	if cols, ok := values["json_width"].(int); ok {
		return cols
	}

	return results.DefaultColumns
}

// RowJSON is a result row as the inspector shows it for the JSON view.
type RowJSON struct {
	Text  string             // indented JSON, at most MaxRowJSONBytes
	Spans []results.JSONSpan // syntax runs of Text (byte offsets)
	Note  string             // why Text is cut; "" when it is whole
}

// ShownRowJSON prepares a row for the inspector: the console's JSON
// encoding laid out at cols columns (results.IndentRowJSONLimit), cut at
// MaxRowJSONBytes with a note, and its syntax runs. It does work
// proportional to the row, so call it off the main thread.
func ShownRowJSON(fields []results.Field, row []any, cols int) RowJSON {
	ind := results.IndentRowJSONLimit(fields, row, MaxRowJSONBytes, cols)

	text, cut := ind.Text, ind.Cut
	if !utf8.ValidString(text) {
		// A JSON-typed value may carry invalid UTF-8, which AppKit
		// would turn into no text at all. A replacement can be longer
		// than the bytes it replaces, so cut again to the cap.
		text = strings.ToValidUTF8(text, "\uFFFD")
		if len(text) > MaxRowJSONBytes {
			n := MaxRowJSONBytes
			for n > 0 && !utf8.RuneStart(text[n]) {
				n--
			}

			text, cut = text[:n], true
		}
	}

	v := RowJSON{Text: text, Spans: results.JSONSpans(text)}
	if cut {
		v.Note = "… Cut at " + maxRowJSONLabel + ". The row is " + Bytes(int64(ind.CompactBytes)) +
			" as compact JSON; Copy Row as JSON in the JSON view copies all of it."
	}

	return v
}
