package results

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
)

// ErrArrowMismatch is returned when an Arrow column does not fit its field.
var ErrArrowMismatch = errors.New("results: arrow column does not match schema")

const microsPerMilli = 1000

type getter func(i int) any

// RowsFromRecord converts an Arrow record batch from the Storage Read API
// into rows with exactly the values bq.DecodeRows produces for the same
// data over REST, so both paths render identically. Strings and bytes are
// copied: rows outlive the record.
func RowsFromRecord(fields []Field, rec arrow.RecordBatch) ([][]any, error) {
	getters, err := recordGetters(fields, rec)
	if err != nil {
		return nil, err
	}

	return buildRows(getters, 0, int(rec.NumRows())), nil
}

// CheckArrowSchema verifies that schema matches fields: column count,
// case-insensitive field names, logical-to-physical Arrow types, timezone
// markers (zoned TIMESTAMP vs civil DATETIME), decimal scale bounds, RANGE
// bounds, repeated lists, and nested STRUCT children.
func CheckArrowSchema(fields []Field, schema *arrow.Schema) error {
	if schema == nil {
		return fmt.Errorf("%w: nil arrow schema", ErrArrowMismatch)
	}

	if schema.NumFields() != len(fields) {
		return fmt.Errorf("%w: %d columns for %d fields", ErrArrowMismatch, schema.NumFields(), len(fields))
	}

	for i, f := range fields {
		if err := checkArrowField(f, schema.Field(i)); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}

	return nil
}

func checkArrowField(f Field, af arrow.Field) error {
	if !strings.EqualFold(f.Name, af.Name) {
		return fmt.Errorf("%w: expected field %q, got %q", ErrArrowMismatch, f.Name, af.Name)
	}

	f.Type = NormalizeType(f.Type)
	if !f.Repeated {
		return checkArrowValueType(f, af.Type)
	}

	lt, ok := af.Type.(*arrow.ListType)
	if !ok {
		return fmt.Errorf("%w: repeated field is %s", ErrArrowMismatch, af.Type)
	}

	return checkArrowValueType(f, lt.Elem())
}

func checkArrowValueType(f Field, dt arrow.DataType) error {
	if !compatibleArrowType(f.Type, dt.ID()) {
		return fmt.Errorf("%w: %s for %s", ErrArrowMismatch, dt, f.Type)
	}

	switch f.Type {
	case TypeRange:
		return checkArrowRange(f, dt)
	case TypeStruct:
		return checkArrowStruct(f, dt)
	case TypeNumeric, TypeBigNumeric:
		return checkArrowDecimal(f.Type, dt)
	case TypeTimestamp, TypeDatetime, TypeTime:
		return checkArrowTemporal(f.Type, dt)
	default:
		return nil
	}
}

func checkArrowRange(f Field, dt arrow.DataType) error {
	st, ok := dt.(*arrow.StructType)
	if !ok || st.NumFields() != 2 {
		return fmt.Errorf("%w: RANGE is %s", ErrArrowMismatch, dt)
	}

	if st.Field(0).Name != "start" || st.Field(1).Name != "end" {
		return fmt.Errorf("%w: expected RANGE bounds start, end", ErrArrowMismatch)
	}

	elem := Field{Name: "bound", Type: NormalizeType(f.RangeElem)}
	if err := checkArrowValueType(elem, st.Field(0).Type); err != nil {
		return err
	}

	return checkArrowValueType(elem, st.Field(1).Type)
}

func checkArrowStruct(f Field, dt arrow.DataType) error {
	st, ok := dt.(*arrow.StructType)
	if !ok {
		return fmt.Errorf("%w: %s for %s", ErrArrowMismatch, dt, f.Type)
	}

	if st.NumFields() != len(f.Fields) {
		return fmt.Errorf("%w: struct has %d fields, schema %d", ErrArrowMismatch, st.NumFields(), len(f.Fields))
	}

	for j, sf := range f.Fields {
		if err := checkArrowField(sf, st.Field(j)); err != nil {
			return fmt.Errorf("%s: %w", sf.Name, err)
		}
	}

	return nil
}

