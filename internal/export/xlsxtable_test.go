package export

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/results"
)

const (
	tablePart     = "xl/tables/table1.xml"
	sheetRelsPart = "xl/worksheets/_rels/sheet1.xml.rels"
)

type xtable struct {
	Name        string `xml:"name,attr"`
	DisplayName string `xml:"displayName,attr"`
	Ref         string `xml:"ref,attr"`
	Filter      struct {
		Ref string `xml:"ref,attr"`
	} `xml:"autoFilter"`
	Columns struct {
		Count int `xml:"count,attr"`
		Cols  []struct {
			ID   int    `xml:"id,attr"`
			Name string `xml:"name,attr"`
		} `xml:"tableColumn"`
	} `xml:"tableColumns"`
	Style struct {
		Name    string `xml:"name,attr"`
		Stripes string `xml:"showRowStripes,attr"`
	} `xml:"tableStyleInfo"`
}

func readTable(t *testing.T, parts map[string][]byte) xtable {
	t.Helper()

	var tb xtable
	if err := xml.Unmarshal(parts[tablePart], &tb); err != nil {
		t.Fatalf("table part: %v", err)
	}

	return tb
}

// sheetCols returns the <col> widths of the sheet.
func sheetCols(t *testing.T, sheet []byte) []float64 {
	t.Helper()

	var s struct {
		Cols []struct {
			Width float64 `xml:"width,attr"`
		} `xml:"cols>col"`
	}
	if err := xml.Unmarshal(sheet, &s); err != nil {
		t.Fatal(err)
	}

	out := make([]float64, len(s.Cols))
	for i, c := range s.Cols {
		out[i] = c.Width
	}

	return out
}

