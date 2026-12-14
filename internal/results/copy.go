package results

import (
	"context"
	"iter"
	"strings"
)

// CopyKind is a text form of a multi-line copy.
type CopyKind int

// Copy forms.
const (
	CopyTSV    CopyKind = iota // the header, then each line's whole values, tab-separated
	CopyNDJSON                 // the rows behind the lines, one compact JSON object each
)

// CopyLimits bound a copy's text: Bytes of text and Lines output units
// (TSV data lines, NDJSON rows). Zero or less means no limit.
type CopyLimits struct{ Bytes, Lines int }

// CutBy names the limit that ended a copy early.
type CutBy int

// Why a copy ended early.
const (
	CutNone  CutBy = iota // every line fit
	CutBytes              // the next unit would cross CopyLimits.Bytes
	CutLines              // CopyLimits.Lines units were copied and more remained
)

// CopyOut is a built copy.
type CopyOut struct {
	Text  string
	Lines int   // output units in Text (TSV data lines; NDJSON rows)
	Cut   CutBy // CutNone when every line fit
	// Over > 0 when the first unit alone (a TSV line with the header, an
	// NDJSON row with its newline) is larger than CopyLimits.Bytes: it
	// holds that unit's size, and Text is "".
	Over int
}

// copyCheckEvery is how many lines a copy builds between context checks.
const copyCheckEvery = 256

// CopyLines renders the grid lines from lines (ascending, as a table
// selection gives them) as TSV or NDJSON. TSV is the column header and
// then each line's whole values (appendTSVField, "null", blank
// continuation cells), never the grid's cut display form; NDJSON is the
// logical rows behind the lines, each once, in the order they first
// appear. The copy stops before a line or
// row that would cross a limit, so it always ends on a whole unit, and
// it checks ctx every 256 lines. Lines that cannot be read copy as
// blank cells (TSV) or are skipped (NDJSON). Only the grid's own reads
// cost memory beyond the text, which lim bounds.
func CopyLines(ctx context.Context, g *Grid, kind CopyKind, lines iter.Seq[int64], lim CopyLimits) (CopyOut, error) {
	c := copier{lim: lim}

	if kind == CopyNDJSON {
		c.ndjson(ctx, g, lines)
	} else {
		c.tsv(ctx, g, lines, nil, true)
	}

	return c.out()
}

// CopyCells renders a cell range: the cells of the leaf columns cols, in
// that order, on the grid lines from lines, as TSV without the header
// (what a spreadsheet pastes as the same range). Cells copy as in
// CopyLines' TSV, and so do the limits; an index out of range copies
// blank cells.
func CopyCells(ctx context.Context, g *Grid, lines iter.Seq[int64], cols []int, lim CopyLimits) (CopyOut, error) {
	c := copier{lim: lim}
	c.tsv(ctx, g, lines, cols, false)

	return c.out()
}

func (c *copier) out() (CopyOut, error) {
	if c.err != nil {
		return CopyOut{}, c.err
	}

	out := CopyOut{Lines: c.units, Cut: c.cut, Over: c.over}
	if c.over == 0 {
		out.Text = c.b.String()
	}

	return out, nil
}

type copier struct {
	lim   CopyLimits
	b     strings.Builder
	units int
	cut   CutBy
	over  int
	err   error
	seen  int
}

// tick checks ctx every copyCheckEvery lines, starting with the first line.
func (c *copier) tick(ctx context.Context) bool {
	if c.seen%copyCheckEvery == 0 {
		c.err = ctx.Err()
	}

	c.seen++

	return c.err == nil
}

// add appends one unit (with its prefix, written only before the first
// unit) unless it would cross a limit; false stops the copy.
func (c *copier) add(prefix, unit []byte) bool {
	if c.lim.Lines > 0 && c.units >= c.lim.Lines {
		c.cut = CutLines

		return false
	}

	size := len(unit)
	if c.units == 0 {
		size += len(prefix)
	}

	if c.lim.Bytes > 0 && c.b.Len()+size > c.lim.Bytes {
		if c.units == 0 {
			c.over = size
		} else {
			c.cut = CutBytes
		}

		return false
	}

	if c.units == 0 {
		c.b.Write(prefix)
	}

	c.b.Write(unit)
	c.units++

	return true
}

// tsv writes lines as TSV: the columns pick (all when nil) and, with
// header, their names first.
func (c *copier) tsv(ctx context.Context, g *Grid, lines iter.Seq[int64], pick []int, header bool) {
	if err := ctx.Err(); err != nil {
		c.err = err

		return
	}

	cols := g.Columns()
	pick = allColumnsIfNil(pick, len(cols))

	var head []byte
	if header {
		head = tsvHeader(cols, pick)
	}

	var (
		cells []Cell
		line  []byte
	)

	for l := range lines {
		if !c.tick(ctx) {
			return
		}

		if c.lim.Lines > 0 && c.units >= c.lim.Lines {
			c.cut = CutLines

			return
		}

		cells = lineCells(g, l, len(cols), cells)
		line = formatTSVLine(line[:0], cols, pick, cells)

		if !c.add(head, line) {
			return
		}
	}
}

