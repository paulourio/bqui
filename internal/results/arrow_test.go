package results

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// The expected strings below are what BigQuery returned over REST for the
// same values (probed live against the BigQuery API).
func TestFormatIntervalMatchesBigQuery(t *testing.T) {
	cases := []struct {
		v    arrow.MonthDayNanoInterval
		want string
	}{
		{arrow.MonthDayNanoInterval{Days: 3}, "0-0 3 0:0:0"},
		{arrow.MonthDayNanoInterval{Months: -14}, "-1-2 0 0:0:0"},
		{arrow.MonthDayNanoInterval{Nanoseconds: -(26*3600 + 60 + 1) * int64(time.Second)}, "0-0 0 -26:1:1"},
		{arrow.MonthDayNanoInterval{Months: 14, Days: 3, Nanoseconds: (4*3600+5*60+6)*int64(time.Second) + 1000}, "1-2 3 4:5:6.000001"},
		{arrow.MonthDayNanoInterval{Nanoseconds: int64(500 * time.Millisecond)}, "0-0 0 0:0:0.500"},
	}

	for _, c := range cases {
		if got := FormatInterval(c.v); got != c.want {
			t.Errorf("FormatInterval(%+v) = %q, want %q", c.v, got, c.want)
		}
	}
}

func TestTimeFormatsMatchBigQuery(t *testing.T) {
	half := time.Date(2024, 1, 2, 3, 4, 5, 500_000_000, time.UTC)
	whole := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)

	cases := map[string]string{
		FormatTimeOfDay(half):       "03:04:05.500000",
		FormatTimeOfDay(whole):      "03:04:05",
		FormatDatetime(half):        "2024-01-02T03:04:05.500000",
		FormatDatetime(whole):       "2024-01-02T03:04:05",
		trimDecimal("12.500000000"): "12.5",
		trimDecimal("12.000000000"): "12",
		trimDecimal("-0.000000001"): "-0.000000001",
	}

	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestRowsFromRecordAllTypes(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	rangeType := arrow.StructOf(
		arrow.Field{Name: "start", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
		arrow.Field{Name: "end", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
	)
	itemType := arrow.StructOf(arrow.Field{Name: "y", Type: arrow.BinaryTypes.String, Nullable: true})
	stType := arrow.StructOf(
		arrow.Field{Name: "x", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		arrow.Field{Name: "zs", Type: arrow.ListOf(itemType)},
	)

	schema := arrow.NewSchema([]arrow.Field{
		{Name: "i", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "n", Type: &arrow.Decimal128Type{Precision: 38, Scale: 9}, Nullable: true},
		{Name: "ts", Type: &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}, Nullable: true},
		{Name: "d", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
		{Name: "t", Type: arrow.FixedWidthTypes.Time64us, Nullable: true},
		{Name: "dt", Type: &arrow.TimestampType{Unit: arrow.Microsecond}, Nullable: true},
		{Name: "iv", Type: arrow.FixedWidthTypes.MonthDayNanoInterval, Nullable: true},
		{Name: "r", Type: rangeType, Nullable: true},
		{Name: "arr", Type: arrow.ListOf(arrow.PrimitiveTypes.Int64)},
		{Name: "st", Type: stType, Nullable: true},
		{Name: "b", Type: arrow.BinaryTypes.Binary, Nullable: true},
	}, nil)

	fields := []Field{
		{Name: "i", Type: TypeInt64},
		{Name: "n", Type: TypeNumeric},
		{Name: "ts", Type: TypeTimestamp},
		{Name: "d", Type: TypeDate},
		{Name: "t", Type: TypeTime},
		{Name: "dt", Type: TypeDatetime},
		{Name: "iv", Type: TypeInterval},
		{Name: "r", Type: TypeRange, RangeElem: TypeDate},
		{Name: "arr", Type: TypeInt64, Repeated: true},
		{Name: "st", Type: TypeStruct, Fields: []Field{
			{Name: "x", Type: TypeInt64},
			{Name: "zs", Type: TypeStruct, Repeated: true, Fields: []Field{{Name: "y", Type: TypeString}}},
		}},
		{Name: "b", Type: TypeBytes},
	}

	ts := time.Date(2024, 1, 2, 3, 4, 5, 123456000, time.UTC)
	day := arrow.Date32FromTime(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC))

	b := array.NewRecordBuilder(mem, schema)
	defer b.Release()

	// Row 0: values. Row 1: NULLs / empties.
	b.Field(0).(*array.Int64Builder).AppendValues([]int64{1}, nil)
	b.Field(0).(*array.Int64Builder).AppendNull()

	n, _ := decimal128.FromString("12.5", 38, 9)
	b.Field(1).(*array.Decimal128Builder).Append(n)
	b.Field(1).(*array.Decimal128Builder).AppendNull()

	b.Field(2).(*array.TimestampBuilder).Append(arrow.Timestamp(ts.UnixMicro()))
	b.Field(2).(*array.TimestampBuilder).AppendNull()

	b.Field(3).(*array.Date32Builder).Append(day)
	b.Field(3).(*array.Date32Builder).AppendNull()

	b.Field(4).(*array.Time64Builder).Append(arrow.Time64((3*3600 + 4*60 + 5) * 1_000_000))
	b.Field(4).(*array.Time64Builder).AppendNull()

	b.Field(5).(*array.TimestampBuilder).Append(arrow.Timestamp(ts.UnixMicro()))
	b.Field(5).(*array.TimestampBuilder).AppendNull()

	b.Field(6).(*array.MonthDayNanoIntervalBuilder).Append(arrow.MonthDayNanoInterval{Days: 3})
	b.Field(6).(*array.MonthDayNanoIntervalBuilder).AppendNull()

	rb := b.Field(7).(*array.StructBuilder)
	rb.Append(true)
	rb.FieldBuilder(0).(*array.Date32Builder).Append(day)
	rb.FieldBuilder(1).(*array.Date32Builder).AppendNull()
	rb.AppendNull()

	lb := b.Field(8).(*array.ListBuilder)
	lb.Append(true)
	lb.ValueBuilder().(*array.Int64Builder).AppendValues([]int64{1, 2}, nil)
	lb.Append(true) // empty list

	sb := b.Field(9).(*array.StructBuilder)
	sb.Append(true)
	sb.FieldBuilder(0).(*array.Int64Builder).Append(1)
	zs := sb.FieldBuilder(1).(*array.ListBuilder)
	zs.Append(true)
	zsb := zs.ValueBuilder().(*array.StructBuilder)
	zsb.Append(true)
	zsb.FieldBuilder(0).(*array.StringBuilder).Append("a")
	sb.AppendNull()

	b.Field(10).(*array.BinaryBuilder).Append([]byte{1, 2})
	b.Field(10).(*array.BinaryBuilder).AppendNull()

	rec := b.NewRecordBatch()
	defer rec.Release()

	rows, err := RowsFromRecord(fields, rec)
	if err != nil {
		t.Fatal(err)
	}

	r := rows[0]
	checks := []struct {
		got, want any
	}{
		{r[0], int64(1)},
		{r[1], "12.5"},
		{r[3], "2024-01-02"},
		{r[4], "03:04:05"},
		{r[5], "2024-01-02T03:04:05.123456"},
		{r[6], "0-0 3 0:0:0"},
		{r[7], "[2024-01-02, UNBOUNDED)"},
	}

	for i, c := range checks {
		if c.got != c.want {
			t.Errorf("check %d: got %#v, want %#v", i, c.got, c.want)
		}
	}

	if got, ok := r[2].(time.Time); !ok || !got.Equal(ts) {
		t.Errorf("timestamp = %#v", r[2])
	}

	if arr := r[8].([]any); len(arr) != 2 || arr[1] != int64(2) {
		t.Errorf("arr = %#v", r[8])
	}

	st := r[9].([]any)
	if st[0] != int64(1) || st[1].([]any)[0].([]any)[0] != "a" {
		t.Errorf("struct = %#v", st)
	}

	if bs := r[10].([]byte); len(bs) != 2 || bs[1] != 2 {
		t.Errorf("bytes = %#v", r[10])
	}

	n1 := rows[1]
	for i, v := range n1 {
		if i == 8 {
			if arr, ok := v.([]any); !ok || len(arr) != 0 {
				t.Errorf("empty list should be empty slice, got %#v", v)
			}

			continue
		}

		if v != nil {
			t.Errorf("row 1 col %d = %#v, want nil", i, v)
		}
	}
}

func TestRowsFromRecordParameterizedDecimalsAndSlicedBatch(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	innerList := arrow.ListOf(arrow.BinaryTypes.String)
	stType := arrow.StructOf(
		arrow.Field{Name: "k", Type: arrow.BinaryTypes.String, Nullable: true},
		arrow.Field{Name: "vals", Type: innerList},
	)
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "d128", Type: &arrow.Decimal128Type{Precision: 38, Scale: 2}, Nullable: true},
		{Name: "d256", Type: &arrow.Decimal256Type{Precision: 48, Scale: 10}, Nullable: true},
		{Name: "tms", Type: &arrow.Time64Type{Unit: arrow.Millisecond}, Nullable: true},
		{Name: "tns", Type: arrow.FixedWidthTypes.Time64ns, Nullable: true},
		{Name: "nested", Type: arrow.ListOf(stType)},
	}, nil)

	fields := []Field{
		{Name: "d128", Type: TypeNumeric},
		{Name: "d256", Type: TypeBigNumeric},
		{Name: "tms", Type: TypeTime},
		{Name: "tns", Type: TypeTime},
		{Name: "nested", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "k", Type: TypeString},
			{Name: "vals", Type: TypeString, Repeated: true},
		}},
	}

	b := array.NewRecordBuilder(mem, schema)
	defer b.Release()

	appendRow := func(d128, d256 string, ms, ns int64, key string, vals []string) {
		n128, err := decimal128.FromString(d128, 38, 2)
		if err != nil {
			t.Fatal(err)
		}
		n256, err := decimal256.FromString(d256, 48, 10)
		if err != nil {
			t.Fatal(err)
		}

		b.Field(0).(*array.Decimal128Builder).Append(n128)
		b.Field(1).(*array.Decimal256Builder).Append(n256)
		b.Field(2).(*array.Time64Builder).Append(arrow.Time64(ms))
		b.Field(3).(*array.Time64Builder).Append(arrow.Time64(ns))

		lb := b.Field(4).(*array.ListBuilder)
		if key == "" && vals == nil {
			lb.AppendNull()

			return
		}

		lb.Append(true)
		sb := lb.ValueBuilder().(*array.StructBuilder)
		sb.Append(true)
		sb.FieldBuilder(0).(*array.StringBuilder).Append(key)
		vb := sb.FieldBuilder(1).(*array.ListBuilder)
		vb.Append(true)
		for _, v := range vals {
			vb.ValueBuilder().(*array.StringBuilder).Append(v)
		}
	}

	// Row 0 (sliced away), Row 1 & Row 2 (retained in slice), Row 3 (sliced away).
	appendRow("1.10", "1.0000000001", 1000, 1_000_000_000, "skip0", []string{"z"})
	appendRow("123.45", "98765432109876543210.1234500000", (3*3600+4*60+5)*1000+500, (12*3600+30*60+1)*1_000_000_000+250_000_000, "k1", []string{"a", "b"})
	appendRow("-0.50", "-42.0000000000", 0, 0, "", nil)
	appendRow("9.99", "2.5000000000", 2000, 2_000_000_000, "skip3", []string{"w"})

	rec := b.NewRecordBatch()
	defer rec.Release()

	sliced := rec.NewSlice(1, 3)
	defer sliced.Release()

	rows, err := RowsFromRecord(fields, sliced)
	if err != nil {
		t.Fatal(err)
	}

	want := [][]any{
		{
			"123.45",
			"98765432109876543210.12345",
			"03:04:05.500000",
			"12:30:01.250000",
			[]any{[]any{"k1", []any{"a", "b"}}},
		},
		{
			"-0.5",
			"-42",
			"00:00:00",
			"00:00:00",
			[]any{},
		},
	}

	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows mismatch:\n got: %#v\nwant: %#v", rows, want)
	}
}