// styleCodes maps each cellXfs index to its number format code.
func styleCodes(t *testing.T, styles []byte) map[string]string {
	t.Helper()

	var st struct {
		NumFmts []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Xfs []struct {
			NumFmtID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if err := xml.Unmarshal(styles, &st); err != nil {
		t.Fatal(err)
	}

	codes := map[int]string{0: "General"}
	for _, f := range st.NumFmts {
		codes[f.ID] = f.Code
	}

	out := map[string]string{"": "General"}
	for i, xf := range st.Xfs {
		out[strconv.Itoa(i)] = codes[xf.NumFmtID]
	}

	return out
}

func TestXLSXTablePackage(t *testing.T) {
	b := []byte(write(t, XLSX, Options{Table: true}))
	parts := unzipParts(t, b)

	for name, data := range parts {
		if err := wellFormed(data); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	names := slices.Sorted(func(yield func(string) bool) {
		for n := range parts {
			if !yield(n) {
				return
			}
		}
	})
	want := slices.Sorted(slices.Values(append(slices.Clone(xlsxPartNames), tablePart, sheetRelsPart)))

	if !slices.Equal(names, want) {
		t.Fatalf("parts = %q, want %q", names, want)
	}

	checkContentTypes(t, parts)
	checkRelationships(t, parts)
	checkStyles(t, parts["xl/styles.xml"])

	var rels xrels
	if err := xml.Unmarshal(parts[sheetRelsPart], &rels); err != nil {
		t.Fatal(err)
	}

	if len(rels.Rels) != 1 || !strings.HasSuffix(rels.Rels[0].Type, "/table") || rels.Rels[0].Target != "../tables/table1.xml" {
		t.Errorf("sheet rels = %+v", rels)
	}

	if !strings.HasSuffix(string(parts[sheetPart]), `<tableParts count="1"><tablePart r:id="`+rels.Rels[0].ID+`"/></tableParts></worksheet>`) {
		t.Errorf("sheet does not end with its table part: …%s", parts[sheetPart][len(parts[sheetPart])-120:])
	}

	// fields(): id, note, items.sku, items.qty; rows(): 2 + 1 lines.
	rows := readSheet(t, b)
	tb := readTable(t, parts)

	if tb.Name != tableName || tb.DisplayName != tableName || tb.Ref != "A1:D4" || tb.Filter.Ref != tb.Ref {
		t.Errorf("table = %+v, want ref A1:D4 (%d sheet rows)", tb, len(rows))
	}

	if tb.Style.Name != tableStyle || tb.Style.Stripes != "1" {
		t.Errorf("table style = %+v", tb.Style)
	}

	header := make([]string, 0, len(rows[0].Cells))
	for _, c := range rows[0].Cells {
		header = append(header, c.value())
	}

	cols := make([]string, 0, len(tb.Columns.Cols))
	for i, c := range tb.Columns.Cols {
		if c.ID != i+1 {
			t.Errorf("column %d has id %d", i, c.ID)
		}

		cols = append(cols, c.Name)
	}

	if tb.Columns.Count != 4 || !slices.Equal(cols, header) || !slices.Equal(header, []string{"id", "note", "items.sku", "items.qty"}) {
		t.Errorf("table columns %d %q, header %q", tb.Columns.Count, cols, header)
	}

	// Control: a plain export has neither part.
	plain := unzipParts(t, []byte(write(t, XLSX, Options{})))
	if _, ok := plain[tablePart]; ok {
		t.Error("a plain export has a table")
	}
}

func TestXLSXTableHeaderNames(t *testing.T) {
	cols := []results.Column{{Name: "a"}, {Name: "A"}, {Name: "a2"}, {Name: ""}, {Name: "x\x01y"}, {Name: "b"}}

	got := headerNames(cols, true)
	want := []string{"a", "A2", "a22", "Column", "x�y", "b"}

	if !slices.Equal(got, want) {
		t.Errorf("unique names = %q, want %q", got, want)
	}

	if plain := headerNames(cols, false); plain[1] != "A" || plain[3] != "" {
		t.Errorf("plain names = %q, want the column names as they are", plain)
	}

	// The written header and the table agree on the renamed columns.
	fs := []results.Field{{Name: "v", Type: results.TypeInt64}, {Name: "V", Type: results.TypeInt64}}
	b := writeXLSX(t, fs, [][]any{{int64(1), int64(2)}}, Options{Table: true}, excelLimits)
	tb := readTable(t, unzipParts(t, b))
	rows := readSheet(t, b)

	if tb.Columns.Cols[1].Name != "V2" || rows[0].Cells[1].value() != "V2" {
		t.Errorf("table column %q, header cell %q, want V2", tb.Columns.Cols[1].Name, rows[0].Cells[1].value())
	}
}

func TestXLSXTableRanges(t *testing.T) {
	fs := []results.Field{{Name: "n", Type: results.TypeInt64}, {Name: "s", Type: results.TypeString}}

	// No rows: the table keeps one empty data row, which Excel needs.
	tb := readTable(t, unzipParts(t, writeXLSX(t, fs, nil, Options{Table: true}, excelLimits)))
	if tb.Ref != "A1:B2" {
		t.Errorf("empty table ref = %q, want A1:B2", tb.Ref)
	}

	// Cut at the row limit: the table ends at the last written line.
	lim := excelLimits
	lim.rows = 5

	var buf strings.Builder

	x, err := newXLSXWith(&buf, fs, Options{Table: true}, lim)
	if err != nil {
		t.Fatal(err)
	}

	rs := make([][]any, 10)
	for i := range rs {
		rs[i] = []any{int64(i), "s"}
	}

	if _, ok := errors.AsType[*SheetFullError](x.WriteRows(rs)); !ok {
		t.Fatal("no SheetFullError at the row limit")
	}

	if err := x.Close(); err != nil {
		t.Fatal(err)
	}

	if tb := readTable(t, unzipParts(t, []byte(buf.String()))); tb.Ref != "A1:B5" {
		t.Errorf("cut table ref = %q, want A1:B5", tb.Ref)
	}

	// No columns: no table, as a table needs one.
	parts := unzipParts(t, writeXLSX(t, nil, [][]any{{}}, Options{Table: true}, excelLimits))
	if _, ok := parts[tablePart]; ok {
		t.Error("a sheet with no columns has a table")
	}
}

func TestXLSXGroupedNumbers(t *testing.T) {
	fs := []results.Field{{Name: "x", Type: results.TypeString}}
	codes := styleCodes(t, unzipParts(t, writeXLSX(t, fs, nil, Options{Table: true}, excelLimits))["xl/styles.xml"])

	for _, tc := range []struct {
		typ   string
		v     any
		code  string
		value string
	}{
		{results.TypeInt64, int64(1234567), "#,##0", "1234567"},
		{results.TypeInt64, int64(-5), "#,##0", "-5"},
		{results.TypeInt64, int64(1_000_000_000_000_000), "General", "1000000000000000"}, // text: past 15 digits
		{results.TypeFloat64, 1234567.5, "#,##0.0", "1.2345675e+06"},                     // the text Excel reads
		{results.TypeFloat64, 3.0, "#,##0", "3"},
		{results.TypeFloat64, 1.5e-7, "#,##0.00000000", "1.5e-07"},
		{results.TypeFloat64, 1e20, "#,##0", "1e+20"},
		{results.TypeFloat64, math.Nextafter(0.3, 1), "General", "0.30000000000000004"}, // 17 decimals
		{results.TypeFloat64, 1e-300, "General", "1e-300"},
		{results.TypeNumeric, "10.10", "#,##0.00", "10.10"},
		{results.TypeNumeric, "-0.000000000000001", "#,##0.000000000000000", "-0.000000000000001"},
		{results.TypeNumeric, "0.0000000000000001", "General", "0.0000000000000001"},
		{results.TypeBigNumeric, "1234567890123456789012345678901234567890", "General", "1234567890123456789012345678901234567890"},
		{results.TypeDate, "2024-01-01", "yyyy-mm-dd", "45292"},
		{results.TypeString, "1234", "General", "1234"},
	} {
		c := cellWith(t, tc.typ, tc.v, true)
		if got := codes[c.S]; got != tc.code || c.value() != tc.value {
			t.Errorf("%s %v: format %q value %q, want %q %q", tc.typ, tc.v, got, c.value(), tc.code, tc.value)
		}

		// Control: without grouping, numbers stay General.
		if p := cellWith(t, tc.typ, tc.v, false); tc.typ != results.TypeDate && codes[p.S] != "General" {
			t.Errorf("%s %v: plain format %q", tc.typ, tc.v, codes[p.S])
		}
	}
}

func TestFloatDecimals(t *testing.T) {
	for _, tc := range []struct {
		f    float64
		want int
	}{
		{0, 0}, {1, 0}, {-2.5, 1}, {1234.5678, 4}, {1.5e-7, 8}, {1e-15, 15}, {1e-16, 16}, {1e300, 0}, {123456789.125, 3},
	} {
		if got := floatDecimals(tc.f); got != tc.want {
			t.Errorf("floatDecimals(%v) = %d, want %d", tc.f, got, tc.want)
		}
	}
}

func TestXLSXTableWidths(t *testing.T) {
	fs := []results.Field{
		{Name: "id", Type: results.TypeInt64},
		{Name: "a_long_column_name", Type: results.TypeString},
		{Name: "s", Type: results.TypeString},
		{Name: "ts", Type: results.TypeTimestamp},
	}

	widths := func(rs [][]any) []float64 {
		t.Helper()

		return sheetCols(t, unzipParts(t, writeXLSX(t, fs, rs, Options{Table: true}, excelLimits))[sheetPart])
	}

	row := func(id int64, s string) []any { return []any{id, nil, s, nil} }

	got := widths([][]any{row(1234567, "twelve chars"), row(1, strings.Repeat("w", 500))})
	want := []float64{
		9 + cellPadding,        // "1,234,567"
		18 + filterButtonWidth, // the header and its filter button
		maxColumnWidth,         // capped
		float64(typeWidth(results.TypeTimestamp)),
	}

	if !slices.Equal(got, want) {
		t.Errorf("widths = %v, want %v", got, want)
	}

	// Only the first widthSampleLines lines count: a long value just past
	// them does not widen the column; one on the last sampled line does.
	rs := make([][]any, widthSampleLines+1)
	for i := range rs {
		rs[i] = row(1, "x")
	}

	rs[widthSampleLines] = row(1, strings.Repeat("w", 30))
	if w := widths(rs)[2]; w != minColumnWidth {
		t.Errorf("a value past the sample widened the column to %v", w)
	}

	rs[widthSampleLines-1] = row(1, strings.Repeat("w", 30))
	if w := widths(rs)[2]; w != 32 {
		t.Errorf("a value on the last sampled line gives width %v, want 32", w)
	}

	// Control: a plain sheet sizes from the schema alone.
	plain := sheetCols(t, unzipParts(t, writeXLSX(t, fs, rs, Options{}, excelLimits))[sheetPart])
	if plain[2] != minColumnWidth {
		t.Errorf("plain width = %v, want %d", plain[2], minColumnWidth)
	}
}

// TestXLSXTableHeadersMatchTruncatedSheet: when long header names are cut
// to the cell limit, the table part lists the same cut, de-duplicated
// names as the sheet's header row.
func TestXLSXTableHeadersMatchTruncatedSheet(t *testing.T) {
	lim := xlsxLimits{rows: MaxSheetRows, bytes: maxSheetBytes, cellChars: 10}
	tfs := []results.Field{
		{Name: "long_column_alpha", Type: results.TypeInt64},
		{Name: "long_column_beta", Type: results.TypeInt64},
	}
	var xBuf bytes.Buffer
	xw, err := newXLSXWith(&xBuf, tfs, Options{Table: true}, lim)
	if err != nil {
		t.Fatal(err)
	}
	if err = xw.WriteRows([][]any{{int64(1), int64(2)}}); err != nil {
		t.Fatal(err)
	}
	if err = xw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(xBuf.Bytes()), int64(xBuf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		parts[f.Name] = string(b)
	}
	if strings.Count(parts["xl/worksheets/sheet1.xml"], ">long_colu…</t>") > 1 ||
		strings.Contains(parts["xl/tables/table1.xml"], `name="long_column_alpha"`) {
		t.Fatalf("XLSX Table header collision and table1.xml desync:\nsheet1.xml row 1 has duplicate 'long_colu…' while table1.xml has untruncated names:\n%s",
			parts["xl/tables/table1.xml"])
	}
	if !strings.Contains(parts["xl/tables/table1.xml"], `name="long_colu…"`) ||
		!strings.Contains(parts["xl/tables/table1.xml"], `name="long_col…2"`) {
		t.Fatalf("table1.xml headers did not match truncated deduplicated sheet headers:\n%s", parts["xl/tables/table1.xml"])
	}
}
