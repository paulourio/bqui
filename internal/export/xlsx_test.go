package export

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
)

const sheetPart = "xl/worksheets/sheet1.xml"

var xlsxPartNames = []string{
	"[Content_Types].xml",
	"_rels/.rels",
	"xl/workbook.xml",
	"xl/_rels/workbook.xml.rels",
	"xl/styles.xml",
	sheetPart,
}

type xcell struct {
	R    string `xml:"r,attr"`
	T    string `xml:"t,attr"`
	S    string `xml:"s,attr"`
	V    string `xml:"v"`
	Text string `xml:"is>t"`
}

// value is what the cell holds: the number or the text.
func (c xcell) value() string {
	if c.T == "inlineStr" {
		return c.Text
	}

	return c.V
}

type xrow struct {
	R     string  `xml:"r,attr"`
	Cells []xcell `xml:"c"`
}

type xsheet struct {
	Rows []xrow `xml:"sheetData>row"`
}

func unzipParts(t *testing.T, b []byte) map[string][]byte {
	t.Helper()

	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}

	parts := map[string][]byte{}

	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}

		data, err := io.ReadAll(rc)
		_ = rc.Close()

		if err != nil {
			t.Fatal(err)
		}

		parts[f.Name] = data
	}

	return parts
}

// wellFormed parses every token, as a strict XML reader would.
func wellFormed(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))

	for {
		_, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}
	}
}

func readSheet(t *testing.T, b []byte) []xrow {
	t.Helper()

	parts := unzipParts(t, b)

	for name, data := range parts {
		if err := wellFormed(data); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	var s xsheet
	if err := xml.Unmarshal(parts[sheetPart], &s); err != nil {
		t.Fatal(err)
	}

	return s.Rows
}

// countRows streams the sheet's tokens, for sheets too big to unmarshal.
func countRows(t *testing.T, b []byte) (n int, lastR string) {
	t.Helper()

	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}

	rc, err := zr.Open(sheetPart)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()

	d := xml.NewDecoder(rc)

	for {
		tok, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return n, lastR
		}

		if err != nil {
			t.Fatal(err)
		}

		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "row" {
			n++

			for _, a := range se.Attr {
				if a.Name.Local == "r" {
					lastR = a.Value
				}
			}
		}
	}
}

