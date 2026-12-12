package results

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
)

// ordersFields is the schema from the M0 discussion: a struct, a repeated
// struct containing a repeated scalar, and scalars.
func ordersFields() []Field {
	return []Field{
		{Name: "order_id", Type: TypeInt64},
		{Name: "customer", Type: TypeStruct, Fields: []Field{
			{Name: "name", Type: TypeString},
			{Name: "tier", Type: TypeString},
		}},
		{Name: "items", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "sku", Type: TypeString},
			{Name: "qty", Type: TypeInt64},
			{Name: "tags", Type: TypeString, Repeated: true},
		}},
	}
}

func order(id int64, name string, tier any, items ...[]any) []any {
	its := make([]any, 0, len(items))
	for _, it := range items {
		its = append(its, it)
	}

	return []any{id, []any{name, tier}, its}
}

func item(sku string, qty int64, tags ...string) []any {
	ts := make([]any, 0, len(tags))
	for _, t := range tags {
		ts = append(ts, t)
	}

	return []any{sku, qty, ts}
}

func TestLeavesFlattenNestedColumns(t *testing.T) {
	var names []string
	for _, c := range Leaves(ordersFields()) {
		names = append(names, c.Name)
	}

	want := "order_id customer.name customer.tier items.sku items.qty items.tags"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("leaves = %s", got)
	}

	cols := Leaves(ordersFields())
	if cols[0].Repeated || !cols[3].Repeated || !cols[5].Repeated || !cols[0].Numeric() || cols[3].Numeric() {
		t.Errorf("column flags wrong: %+v", cols)
	}
}

// render returns the grid as text: one line per visual line, cells joined
// by "|", "-" for blank, "∅" for null and "0" for an empty array.
func render(fields []Field, row []any) string {
	cells := Render(fields, row)
	lines := len(cells[0])

	var b strings.Builder

	for l := range lines {
		for c := range cells {
			if c > 0 {
				b.WriteByte('|')
			}

			switch cell := cells[c][l]; cell.Kind {
			case Blank:
				b.WriteByte('-')
			case Null:
				b.WriteString("∅")
			case Empty:
				b.WriteByte('0')
			case Value:
				fmt.Fprint(&b, cell.V)
			}
		}

		b.WriteByte('\n')
	}

	return b.String()
}

func TestRenderConsoleLayout(t *testing.T) {
	tests := []struct {
		name string
		row  []any
		want string
	}{
		{
			name: "array of struct of array stacks sub-rows",
			row:  order(1001, "Ana", "gold", item("A-1", 2, "x", "y"), item("B-7", 1), item("C-3", 5, "z")),
			want: "1001|Ana|gold|A-1|2|x\n" +
				"-|-|-|-|-|y\n" +
				"-|-|-|B-7|1|0\n" +
				"-|-|-|C-3|5|z\n",
		},
		{
			name: "null struct field and single item",
			row:  order(1002, "Bruno", nil, item("A-1", 1)),
			want: "1002|Bruno|∅|A-1|1|0\n",
		},
		{
			name: "empty array shows 0 rows in its first column, one line",
			row:  order(1003, "Carla", "silver"),
			want: "1003|Carla|silver|0|-|-\n",
		},
		{
			name: "null struct shows null in every leaf",
			row:  []any{int64(1004), nil, []any{}},
			want: "1004|∅|∅|0|-|-\n",
		},
		{
			// A NULL leaf inside a repeated record shows null on its
			// element's first line; the lines its sibling tags array
			// adds stay blank.
			name: "null leaf in a repeated record",
			row:  order(1005, "Diego", "gold", []any{nil, int64(3), []any{"x", "y"}}, item("B-7", 1)),
			want: "1005|Diego|gold|∅|3|x\n" +
				"-|-|-|-|-|y\n" +
				"-|-|-|B-7|1|0\n",
		},
		{
			name: "null struct element in a repeated record",
			row:  []any{int64(1006), []any{"Elisa", "silver"}, []any{nil, item("C-3", 2)}},
			want: "1006|Elisa|silver|∅|∅|∅\n" +
				"-|-|-|C-3|2|0\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := render(ordersFields(), tt.row); got != tt.want {
				t.Errorf("layout mismatch\n got:\n%s\nwant:\n%s", got, tt.want)
			}

			if n := Lines(ordersFields(), tt.row); n != strings.Count(tt.want, "\n") {
				t.Errorf("Lines = %d", n)
			}
		})
	}
}