// boolRecord is a record of 10 BOOL columns without nulls.
func boolRecord(t *testing.T, rows int) ([]Field, arrow.RecordBatch) {
	t.Helper()

	const cols = 10

	fields := make([]Field, cols)
	afs := make([]arrow.Field, cols)

	for c := range cols {
		name := fmt.Sprintf("b%d", c)
		fields[c] = Field{Name: name, Type: TypeBool}
		afs[c] = arrow.Field{Name: name, Type: arrow.FixedWidthTypes.Boolean, Nullable: true}
	}

	bld := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(afs, nil))
	defer bld.Release()

	for r := range rows {
		for c := range cols {
			bld.Field(c).(*array.BooleanBuilder).Append((r+c)&1 == 0)
		}
	}

	rec := bld.NewRecordBatch()
	t.Cleanup(rec.Release)

	return fields, rec
}

// Building rows allocates per slab, not per row: boxing a bool never
// allocates, so a BOOL table shows any per-row allocation directly. A
// slab holds at most slabCells cells, so a long record takes one more
// allocation per slab and is never one large object.
func TestRowsFromRecordAllocsPerSlab(t *testing.T) {
	const cols = 10 // boolRecord's

	perSlab := slabCells / cols
	allocs := func(rows int) float64 {
		fields, rec := boolRecord(t, rows)

		return testing.AllocsPerRun(20, func() {
			if got, err := RowsFromRecord(fields, rec); err != nil || len(got) != rows {
				t.Fatalf("%d rows, %v", len(got), err)
			}
		})
	}

	if small, full := allocs(maxBlockRows), allocs(perSlab); full != small {
		t.Errorf("RowsFromRecord allocs: %.0f for %d rows, %.0f for one full slab", small, maxBlockRows, full)
	}

	const rows = 4096

	slabs := (rows + perSlab - 1) / perSlab
	if one, many := allocs(perSlab), allocs(rows); many != one+float64(slabs-1) {
		t.Errorf("RowsFromRecord allocs: %.0f for %d rows, want %.0f (%d slabs of %d rows)",
			many, rows, one+float64(slabs-1), slabs, perSlab)
	}

	fields, rec := boolRecord(t, rows)

	out, err := RowsFromRecord(fields, rec)
	if err != nil {
		t.Fatal(err)
	}

	// Rows within a slab are adjacent in memory.
	for r := 1; r < rows; r++ {
		if r%perSlab == 0 {
			continue
		}

		next := unsafe.Add(unsafe.Pointer(&out[r-1][cols-1]), unsafe.Sizeof(out[r][0]))
		if unsafe.Pointer(&out[r][0]) != next {
			t.Fatalf("row %d does not follow row %d in its slab", r, r-1)
		}
	}
}