func allColumnsIfNil(pick []int, n int) []int {
	if pick != nil {
		return pick
	}

	out := make([]int, n)
	for i := range out {
		out[i] = i
	}

	return out
}

func formatTSVLine(line []byte, cols []Column, pick []int, cells []Cell) []byte {
	for k, i := range pick {
		if k > 0 {
			line = append(line, '\t')
		}

		if i >= 0 && i < len(cols) {
			line = appendTSVCell(line, cols[i], cells[i])
		}
	}

	return append(line, '\n')
}

// tsvHeader is the names of the columns pick, tab-separated, with a
// newline; an index out of range names nothing. Names are quoted like
// values, so a name with a tab or line break keeps the header one row.
func tsvHeader(cols []Column, pick []int) []byte {
	var head []byte

	for k, i := range pick {
		if k > 0 {
			head = append(head, '\t')
		}

		if i >= 0 && i < len(cols) {
			head = appendTSVField(head, cols[i].Name)
		}
	}

	return append(head, '\n')
}

// appendTSVCell appends a cell as a TSV field: the whole value, "null",
// or nothing for a blank or empty-array cell.
func appendTSVCell(line []byte, col Column, cell Cell) []byte {
	switch cell.Kind {
	case Value:
		return appendTSVField(line, FormatValue(col.Type, cell.V))
	case Null:
		return append(line, "null"...)
	case Blank, Empty:
	}

	return line
}

func (c *copier) ndjson(ctx context.Context, g *Grid, lines iter.Seq[int64]) {
	if err := ctx.Err(); err != nil {
		c.err = err

		return
	}

	var (
		row      []byte
		seen     = make(map[int64]struct{})
		hasCur   bool
		curStart int64
		curEnd   int64
	)

	fields := g.Fields()

	for l := range lines {
		if !c.tick(ctx) {
			return
		}

		// Skip contiguous visual sub-lines of the logical row already handled
		// without locking the grid or probing seen.
		if hasCur && l >= curStart && l < curEnd {
			continue
		}

		pos, err := g.Locate(l)
		if err != nil {
			continue
		}

		curStart = l - int64(pos.Sub)
		curEnd = curStart + int64(pos.Lines)
		hasCur = true

		if _, dup := seen[pos.Row]; dup {
			continue
		}

		if c.lim.Lines > 0 && c.units >= c.lim.Lines {
			c.cut = CutLines

			return
		}

		values, err := g.Row(pos.Row)
		if err != nil {
			continue
		}

		var ok bool
		if row, ok = c.encodeNDJSONRow(fields, values, row); !ok {
			return
		}

		if !c.add(nil, row) {
			return
		}

		seen[pos.Row] = struct{}{}
	}
}

func (c *copier) encodeNDJSONRow(fields []Field, values []any, row []byte) ([]byte, bool) {
	if c.lim.Bytes <= 0 {
		return append(AppendRowJSON(row[:0], fields, values), '\n'), true
	}

	rem := c.lim.Bytes - c.b.Len() - 1 // leave room for '\n'
	if rem > 0 {
		var ok bool
		if row, ok = AppendRowJSONLimit(row[:0], fields, values, rem); ok {
			return append(row, '\n'), true
		}
	}

	if c.units == 0 {
		c.over = RowJSONBytes(fields, values) + 1
	} else {
		c.cut = CutBytes
	}

	return row, false
}

// lineCells returns the first n cells of a visual line in dst (cells that
// cannot be read are blank).
func lineCells(g *Grid, line int64, n int, dst []Cell) []Cell {
	dst, _, err := g.LineCells(line, dst)
	if err != nil || len(dst) != n {
		dst = dst[:0]
		for range n {
			dst = append(dst, Cell{Kind: Blank})
		}
	}

	return dst
}

// appendTSVField appends a whole value as one TSV field. A value holding
// a tab or a line break, or starting with a double quote (which a reader
// would take for an opening quote), is wrapped in double quotes with its
// own quotes doubled, the form spreadsheets read on paste; any other
// value, a JSON object with its quotes included, is written as is.
func appendTSVField(line []byte, v string) []byte {
	if !strings.ContainsAny(v, "\t\n\r") && !strings.HasPrefix(v, `"`) {
		return append(line, v...)
	}

	line = append(line, '"')
	line = append(line, strings.ReplaceAll(v, `"`, `""`)...)

	return append(line, '"')
}
