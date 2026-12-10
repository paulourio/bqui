package app

import (
	"context"
	"encoding/base64"
	"iter"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
)

// CopyRequest is one copy to the pasteboard, built off the main thread
// by BuildCopy.
type CopyRequest struct {
	Kind CopyKind
	Grid *results.Grid
	// Lines are the grid lines a TSV or NDJSON copy covers, ascending.
	Lines iter.Seq[int64]
	// Columns, when set, makes a TSV copy a cell range: these leaf
	// columns only, in this order, without the header.
	Columns []int
	// All marks a Copy All: its result carries Coverage, for the note
	// that says when the loaded rows are a sample of the result.
	All      bool
	Coverage Coverage
	// Line is the grid line whose row a row form copies (when Row is
	// nil), and with Col the cell CopyCell copies.
	Line int64
	Col  int
	// Fields and Row are a row already in hand (the inspector's).
	Fields []results.Field
	Row    []any
	// Cols is the indented form's layout width ([ui.results] json_width).
	Cols int
	// Schema is what a CopySchema copies.
	Schema *SchemaCopy
	// Limits bounds the copy; a zero field takes MaxCopyBytes or
	// MaxCopyLines.
	Limits results.CopyLimits
}

// CopyResult is a built copy: Text for the pasteboard ("" copies
// nothing, so the pasteboard keeps what it holds) and Msg for the status
// bar (why the copy was cut, refused or changed; "" when it is whole).
// Sample is set for a Copy All: how much of the result the grid's rows
// cover.
type CopyResult struct {
	Text, Msg string
	Sample    *Coverage
}

// limits fills the zero fields of l with the app's caps and returns the
// label the messages name the byte cap by. The line cap is named by its
// unit: lines of a TSV copy, rows of an NDJSON one.
func limits(l results.CopyLimits) (lim results.CopyLimits, bytesLabel string) {
	lim, bytesLabel = l, MaxCopyLabel

	if lim.Bytes <= 0 {
		lim.Bytes = MaxCopyBytes
	} else if lim.Bytes != MaxCopyBytes {
		bytesLabel = Bytes(int64(lim.Bytes))
	}

	if lim.Lines <= 0 {
		lim.Lines = MaxCopyLines
	}

	return lim, bytesLabel
}

// BuildCopy builds what req copies, within its limits. It reads grid
// rows and does work proportional to the copy, so call it off the main
// thread; a cancelled ctx gives an empty result.
func BuildCopy(ctx context.Context, req CopyRequest) CopyResult {
	lim, bytesLabel := limits(req.Limits)

	var res CopyResult

	switch req.Kind {
	case CopyTSV, CopyNDJSON:
		res = buildLines(ctx, req, lim, bytesLabel)
	case CopyCell:
		res = buildCell(req, lim.Bytes, bytesLabel)
	case CopySchema:
		res = buildSchema(ctx, req, lim.Bytes, bytesLabel)
	default:
		fields, row, ok := req.Fields, req.Row, req.Row != nil
		if !ok && req.Grid != nil {
			fields = req.Grid.Fields()
			row, ok = lineRow(req.Grid, req.Line)
		}

		if ok {
			res.Text, res.Msg = copyRow(req.Kind, fields, row, req.Cols, lim.Bytes, bytesLabel)
		}
	}

	if ctx.Err() != nil {
		return CopyResult{}
	}

	// AppKit turns invalid UTF-8 into no text at all.
	if !utf8.ValidString(res.Text) {
		res.Text = strings.ToValidUTF8(res.Text, "�")
	}

	return res
}

// lineRow reads the logical row behind a grid line.
func lineRow(g *results.Grid, line int64) ([]any, bool) {
	pos, err := g.Locate(line)
	if err != nil {
		return nil, false
	}

	row, err := g.Row(pos.Row)

	return row, err == nil
}