func TestRenderSiblingArraysAndNestedStructs(t *testing.T) {
	fields := []Field{
		{Name: "a", Type: TypeInt64, Repeated: true},
		{Name: "b", Type: TypeString, Repeated: true},
		{Name: "s", Type: TypeStruct, Fields: []Field{
			{Name: "inner", Type: TypeStruct, Fields: []Field{{Name: "v", Type: TypeInt64}}},
		}},
	}

	row := []any{[]any{int64(1), int64(2), int64(3)}, []any{"x"}, []any{[]any{int64(9)}}}
	want := "1|x|9\n2|-|-\n3|-|-\n"

	if got := render(fields, row); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestLayoutAgreesWithReference fuzzes random nested rows and checks that
// Render's line count matches Lines and that every value appears exactly once.
func TestLayoutAgreesWithReference(t *testing.T) {
	fields := ordersFields()
	seed := uint64(42)

	rnd := func(n uint64) uint64 {
		seed = seed*6364136223846793005 + 1442695040888963407

		return (seed >> 33) % n
	}

	for range 2000 {
		var items []any
		for range rnd(5) {
			var tags []any
			for range rnd(4) {
				tags = append(tags, "t")
			}

			items = append(items, []any{"s", int64(1), tags})
		}

		row := []any{int64(rnd(100)), []any{"n", nil}, items}
		if rnd(10) == 0 {
			row[1] = nil
		}

		cells := Render(fields, row)
		if len(cells[0]) != Lines(fields, row) {
			t.Fatalf("Render lines %d != Lines %d for %v", len(cells[0]), Lines(fields, row), row)
		}

		values := 0
		for _, col := range cells {
			for _, c := range col {
				if c.Kind == Value {
					values++
				}
			}
		}

		want := 2 // order_id + customer.name
		if row[1] == nil {
			want = 1
		}

		for _, it := range items {
			want += 2 + len(it.([]any)[2].([]any))
		}

		if values != want {
			t.Fatalf("values = %d, want %d for %v", values, want, row)
		}
	}
}

func TestFormatValue(t *testing.T) {
	cases := map[string]string{
		FormatValue(TypeInt64, int64(-42)):                                      "-42",
		FormatValue(TypeFloat64, 3.14):                                          "3.14",
		FormatValue(TypeFloat64, 1e21):                                          "1e+21",
		FormatValue(TypeFloat64, 1234567.0):                                     "1234567",
		FormatValue(TypeFloat64, math.NaN()):                                    "NaN",
		FormatValue(TypeFloat64, math.Inf(-1)):                                  "-Infinity",
		FormatValue(TypeBool, true):                                             "true",
		FormatValue(TypeBytes, []byte{1, 2, 3}):                                 "AQID",
		FormatValue(TypeTimestamp, time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)): "2024-01-02 03:04:05 UTC",
		FormatValue(TypeNumeric, "12.5"):                                        "12.5",
		FormatValue(TypeString, nil):                                            "null",
		FormatCell(TypeString, "a\nb\tc"):                                       "a⏎b⇥c",
	}

	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	long := FormatCell(TypeString, strings.Repeat("é", MaxCellRunes+10))
	if !strings.HasSuffix(long, "…") || len([]rune(long)) != MaxCellRunes+1 {
		t.Errorf("truncation: %d runes", len([]rune(long)))
	}
}

func TestEmptyStructFormattingAndLayout(t *testing.T) {
	fields := []Field{
		{Name: "id", Type: TypeInt64},
		{Name: "empty_s", Type: TypeStruct},
		{Name: "rep_empty_s", Type: TypeStruct, Repeated: true},
	}

	cols := Leaves(fields)
	if len(cols) != 3 || cols[1].Type != TypeStruct || cols[2].Type != TypeStruct {
		t.Fatalf("unexpected cols = %+v", cols)
	}

	if got := FormatValue(TypeStruct, []any{}); got != "{}" {
		t.Errorf("FormatValue(TypeStruct, []) = %q, want {}", got)
	}

	if got := FormatValue("RECORD", []any{}); got != "{}" {
		t.Errorf("FormatValue(RECORD, []) = %q, want {}", got)
	}

	if got := FormatValue(TypeStruct, nil); got != "null" {
		t.Errorf("FormatValue(TypeStruct, nil) = %q, want null", got)
	}

	row := []any{int64(1), []any{}, []any{[]any{}, nil}}
	cells := Render(fields, row)

	if got := FormatCell(cols[1].Type, cells[1][0].V); got != "{}" {
		t.Errorf("FormatCell(empty_s) = %q, want {}", got)
	}

	if got := FormatCell(cols[2].Type, cells[2][0].V); got != "{}" {
		t.Errorf("FormatCell(rep_empty_s[0]) = %q, want {}", got)
	}

	if cells[2][1].Kind != Null {
		t.Errorf("rep_empty_s[1] kind = %v, want Null", cells[2][1].Kind)
	}

	nullRow := []any{int64(2), nil, []any{}}
	nullCells := Render(fields, nullRow)

	if nullCells[1][0].Kind != Null || nullCells[2][0].Kind != Empty {
		t.Errorf("unexpected nullRow kinds: empty_s=%+v rep_empty_s=%+v", nullCells[1][0], nullCells[2][0])
	}
}