func writeXLSX(t *testing.T, fs []results.Field, rs [][]any, opts Options, lim xlsxLimits) []byte {
	t.Helper()

	var buf bytes.Buffer

	x, err := newXLSXWith(&buf, fs, opts, lim)
	if err != nil {
		t.Fatal(err)
	}

	if err := x.WriteRows(rs); err != nil {
		t.Fatal(err)
	}

	if err := x.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func TestXLSXPackageParts(t *testing.T) {
	parts := unzipParts(t, []byte(write(t, XLSX, Options{})))

	names := make([]string, 0, len(parts))
	for n, data := range parts {
		names = append(names, n)

		if err := wellFormed(data); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}

	slices.Sort(names)

	want := slices.Sorted(slices.Values(xlsxPartNames))
	if !slices.Equal(names, want) {
		t.Fatalf("parts = %q, want %q", names, want)
	}

	checkContentTypes(t, parts)
	checkRelationships(t, parts)
	checkStyles(t, parts["xl/styles.xml"])
}

func checkContentTypes(t *testing.T, parts map[string][]byte) {
	t.Helper()

	var ct struct {
		Defaults []struct {
			Ext  string `xml:"Extension,attr"`
			Type string `xml:"ContentType,attr"`
		} `xml:"Default"`
		Overrides []struct {
			Part string `xml:"PartName,attr"`
			Type string `xml:"ContentType,attr"`
		} `xml:"Override"`
	}
	if err := xml.Unmarshal(parts["[Content_Types].xml"], &ct); err != nil {
		t.Fatal(err)
	}

	types := map[string]string{}
	for _, o := range ct.Overrides {
		types[strings.TrimPrefix(o.Part, "/")] = o.Type
	}

	defaults := map[string]string{}
	for _, d := range ct.Defaults {
		defaults[d.Ext] = d.Type
	}

	const ns = "application/vnd.openxmlformats-officedocument.spreadsheetml."

	for part, want := range map[string]string{
		"xl/workbook.xml": ns + "sheet.main+xml",
		sheetPart:         ns + "worksheet+xml",
		"xl/styles.xml":   ns + "styles+xml",
	} {
		if types[part] != want {
			t.Errorf("content type of %s = %q, want %q", part, types[part], want)
		}
	}

	for name := range parts {
		if name == "[Content_Types].xml" {
			continue
		}

		if _, ok := types[name]; !ok && defaults[strings.TrimPrefix(path.Ext(name), ".")] == "" {
			t.Errorf("%s has no content type", name)
		}
	}
}

type xrels struct {
	Rels []struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

func checkRelationships(t *testing.T, parts map[string][]byte) {
	t.Helper()

	var root, wb xrels
	if err := xml.Unmarshal(parts["_rels/.rels"], &root); err != nil {
		t.Fatal(err)
	}

	if len(root.Rels) != 1 || !strings.HasSuffix(root.Rels[0].Type, "/officeDocument") || root.Rels[0].Target != "xl/workbook.xml" {
		t.Errorf("root rels = %+v", root)
	}

	if err := xml.Unmarshal(parts["xl/_rels/workbook.xml.rels"], &wb); err != nil {
		t.Fatal(err)
	}

	kinds := map[string]string{}

	for _, r := range wb.Rels {
		if _, ok := parts["xl/"+r.Target]; !ok {
			t.Errorf("workbook relationship %s points to missing %s", r.ID, r.Target)
		}

		kinds[path.Base(r.Type)] = r.ID
	}

	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
		Views []struct{} `xml:"bookViews>workbookView"`
	}
	if err := xml.Unmarshal(parts["xl/workbook.xml"], &book); err != nil {
		t.Fatal(err)
	}

	if len(book.Sheets) != 1 || book.Sheets[0].RID != kinds["worksheet"] || kinds["styles"] == "" || book.Sheets[0].Name != "Results" {
		t.Errorf("workbook sheets = %+v, relationships %v", book.Sheets, kinds)
	}

	// Each sheet view names a workbook view the workbook declares.
	var sheet struct {
		Views []struct {
			WorkbookViewID int `xml:"workbookViewId,attr"`
		} `xml:"sheetViews>sheetView"`
	}
	if err := xml.Unmarshal(parts[sheetPart], &sheet); err != nil {
		t.Fatal(err)
	}

	if len(sheet.Views) == 0 {
		t.Error("the sheet has no view (the frozen header)")
	}

	for _, v := range sheet.Views {
		if v.WorkbookViewID < 0 || v.WorkbookViewID >= len(book.Views) {
			t.Errorf("sheetView names workbook view %d; the workbook has %d", v.WorkbookViewID, len(book.Views))
		}
	}
}

func checkStyles(t *testing.T, data []byte) {
	t.Helper()

	type xf struct {
		NumFmtID int `xml:"numFmtId,attr"`
	}

	var st struct {
		NumFmts []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		CellXfs struct {
			Count int  `xml:"count,attr"`
			Xfs   []xf `xml:"xf"`
		} `xml:"cellXfs"`
		Fills []struct {
			Pattern struct {
				Type string `xml:"patternType,attr"`
			} `xml:"patternFill"`
		} `xml:"fills>fill"`
	}
	if err := xml.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}

	if st.CellXfs.Count != len(st.CellXfs.Xfs) || len(st.CellXfs.Xfs) != int(styleCount) {
		t.Fatalf("cellXfs count %d, %d children, %d styles", st.CellXfs.Count, len(st.CellXfs.Xfs), styleCount)
	}

	xfs := st.CellXfs.Xfs

	declared := map[int]bool{}
	for _, f := range st.NumFmts {
		declared[f.ID] = true
	}

	for i, f := range xfs {
		if f.NumFmtID >= firstCustomNumFmt && !declared[f.NumFmtID] {
			t.Errorf("xf %d uses undeclared numFmt %d", i, f.NumFmtID)
		}
	}

	if xfs[styleTimestamp].NumFmtID != firstCustomNumFmt+int(styleTimestamp-styleDate) {
		t.Errorf("timestamp xf = %+v", xfs[styleTimestamp])
	}

	if len(st.Fills) != 2 || st.Fills[0].Pattern.Type != "none" || st.Fills[1].Pattern.Type != "gray125" {
		t.Errorf("fills = %+v (Excel requires none and gray125)", st.Fills)
	}
}