func buildLines(ctx context.Context, req CopyRequest, lim results.CopyLimits, bytesLabel string) CopyResult {
	if req.Grid == nil || req.Lines == nil {
		return CopyResult{}
	}

	kind, unit, units := results.CopyTSV, "line", "lines"
	if req.Kind == CopyNDJSON {
		kind, unit, units = results.CopyNDJSON, "row's JSON", "rows"
	}

	var (
		out results.CopyOut
		err error
	)

	if kind == results.CopyTSV && req.Columns != nil {
		out, err = results.CopyCells(ctx, req.Grid, req.Lines, req.Columns, lim)
	} else {
		out, err = results.CopyLines(ctx, req.Grid, kind, req.Lines, lim)
	}

	if err != nil {
		return CopyResult{}
	}

	res := CopyResult{Text: out.Text}

	if req.All {
		c := req.Coverage
		res.Sample = &c
	}

	switch {
	case out.Over > 0:
		res.Msg = refusal("the "+unit+" is "+Bytes(int64(out.Over))+",", bytesLabel)
	case out.Cut == results.CutBytes:
		res.Msg = copyCutNote(out.Lines, units, "at most "+bytesLabel)
	case out.Cut == results.CutLines:
		res.Msg = copyCutNote(out.Lines, units, "at most "+CountInt(int64(lim.Lines))+" "+units)
	}

	return res
}

// copyCutNote says a multi-line copy stopped at a limit.
func copyCutNote(n int, units, limit string) string {
	return "Copied the first " + Count(uint64(n)) + " " + units + ": a copy holds " + limit + //nolint:gosec // non-negative
		". Use Export for all of them."
}

// refusal says why nothing was copied: what is the thing and its size,
// followed by a comma ("the value is 40.2 MiB,").
func refusal(what, limitLabel string) string {
	return "Nothing copied: " + what + " more than the " + limitLabel + " a copy holds. Export the result to get all of it."
}

// wholeRefusal says why nothing was copied of a text that is one unit
// and has no Export: what is the thing ("the schema of p.d.t is").
func wholeRefusal(what, limitLabel string) string {
	return "Nothing copied: " + what + " more than the " + limitLabel + " a copy holds."
}

// ValueTooLarge is the refusal for a single value of size bytes past
// MaxCopyBytes; "" when it fits.
func ValueTooLarge(size int) string {
	if size <= MaxCopyBytes {
		return ""
	}

	return refusal("the value is "+Bytes(int64(size))+",", MaxCopyLabel)
}

// buildCell copies one cell's whole value (results.FormatValue). A
// string or BYTES value's size is checked before it is formatted, so a
// value past the limit is never encoded.
func buildCell(req CopyRequest, limit int, limitLabel string) CopyResult {
	if req.Grid == nil {
		return CopyResult{}
	}

	cols := req.Grid.Columns()
	if req.Col < 0 || req.Col >= len(cols) {
		return CopyResult{}
	}

	cell, _, err := req.Grid.Cell(req.Line, req.Col)
	if err != nil || cell.Kind != results.Value {
		return CopyResult{}
	}

	size := -1

	switch v := cell.V.(type) {
	case string:
		size = len(v)
	case []byte:
		size = base64.StdEncoding.EncodedLen(len(v))
	}

	if size > limit {
		return CopyResult{Msg: refusal("the value is "+Bytes(int64(size))+",", limitLabel)}
	}

	text := results.FormatValue(cols[req.Col].Type, cell.V)
	if len(text) > limit {
		return CopyResult{Msg: refusal("the value is "+Bytes(int64(len(text)))+",", limitLabel)}
	}

	return CopyResult{Text: text}
}

// SampleNote is the note shown after a copy or export of loaded rows
// that are a sample of the result: what names the copy or file and what
// it did ("Copy All copied", "results.csv holds"). It is "" when c is
// not a sample.
func SampleNote(what string, c Coverage) string {
	if !c.Sample {
		return ""
	}

	rows := " rows"
	if c.Loaded == 1 {
		rows = " row"
	}

	if c.Total > c.Loaded {
		return "Sample: " + what + " the first " + CountInt(c.Loaded) + " of " + CountInt(c.Total) + " rows."
	}

	return "Sample: " + what + " the first " + CountInt(c.Loaded) + rows + "; more remain on the server."
}
