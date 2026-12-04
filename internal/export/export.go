// Package export writes BigQuery results to files: CSV (flattened
// console-style lines or JSON cells), newline-delimited JSON, XLSX (one
// sheet of console-style lines) and Parquet.
// Row formats take decoded rows; Parquet takes Arrow records straight from
// the Storage Read API, preserving nesting.
package export

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"

	"github.com/paulourio/bqui/internal/results"
)

// Format is an export file format.
type Format int

// Formats.
const (
	CSV Format = iota
	NDJSON
	Parquet
	XLSX
)

var formatInfo = [...]struct {
	name, ext string
	columnar  bool
}{
	CSV:     {"CSV", "csv", false},
	NDJSON:  {"NDJSON", "ndjson", false},
	Parquet: {"Parquet", "parquet", true},
	XLSX:    {"XLSX", "xlsx", false},
}

func (f Format) String() string { return formatInfo[f].name }

// Ext is the file extension (without dot).
func (f Format) Ext() string { return formatInfo[f].ext }

// Columnar formats need Arrow records (Storage Read API sources).
func (f Format) Columnar() bool { return formatInfo[f].columnar }

// Formats lists every format.
func Formats() []Format { return []Format{CSV, NDJSON, Parquet, XLSX} }

// CSVNesting chooses how CSV represents nested and repeated data.
type CSVNesting int

// CSV nesting modes.
const (
	// CSVLines flattens like the grid: leaf columns, repeated values on
	// continuation lines (blank cells elsewhere).
	CSVLines CSVNesting = iota
	// CSVJSONCells keeps one line per row and writes STRUCT/ARRAY fields as
	// JSON text (CSV export only; the grid never does this).
	CSVJSONCells
)

// Options tunes row formats.
type Options struct {
	// CSVNesting applies to CSV only. XLSX always flattens into lines like
	// the grid, which never shows JSON in a cell.
	CSVNesting CSVNesting
	NoHeader   bool
	// SheetName names the XLSX sheet tab; it is made valid for Excel, and
	// an empty or reserved name becomes "Results".
	SheetName string
	// Table makes the XLSX sheet an Excel Table named "Results": a styled
	// header with filter buttons, banded rows, numbers with thousands
	// separators, and columns sized to the header and the first rows.
	// The header is always written; duplicate names get a number, as
	// Excel requires. A sheet with no columns stays plain.
	Table bool
}

// ErrColumnar is returned when a columnar format is given rows.
var ErrColumnar = errors.New("export: Parquet needs a Storage Read API source")

// RowWriter writes decoded rows.
type RowWriter interface {
	WriteRows(rows [][]any) error
	Close() error
}

// NewRowWriter creates a CSV, NDJSON or XLSX writer. For XLSX it fails
// with ErrTooManyColumns past MaxSheetColumns, and WriteRows returns a
// *SheetFullError at a sheet limit.
func NewRowWriter(w io.Writer, f Format, fields []results.Field, opts Options) (RowWriter, error) {
	switch f {
	case CSV:
		return newCSV(w, fields, opts)
	case NDJSON:
		return &ndjsonWriter{w: w, fields: fields}, nil
	case XLSX:
		x, err := newXLSX(w, fields, opts)
		if err != nil {
			return nil, err // no typed nil inside the interface
		}

		return x, nil
	case Parquet:
	}

	return nil, ErrColumnar
}

const (
	// ndjsonFlush bounds buffered NDJSON output between writes.
	ndjsonFlush = 64 << 10
	// ndjsonMaxBufCap releases a buffer that grew past 1 MiB for one huge row.
	ndjsonMaxBufCap = 1 << 20
)

type ndjsonWriter struct {
	w      io.Writer
	fields []results.Field
	buf    []byte
}

func (n *ndjsonWriter) WriteRows(rows [][]any) error {
	for _, r := range rows {
		n.buf = append(results.AppendRowJSON(n.buf, n.fields, r), '\n')
		if len(n.buf) >= ndjsonFlush {
			if err := n.flush(); err != nil {
				return err
			}
		}
	}

	return n.flush()
}

func (n *ndjsonWriter) flush() error {
	var err error
	if len(n.buf) > 0 {
		_, err = n.w.Write(n.buf)
	}

	if cap(n.buf) > ndjsonMaxBufCap {
		n.buf = nil
	} else {
		n.buf = n.buf[:0]
	}

	return err
}

func (n *ndjsonWriter) Close() error { return nil }

type csvWriter struct {
	cw      *csv.Writer
	fields  []results.Field
	cols    []results.Column
	mode    CSVNesting
	sr      sparseRow
	rec     []string
	jsonBuf []byte
}