// sheetLines turns sheet rows into CSV-like records, blank for absent cells.
func sheetLines(rows []xrow, width int) [][]string {
	out := make([][]string, 0, len(rows))

	for _, r := range rows {
		rec := make([]string, width)

		for _, c := range r.Cells {
			letters := strings.TrimRight(c.R, "0123456789")
			if c.R[len(letters):] != r.R {
				rec[0] = "cell " + c.R + " in row " + r.R
			}

			for i := range width {
				if columnName(i) == letters {
					rec[i] = c.value()
				}
			}
		}

		out = append(out, rec)
	}

	return out
}

func TestXLSXMatchesCSVLines(t *testing.T) {
	rows := readSheet(t, []byte(write(t, XLSX, Options{})))

	recs, err := csv.NewReader(strings.NewReader(write(t, CSV, Options{}))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	got := sheetLines(rows, 4)
	if len(got) != len(recs) {
		t.Fatalf("sheet lines %q, csv %q", got, recs)
	}

	for i := range recs {
		if !slices.Equal(got[i], recs[i]) {
			t.Errorf("line %d = %q, csv %q", i+1, got[i], recs[i])
		}
	}

	for _, c := range rows[0].Cells {
		if c.S != "1" || c.T != "inlineStr" {
			t.Errorf("header cell %+v is not bold text", c)
		}
	}

	// Blank continuation and NULL cells are absent, not empty strings.
	if len(rows[2].Cells) != 2 || rows[2].Cells[0].R != "C3" || len(rows[3].Cells) != 1 || rows[3].Cells[0].R != "A4" {
		t.Errorf("rows 3-4 = %+v", rows[2:])
	}
}

func cellOf(t *testing.T, typ string, v any) xcell {
	t.Helper()

	return cellWith(t, typ, v, false)
}

func cellWith(t *testing.T, typ string, v any, grouped bool) xcell {
	t.Helper()

	data := appendCell(nil, "A", 2, typ, v, MaxCellChars, grouped)
	if err := wellFormed(data); err != nil {
		t.Fatalf("%s %v: %v in %s", typ, v, err, data)
	}

	var c xcell
	if err := xml.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}

	if c.R != "A2" {
		t.Errorf("ref = %q", c.R)
	}

	return c
}

