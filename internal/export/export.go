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
	"slices"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/bitutil"
	"github.com/apache/arrow-go/v18/arrow/memory"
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
	w       io.Writer // under cw, for the quoted empty lone field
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
		w:      w,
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
		if len(c.rec) == 1 { // a lone empty array still is a row
			c.rec[0] = ""

			return c.writeRec()
		}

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

	return c.writeRec()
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

	if err := c.writeRec(); err != nil {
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

		if err := c.writeRec(); err != nil {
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
		case !f.Repeated && v == nil:
			c.rec[i] = ""
		case f.Repeated || results.IsStructType(f.Type):
			// Encode the field as a one-field object and keep only its value.
			c.jsonBuf = results.AppendRowJSON(c.jsonBuf[:0], []results.Field{f}, []any{v})
			key, _ := json.Marshal(f.Name)
			obj := string(c.jsonBuf)
			c.rec[i] = strings.TrimSuffix(strings.TrimPrefix(obj, "{"+string(key)+":"), "}")
		default:
			c.rec[i] = results.FormatValue(f.Type, v)
		}
	}

	if cap(c.jsonBuf) > ndjsonMaxBufCap {
		c.jsonBuf = nil
	}

	return c.writeRec()
}

// writeRec writes c.rec. A record whose only field is empty (NULL, "" or
// an empty array) goes out as `""`: encoding/csv writes it as an empty
// line, which CSV readers skip, so the row would be lost.
func (c *csvWriter) writeRec() error {
	if len(c.rec) != 1 || c.rec[0] != "" {
		return c.cw.Write(c.rec)
	}

	c.cw.Flush()

	if err := c.cw.Error(); err != nil {
		return err
	}

	_, err := io.WriteString(c.w, "\"\"\n")

	return err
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

		target := schema
		rewrite := schemaNeedsRewrite(schema)

		if rewrite {
			target = rewriteSchema(schema)
		}

		fw, err := pqarrow.NewFileWriter(target, w, props, pqarrow.NewArrowWriterProperties(pqarrow.WithStoreSchema()))
		if err != nil {
			return nil, fmt.Errorf("export: parquet: %w", err)
		}

		if rewrite {
			return &parquetRewriteWriter{fw: fw, schema: target, mem: memory.NewGoAllocator()}, nil
		}

		return fw, nil
	case CSV, NDJSON, XLSX:
	}

	return nil, fmt.Errorf("export: %s is a row format", f)
}

// parquetRewriteWriter writes records whose types Parquet cannot hold
// as STRING columns, at any depth: an INTERVAL as its BigQuery text, and
// a STRUCT<> (no fields) as "{}". NULL stays NULL.
type parquetRewriteWriter struct {
	fw     *pqarrow.FileWriter
	schema *arrow.Schema
	mem    memory.Allocator
}

func (p *parquetRewriteWriter) Write(rec arrow.RecordBatch) error {
	cols := make([]arrow.Array, rec.NumCols())
	for i := range cols {
		arr, err := rewriteArray(p.mem, rec.Column(i), p.schema.Field(i).Type)
		if err != nil {
			for j := range i {
				cols[j].Release()
			}

			return fmt.Errorf("export: parquet: %w", err)
		}

		cols[i] = arr
	}

	out := array.NewRecordBatch(p.schema, cols, rec.NumRows())
	for _, c := range cols {
		c.Release()
	}

	defer out.Release()

	return p.fw.Write(out)
}

func (p *parquetRewriteWriter) Close() error { return p.fw.Close() }

func schemaNeedsRewrite(s *arrow.Schema) bool {
	return slices.ContainsFunc(s.Fields(), func(f arrow.Field) bool { return needsRewrite(f.Type) })
}

// needsRewrite reports a type parquetRewriteWriter changes, or one
// holding such a type.
func needsRewrite(dt arrow.DataType) bool {
	switch t := dt.(type) {
	case *arrow.MonthDayNanoIntervalType:
		return true
	case *arrow.StructType:
		return t.NumFields() == 0 || slices.ContainsFunc(t.Fields(), func(f arrow.Field) bool { return needsRewrite(f.Type) })
	case arrow.ListLikeType:
		return needsRewrite(t.Elem())
	default:
		return false
	}
}

func rewriteSchema(s *arrow.Schema) *arrow.Schema {
	fields := make([]arrow.Field, len(s.Fields()))
	for i, f := range s.Fields() {
		fields[i] = rewriteField(f)
	}

	md := s.Metadata()

	return arrow.NewSchema(fields, &md)
}

func rewriteField(f arrow.Field) arrow.Field {
	if !needsRewrite(f.Type) {
		return f
	}

	f.Type = rewriteType(f.Type)

	return f
}