func checkArrowDecimal(typ string, dt arrow.DataType) error {
	if typ == TypeNumeric {
		d128, ok := dt.(*arrow.Decimal128Type)
		if !ok {
			return fmt.Errorf("%w: %s", ErrArrowMismatch, dt)
		}

		if d128.Scale < -decimal128.MaxScale || d128.Scale > decimal128.MaxScale {
			return fmt.Errorf("%w: decimal128 scale %d outside [%d, %d]", ErrArrowMismatch, d128.Scale, -decimal128.MaxScale, decimal128.MaxScale)
		}

		return nil
	}

	d256, ok := dt.(*arrow.Decimal256Type)
	if !ok {
		return fmt.Errorf("%w: %s", ErrArrowMismatch, dt)
	}

	if d256.Scale < -decimal256.MaxScale || d256.Scale > decimal256.MaxScale {
		return fmt.Errorf("%w: decimal256 scale %d outside [%d, %d]", ErrArrowMismatch, d256.Scale, -decimal256.MaxScale, decimal256.MaxScale)
	}

	return nil
}

func checkArrowTemporal(typ string, dt arrow.DataType) error {
	if typ == TypeTime {
		if _, ok := dt.(*arrow.Time64Type); !ok {
			return fmt.Errorf("%w: %s", ErrArrowMismatch, dt)
		}

		return nil
	}

	tt, ok := dt.(*arrow.TimestampType)
	if !ok {
		return fmt.Errorf("%w: %s", ErrArrowMismatch, dt)
	}

	if (typ == TypeDatetime) != (tt.TimeZone == "") {
		return fmt.Errorf("%w: %s timezone %q for %s", ErrArrowMismatch, dt, tt.TimeZone, typ)
	}

	return nil
}

// recordGetters checks rec against fields and returns a getter per column.
func recordGetters(fields []Field, rec arrow.RecordBatch) ([]getter, error) {
	if err := CheckArrowSchema(fields, rec.Schema()); err != nil {
		return nil, err
	}

	if int(rec.NumCols()) != len(fields) {
		return nil, fmt.Errorf("%w: %d columns for %d fields", ErrArrowMismatch, rec.NumCols(), len(fields))
	}

	getters := make([]getter, len(fields))

	for i, f := range fields {
		g, err := fieldGetter(f, rec.Schema().Field(i).Name, rec.Column(i))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}

		getters[i] = g
	}

	return getters, nil
}

func fieldGetter(f Field, name string, arr arrow.Array) (getter, error) {
	if !strings.EqualFold(f.Name, name) {
		return nil, fmt.Errorf("%w: expected field %q, got %q", ErrArrowMismatch, f.Name, name)
	}
	f.Type = NormalizeType(f.Type)

	if !f.Repeated {
		return valueGetter(f, arr)
	}

	list, ok := arr.(*array.List)
	if !ok {
		return nil, fmt.Errorf("%w: repeated field is %s", ErrArrowMismatch, arr.DataType())
	}

	elem, err := valueGetter(f, list.ListValues())
	if err != nil {
		return nil, err
	}

	return func(i int) any {
		if list.IsNull(i) {
			return []any{} // REST decodes NULL arrays as empty slices
		}

		start, end := list.ValueOffsets(i)
		out := make([]any, end-start) // non-nil when empty, as REST decodes it

		for j := range out {
			out[j] = elem(int(start) + j)
		}

		return out
	}, nil
}

// The metadata request and Storage Read session can observe different
// schemas. Reject a mismatched physical representation before reading rows.
func compatibleArrowType(typ string, id arrow.Type) bool {
	switch typ {
	case TypeString, TypeJSON, TypeGeography:
		return id == arrow.STRING || id == arrow.LARGE_STRING
	case TypeInt64:
		return id == arrow.INT64
	case TypeFloat64:
		return id == arrow.FLOAT64
	case TypeBool:
		return id == arrow.BOOL
	case TypeBytes:
		return id == arrow.BINARY
	case TypeNumeric:
		return id == arrow.DECIMAL128
	case TypeBigNumeric:
		return id == arrow.DECIMAL256
	case TypeDate:
		return id == arrow.DATE32
	case TypeTime:
		return id == arrow.TIME64
	case TypeTimestamp, TypeDatetime:
		return id == arrow.TIMESTAMP
	case TypeInterval:
		return id == arrow.INTERVAL_MONTH_DAY_NANO
	case TypeStruct, TypeRange:
		return id == arrow.STRUCT
	}
	return false
}