func TestXLSXCellTypes(t *testing.T) {
	const (
		num  = ""
		text = "inlineStr"
	)

	ts := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		typ   string
		v     any
		t, s  string
		value string
	}{
		{results.TypeInt64, int64(999_999_999_999_999), num, "", "999999999999999"},
		{results.TypeInt64, int64(-999_999_999_999_999), num, "", "-999999999999999"},
		{results.TypeInt64, int64(1_000_000_000_000_000), text, "", "1000000000000000"},
		{results.TypeInt64, int64(math.MinInt64), text, "", "-9223372036854775808"},
		{results.TypeNumeric, "123456789012345", num, "", "123456789012345"},
		{results.TypeNumeric, "1234567890123456", text, "", "1234567890123456"},
		{results.TypeNumeric, "12345678901234.5", num, "", "12345678901234.5"},
		{results.TypeNumeric, "0.000000001", num, "", "0.000000001"},
		{results.TypeNumeric, "-0.5", num, "", "-0.5"},
		{results.TypeNumeric, "1000000000000000000000", num, "", "1000000000000000000000"},
		{results.TypeNumeric, "1.", text, "", "1."},
		{results.TypeNumeric, "abc", text, "", "abc"},
		{results.TypeBigNumeric, "0.00000000000000000000000000000000000001", num, "", "0.00000000000000000000000000000000000001"},
		{results.TypeBigNumeric, "1234567890123456789012345678901234567890", text, "", "1234567890123456789012345678901234567890"},
		{results.TypeFloat64, 1.5, num, "", "1.5"},
		{results.TypeFloat64, 0.0, num, "", "0"},
		{results.TypeFloat64, 1e-300, num, "", "1e-300"},
		{results.TypeFloat64, math.NaN(), text, "", "NaN"},
		{results.TypeFloat64, math.Inf(1), text, "", "Infinity"},
		{results.TypeFloat64, math.Inf(-1), text, "", "-Infinity"},
		{results.TypeFloat64, 1e308, text, "", "1e+308"},
		{results.TypeFloat64, 5e-324, text, "", "5e-324"},
		{results.TypeBool, true, "b", "", "1"},
		{results.TypeBool, false, "b", "", "0"},
		{results.TypeDate, "2024-01-01", num, "2", "45292"},
		{results.TypeDate, "1900-03-01", num, "2", "61"},
		{results.TypeDate, "9999-12-31", num, "2", "2958465"},
		{results.TypeDate, "1900-02-28", text, "", "1900-02-28"},
		{results.TypeDate, "0001-01-01", text, "", "0001-01-01"},
		{results.TypeDate, "2024-13-01", text, "", "2024-13-01"},
		{results.TypeDatetime, "2024-01-01T12:00:00", num, "3", "45292.5"},
		{results.TypeDatetime, "2024-01-01 12:00:00", num, "3", "45292.5"},
		{results.TypeDatetime, "2024-01-01T06:00:00.250000", num, "4", "45292.25000289352"},
		{results.TypeDatetime, "1899-12-31T00:00:00", text, "", "1899-12-31T00:00:00"},
		{results.TypeTimestamp, ts, num, "5", "45292.5"},
		{results.TypeTimestamp, time.Date(2024, 1, 1, 13, 0, 0, 0, time.FixedZone("CET", 3600)), num, "5", "45292.5"},
		{results.TypeTimestamp, time.Date(1800, 1, 1, 0, 0, 0, 0, time.UTC), text, "", "1800-01-01 00:00:00 UTC"},
		{results.TypeTime, "06:00:00", num, "7", "0.25"},
		{results.TypeTime, "06:00:00.5", num, "8", "0.250005787037037"},
		{results.TypeTime, "25:00:00", text, "", "25:00:00"},
		{results.TypeBytes, []byte("hi"), text, "", "aGk="},
		{results.TypeString, "=cmd|' /C calc'!A0", text, "", "=cmd|' /C calc'!A0"},
		{results.TypeGeography, "POINT(1 2)", text, "", "POINT(1 2)"},
		{results.TypeJSON, `{"a":1}`, text, "", `{"a":1}`},
		{results.TypeInterval, "1-2 3 4:5:6", text, "", "1-2 3 4:5:6"},
		{results.TypeRange, "[2024-01-01, UNBOUNDED)", text, "", "[2024-01-01, UNBOUNDED)"},
		{results.TypeStruct, []any{}, text, "", "{}"},
	} {
		c := cellOf(t, tc.typ, tc.v)
		if c.T != tc.t || c.S != tc.s || c.value() != tc.value {
			t.Errorf("%s %v = %+v, want t=%q s=%q %q", tc.typ, tc.v, c, tc.t, tc.s, tc.value)
		}
	}

	// Readers keep about 1e-10 of a day, and the formats show
	// milliseconds, so the serial holds whole milliseconds.
	c := cellOf(t, results.TypeTimestamp, ts.Add(123456*time.Microsecond))
	if got := serialMillis(t, c); c.S != "6" || got != 12*3600_000+123 {
		t.Errorf("timestamp with µs = %+v (%d ms into the day)", c, got)
	}
}

// serialMillis returns the milliseconds into the day that a reader shows
// for a serial, after it rounds to the format's milliseconds.
func serialMillis(t *testing.T, c xcell) int64 {
	t.Helper()

	v, err := strconv.ParseFloat(c.V, 64)
	if err != nil {
		t.Fatalf("serial %+v: %v", c, err)
	}

	return int64(math.Round((v - math.Floor(v)) * 86_400_000))
}

