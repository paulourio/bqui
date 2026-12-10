package export

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
)

// Excel Table exports (Options.Table): the sheet carries one table part,
// xl/tables/table1.xml, that covers the header and every written line.
// The table holds the filter buttons and the banded style; the cells
// keep their own number formats.

// tableName names the table (its name and displayName must be equal, and
// must not look like a cell reference).
const tableName = "Results"

// tableStyle is the built-in style Excel gives a new table.
const tableStyle = "TableStyleMedium2"

// Column widths of a table, in Excel's character units: the header with
// room for its filter button, and the widest of the first lines.
const (
	widthSampleLines  = 1000 // lines of the first batch that size the columns
	filterButtonWidth = 4    // header padding for the filter button
	cellPadding       = 2
)

const (
	xlsxTableContentType = `<Override PartName="/xl/tables/table1.xml" ` +
		`ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.table+xml"/>`

	xlsxSheetRels = xmlDecl + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/table" Target="../tables/table1.xml"/>` +
		`</Relationships>`

	// tableParts comes last in a worksheet (CT_Worksheet's sequence).
	xlsxTableSheetTail = `</sheetData><tableParts count="1"><tablePart r:id="rId1"/></tableParts></worksheet>`
)

// contentTypes is [Content_Types].xml, with the table part when table.
func contentTypes(table bool) []byte {
	b := []byte(xlsxContentTypes)
	if table {
		b = append(b, xlsxTableContentType...)
	}

	return append(b, xlsxContentTypesTail...)
}

// tail ends the sheet part.
func (x *xlsxWriter) tail() string {
	if x.table {
		return xlsxTableSheetTail
	}

	return xlsxSheetTail
}

// headerNames returns the header texts. A table needs them unique, ignoring
// case, and not empty: a repeated name gets the first free number after
// it ("id", "id2"), as Excel names them.
func headerNames(cols []results.Column, unique bool) []string {
	return headerNamesLimit(cols, unique, MaxCellChars)
}

func headerNamesLimit(cols []results.Column, unique bool, maxChars int) []string {
	names := make([]string, len(cols))
	seen := make(map[string]bool, len(cols))

	for i, c := range cols {
		name := c.Name
		if !unique {
			names[i] = name

			continue
		}

		// Excel compares the text as the cell holds it, capped at maxChars.
		base := xmlSafe(name)
		if base == "" {
			base = "Column"
		}

		name = clipHeader(base, "", maxChars)
		for n := 2; seen[strings.ToLower(name)]; n++ {
			name = clipHeader(base, strconv.Itoa(n), maxChars)
		}

		seen[strings.ToLower(name)] = true
		names[i] = name
	}

	return names
}

func clipHeader(base, suf string, maxChars int) string {
	if maxChars <= 0 {
		return base + suf
	}

	sufUnits := textUnits(suf, maxChars)
	if sufUnits > maxChars {
		return takeUnits(suf, maxChars)
	}

	if textUnits(base, maxChars)+sufUnits <= maxChars {
		return base + suf
	}

	if maxChars == sufUnits {
		return suf
	}

	return takeUnits(base, maxChars-sufUnits-1) + string(cutMark) + suf
}

func takeUnits(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}

	units := 0
	for i := 0; i < len(s); {
		r, size := nextRune(s, i)

		u := utf16Units(r)
		if units+u > maxUnits {
			return s[:i]
		}

		units += u
		i += size
	}

	return s
}

// xmlSafe replaces the characters XML cannot hold with U+FFFD, as cells
// and attributes write them.
func xmlSafe(s string) string {
	var b strings.Builder

	for i := 0; i < len(s); {
		r, size := nextRune(s, i)
		i += size
		b.WriteRune(r)
	}

	return b.String()
}

// tableWidths sizes each column to its header and filter button and to the
// widest cell of the first widthSampleLines lines of rows.
func (x *xlsxWriter) tableWidths(rows [][]any) []int {
	widths := make([]int, len(x.cols))
	for i, c := range x.cols {
		widths[i] = max(utf8.RuneCountInString(x.names[i])+filterButtonWidth, typeWidth(c.Type), minColumnWidth)
	}

	lines := 0

	for _, r := range rows {
		if lines >= widthSampleLines || len(x.cols) == 0 {
			break
		}

		for c, col := range x.cols {
			if widths[c] >= maxColumnWidth {
				continue
			}

			results.LeafValues(x.fields, r, col, func(v any) bool {
				if v != nil {
					widths[c] = max(widths[c], cellWidth(col.Type, v)+cellPadding)
				}

				return widths[c] < maxColumnWidth
			})
		}

		lines += results.Lines(x.fields, r)
	}

	for i := range widths {
		widths[i] = min(widths[i], maxColumnWidth)
	}

	return widths
}

// cellWidth estimates the characters a value shows in a table: numbers
// with their thousands separators, dates and times in their format, text
// counted up to maxColumnWidth.
func cellWidth(typ string, v any) int {
	if w := typeWidth(typ); w > 0 {
		return w
	}

	switch typ {
	case results.TypeInt64, results.TypeFloat64, results.TypeNumeric, results.TypeBigNumeric:
		return groupedWidth(results.FormatValue(typ, v))
	}

	s, ok := v.(string)
	if !ok {
		s = results.FormatValue(typ, v)
	}

	n := 0
	for range s {
		if n++; n > maxColumnWidth {
			break
		}
	}

	return n
}

// groupedWidth is the length of a number's text once its integer part has
// thousands separators. Text in exponent form is left as is.
func groupedWidth(text string) int {
	if strings.ContainsAny(text, "eE") {
		return len(text)
	}

	whole, _, _ := strings.Cut(strings.TrimPrefix(text, "-"), ".")
	if len(whole) == 0 {
		return len(text)
	}

	return len(text) + (len(whole)-1)/3
}

// writeTable writes the sheet's relationships and the table part. The
// table covers the header and every written line, and at least one data
// row: Excel rejects a table of a header alone.
func (x *xlsxWriter) writeTable() error {
	rels, err := x.part("xl/worksheets/_rels/sheet1.xml.rels")
	if err != nil {
		return err
	}

	if _, err = rels.Write([]byte(xlsxSheetRels)); err != nil {
		return err
	}

	table, err := x.part("xl/tables/table1.xml")
	if err != nil {
		return err
	}

	_, err = table.Write(x.tableXML())

	return err
}

func (x *xlsxWriter) tableXML() []byte {
	ref := "A1:" + x.refs[len(x.refs)-1] + strconv.Itoa(max(x.rows, 2))

	b := []byte(xmlDecl + `<table xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" id="1" name="` +
		tableName + `" displayName="` + tableName + `" ref="` + ref + `" totalsRowShown="0">` +
		`<autoFilter ref="` + ref + `"/><tableColumns count="`)
	b = strconv.AppendInt(b, int64(len(x.names)), 10)
	b = append(b, `">`...)

	for i, name := range x.names {
		b = append(b, `<tableColumn id="`...)
		b = strconv.AppendInt(b, int64(i+1), 10)
		b = append(b, `" name="`...)
		b = appendXMLAttr(b, name)
		b = append(b, `"/>`...)
	}

	return append(b, `</tableColumns><tableStyleInfo name="`+tableStyle+
		`" showFirstColumn="0" showLastColumn="0" showRowStripes="1" showColumnStripes="0"/></table>`...)
}
