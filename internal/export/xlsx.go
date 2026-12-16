package export

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/results"
)

// Excel's sheet limits (Excel specifications and limits).
const (
	MaxSheetRows    = 1_048_576 // rows per sheet, header included
	MaxSheetColumns = 16_384    // columns per sheet ("XFD")
	MaxCellChars    = 32_767    // characters (UTF-16 code units) per cell
)

// maxSheetBytes keeps the sheet part below 4 GiB of XML so archive/zip
// never switches the package to zip64, which not every reader opens.
const maxSheetBytes = 4<<30 - 1<<20

// xlsxFlush is how much sheet XML the writer buffers between rows.
const xlsxFlush = 256 << 10

// ErrTooManyColumns is returned by NewRowWriter for XLSX when the leaf
// columns exceed MaxSheetColumns. Nothing is written.
var ErrTooManyColumns = errors.New("export: too many columns for an Excel sheet")

// SheetFullError reports that an XLSX sheet reached a limit: Excel's rows
// per sheet, or the sheet size bqui writes without zip64. WriteRows wrote
// the first Rows rows of its batch, as whole rows (all of a row's lines or
// none), and dropped the rest. Later calls write nothing and return a
// SheetFullError with Rows 0. Close still finishes a valid file.
type SheetFullError struct {
	Rows  int    // rows of this batch that were written
	Limit string // the limit, worded for the user
}

func (e *SheetFullError) Error() string {
	return "export: the sheet is full (" + e.Limit + ")"
}

func rowsLimit(n int) string { return "Excel's limit of " + groupDigits(n) + " rows" }

const sheetBytesLimit = "4 GiB of sheet data, the most one XLSX file holds without zip64"

// xlsxMaxBufCap is the row buffer capacity kept after a flush; a buffer
// that grew past it for one huge row is released.
const xlsxMaxBufCap = 4 * xlsxFlush

type xlsxLimits struct {
	rows      int   // sheet rows, header included
	bytes     int64 // sheet XML bytes
	cellChars int   // UTF-16 units per cell
}

var excelLimits = xlsxLimits{rows: MaxSheetRows, bytes: maxSheetBytes, cellChars: MaxCellChars}

type xlsxWriter struct {
	zw       *zip.Writer
	sheet    io.Writer // the sheet1.xml entry
	fields   []results.Field
	cols     []results.Column
	sr       sparseRow
	refs     []string // column letters
	names    []string // header texts, unique in a table
	header   bool     // row 1 holds the header
	table    bool     // an Excel Table covers the sheet (Options.Table)
	started  bool     // the sheet prologue is in buf or written
	lim      xlsxLimits
	rows     int   // sheet rows written so far (the last <row r>)
	bytes    int64 // sheet XML bytes flushed
	buf      []byte
	full     *SheetFullError // set once a limit is hit
	closed   bool
	closeErr error // what the first Close returned
}

func newXLSX(w io.Writer, fields []results.Field, opts Options) (*xlsxWriter, error) {
	return newXLSXWith(w, fields, opts, excelLimits)
}

func newXLSXWith(w io.Writer, fields []results.Field, opts Options, lim xlsxLimits) (*xlsxWriter, error) {
	cols := results.Leaves(fields)
	if len(cols) > MaxSheetColumns {
		return nil, fmt.Errorf("%w: %d columns; a sheet holds %d", ErrTooManyColumns, len(cols), MaxSheetColumns)
	}

	x := &xlsxWriter{
		zw:     zip.NewWriter(w),
		fields: fields,
		cols:   cols,
		sr:     newSparseRow(fields, cols),
		refs:   make([]string, len(cols)),
		lim:    lim,
	}
	for i := range cols {
		x.refs[i] = columnName(i)
	}

	// A table needs a header; a sheet with no columns gets neither.
	x.table = opts.Table && len(cols) > 0
	x.header = len(cols) > 0
	x.names = headerNamesLimit(cols, x.table, x.lim.cellChars)

	workbook := append([]byte(xlsxWorkbookHead), appendXMLAttr(nil, sheetName)...)
	workbook = append(workbook, xlsxWorkbookTail...)

	for _, p := range []struct {
		name string
		data []byte
	}{
		{"[Content_Types].xml", contentTypes(x.table)},
		{"_rels/.rels", []byte(xlsxRootRels)},
		{"xl/workbook.xml", workbook},
		{"xl/_rels/workbook.xml.rels", []byte(xlsxWorkbookRels)},
		{"xl/styles.xml", xlsxStyles()},
	} {
		pw, err := x.part(p.name)
		if err != nil {
			return nil, err
		}

		if _, err := pw.Write(p.data); err != nil {
			return nil, err
		}
	}

	sheet, err := x.part("xl/worksheets/sheet1.xml")
	if err != nil {
		return nil, err
	}

	x.sheet = sheet
	x.buf = make([]byte, 0, xlsxFlush+4096)

	if x.table {
		return x, nil // the prologue waits for the first rows, which size the columns
	}

	x.start(nil)

	return x, x.flush()
}