// TestXLSXSerialsStayOnTheirDay covers the last millisecond of a day: a
// serial that kept the microseconds would round up to the next day, and
// BigQuery's largest DATETIME would leave Excel's range (2958466 is
// 10000-01-01).
func TestXLSXSerialsStayOnTheirDay(t *testing.T) {
	const lastMilli = 86_400_000 - 1

	for _, tc := range []struct {
		typ string
		v   any
		day float64
	}{
		{results.TypeDatetime, "2024-06-30T23:59:59.999999", 45473},
		{results.TypeTimestamp, time.Date(2024, 6, 30, 23, 59, 59, 999_999_000, time.UTC), 45473},
		{results.TypeDatetime, "9999-12-31T23:59:59.999999", 2958465},
		{results.TypeTimestamp, time.Date(9999, 12, 31, 23, 59, 59, 999_999_000, time.UTC), 2958465},
		{results.TypeTime, "23:59:59.9996", 0},
		{results.TypeTime, "23:59:59.999999", 0},
	} {
		c := cellOf(t, tc.typ, tc.v)

		v, err := strconv.ParseFloat(c.V, 64)
		if err != nil || math.Floor(v) != tc.day || serialMillis(t, c) != lastMilli {
			t.Errorf("%s %v = %s, want day %v at %d ms", tc.typ, tc.v, c.V, tc.day, lastMilli)
		}

		// A reader keeping 15 significant digits stays on the same day.
		if r, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', excelDigits, 64), 64); r >= tc.day+1 {
			t.Errorf("%s %v at 15 digits = %v, the next day", tc.typ, tc.v, r)
		}
	}

	// The control: a value well inside its millisecond is unchanged.
	if c := cellOf(t, results.TypeTime, "23:59:59.998"); serialMillis(t, c) != lastMilli-1 {
		t.Errorf("TIME 23:59:59.998 = %s", c.V)
	}
}

func TestXLSXSanitizesText(t *testing.T) {
	const (
		bad      = string(rune(0xFFFD)) // the replacement character
		nonChars = string(rune(0xFFFE)) + string(rune(0xFFFF))
		in       = " a\x00b\x01c\x0b\x1f" + nonChars + "\xff\xed\xa0\x80 d\te\nf\rg & <h> " + bad + " "
	)

	want := " a" + bad + "b" + bad + "c" + strings.Repeat(bad, 8) + " d\te\nf\rg & <h> " + bad + " "
	fs := []results.Field{{Name: "x" + in, Type: results.TypeString}}
	b := writeXLSX(t, fs, [][]any{{in}}, Options{SheetName: "s" + in}, excelLimits)

	rows := readSheet(t, b) // fails on any part that is not well-formed
	if got := rows[1].Cells[0].Text; got != want {
		t.Errorf("cell text = %q, want %q", got, want)
	}

	if got := rows[0].Cells[0].Text; got != "x"+want {
		t.Errorf("header text = %q, want %q", got, "x"+want)
	}

	if got := bookSheetName(t, b); got != sheetName("s"+in) || strings.ContainsAny(got, "\x00\x01\t\n\r"+bad) {
		t.Errorf("sheet name = %q", got)
	}
}

func bookSheetName(t *testing.T, b []byte) string {
	t.Helper()

	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(unzipParts(t, b)["xl/workbook.xml"], &book); err != nil || len(book.Sheets) != 1 {
		t.Fatalf("workbook sheets %+v: %v", book.Sheets, err)
	}

	return book.Sheets[0].Name
}

// TestWellFormedRejectsControlChars shows that wellFormed is a real check:
// the raw characters the writer replaces make it fail.
func TestWellFormedRejectsControlChars(t *testing.T) {
	for _, doc := range []string{"<t>a\x01</t>", "<t>a\x00</t>", "<t>a\xff</t>", "<t>" + string(rune(0xFFFE)) + "</t>"} {
		if wellFormed([]byte(doc)) == nil {
			t.Errorf("wellFormed(%q) accepted it", doc)
		}
	}

	if err := wellFormed([]byte("<t>a\t\n\r&amp;</t>")); err != nil {
		t.Errorf("control document rejected: %v", err)
	}
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

func TestXLSXCellCap(t *testing.T) {
	small := excelLimits
	small.cellChars = 10

	fs := []results.Field{{Name: "s", Type: results.TypeString}, {Name: "b", Type: results.TypeBytes}}
	rows := readSheet(t, writeXLSX(t, fs, [][]any{{"0123456789", nil}, {"0123456789a", nil}}, Options{}, small))

	if got := rows[1].Cells[0].Text; got != "0123456789" {
		t.Errorf("10 chars at a cap of 10 = %q", got)
	}

	if got := rows[2].Cells[0].Text; got != "012345678…" {
		t.Errorf("11 chars at a cap of 10 = %q", got)
	}

	emoji := "\U0001F600"
	long := []any{
		strings.Repeat("x", MaxCellChars),             // the control: kept whole
		strings.Repeat("x", MaxCellChars+1),           // cut
		strings.Repeat(emoji, MaxCellChars/2+1),       // pairs at the edge
		"a" + strings.Repeat(emoji, MaxCellChars/2+1), // odd offset
		bytes.Repeat([]byte{0xff}, MaxCellChars),      // base64 is longer
		strings.Repeat("é", MaxCellChars) + "x",       // multi-byte, one over
	}

	in := make([][]any, len(long))
	for i, v := range long {
		in[i] = []any{nil, nil}
		if _, ok := v.([]byte); ok {
			in[i][1] = v
		} else {
			in[i][0] = v
		}
	}

	rows = readSheet(t, writeXLSX(t, fs, in, Options{}, excelLimits))

	for i, r := range rows[1:] {
		got := r.Cells[0].Text
		if n := utf16Len(got); n > MaxCellChars || !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
			t.Errorf("value %d: %d units", i, n)
		}

		if cut := strings.HasSuffix(got, "…"); cut != (i != 0) {
			t.Errorf("value %d: cut = %v (%d units)", i, cut, utf16Len(got))
		}
	}

	if got := rows[1].Cells[0].Text; got != long[0] {
		t.Errorf("a value of exactly %d chars was changed", MaxCellChars)
	}

	if n := utf16Len(rows[2].Cells[0].Text); n != MaxCellChars {
		t.Errorf("cut value has %d units, want %d", n, MaxCellChars)
	}
}

