package app

import (
	"bytes"
	"encoding/base64"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/settings"
)

// Tiers of a row's laid-out JSON in the inspector. Up to RowJSONPlainBytes
// it is shown, with each line cut at JSONLineRunes; past that only a note
// gives its size and line count. The shown text has syntax colors while it
// holds at most RowJSONColorRuns keys and values, and is plain past that.
//
// Measured on an M4 Mac mini (TestSpansCostProbe, docs/ROADMAP.md): each
// colored key or value costs about 0.77 µs on the main thread whatever its
// length, so 100,000 take about 80 ms; plain text with short lines takes
// about 50 ms at 8 MiB, scrolled to its end. Colors are bounded by count,
// not bytes: a row of small numbers has four times the colored values per
// byte of a row of objects.
const (
	RowJSONColorRuns  = 100_000
	RowJSONPlainBytes = 8 << 20 // results.MaxLayoutBytes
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
	MaxCopyLabel   = "32 MiB"
	maxLayoutLabel = "8 MiB" // results.MaxLayoutBytes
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
	Text  string             // laid-out JSON with long lines cut; "" when the row is too large to show
	Spans []results.JSONSpan // syntax runs of Text (byte offsets); nil when Text is plain
	Cuts  []TextRange        // the LineCutNote after each cut line in Text, in order
	Note  string             // why Text is plain or missing; "" when it is colored
}

// TextRange is a range of bytes in a text, End excluded.
type TextRange struct{ Start, End int }

// ShownRowJSON prepares a row for the inspector: the console's JSON
// encoding laid out at cols columns (results.IndentRowJSON), in the tier
// it falls in (see RowJSONColorRuns). It lays out the whole row, up to
// results.MaxLayoutBytes, so call it off the main thread.
func ShownRowJSON(fields []results.Field, row []any, cols int) RowJSON {
	flat, ok := results.AppendRowJSONLimit(nil, fields, row, results.MaxLayoutBytes)

	var text []byte

	if !ok {
		validSize := results.RowJSONValidUTF8Bytes(fields, row)
		if validSize > RowJSONPlainBytes {
			// Compact AppendRowJSON never emits raw newlines, so lines == 1.
			return RowJSON{Note: tooLargeNote(validSize, 1)}
		}

		// Invalid-UTF-8 collapsing in a TypeJSON value shrunk the row to
		// <= RowJSONPlainBytes; fall back to full layout.
		text = results.IndentRowJSON(fields, row, cols)
	} else {
		text, _ = results.IndentCompactJSON(flat, cols)
	}
	if !utf8.Valid(text) {
		// A JSON-typed value may carry invalid UTF-8, which AppKit would
		// turn into no text at all. A replacement can be longer than the
		// bytes it replaces, so the tier follows the replaced text.
		text = bytes.ToValidUTF8(text, []byte("�"))
	}

	if len(text) > RowJSONPlainBytes {
		return RowJSON{Note: tooLargeNote(len(text), bytes.Count(text, []byte{'\n'})+1)}
	}

	s, cuts := cutLongLines(text, JSONLineRunes)
	if n := colorRuns(s, cuts); n > RowJSONColorRuns {
		return RowJSON{Text: s, Cuts: cuts, Note: "Shown without colors: the row has " + CountInt(int64(n)) +
			" keys and values, more than " + CountInt(RowJSONColorRuns) + "."}
	}

	return RowJSON{Text: s, Spans: cutJSONSpans(s, cuts), Cuts: cuts}
}

// cutLongLines returns text with each line over maxRunes runes cut after
// maxRunes and followed by LineCutNote, and the ranges of those notes.
func cutLongLines(text []byte, maxRunes int) (string, []TextRange) {
	var (
		b      strings.Builder
		cuts   []TextRange
		copied int // text[:copied] is in b
	)

	for start := 0; start < len(text); {
		end := len(text)
		if i := bytes.IndexByte(text[start:], '\n'); i >= 0 {
			end = start + i
		}

		if keep, more := cutLine(text[start:end], maxRunes); more > 0 {
			if cuts == nil {
				b.Grow(len(text))
			}

			b.Write(text[copied : start+keep])
			at := b.Len()
			b.WriteString(LineCutNote(more))
			cuts = append(cuts, TextRange{Start: at, End: b.Len()})
			copied = end // the newline, if any, goes with what follows
		}

		start = end + 1
	}

	if cuts == nil {
		return string(text), nil
	}

	b.Write(text[copied:])

	return b.String(), cuts
}

// cutLine returns how many bytes of line (without its newline) to keep
// and how many runes follow them: 0 runes when it holds at most maxRunes.
func cutLine(line []byte, maxRunes int) (keep int, more int64) {
	if len(line) <= maxRunes { // runes never outnumber bytes
		return len(line), 0
	}

	for n := 0; n < maxRunes && keep < len(line); n++ {
		_, size := utf8.DecodeRune(line[keep:])
		keep += size
	}

	return keep, int64(utf8.RuneCount(line[keep:]))
}

