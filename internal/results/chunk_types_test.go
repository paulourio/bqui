package results

import (
	"strconv"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

var allTypesFields = []Field{
	{Name: "i", Type: TypeInt64},
	{Name: "f", Type: TypeFloat64},
	{Name: "b", Type: TypeBool},
	{Name: "s", Type: TypeString},
	{Name: "by", Type: TypeBytes},
	{Name: "n", Type: TypeNumeric},
	{Name: "bn", Type: TypeBigNumeric},
	{Name: "ts", Type: TypeTimestamp},
	{Name: "d", Type: TypeDate},
	{Name: "t", Type: TypeTime},
	{Name: "dt", Type: TypeDatetime},
	{Name: "iv", Type: TypeInterval},
	{Name: "r", Type: TypeRange, RangeElem: TypeDate},
	{Name: "arr", Type: TypeInt64, Repeated: true},
	{Name: "st", Type: TypeStruct, Fields: []Field{
		{Name: "x", Type: TypeInt64},
		{Name: "zs", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "y", Type: TypeString},
			{Name: "ws", Type: TypeString, Repeated: true},
		}},
	}},
}

func allTypesRecord(tb testing.TB, mem memory.Allocator, n int) arrow.RecordBatch {
	tb.Helper()

	rangeType := arrow.StructOf(
		arrow.Field{Name: "start", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
		arrow.Field{Name: "end", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
	)
	zType := arrow.StructOf(
		arrow.Field{Name: "y", Type: arrow.BinaryTypes.String, Nullable: true},
		arrow.Field{Name: "ws", Type: arrow.ListOf(arrow.BinaryTypes.String)},
	)
	stType := arrow.StructOf(
		arrow.Field{Name: "x", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		arrow.Field{Name: "zs", Type: arrow.ListOf(zType)},
	)
	sc := arrow.NewSchema([]arrow.Field{
		{Name: "i", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "f", Type: arrow.PrimitiveTypes.Float64, Nullable: true},
		{Name: "b", Type: arrow.FixedWidthTypes.Boolean, Nullable: true},
		{Name: "s", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "by", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "n", Type: &arrow.Decimal128Type{Precision: 38, Scale: 9}, Nullable: true},
		{Name: "bn", Type: &arrow.Decimal256Type{Precision: 76, Scale: 38}, Nullable: true},
		{Name: "ts", Type: &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}, Nullable: true},
		{Name: "d", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
		{Name: "t", Type: arrow.FixedWidthTypes.Time64us, Nullable: true},
		{Name: "dt", Type: &arrow.TimestampType{Unit: arrow.Microsecond}, Nullable: true},
		{Name: "iv", Type: arrow.FixedWidthTypes.MonthDayNanoInterval, Nullable: true},
		{Name: "r", Type: rangeType, Nullable: true},
		{Name: "arr", Type: arrow.ListOf(arrow.PrimitiveTypes.Int64), Nullable: true},
		{Name: "st", Type: stType, Nullable: true},
	}, nil)

	bld := array.NewRecordBuilder(mem, sc)
	defer bld.Release()

	for id := range n {
		null := id%4 == 1

		for c := range sc.NumFields() {
			fb := bld.Field(c)
			if null && c != 13 {
				fb.AppendNull()

				continue
			}

			switch c {
			case 0:
				fb.(*array.Int64Builder).Append(int64(id) * -7_000_000_000_001)
			case 1:
				fb.(*array.Float64Builder).Append(float64(id) / 3)
			case 2:
				fb.(*array.BooleanBuilder).Append(id%3 == 0)
			case 3:
				fb.(*array.StringBuilder).Append("é \"\\\n" + strconv.Itoa(id))
			case 4:
				fb.(*array.BinaryBuilder).Append([]byte{byte(id), 0, 0xff})
			case 5:
				v, _ := decimal128.FromString("-12345678901234567890123456789."+strconv.Itoa(id%10)+"00000000", 38, 9)
				fb.(*array.Decimal128Builder).Append(v)
			case 6:
				v, _ := decimal256.FromString("578960446186580977117854925043439539266."+strconv.Itoa(id), 76, 38)
				fb.(*array.Decimal256Builder).Append(v)
			case 7, 10:
				fb.(*array.TimestampBuilder).Append(arrow.Timestamp(int64(id)*86_400_000_123 - 1))
			case 8:
				fb.(*array.Date32Builder).Append(arrow.Date32(id - 500))
			case 9:
				fb.(*array.Time64Builder).Append(arrow.Time64(int64(id) * 1_000_001))
			case 11:
				fb.(*array.MonthDayNanoIntervalBuilder).Append(arrow.MonthDayNanoInterval{Months: int32(-id), Days: int32(id), Nanoseconds: int64(id) * 1_500})
			case 12:
				rb := fb.(*array.StructBuilder)
				rb.Append(true)
				if id%3 == 0 {
					rb.FieldBuilder(0).(*array.Date32Builder).AppendNull()
				} else {
					rb.FieldBuilder(0).(*array.Date32Builder).Append(arrow.Date32(id))
				}
				rb.FieldBuilder(1).(*array.Date32Builder).Append(arrow.Date32(id + 9))
			case 13:
				lb := fb.(*array.ListBuilder)
				switch id % 3 {
				case 0:
					lb.AppendNull() // NULL array
				case 1:
					lb.Append(true) // empty array
				default:
					lb.Append(true)
					lb.ValueBuilder().(*array.Int64Builder).AppendValues([]int64{1, int64(id)}, nil)
				}
			case 14:
				sb := fb.(*array.StructBuilder)
				sb.Append(true)
				sb.FieldBuilder(0).(*array.Int64Builder).Append(int64(id))
				zs := sb.FieldBuilder(1).(*array.ListBuilder)
				zs.Append(true)
				zb := zs.ValueBuilder().(*array.StructBuilder)
				for k := range id % 4 {
					zb.Append(true)
					zb.FieldBuilder(0).(*array.StringBuilder).Append("y" + strconv.Itoa(k))
					ws := zb.FieldBuilder(1).(*array.ListBuilder)
					ws.Append(true)
					for j := range k {
						ws.ValueBuilder().(*array.StringBuilder).Append("w" + strconv.Itoa(j))
					}
				}
			}
		}
	}

	return bld.NewRecordBatch()
}