// start appends the sheet prologue. A table sizes its columns from the
// first rows; a plain sheet from the schema alone.
func (x *xlsxWriter) start(rows [][]any) {
	var widths []int

	if x.table {
		widths = x.tableWidths(rows)
	} else {
		widths = make([]int, len(x.cols))
		for i, c := range x.cols {
			widths[i] = columnWidth(c)
		}
	}

	x.buf = x.appendPrologue(x.buf, widths)
	x.started = true
}

// zipTime is the fixed modification time of every part, so the same rows
// give the same bytes.
var zipTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

func (x *xlsxWriter) part(name string) (io.Writer, error) {
	w, err := x.zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: zipTime})
	if err != nil {
		return nil, fmt.Errorf("export: xlsx: %w", err)
	}

	return w, nil
}

// appendPrologue writes the worksheet start: a frozen header row, column
// widths and the header cells.
func (x *xlsxWriter) appendPrologue(dst []byte, widths []int) []byte {
	dst = append(dst, xlsxSheetHead...)

	if x.header {
		dst = append(dst, xlsxFrozenHeader...)
	}

	if len(x.cols) > 0 {
		dst = append(dst, "<cols>"...)

		for i, w := range widths {
			dst = append(dst, `<col min="`...)
			dst = strconv.AppendInt(dst, int64(i+1), 10)
			dst = append(dst, `" max="`...)
			dst = strconv.AppendInt(dst, int64(i+1), 10)
			dst = append(dst, `" width="`...)
			dst = strconv.AppendInt(dst, int64(w), 10)
			dst = append(dst, `" customWidth="1"/>`...)
		}

		dst = append(dst, "</cols>"...)
	}

	dst = append(dst, "<sheetData>"...)

	if x.header {
		x.rows = 1
		dst = append(dst, `<row r="1">`...)

		for i, name := range x.names {
			dst = appendText(dst, x.refs[i], 1, styleHeader, name, x.lim.cellChars)
		}

		dst = append(dst, "</row>"...)
	}

	return dst
}

// flush writes the buffer to the sheet entry. A buffer that one huge row
// grew past xlsxMaxBufCap is released, so its memory is not held for the
// rest of the export.
func (x *xlsxWriter) flush() error {
	var err error

	if len(x.buf) > 0 {
		var n int

		n, err = x.sheet.Write(x.buf)
		x.bytes += int64(n)
	}

	x.buf = x.buf[:0]
	if cap(x.buf) > xlsxMaxBufCap {
		x.buf = make([]byte, 0, xlsxFlush+4096)
	}

	if err != nil {
		return fmt.Errorf("export: xlsx: %w", err)
	}

	return nil
}

// WriteRows appends whole rows (each with all its lines) until a sheet
// limit; see SheetFullError.
func (x *xlsxWriter) WriteRows(rows [][]any) error {
	if x.full != nil {
		return &SheetFullError{Limit: x.full.Limit}
	}

	if !x.started {
		x.start(rows)
	}

	headerRows := 0
	if x.header {
		headerRows = 1
	}

	tail := len(x.tail())

	for i, r := range rows {
		lines := x.sr.countLines(r)
		if lines == 0 {
			continue
		}

		if x.rows == headerRows && lines > x.lim.rows-headerRows {
			return fmt.Errorf("export: one row expands to %d lines, exceeding Excel's %d-row sheet limit; use CSV or NDJSON", lines, x.lim.rows)
		}

		if x.rows+lines > x.lim.rows {
			return x.fill(i, rowsLimit(x.lim.rows))
		}

		if !x.appendRow(r, lines, tail) {
			return x.fill(i, sheetBytesLimit)
		}

		x.rows += lines

		if len(x.buf) >= xlsxFlush {
			if err := x.flush(); err != nil {
				return err
			}
		}
	}

	return x.flush()
}

func (x *xlsxWriter) appendRow(r []any, lines, tail int) bool {
	start := len(x.buf)
	if x.sr.flat {
		x.buf = x.appendFlatRow(x.buf, r)
		if x.bytes+int64(len(x.buf)+tail) > x.lim.bytes {
			x.buf = x.buf[:start]

			return false
		}

		return true
	}

	for winStart := 0; winStart < lines; winStart += sparseWindowLines {
		winEnd := min(winStart+sparseWindowLines, lines)
		x.sr.loadWindow(r, winStart, winEnd)
		x.buf = x.appendSparseWindow(x.buf, x.rows+winStart, winEnd-winStart)

		if x.bytes+int64(len(x.buf)+tail) > x.lim.bytes {
			x.buf = x.buf[:start]

			return false
		}
	}

	return true
}

// fill marks the sheet full after written rows of the batch.
func (x *xlsxWriter) fill(written int, limit string) error {
	x.full = &SheetFullError{Rows: written, Limit: limit}

	if err := x.flush(); err != nil {
		return err
	}

	return x.full
}