func TestBuildRowsBlock(t *testing.T) {
	fields, rec := boolRecord(t, maxBlockRows)

	get, err := recordGetters(fields, rec)
	if err != nil {
		t.Fatal(err)
	}

	if a := testing.AllocsPerRun(20, func() { buildRows(get, 0, maxBlockRows) }); a > 2 {
		t.Errorf("buildRows of one %d-row block: %.0f allocs, want at most 2", maxBlockRows, a)
	}

	rows := buildRows(get, 0, maxBlockRows)
	for _, row := range rows {
		if len(row) != len(fields) || cap(row) != len(fields) {
			t.Fatalf("row len %d cap %d, want %d (rowsBytes charges cap)", len(row), cap(row), len(fields))
		}
	}

	if empty := buildRows(nil, 0, 3); len(empty) != 3 || empty[0] == nil || len(empty[0]) != 0 {
		t.Errorf("rows without columns = %#v, want non-nil empty rows", empty)
	}
}

func TestRecordSchemaMismatch(t *testing.T) {
	fs, rec := boolRecord(t, 1)
	for _, bad := range []Field{fs[1], {Name: fs[0].Name, Type: TypeInt64}} {
		fs[0] = bad
		if _, err := RowsFromRecord(fs, rec); !errors.Is(err, ErrArrowMismatch) {
			t.Errorf("rows with %+v: %v", bad, err)
		}
		if _, err := RecordLines(fs, rec); !errors.Is(err, ErrArrowMismatch) {
			t.Errorf("lines with %+v: %v", bad, err)
		}
	}
}