// A column without nulls reads its values directly: one closure per
// value instead of two.
func nullable(arr arrow.Array, g getter) getter {
	if arr.NullN() == 0 {
		return g
	}

	return func(i int) any {
		if arr.IsNull(i) {
			return nil
		}

		return g(i)
	}
}

//nolint:gocyclo,cyclop,funlen // one case per BigQuery type
func valueGetter(f Field, arr arrow.Array) (getter, error) {
	if !compatibleArrowType(f.Type, arr.DataType().ID()) {
		return nil, fmt.Errorf("%w: %s for %s", ErrArrowMismatch, arr.DataType(), f.Type)
	}

	if f.Type == TypeRange {
		return rangeGetter(f, arr)
	}

	switch a := arr.(type) {
	case *array.Int64:
		return nullable(arr, func(i int) any { return a.Value(i) }), nil
	case *array.Float64:
		return nullable(arr, func(i int) any { return a.Value(i) }), nil
	case *array.Boolean:
		return nullable(arr, func(i int) any { return a.Value(i) }), nil
	case *array.String:
		return nullable(arr, func(i int) any { return strings.Clone(a.Value(i)) }), nil
	case *array.LargeString:
		return nullable(arr, func(i int) any { return strings.Clone(a.Value(i)) }), nil
	case *array.Binary:
		return nullable(arr, func(i int) any { return append([]byte(nil), a.Value(i)...) }), nil
	case *array.Decimal128:
		if err := checkArrowDecimal(TypeNumeric, a.DataType()); err != nil {
			return nil, err
		}

		scale := a.DataType().(*arrow.Decimal128Type).Scale //nolint:errcheck // checked by checkArrowDecimal

		return nullable(arr, func(i int) any { return formatDecimal128(a.Value(i), scale) }), nil
	case *array.Decimal256:
		if err := checkArrowDecimal(TypeBigNumeric, a.DataType()); err != nil {
			return nil, err
		}

		scale := a.DataType().(*arrow.Decimal256Type).Scale //nolint:errcheck // checked by checkArrowDecimal

		return nullable(arr, func(i int) any { return formatDecimal256(a.Value(i), scale) }), nil
	case *array.Date32:
		return nullable(arr, func(i int) any { return a.Value(i).ToTime().Format(time.DateOnly) }), nil
	case *array.Time64:
		tt, ok := a.DataType().(*arrow.Time64Type)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrArrowMismatch, a.DataType())
		}

		unit := tt.Unit

		return nullable(arr, func(i int) any { return FormatTimeOfDay(a.Value(i).ToTime(unit)) }), nil
	case *array.Timestamp:
		return timestampGetter(f.Type, a)
	case *array.MonthDayNanoInterval:
		return nullable(arr, func(i int) any { return FormatInterval(a.Value(i)) }), nil
	case *array.Struct:
		return structGetter(f, a)
	}

	return nil, fmt.Errorf("%w: %s for %s", ErrArrowMismatch, arr.DataType(), f.Type)
}

func timestampGetter(typ string, a *array.Timestamp) (getter, error) {
	if err := checkArrowTemporal(typ, a.DataType()); err != nil {
		return nil, err
	}

	tt, ok := a.DataType().(*arrow.TimestampType)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrArrowMismatch, a.DataType())
	}

	unit := tt.Unit
	if typ == TypeDatetime {
		return nullable(a, func(i int) any { return FormatDatetime(a.Value(i).ToTime(unit)) }), nil
	}

	return nullable(a, func(i int) any { return a.Value(i).ToTime(unit).UTC() }), nil
}

func structGetter(f Field, a *array.Struct) (getter, error) {
	if a.NumField() != len(f.Fields) {
		return nil, fmt.Errorf("%w: struct has %d fields, schema %d", ErrArrowMismatch, a.NumField(), len(f.Fields))
	}

	typ, ok := a.DataType().(*arrow.StructType)
	if !ok {
		return nil, ErrArrowMismatch
	}
	subs := make([]getter, len(f.Fields))

	for j, sf := range f.Fields {
		g, err := fieldGetter(sf, typ.Field(j).Name, a.Field(j))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sf.Name, err)
		}

		subs[j] = g
	}

	return func(i int) any {
		if a.IsNull(i) {
			return nil
		}

		out := make([]any, len(subs))
		for j, g := range subs {
			out[j] = g(i)
		}

		return out
	}, nil
}