func repeatedField() []results.Field {
	return []results.Field{{Name: "v", Type: results.TypeInt64, Repeated: true}}
}

func lineRow(n int) []any {
	vs := make([]any, n)
	for i := range vs {
		vs[i] = int64(i)
	}

	return []any{vs}
}

func TestXLSXRowCap(t *testing.T) {
	lim := excelLimits
	lim.rows = 5

	// The control: the header and 4 one-line rows fill the sheet exactly.
	rows := readSheet(t, writeXLSX(t, repeatedField(), [][]any{lineRow(1), lineRow(1), lineRow(1), lineRow(1)}, Options{}, lim))
	if len(rows) != 5 {
		t.Errorf("%d sheet rows at the bound", len(rows))
	}

	var buf bytes.Buffer

	x, err := newXLSXWith(&buf, repeatedField(), Options{}, lim)
	if err != nil {
		t.Fatal(err)
	}

	err = x.WriteRows([][]any{lineRow(1), lineRow(1), lineRow(1), lineRow(2), lineRow(1)})

	var sf *SheetFullError
	if !errors.As(err, &sf) || sf.Rows != 3 || sf.Limit != "Excel's limit of 5 rows" {
		t.Fatalf("WriteRows over the cap = %v", err)
	}

	if err := x.WriteRows([][]any{lineRow(1)}); !errors.As(err, &sf) || sf.Rows != 0 {
		t.Fatalf("WriteRows after the cap = %v", err)
	}

	if err := x.Close(); err != nil {
		t.Fatal(err)
	}

	if err := x.Close(); err != nil {
		t.Errorf("second Close = %v", err)
	}

	if rows := readSheet(t, buf.Bytes()); len(rows) != 4 || rows[3].R != "4" {
		t.Errorf("truncated sheet has %d rows: %+v", len(rows), rows)
	}

	// Without a header, five data lines fit.
	b := writeXLSX(t, repeatedField(), [][]any{lineRow(2), lineRow(3)}, Options{NoHeader: true}, lim)
	if rows := readSheet(t, b); len(rows) != 5 || rows[0].Cells[0].R != "A1" {
		t.Errorf("no-header sheet = %+v", rows)
	}

	if strings.Contains(string(unzipParts(t, b)[sheetPart]), "frozen") {
		t.Error("a sheet without a header freezes its first row")
	}
}

func TestXLSXRealRowLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a full sheet")
	}

	fs := []results.Field{{Name: "v", Type: results.TypeInt64}}

	var buf bytes.Buffer

	x, err := newXLSX(&buf, fs, Options{})
	if err != nil {
		t.Fatal(err)
	}

	batch := make([][]any, 1000)
	for i := range batch {
		batch[i] = []any{int64(i)}
	}

	for left := MaxSheetRows - 1; left > 0; left -= len(batch) {
		if err := x.WriteRows(batch[:min(left, len(batch))]); err != nil {
			t.Fatalf("with %d rows left: %v", left, err)
		}
	}

	var sf *SheetFullError
	if err := x.WriteRows(batch[:1]); !errors.As(err, &sf) || sf.Rows != 0 || sf.Limit != "Excel's limit of 1,048,576 rows" {
		t.Fatalf("row past the limit = %v", err)
	}

	if err := x.Close(); err != nil {
		t.Fatal(err)
	}

	if n, last := countRows(t, buf.Bytes()); n != MaxSheetRows || last != "1048576" {
		t.Errorf("sheet has %d rows, last %s", n, last)
	}
}

func TestXLSXByteCap(t *testing.T) {
	fs := []results.Field{{Name: "v", Type: results.TypeString}}
	row := []any{"0123456789"}
	two := writeXLSX(t, fs, [][]any{row, row}, Options{}, excelLimits)

	lim := excelLimits
	lim.bytes = int64(len(unzipParts(t, two)[sheetPart])) // exactly two rows

	var buf bytes.Buffer

	x, err := newXLSXWith(&buf, fs, Options{}, lim)
	if err != nil {
		t.Fatal(err)
	}

	var sf *SheetFullError
	if err := x.WriteRows([][]any{row, row, row}); !errors.As(err, &sf) || sf.Rows != 2 || !strings.Contains(sf.Error(), "without zip64") || strings.Contains(sf.Error(), "Excel") {
		t.Fatalf("WriteRows over the byte cap = %v", err)
	}

	if err := x.Close(); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(buf.Bytes(), two) {
		t.Error("the capped file differs from the two-row file")
	}
}

func TestXLSXColumnCap(t *testing.T) {
	fs := make([]results.Field, 0, MaxSheetColumns+1)
	for i := range MaxSheetColumns {
		fs = append(fs, results.Field{Name: "c" + strconv.Itoa(i), Type: results.TypeInt64})
	}

	rows := readSheet(t, writeXLSX(t, fs, nil, Options{}, excelLimits))
	if cells := rows[0].Cells; len(cells) != MaxSheetColumns || cells[len(cells)-1].R != "XFD1" {
		t.Errorf("header of %d cells ends at %s", len(cells), cells[len(cells)-1].R)
	}

	var buf bytes.Buffer

	w, err := NewRowWriter(&buf, XLSX, append(fs, results.Field{Name: "one_more", Type: results.TypeInt64}), Options{})
	if !errors.Is(err, ErrTooManyColumns) || w != nil || buf.Len() != 0 {
		t.Errorf("16,385 columns: %v, writer %v, %d bytes", err, w, buf.Len())
	}
}

func TestColumnName(t *testing.T) {
	for i, want := range map[int]string{0: "A", 25: "Z", 26: "AA", 701: "ZZ", 702: "AAA", 16383: "XFD"} {
		if got := columnName(i); got != want {
			t.Errorf("columnName(%d) = %q, want %q", i, got, want)
		}
	}
}

