package app

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/settings"
)

// Tiers of a row's laid-out JSON in the inspector. Up to RowJSONColorBytes
// it is shown with syntax colors, up to RowJSONPlainBytes as plain text,
// and past that not at all: a note gives its size and line count. Both
// bounds are provisional, set from timings in the test VM; they are still
// to be measured on Apple silicon (docs/ROADMAP.md).
const (
	RowJSONColorBytes = 64 << 10
	RowJSONPlainBytes = 1 << 20
)

// Every copy to the pasteboard stops at MaxCopyBytes of text or
// MaxCopyLines lines, whichever comes first, and says to use Export,
// which streams to a file. The line cap counts the output units of a
// multi-row copy (TSV grid lines, NDJSON rows); a single row or value
// has only the byte cap, and one larger than it copies nothing.
const (
	MaxCopyBytes = 32 << 20
	MaxCopyLines = 100_000
)

// Labels of the bounds above, as the notes name them.
const (
	rowJSONColorLabel = "64 KiB"
	MaxCopyLabel      = "32 MiB"
	maxLayoutLabel    = "8 MiB" // results.MaxLayoutBytes
)

// JSONWidth reads [ui.results] json_width from the user file's [ui]
// table: the line width of a row's JSON in the inspector, its copy button
// and Copy Row as Indented JSON. A missing or invalid value gives
// results.DefaultColumns; the table's warnings come with SpillLimit,
// which reads it too.
func JSONWidth(ui map[string]any) int {
	values, _ := settings.ReadUI(ui, "results")
	if cols, ok := values["json_width"].(int); ok {
		return cols
	}

	return results.DefaultColumns
}

// RowJSON is a result row as the inspector shows it for the JSON view.
type RowJSON struct {
	Text  string             // laid-out JSON; "" when the row is too large to show
	Spans []results.JSONSpan // syntax runs of Text (byte offsets); nil when Text is plain
	Note  string             // why Text is plain or missing; "" when it is colored
}

// ShownRowJSON prepares a row for the inspector: the console's JSON
// encoding laid out at cols columns (results.IndentRowJSON), in the tier
// its size falls in (see RowJSONColorBytes). It lays out the whole row,
// up to results.MaxLayoutBytes, so call it off the main thread.
func ShownRowJSON(fields []results.Field, row []any, cols int) RowJSON {
	text := results.IndentRowJSON(fields, row, cols)
	if !utf8.Valid(text) {
		// A JSON-typed value may carry invalid UTF-8, which AppKit would
		// turn into no text at all. A replacement can be longer than the
		// bytes it replaces, so the tier follows the replaced text.
		text = bytes.ToValidUTF8(text, []byte("�"))
	}

	switch {
	case len(text) > RowJSONPlainBytes:
		return RowJSON{Note: tooLargeNote(len(text), bytes.Count(text, []byte{'\n'})+1)}
	case len(text) > RowJSONColorBytes:
		return RowJSON{Text: string(text), Note: "Shown without colors: the row is " + Bytes(int64(len(text))) +
			" as JSON, more than " + rowJSONColorLabel + "."}
	}

	s := string(text)

	return RowJSON{Text: s, Spans: results.JSONSpans(s)}
}

func tooLargeNote(size, lines int) string {
	unit := " lines)"
	if lines == 1 {
		unit = " line)"
	}

	about := "The row is " + Bytes(int64(size)) + " as JSON (" + Count(uint64(lines)) + unit //nolint:gosec // non-negative
	if size > MaxCopyBytes {
		return about + ", too large to show or copy here. Export the result to get all of it."
	}

	return about + ", too large to show here. The copy button copies all of it."
}

// CopyKind is what a copy takes and the form it puts it in.
type CopyKind int

// RowCopy names the row forms of CopyKind.
type RowCopy = CopyKind

// Copy kinds: three forms of one row, two of a line selection, one
// cell, and a schema.
const (
	CopyRowJSON     CopyKind = iota // a row as compact JSON on one line
	CopyRowIndented                 // a row as laid-out JSON, as the inspector shows it
	CopyRowValues                   // a row's value tree as "path<TAB>value" lines
	CopyTSV                         // lines' whole values, with the header
	CopyNDJSON                      // the rows behind lines, one compact JSON object each
	CopyCell                        // one cell's whole value
	CopySchema                      // a table's schema, or one field, as BigQuery API JSON
)

// CopyRow returns what copying a row in form puts on the pasteboard, the
// indented form laid out at cols columns. A copy past MaxCopyBytes is
// refused: text is "" and msg says why and points to Export. It does work
// proportional to the row, so call it off the main thread.
func CopyRow(form RowCopy, fields []results.Field, row []any, cols int) (text, msg string) {
	return copyRow(form, fields, row, cols, MaxCopyBytes, MaxCopyLabel)
}

func copyRow(form RowCopy, fields []results.Field, row []any, cols, limit int, limitLabel string) (text, msg string) {
	refuse := func(what string) (string, string) {
		return "", refusal("the row's "+what, limitLabel)
	}

	switch form {
	case CopyRowValues:
		tree := results.Tree(fields, row)
		if size := results.ValuesSize(tree); size > limit {
			return refuse("values take " + Bytes(int64(size)) + ",")
		}

		text, _ := results.ValuesText(tree, limit)

		return text, ""
	case CopyRowIndented:
		laid, compact := results.IndentRowJSONReport(fields, row, cols)
		if len(laid) > limit {
			return refuse("indented JSON is " + Bytes(int64(len(laid))) + ",")
		}

		if compact {
			return string(laid), compactNote(len(laid))
		}

		return string(laid), ""
	default:
		compact := results.AppendRowJSON(nil, fields, row)
		if len(compact) > limit {
			return refuse("JSON is " + Bytes(int64(len(compact))) + ",")
		}

		return string(compact), ""
	}
}

// compactNote says an indented row copy is compact JSON instead, because
// laying out size bytes of JSON is past what the layout handles.
func compactNote(size int) string {
	if size > results.MaxLayoutBytes {
		return "Copied as compact JSON: the row is " + Bytes(int64(size)) + ", more than the " + maxLayoutLabel +
			" the layout handles."
	}

	return "Copied as compact JSON: laid out, the row would be too large."
}

// WrapWords breaks s into lines of at most width bytes at spaces, for a
// note shown in a view that does not wrap. A word longer than width keeps
// a line of its own; existing line breaks stay.
func WrapWords(s string, width int) string {
	var b strings.Builder

	for i, para := range strings.Split(s, "\n") {
		if i > 0 {
			b.WriteByte('\n')
		}

		n := 0

		for j, w := range strings.Fields(para) {
			if j > 0 {
				if n+1+len(w) > width {
					b.WriteByte('\n')

					n = 0
				} else {
					b.WriteByte(' ')
					n++
				}
			}

			b.WriteString(w)
			n += len(w)
		}
	}

	return b.String()
}