// rangeGetter renders RANGE<T> (an Arrow struct<start, end>) the way the
// REST path does: "[start, end)" with UNBOUNDED for NULL bounds.
func rangeGetter(f Field, arr arrow.Array) (getter, error) {
	st, ok := arr.(*array.Struct)
	if !ok || st.NumField() != 2 {
		return nil, fmt.Errorf("%w: RANGE is %s", ErrArrowMismatch, arr.DataType())
	}

	typ, ok := st.DataType().(*arrow.StructType)
	if !ok || typ.Field(0).Name != "start" || typ.Field(1).Name != "end" {
		return nil, fmt.Errorf("%w: expected RANGE bounds start, end", ErrArrowMismatch)
	}
	elem := Field{Name: "bound", Type: NormalizeType(f.RangeElem)}

	start, err := valueGetter(elem, st.Field(0))
	if err != nil {
		return nil, err
	}

	end, err := valueGetter(elem, st.Field(1))
	if err != nil {
		return nil, err
	}

	return func(i int) any {
		if st.IsNull(i) {
			return nil
		}

		return "[" + rangeBound(start(i)) + ", " + rangeBound(end(i)) + ")"
	}, nil
}

func rangeBound(v any) string {
	switch x := v.(type) {
	case nil:
		return "UNBOUNDED"
	case time.Time:
		return FormatTimestamp(x)
	case string:
		return x
	}

	return fmt.Sprint(v)
}

// trimDecimal turns "12.500000000" into "12.5" and "12.000000000" into "12".
func trimDecimal(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}

	s = strings.TrimRight(s, "0")

	return strings.TrimSuffix(s, ".")
}

func appendMicros(dst []byte, micros int) []byte {
	if micros == 0 {
		return dst
	}

	dst = append(dst, '.')
	var d [6]byte
	for k := 5; k >= 0; k-- {
		d[k] = byte('0' + micros%10)
		micros /= 10
	}

	return append(dst, d[:]...)
}

// FormatTimeOfDay renders TIME like BigQuery: "03:04:05" or "03:04:05.500000".
func FormatTimeOfDay(t time.Time) string {
	var buf [24]byte
	b := t.AppendFormat(buf[:0], "15:04:05")
	b = appendMicros(b, t.Nanosecond()/int(time.Microsecond))

	return string(b)
}

// FormatDatetime renders DATETIME like BigQuery: "2024-01-02T03:04:05[.ffffff]".
func FormatDatetime(t time.Time) string {
	var buf [32]byte
	b := t.AppendFormat(buf[:0], "2006-01-02T15:04:05")
	b = appendMicros(b, t.Nanosecond()/int(time.Microsecond))

	return string(b)
}

// FormatInterval renders INTERVAL like BigQuery's canonical form
// "Y-M D H:M:S[.fff|.ffffff]", e.g. "1-2 3 4:5:6.000001", "-1-2 0 0:0:0",
// "0-0 0 -26:1:1", "0-0 0 0:0:0.500".
func FormatInterval(v arrow.MonthDayNanoInterval) string {
	var buf [64]byte
	b := buf[:0]

	months := int64(v.Months)
	if months < 0 {
		b = append(b, '-')
		months = -months
	}

	b = strconv.AppendInt(b, months/12, 10)
	b = append(b, '-')
	b = strconv.AppendInt(b, months%12, 10)
	b = append(b, ' ')
	b = strconv.AppendInt(b, int64(v.Days), 10)
	b = append(b, ' ')

	micros := v.Nanoseconds / int64(time.Microsecond)
	if micros < 0 {
		b = append(b, '-')
		micros = -micros
	}

	secs := micros / 1_000_000
	frac := micros % 1_000_000

	b = strconv.AppendInt(b, secs/3600, 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, secs%3600/60, 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, secs%60, 10)

	switch {
	case frac == 0:
	case frac%microsPerMilli == 0:
		ms := frac / microsPerMilli
		b = append(b, '.', byte('0'+ms/100), byte('0'+ms/10%10), byte('0'+ms%10))
	default:
		b = appendMicros(b, int(frac))
	}

	return string(b)
}