func newCSV(w io.Writer, fields []results.Field, opts Options) (*csvWriter, error) {
	cols := results.Leaves(fields)

	recLen := len(cols)
	if opts.CSVNesting == CSVJSONCells {
		recLen = len(fields)
	}

	c := &csvWriter{
		cw:     csv.NewWriter(w),
		fields: fields,
		cols:   cols,
		mode:   opts.CSVNesting,
		sr:     newSparseRow(fields, cols),
		rec:    make([]string, recLen),
	}

	if opts.NoHeader {
		return c, nil
	}

	var header []string

	if c.mode == CSVJSONCells {
		for _, f := range fields {
			header = append(header, f.Name)
		}
	} else {
		for _, col := range c.cols {
			header = append(header, col.Name)
		}
	}

	return c, c.cw.Write(header)
}

func (c *csvWriter) WriteRows(rows [][]any) error {
	for _, r := range rows {
		var err error
		if c.mode == CSVJSONCells {
			err = c.writeJSONCells(r)
		} else {
			err = c.writeLines(r)
		}

		if err != nil {
			return err
		}
	}

	c.cw.Flush()

	return c.cw.Error()
}

func (c *csvWriter) writeLines(row []any) error {
	lines := c.sr.load(row)
	if lines == 0 {
		return nil
	}

	if c.sr.flat {
		return c.writeFlatLine(row)
	}

	return c.writeSparseLines(lines)
}

func (c *csvWriter) writeFlatLine(row []any) error {
	for i, col := range c.cols {
		if v, ok := results.LeafValue(row, col); ok && v != nil {
			c.rec[i] = results.FormatValue(col.Type, v)
		} else {
			c.rec[i] = ""
		}
	}

	return c.cw.Write(c.rec)
}

func (c *csvWriter) writeSparseLines(lines int) error {
	// Line 0: every column may carry a value.
	for i, col := range c.cols {
		sc := &c.sr.sparse[i]
		if len(sc.lines) > 0 && sc.lines[0] == 0 {
			c.rec[i] = results.FormatValue(col.Type, sc.vals[0])
			c.sr.cur[i] = 1
		} else {
			c.rec[i] = ""
		}
	}

	if err := c.cw.Write(c.rec); err != nil {
		return err
	}

	if lines == 1 {
		return nil
	}

	// Clear line-0 entries once; subsequent lines only touch sr.multi columns.
	clear(c.rec)

	for l := 1; l < lines; l++ {
		for _, colIdx := range c.sr.multi {
			sc := &c.sr.sparse[colIdx]
			k := c.sr.cur[colIdx]

			if k < len(sc.lines) && int(sc.lines[k]) == l {
				c.rec[colIdx] = results.FormatValue(c.cols[colIdx].Type, sc.vals[k])
				c.sr.cur[colIdx] = k + 1
			} else {
				c.rec[colIdx] = ""
			}
		}

		if err := c.cw.Write(c.rec); err != nil {
			return err
		}
	}

	return nil
}

func (c *csvWriter) writeJSONCells(row []any) error {
	for i, f := range c.fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		switch {
		case f.Repeated || results.IsStructType(f.Type):
			// Encode the field as a one-field object and keep only its value.
			c.jsonBuf = results.AppendRowJSON(c.jsonBuf[:0], []results.Field{f}, []any{v})
			key, _ := json.Marshal(f.Name)
			obj := string(c.jsonBuf)
			c.rec[i] = strings.TrimSuffix(strings.TrimPrefix(obj, "{"+string(key)+":"), "}")
		case v == nil:
			c.rec[i] = ""
		default:
			c.rec[i] = results.FormatValue(f.Type, v)
		}
	}

	if cap(c.jsonBuf) > ndjsonMaxBufCap {
		c.jsonBuf = nil
	}

	return c.cw.Write(c.rec)
}

func (c *csvWriter) Close() error {
	c.cw.Flush()

	return c.cw.Error()
}

// RecordWriter writes Arrow records.
type RecordWriter interface {
	Write(rec arrow.RecordBatch) error
	Close() error
}

// NewRecordWriter creates a Parquet (zstd) file writer.
func NewRecordWriter(w io.Writer, f Format, schema *arrow.Schema) (RecordWriter, error) {
	switch f {
	case Parquet:
		props := parquet.NewWriterProperties(parquet.WithCompression(compress.Codecs.Zstd), parquet.WithDictionaryDefault(true))

		fw, err := pqarrow.NewFileWriter(schema, w, props, pqarrow.NewArrowWriterProperties(pqarrow.WithStoreSchema()))
		if err != nil {
			return nil, fmt.Errorf("export: parquet: %w", err)
		}

		return fw, nil
	case CSV, NDJSON, XLSX:
	}

	return nil, fmt.Errorf("export: %s is a row format", f)
}