func TestRecordTypeParityWithTypeStruct(t *testing.T) {
	recordFields := []Field{
		{Name: "id", Type: TypeInt64},
		{Name: "meta", Type: "RECORD", Fields: []Field{
			{Name: "code", Type: TypeString},
			{Name: "tags", Type: TypeString, Repeated: true},
		}},
		{Name: "items", Type: "RECORD", Repeated: true, Fields: []Field{
			{Name: "sku", Type: TypeString},
		}},
	}
	structFields := []Field{
		{Name: "id", Type: TypeInt64},
		{Name: "meta", Type: TypeStruct, Fields: []Field{
			{Name: "code", Type: TypeString},
			{Name: "tags", Type: TypeString, Repeated: true},
		}},
		{Name: "items", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "sku", Type: TypeString},
		}},
	}

	row := []any{
		int64(1),
		[]any{"ok", []any{"a", "b"}},
		[]any{[]any{"S-1"}, []any{"S-2"}},
	}

	recCols := Leaves(recordFields)
	strCols := Leaves(structFields)
	if len(recCols) != len(strCols) || len(recCols) != 4 {
		t.Fatalf("Leaves mismatch: rec=%+v struct=%+v", recCols, strCols)
	}

	for i := range recCols {
		if recCols[i].Name != strCols[i].Name {
			t.Errorf("leaf[%d].Name = %q, want %q", i, recCols[i].Name, strCols[i].Name)
		}
	}

	if got, want := Lines(recordFields, row), Lines(structFields, row); got != want {
		t.Errorf("Lines(RECORD) = %d, want %d", got, want)
	}

	if got, want := render(recordFields, row), render(structFields, row); got != want {
		t.Errorf("Render(RECORD) mismatch:\n got:\n%s\nwant:\n%s", got, want)
	}

	if got, want := string(AppendRowJSON(nil, recordFields, row)), string(AppendRowJSON(nil, structFields, row)); got != want {
		t.Errorf("AppendRowJSON(RECORD) = %s, want %s", got, want)
	}

	recTree := Tree(recordFields, row)
	strTree := Tree(structFields, row)
	if len(recTree) != len(strTree) || recTree[1].Display != strTree[1].Display || len(recTree[1].Children) != len(strTree[1].Children) {
		t.Errorf("Tree(RECORD) = %+v, want %+v", recTree, strTree)
	}
}

func TestFieldsFromRESTNilElements(t *testing.T) {
	got := FieldsFromREST([]*bigquery.TableFieldSchema{
		nil,
		{
			Name: "rec",
			Type: "RECORD",
			Fields: []*bigquery.TableFieldSchema{
				nil,
				{Name: "s", Type: "STRING"},
			},
		},
	})

	if len(got) != 1 || got[0].Name != "rec" || got[0].Type != TypeStruct || len(got[0].Fields) != 1 || got[0].Fields[0].Name != "s" {
		t.Errorf("FieldsFromREST with nil elements = %+v", got)
	}
}

// TestRendererSetOverwritesDenseLine sets the same line of a column twice:
// the second value replaces the first. A one-line row keeps its column
// dense (cells without lines), where an append once left two cells for
// one line. The two-line row is the control: it records line numbers and
// always overwrote.
func TestRendererSetOverwritesDenseLine(t *testing.T) {
	first, second := Cell{Kind: Value, V: int64(1)}, Cell{Kind: Value, V: int64(2)}
	for _, lines := range []int{1, 2} {
		r := renderer{sparse: make([]column, 1), lines: lines}
		r.set(0, 0, first)
		r.set(0, 0, second)

		c := &r.sparse[0]
		if len(c.cells) != 1 {
			t.Fatalf("lines=%d: %d cells after two sets of line 0, want 1", lines, len(c.cells))
		}

		if c.lines != nil && len(c.lines) != len(c.cells) {
			t.Fatalf("lines=%d: %d line numbers for %d cells", lines, len(c.lines), len(c.cells))
		}

		if got := c.at(0); got != second {
			t.Fatalf("lines=%d: line 0 = %+v, want %+v", lines, got, second)
		}
	}
}