// colorRuns counts the keys and values of s that would be colored, the
// LineCutNote ranges left out.
func colorRuns(s string, cuts []TextRange) int {
	n := 0

	forSegments(s, cuts, func(seg string, _ int) { n += results.CountJSONValues(seg) })

	return n
}

// cutJSONSpans returns the syntax runs of s, each segment between the
// cuts' notes tokenized alone so that a string cut short ends at its
// note, and each note a JSONPunct span.
func cutJSONSpans(s string, cuts []TextRange) []results.JSONSpan {
	if len(cuts) == 0 {
		return results.JSONSpans(s)
	}

	var out []results.JSONSpan

	k := 0

	forSegments(s, cuts, func(seg string, at int) {
		for _, sp := range results.JSONSpans(seg) {
			sp.Start += at
			sp.End += at
			out = append(out, sp)
		}

		if k < len(cuts) && cuts[k].Start == at+len(seg) {
			out = append(out, results.JSONSpan{Kind: results.JSONPunct, Start: cuts[k].Start, End: cuts[k].End})
			k++
		}
	})

	return out
}

// forSegments calls fn with each part of s between the cuts (in order,
// not overlapping) and its offset in s, empty parts included.
func forSegments(s string, cuts []TextRange, fn func(seg string, at int)) {
	at := 0
	for _, c := range cuts {
		fn(s[at:c.Start], at)
		at = c.End
	}

	fn(s[at:], at)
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
		text, size, ok := streamRowValues(fields, row, limit)
		if !ok {
			return refuse("values take at least " + Bytes(size) + ",")
		}

		return text, ""
	case CopyRowIndented:
		flat, ok := results.AppendRowJSONLimit(nil, fields, row, max(limit, results.MaxLayoutBytes))
		if !ok {
			return refuse("indented JSON is " + Bytes(int64(results.RowJSONBytes(fields, row))) + ",")
		}

		if len(flat) > results.MaxLayoutBytes {
			if len(flat) > limit {
				return refuse("indented JSON is " + Bytes(int64(len(flat))) + ",")
			}

			return string(flat), compactNote(len(flat))
		}

		laid, compact := results.IndentCompactJSON(flat, cols)
		if len(laid) > limit {
			return refuse("indented JSON is " + Bytes(int64(len(laid))) + ",")
		}

		if compact {
			return string(laid), compactNote(len(laid))
		}

		return string(laid), ""
	default:
		compact, ok := results.AppendRowJSONLimit(nil, fields, row, limit)
		if !ok {
			return refuse("JSON is " + Bytes(int64(results.RowJSONBytes(fields, row))) + ",")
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

// streamRowValues writes a row's leaf values in "path<TAB>value\n" order
// directly against limit without building a full results.Tree, aborting as
// soon as the output would exceed limit bytes. When ok is false, size is
// the byte count at the line that crossed limit.
func streamRowValues(fields []results.Field, row []any, limit int) (text string, size int64, ok bool) {
	w := rowValuesWriter{limit: limit}

	for i, f := range fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		if !w.field(f, f.Name, v) {
			return "", w.over, false
		}
	}

	return w.b.String(), int64(w.b.Len()), true
}

type rowValuesWriter struct {
	b     strings.Builder
	limit int
	over  int64
}

func (w *rowValuesWriter) fits(pathLen, valLen int) bool {
	rem := w.limit - w.b.Len()
	if pathLen+2 <= rem && valLen <= rem-pathLen-2 {
		return true
	}

	w.over = int64(w.b.Len()) + int64(pathLen) + int64(valLen) + 2

	return false
}

func (w *rowValuesWriter) writeLine(path, val string) bool {
	if !w.fits(len(path), len(val)) {
		return false
	}

	w.b.WriteString(path)
	w.b.WriteByte('\t')
	w.b.WriteString(val)
	w.b.WriteByte('\n')

	return true
}

func (w *rowValuesWriter) field(f results.Field, path string, v any) bool {
	if !f.Repeated {
		return w.elem(f, path, v)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		return w.writeLine(path, "0 items")
	}

	for i, it := range items {
		if !w.elem(f, path+"["+strconv.Itoa(i)+"]", it) {
			return false
		}
	}

	return true
}

func (w *rowValuesWriter) elem(f results.Field, path string, v any) bool {
	if v == nil {
		return w.writeLine(path, "null")
	}

	if results.IsStructType(f.Type) {
		if len(f.Fields) == 0 {
			return w.writeLine(path, "0 fields")
		}

		s, _ := v.([]any)
		for i, c := range f.Fields {
			var cv any
			if i < len(s) {
				cv = s[i]
			}

			if !w.field(c, path+"."+c.Name, cv) {
				return false
			}
		}

		return true
	}

	switch x := v.(type) {
	case string:
		if !w.fits(len(path), len(x)) {
			return false
		}
	case []byte:
		if !w.fits(len(path), base64.StdEncoding.EncodedLen(len(x))) {
			return false
		}
	}

	return w.writeLine(path, results.FormatValue(f.Type, v))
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