// appendFlatRow writes one non-repeated row directly via results.LeafValue.
func (x *xlsxWriter) appendFlatRow(dst []byte, row []any) []byte {
	r := x.rows + 1

	dst = append(dst, `<row r="`...)
	dst = strconv.AppendInt(dst, int64(r), 10)
	dst = append(dst, `">`...)

	for c, col := range x.cols {
		if v, ok := results.LeafValue(row, col); ok && v != nil {
			dst = appendCell(dst, x.refs[c], r, col.Type, v, x.lim.cellChars, x.table)
		}
	}

	return append(dst, "</row>"...)
}

// appendSparseWindow writes one window of a nested row as sheet rows after
// baseRow. NULL and blank continuation cells produce no <c>, so they show empty.
func (x *xlsxWriter) appendSparseWindow(dst []byte, baseRow, winLines int) []byte {
	r0 := baseRow + 1
	dst = append(dst, `<row r="`...)
	dst = strconv.AppendInt(dst, int64(r0), 10)
	dst = append(dst, `">`...)

	for c := range x.cols {
		sc := &x.sr.sparse[c]
		if len(sc.lines) > 0 && sc.lines[0] == 0 {
			dst = appendCell(dst, x.refs[c], r0, x.cols[c].Type, sc.vals[0], x.lim.cellChars, x.table)
			x.sr.cur[c] = 1
		}
	}

	dst = append(dst, "</row>"...)

	for l := 1; l < winLines; l++ {
		r := baseRow + 1 + l

		dst = append(dst, `<row r="`...)
		dst = strconv.AppendInt(dst, int64(r), 10)
		dst = append(dst, `">`...)

		for _, c := range x.sr.multi {
			sc := &x.sr.sparse[c]
			k := x.sr.cur[c]

			if k < len(sc.lines) && int(sc.lines[k]) == l {
				dst = appendCell(dst, x.refs[c], r, x.cols[c].Type, sc.vals[k], x.lim.cellChars, x.table)
				x.sr.cur[c] = k + 1
			}
		}

		dst = append(dst, "</row>"...)
	}

	return dst
}

// Close finishes the sheet and the package. A second call returns what
// the first one did.
func (x *xlsxWriter) Close() error {
	if !x.closed {
		x.closed = true
		x.closeErr = x.finish()
	}

	return x.closeErr
}

func (x *xlsxWriter) finish() error {
	if !x.started {
		x.start(nil)
	}

	x.buf = append(x.buf, x.tail()...)

	if err := x.flush(); err != nil {
		return err
	}

	if x.table {
		if err := x.writeTable(); err != nil {
			return err
		}
	}

	if err := x.zw.Close(); err != nil {
		return fmt.Errorf("export: xlsx: %w", err)
	}

	return nil
}

// groupDigits formats n with thousands separators ("1,048,576").
func groupDigits(n int) string {
	s := strconv.Itoa(n)

	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}

// Package parts: the minimal SpreadsheetML package (ECMA-376 Part 1),
// one worksheet with inline strings, and styles for the date formats.
const (
	xmlDecl = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

	xlsxContentTypes = xmlDecl + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
		`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`
	xlsxContentTypesTail = `</Types>`

	xlsxRootRels = xmlDecl + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
		`</Relationships>`

	xlsxWorkbookHead = xmlDecl + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		`<bookViews><workbookView/></bookViews><sheets><sheet name="`
	xlsxWorkbookTail = `" sheetId="1" r:id="rId1"/></sheets></workbook>`

	xlsxWorkbookRels = xmlDecl + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`</Relationships>`

	xlsxSheetHead = xmlDecl + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`
	xlsxFrozenHeader = `<sheetViews><sheetView workbookViewId="0">` +
		`<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`
	xlsxSheetTail = `</sheetData></worksheet>`
)

// xlsxStyles builds styles.xml: cellXfs in xlsxStyle order.
func xlsxStyles() []byte {
	b := []byte(xmlDecl + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	b = append(b, `<numFmts count="`...)
	b = strconv.AppendInt(b, int64(len(xlsxNumFmts)), 10)
	b = append(b, `">`...)

	for i, code := range xlsxNumFmts {
		b = append(b, `<numFmt numFmtId="`...)
		b = strconv.AppendInt(b, int64(firstCustomNumFmt+i), 10)
		b = append(b, `" formatCode="`...)
		b = appendXMLAttr(b, code)
		b = append(b, `"/>`...)
	}

	b = append(b, `</numFmts>`+
		`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>`+
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>`+
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>`+
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>`+
		`<cellXfs count="`...)
	b = strconv.AppendInt(b, int64(styleCount), 10)
	b = append(b, `"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>`+
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>`...)

	for i := range xlsxNumFmts {
		b = append(b, `<xf numFmtId="`...)
		b = strconv.AppendInt(b, int64(firstCustomNumFmt+i), 10)
		b = append(b, `" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>`...)
	}

	return append(b, `</cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`...)
}