// TestRenderRowAllocs pins the allocations of a row cache miss: the
// rendered row, its columns and the line-0 slab, plus a cells slice per
// array of two or more elements (and a lines slice when it does not fill
// every line of the row). The slab cells no column uses count in the
// row's cache bytes.
func TestRenderRowAllocs(t *testing.T) {
	const cols = 200
	fields := make([]Field, cols)
	row := make([]any, cols)
	for i := range cols {
		fields[i] = Field{Name: "c", Type: TypeInt64}
		row[i] = int64(i)
	}

	if a := testing.AllocsPerRun(50, func() { _ = renderRow(fields, row, cols, 1) }); a != 3 {
		t.Fatalf("renderRow(200 flat cols) allocs = %.1f, want 3", a)
	}

	if rr := renderRow(fields, row, cols, 1); rr.slack != 0 {
		t.Fatalf("flat row slack = %d, want 0", rr.slack)
	}

	fields[cols-1].Repeated = true
	items := make([]any, 100)
	for i := range items {
		items[i] = int64(i)
	}
	row[cols-1] = items
	lines := Lines(fields, row)

	if a := testing.AllocsPerRun(50, func() { _ = renderRow(fields, row, cols, lines) }); a != 4 {
		t.Fatalf("renderRow(199 scalars + 100-elem array) allocs = %.1f, want 4", a)
	}

	rr := renderRow(fields, row, cols, lines)
	if rr.slack != 1 {
		t.Fatalf("array row slack = %d, want 1 (the array column's slab cell)", rr.slack)
	}

	if got, without := rr.bytes(), (&renderedRow{cols: rr.cols, lines: rr.lines}).bytes(); got-without != cellSize {
		t.Fatalf("bytes() counts %d B of slack, want %d", got-without, cellSize)
	}
}

// Row shapes for the B2 and B6 benchmarks: wide flat scalars (typical
// table), scalars beside one long array, many short arrays (array-heavy),
// nested arrays of structs, and one huge string (adversarial for spans).
func benchShapes() []struct {
	name   string
	fields []Field
	row    []any
} {
	ts := time.Date(2024, 1, 2, 3, 4, 5, 123000, time.UTC)

	flatF := make([]Field, 0, 200)
	flatR := make([]any, 0, 200)
	for i := range 200 {
		switch i % 5 {
		case 0:
			flatF, flatR = append(flatF, Field{Name: "id_col", Type: TypeInt64}), append(flatR, int64(i*12345))
		case 1:
			flatF, flatR = append(flatF, Field{Name: "amount", Type: TypeFloat64}), append(flatR, float64(i)*1.25)
		case 2:
			flatF, flatR = append(flatF, Field{Name: "label_text", Type: TypeString}), append(flatR, "São Paulo <x>")
		case 3:
			flatF, flatR = append(flatF, Field{Name: "created_at", Type: TypeTimestamp}), append(flatR, ts)
		default:
			flatF, flatR = append(flatF, Field{Name: "maybe", Type: TypeString}), append(flatR, nil)
		}
	}

	longF := append(append([]Field(nil), flatF[:199]...), Field{Name: "arr", Type: TypeInt64, Repeated: true})
	items := make([]any, 100)
	for i := range items {
		items[i] = int64(i)
	}
	longR := append(append([]any(nil), flatR[:199]...), items)

	var arrF []Field
	var arrR []any
	for range 20 {
		arrF = append(arrF, Field{Name: "xs", Type: TypeInt64, Repeated: true})
		xs := make([]any, 50)
		for j := range xs {
			xs[j] = int64(j * 7)
		}
		arrR = append(arrR, xs)
	}

	nestF := []Field{
		{Name: "id", Type: TypeInt64},
		{Name: "orders", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "sku", Type: TypeString},
			{Name: "qty", Type: TypeInt64, Repeated: true},
		}},
	}
	var orders []any
	for i := range 30 {
		orders = append(orders, []any{"sku-" + strings.Repeat("x", i%7), []any{int64(i), int64(i + 1), int64(i + 2)}})
	}
	nestR := []any{int64(7), orders}

	hugeF := []Field{{Name: "id", Type: TypeInt64}, {Name: "payload", Type: TypeString}}
	hugeR := []any{int64(1), strings.Repeat("abc<日\"", 1<<20/9)}

	return []struct {
		name   string
		fields []Field
		row    []any
	}{
		{"flat200", flatF, flatR},
		{"long100", longF, longR},
		{"arrays20x50", arrF, arrR},
		{"nested30", nestF, nestR},
		{"hugeString", hugeF, hugeR},
	}
}

// BenchmarkRenderRow measures a grid row cache miss on each shape.
func BenchmarkRenderRow(b *testing.B) {
	for _, s := range benchShapes() {
		cols := 0
		for _, f := range s.fields {
			cols += leafCount(f)
		}
		lines := Lines(s.fields, s.row)
		b.Run(s.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = renderRow(s.fields, s.row, cols, lines)
			}
		})
	}
}