func TestSheetName(t *testing.T) {
	for in, want := range map[string]string{
		"":                               "Results",
		"history":                        "Results",
		"HISTORY":                        "Results",
		"orders":                         "orders",
		`a/b:c?d*e[f]g\`:                 "a_b_c_d_e_f_g_",
		"'x'":                            "x",
		"\x01\t":                         "Results",
		strings.Repeat("n", 40):          strings.Repeat("n", 31),
		strings.Repeat("\U0001F600", 16): strings.Repeat("\U0001F600", 15),
	} {
		if got := sheetName(in); got != want {
			t.Errorf("sheetName(%q) = %q, want %q", in, got, want)
		}
	}

	b := writeXLSX(t, fields(), nil, Options{SheetName: `a&b<"c">`}, excelLimits)
	if got := bookSheetName(t, b); got != `a&b<"c">` {
		t.Errorf("sheet name = %q", got)
	}
}

func TestXLSXZeroFields(t *testing.T) {
	var buf bytes.Buffer

	w, err := NewRowWriter(&buf, XLSX, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := w.WriteRows([][]any{{}}); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if rows := readSheet(t, buf.Bytes()); len(rows) != 0 {
		t.Errorf("rows = %+v", rows)
	}
}

// TestXLSXReleasesHugeRowBuffer: one huge row grows the buffer, and the
// flush after it releases the memory; ordinary rows keep their buffer.
func TestXLSXReleasesHugeRowBuffer(t *testing.T) {
	fs := []results.Field{{Name: "v", Type: results.TypeString, Repeated: true}}

	x, err := newXLSX(io.Discard, fs, Options{})
	if err != nil {
		t.Fatal(err)
	}

	// The control: a row under the flush size keeps the initial buffer.
	small := cap(x.buf)
	if err := x.WriteRows([][]any{{[]any{"a", "b"}}}); err != nil || cap(x.buf) != small {
		t.Fatalf("small row: %v, buffer cap %d, was %d", err, cap(x.buf), small)
	}

	// 1,000 lines of 3,000 '&' are 3 MB decoded and 15 MB of XML.
	lines := make([]any, 1000)
	for i := range lines {
		lines[i] = strings.Repeat("&", 3000)
	}

	if err := x.WriteRows([][]any{{lines}}); err != nil {
		t.Fatal(err)
	}

	if c := cap(x.buf); c > xlsxMaxBufCap {
		t.Errorf("after a 15 MB row the buffer keeps %d bytes (limit %d)", c, xlsxMaxBufCap)
	}

	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
}

// failAfter accepts n bytes, then fails every write.
type failAfter struct{ n int }

var errDiskFull = errors.New("disk full")

func (f *failAfter) Write(p []byte) (int, error) {
	if len(p) > f.n {
		n := f.n
		f.n = 0

		return n, errDiskFull
	}

	f.n -= len(p)

	return len(p), nil
}

func TestXLSXCloseReportsItsErrorTwice(t *testing.T) {
	x, err := newXLSX(&failAfter{n: 0}, fields(), Options{})
	if err != nil {
		t.Fatal(err) // the zip writer buffers the parts until Close
	}

	first := x.Close()
	if !errors.Is(first, errDiskFull) {
		t.Fatalf("Close on a failing writer = %v", first)
	}

	if second := x.Close(); !errors.Is(second, errDiskFull) {
		t.Errorf("second Close = %v, want the first error", second)
	}
}

func nestedBatch(n int) [][]any {
	base := rows()
	out := make([][]any, n)

	for i := range out {
		out[i] = base[i%len(base)]
	}

	return out
}

func TestXLSXAllocsFlat(t *testing.T) {
	x, err := newXLSX(io.Discard, fields(), Options{})
	if err != nil {
		t.Fatal(err)
	}

	batch := nestedBatch(1000)
	writeBatch := func() {
		if err := x.WriteRows(batch); err != nil {
			t.Fatal(err)
		}
	}

	before := testing.AllocsPerRun(5, writeBatch)

	for range 100 {
		writeBatch()
	}

	after := testing.AllocsPerRun(5, writeBatch)

	if after > before*1.02+1 {
		t.Errorf("allocations per 1,000 rows grew from %.0f to %.0f", before, after)
	}

	t.Logf("%.2f allocations per row", after/1000)
}

func BenchmarkXLSXRows(b *testing.B) {
	for _, n := range []int{1_000, 10_000, 100_000} {
		b.Run(strconv.Itoa(n/1000)+"k", func(b *testing.B) {
			batch := nestedBatch(1000)

			var start, end runtime.MemStats

			runtime.GC()
			runtime.ReadMemStats(&start)

			live := int64(0)

			for i := range b.N {
				x, err := newXLSX(io.Discard, fields(), Options{})
				if err != nil {
					b.Fatal(err)
				}

				for range n / len(batch) {
					if err := x.WriteRows(batch); err != nil {
						b.Fatal(err)
					}
				}

				if i == b.N-1 {
					var m runtime.MemStats

					runtime.GC()
					runtime.ReadMemStats(&m)
					live = int64(m.HeapAlloc) - int64(start.HeapAlloc)
				}

				if err := x.Close(); err != nil {
					b.Fatal(err)
				}
			}

			runtime.ReadMemStats(&end)

			rowsWritten := float64(b.N * n)
			b.ReportMetric(float64(end.TotalAlloc-start.TotalAlloc)/rowsWritten, "B/row")
			b.ReportMetric(float64(end.Mallocs-start.Mallocs)/rowsWritten, "allocs/row")
			b.ReportMetric(float64(live)/1024, "live-KiB")
		})
	}
}