func rewriteType(dt arrow.DataType) arrow.DataType {
	switch t := dt.(type) {
	case *arrow.MonthDayNanoIntervalType:
		return arrow.BinaryTypes.String
	case *arrow.StructType:
		if t.NumFields() == 0 {
			return arrow.BinaryTypes.String
		}

		fs := make([]arrow.Field, t.NumFields())
		for i, f := range t.Fields() {
			fs[i] = rewriteField(f)
		}

		return arrow.StructOf(fs...)
	case *arrow.ListType:
		return arrow.ListOfField(rewriteField(t.ElemField()))
	case *arrow.LargeListType:
		return arrow.LargeListOfField(rewriteField(t.ElemField()))
	case *arrow.FixedSizeListType:
		return arrow.FixedSizeListOfField(t.Len(), rewriteField(t.ElemField()))
	case *arrow.MapType:
		m := arrow.MapOfFields(rewriteField(t.KeyField()), rewriteField(t.ItemField()))
		m.KeysSorted = t.KeysSorted

		return m
	default:
		return dt
	}
}

func rewriteArray(mem memory.Allocator, arr arrow.Array, target arrow.DataType) (arrow.Array, error) {
	if !needsRewrite(arr.DataType()) {
		arr.Retain()

		return arr, nil
	}

	switch a := arr.(type) {
	case *array.MonthDayNanoInterval:
		sb := array.NewStringBuilder(mem)
		defer sb.Release()

		sb.Reserve(a.Len())

		for i := range a.Len() {
			if a.IsNull(i) {
				sb.AppendNull()
			} else {
				sb.Append(results.FormatInterval(a.Value(i)))
			}
		}

		return sb.NewArray(), nil
	case *array.Struct:
		if a.NumField() == 0 {
			return emptyStructStrings(mem, a), nil
		}

		st, ok := target.(*arrow.StructType)
		if !ok {
			return nil, fmt.Errorf("unexpected struct target %s", target)
		}

		return rewriteStruct(mem, a, st)
	case array.ListLike:
		lt, ok := target.(arrow.ListLikeType)
		if !ok {
			return nil, fmt.Errorf("unexpected list target %s", target)
		}

		return rewriteList(mem, a, lt)
	default:
		return nil, fmt.Errorf("unsupported container %s", arr.DataType())
	}
}

// emptyStructStrings is a STRUCT<> column as strings: "{}", or NULL.
func emptyStructStrings(mem memory.Allocator, a *array.Struct) arrow.Array {
	sb := array.NewStringBuilder(mem)
	defer sb.Release()

	sb.Reserve(a.Len())

	for i := range a.Len() {
		if a.IsNull(i) {
			sb.AppendNull()
		} else {
			sb.Append("{}")
		}
	}

	return sb.NewArray()
}

func rewriteStruct(mem memory.Allocator, a *array.Struct, target *arrow.StructType) (arrow.Array, error) {
	children := make([]arrow.ArrayData, a.NumField())
	owned := make([]arrow.Array, 0, a.NumField())

	defer func() {
		for _, c := range owned {
			c.Release()
		}
	}()

	for i := range a.NumField() {
		child, err := rewriteArray(mem, a.Field(i), target.Field(i).Type)
		if err != nil {
			return nil, err
		}

		owned = append(owned, child)
		children[i] = child.Data()
	}

	nullBuf := a.Data().Buffers()[0]

	var ownNull *memory.Buffer
	if a.Data().Offset() > 0 {
		nullBuf = nil
		if a.NullN() != 0 {
			ownNull = memory.NewResizableBuffer(mem)
			ownNull.Resize(int(bitutil.BytesForBits(int64(a.Len()))))
			defer ownNull.Release()

			buf := ownNull.Bytes()
			for i := range a.Len() {
				bitutil.SetBitTo(buf, i, a.IsValid(i))
			}

			nullBuf = ownNull
		}
	}

	data := array.NewData(target, a.Len(), []*memory.Buffer{nullBuf}, children, a.NullN(), 0)
	defer data.Release()

	return array.NewStructData(data), nil
}

func rewriteList(mem memory.Allocator, a array.ListLike, target arrow.ListLikeType) (arrow.Array, error) {
	vals, err := rewriteArray(mem, a.ListValues(), target.Elem())
	if err != nil {
		return nil, err
	}
	defer vals.Release()

	data := array.NewData(target, a.Len(), a.Data().Buffers(), []arrow.ArrayData{vals.Data()}, a.NullN(), a.Data().Offset())
	defer data.Release()

	return array.MakeFromData(data), nil
}