func TestRecordDecimalScaleBounds(t *testing.T) {
	for _, tc := range []struct {
		typ   string
		limit int32
	}{{TypeNumeric, decimal128.MaxScale}, {TypeBigNumeric, decimal256.MaxScale}} {
		for _, scale := range []int32{-tc.limit - 1, -tc.limit, tc.limit, tc.limit + 1} {
			var dt arrow.DataType = &arrow.Decimal128Type{Precision: 38, Scale: scale}
			if tc.typ == TypeBigNumeric {
				dt = &arrow.Decimal256Type{Precision: 76, Scale: scale}
			}
			schema := arrow.NewSchema([]arrow.Field{{Name: "amount", Type: dt}}, nil)
			b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
			b.Field(0).AppendEmptyValue()
			rec := b.NewRecordBatch()
			b.Release()
			_, err := RowsFromRecord([]Field{{Name: "amount", Type: tc.typ}}, rec)
			rec.Release()
			if scale < -tc.limit || scale > tc.limit {
				if !errors.Is(err, ErrArrowMismatch) {
					t.Errorf("accepted %s scale %d: %v", tc.typ, scale, err)
				}
			} else if err != nil {
				t.Error(err)
			}
		}
	}
}

func TestArrowTimestampTimezoneMismatch(t *testing.T) {
	zonedSchema := arrow.NewSchema([]arrow.Field{
		{Name: "ts", Type: &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}, Nullable: true},
	}, nil)
	zb := array.NewRecordBuilder(memory.DefaultAllocator, zonedSchema)
	zb.Field(0).(*array.TimestampBuilder).Append(arrow.Timestamp(1_704_067_200_000_000))
	zrec := zb.NewRecordBatch()
	zb.Release()
	defer zrec.Release()

	dtFields := []Field{{Name: "ts", Type: TypeDatetime}}
	if err := CheckArrowSchema(dtFields, zonedSchema); !errors.Is(err, ErrArrowMismatch) {
		t.Errorf("CheckArrowSchema accepted zoned TIMESTAMP for civil DATETIME: %v", err)
	}
	if rows, err := RowsFromRecord(dtFields, zrec); !errors.Is(err, ErrArrowMismatch) {
		t.Errorf("RowsFromRecord accepted zoned TIMESTAMP for civil DATETIME: err=%v rows=%v", err, rows)
	}
	if counts, err := RecordLines(dtFields, zrec); !errors.Is(err, ErrArrowMismatch) {
		t.Errorf("RecordLines accepted zoned TIMESTAMP for civil DATETIME: err=%v counts=%v", err, counts)
	}

	civilSchema := arrow.NewSchema([]arrow.Field{
		{Name: "dt", Type: &arrow.TimestampType{Unit: arrow.Microsecond}, Nullable: true},
	}, nil)
	cb := array.NewRecordBuilder(memory.DefaultAllocator, civilSchema)
	cb.Field(0).(*array.TimestampBuilder).Append(arrow.Timestamp(1_704_067_200_000_000))
	crec := cb.NewRecordBatch()
	cb.Release()
	defer crec.Release()

	tsFields := []Field{{Name: "dt", Type: TypeTimestamp}}
	if err := CheckArrowSchema(tsFields, civilSchema); !errors.Is(err, ErrArrowMismatch) {
		t.Errorf("CheckArrowSchema accepted unzoned civil DATETIME for zoned TIMESTAMP: %v", err)
	}
	if rows, err := RowsFromRecord(tsFields, crec); !errors.Is(err, ErrArrowMismatch) {
		t.Errorf("RowsFromRecord accepted unzoned civil DATETIME for zoned TIMESTAMP: err=%v rows=%v", err, rows)
	}
	if counts, err := RecordLines(tsFields, crec); !errors.Is(err, ErrArrowMismatch) {
		t.Errorf("RecordLines accepted unzoned civil DATETIME for zoned TIMESTAMP: err=%v counts=%v", err, counts)
	}
}

func TestRecordLinesLowercaseStruct(t *testing.T) {
	stType := arrow.StructOf(arrow.Field{Name: "xs", Type: arrow.ListOf(arrow.PrimitiveTypes.Int64)})
	schema := arrow.NewSchema([]arrow.Field{{Name: "s", Type: stType, Nullable: true}}, nil)

	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	sb := b.Field(0).(*array.StructBuilder)
	sb.Append(true)
	lb := sb.FieldBuilder(0).(*array.ListBuilder)
	lb.Append(true)
	ib := lb.ValueBuilder().(*array.Int64Builder)
	ib.AppendValues([]int64{10, 20, 30, 40, 50}, nil)
	rec := b.NewRecordBatch()
	b.Release()
	defer rec.Release()

	for _, kind := range []string{"record", "struct"} {
		fields := []Field{{
			Name:   "s",
			Type:   kind,
			Fields: []Field{{Name: "xs", Type: TypeInt64, Repeated: true}},
		}}
		rows, err := RowsFromRecord(fields, rec)
		if err != nil {
			t.Fatalf("RowsFromRecord(%q) failed: %v", kind, err)
		}
		gotLines, err := RecordLines(fields, rec)
		if err != nil {
			t.Fatalf("RecordLines(%q) failed: %v", kind, err)
		}
		normFields := []Field{{
			Name:   "s",
			Type:   TypeStruct,
			Fields: []Field{{Name: "xs", Type: TypeInt64, Repeated: true}},
		}}
		wantLines := []int{Lines(normFields, rows[0])}
		if !reflect.DeepEqual(gotLines, wantLines) {
			t.Errorf("RecordLines(%q) = %v, want %v", kind, gotLines, wantLines)
		}
	}
}
