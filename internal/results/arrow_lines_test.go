package results

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/bitutil"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// lineGen builds random nested schemas and matching Arrow data for
// RecordLines property tests.
type lineGen struct {
	rng *rand.Rand
	tb  testing.TB
}

const hugeArray = MaxLinesPerRow + 1

func (g *lineGen) field(name string, depth int) Field {
	f := Field{Name: name, Repeated: g.rng.IntN(3) == 0}

	kinds := []string{TypeInt64, TypeString, TypeNumeric, TypeRange}
	if depth < 4 {
		kinds = append(kinds, TypeStruct, TypeStruct)
	}

	f.Type = kinds[g.rng.IntN(len(kinds))]

	switch f.Type {
	case TypeRange:
		f.RangeElem = TypeDate
	case TypeStruct:
		for i := range 1 + g.rng.IntN(3) {
			f.Fields = append(f.Fields, g.field(fmt.Sprintf("%s_%d", name, i), depth+1))
		}
	}

	return f
}

func arrowType(f Field) arrow.DataType {
	var t arrow.DataType

	switch f.Type {
	case TypeInt64:
		t = arrow.PrimitiveTypes.Int64
	case TypeString:
		t = arrow.BinaryTypes.String
	case TypeNumeric:
		t = &arrow.Decimal128Type{Precision: 38, Scale: 9}
	case TypeRange:
		t = arrow.StructOf(
			arrow.Field{Name: "start", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
			arrow.Field{Name: "end", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
		)
	default:
		fs := make([]arrow.Field, len(f.Fields))
		for i, sf := range f.Fields {
			fs[i] = arrow.Field{Name: sf.Name, Type: arrowType(sf), Nullable: true}
		}

		t = arrow.StructOf(fs...)
	}

	if f.Repeated {
		return arrow.ListOf(t)
	}

	return t
}

func as[T any](tb testing.TB, v any) T {
	tb.Helper()

	t, ok := v.(T)
	if !ok {
		tb.Fatalf("builder is %T", v)
	}

	return t
}

// value appends one value of f; huge allows one array past the line cap.
func (g *lineGen) value(f Field, b array.Builder, huge bool) {
	if !f.Repeated {
		g.elem(f, b, huge)

		return
	}

	lb := as[*array.ListBuilder](g.tb, b)

	switch p := g.rng.IntN(100); {
	case p < 8:
		lb.AppendNull()
	case p < 20:
		lb.Append(true) // empty
	case p < 22 && huge:
		lb.Append(true)

		for range hugeArray {
			g.elem(f, lb.ValueBuilder(), false)
		}
	default:
		lb.Append(true)

		for range 1 + g.rng.IntN(3) {
			g.elem(f, lb.ValueBuilder(), huge)
		}
	}
}

func (g *lineGen) elem(f Field, b array.Builder, huge bool) {
	if g.rng.IntN(8) == 0 && f.Type != TypeStruct {
		b.AppendNull()

		return
	}

	switch f.Type {
	case TypeInt64:
		as[*array.Int64Builder](g.tb, b).Append(g.rng.Int64())
	case TypeString:
		as[*array.StringBuilder](g.tb, b).Append("s")
	case TypeNumeric:
		as[*array.Decimal128Builder](g.tb, b).Append(decimal128.FromI64(g.rng.Int64()))
	case TypeRange:
		sb := as[*array.StructBuilder](g.tb, b)
		sb.Append(true)
		as[*array.Date32Builder](g.tb, sb.FieldBuilder(0)).Append(arrow.Date32(1))
		as[*array.Date32Builder](g.tb, sb.FieldBuilder(1)).AppendNull()
	default:
		sb := as[*array.StructBuilder](g.tb, b)
		// A NULL struct still gets real (often multi-line) child data, so a
		// liner that skips the validity check counts too many lines.
		sb.AppendValues([]bool{g.rng.IntN(6) != 0})

		for i, sf := range f.Fields {
			g.value(sf, sb.FieldBuilder(i), huge)
		}
	}
}

func (g *lineGen) record(fields []Field, rows int) arrow.RecordBatch {
	afs := make([]arrow.Field, len(fields))
	for i, f := range fields {
		afs[i] = arrow.Field{Name: f.Name, Type: arrowType(f), Nullable: true}
	}

	bld := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(afs, nil))
	defer bld.Release()

	for range rows {
		huge := g.rng.IntN(50) == 0

		for i, f := range fields {
			g.value(f, bld.Field(i), huge)
		}
	}

	return bld.NewRecordBatch()
}

// checkRecordLines compares RecordLines with Lines over RowsFromRecord and
// returns how many rows hit the line cap.
func checkRecordLines(t *testing.T, fields []Field, rec arrow.RecordBatch) (capped int) {
	t.Helper()

	rows, err := RowsFromRecord(fields, rec)
	if err != nil {
		t.Fatal(err)
	}

	got, err := RecordLines(fields, rec)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != len(rows) {
		t.Fatalf("RecordLines gave %d counts for %d rows", len(got), len(rows))
	}

	for i, row := range rows {
		if want := Lines(fields, row); got[i] != want {
			t.Fatalf("row %d: RecordLines %d, Lines %d (fields %+v)", i, got[i], want, fields)
		}

		if got[i] == MaxLinesPerRow {
			capped++
		}
	}

	return capped
}

func TestRecordLinesMatchesLines(t *testing.T) {
	g := &lineGen{rng: rand.New(rand.NewPCG(3, 5)), tb: t}

	capped := 0

	for s := range 300 {
		fields := make([]Field, 1+g.rng.IntN(4))
		for i := range fields {
			fields[i] = g.field(fmt.Sprintf("f%d_%d", s, i), 0)
		}

		rec := g.record(fields, 40)
		capped += checkRecordLines(t, fields, rec)

		sliced := rec.NewSlice(1, rec.NumRows()-1)
		checkRecordLines(t, fields, sliced)
		sliced.Release()
		rec.Release()
	}

	if capped == 0 {
		t.Error("no row reached MaxLinesPerRow; the generator lost its huge arrays")
	}
}

func TestRecordLinesRejectsMismatch(t *testing.T) {
	g := &lineGen{rng: rand.New(rand.NewPCG(9, 9)), tb: t}
	fields := []Field{{Name: "a", Type: TypeInt64}, {Name: "b", Type: TypeString, Repeated: true}}

	rec := g.record(fields, 3)
	defer rec.Release()

	for _, bad := range [][]Field{
		fields[:1],
		{{Name: "a", Type: TypeInt64, Repeated: true}, fields[1]},
		{fields[0], {Name: "b", Type: TypeString}},
		{fields[0], {Name: "b", Type: TypeRange, RangeElem: TypeDate, Repeated: true}},
	} {
		_, rerr := RowsFromRecord(bad, rec)
		_, lerr := RecordLines(bad, rec)

		if !errors.Is(rerr, ErrArrowMismatch) || !errors.Is(lerr, ErrArrowMismatch) {
			t.Errorf("fields %+v: RowsFromRecord %v, RecordLines %v; want ErrArrowMismatch", bad, rerr, lerr)
		}
	}
}

// nullOverValues returns arr with about one in four valid, non-empty list
// slots marked NULL while their offsets still span child values, at any
// nesting depth. ListBuilder.AppendNull writes an empty range, so the
// generator alone never produces this shape; Storage batches may. nulled
// counts the slots changed.
func (g *lineGen) nullOverValues(arr arrow.Array, nulled *int) arrow.Array {
	data := arr.Data()

	switch a := arr.(type) {
	case *array.List:
		child := array.MakeFromData(data.Children()[0])
		defer child.Release()

		values := g.nullOverValues(child, nulled)
		defer values.Release()

		off, n := data.Offset(), data.Len()
		bitmap := make([]byte, bitutil.BytesForBits(int64(off+n)))

		for i := range n {
			start, end := a.ValueOffsets(i)

			switch {
			case a.IsNull(i):
			case start < end && g.rng.IntN(4) == 0:
				*nulled++
			default:
				bitutil.SetBit(bitmap, off+i)
			}
		}

		out := array.NewData(data.DataType(), n,
			[]*memory.Buffer{memory.NewBufferBytes(bitmap), data.Buffers()[1]},
			[]arrow.ArrayData{values.Data()}, array.UnknownNullCount, off)
		defer out.Release()

		return array.MakeFromData(out)
	case *array.Struct:
		children := make([]arrow.ArrayData, len(data.Children()))

		for i, cd := range data.Children() {
			child := array.MakeFromData(cd)
			fixed := g.nullOverValues(child, nulled)
			children[i] = fixed.Data()

			defer child.Release()
			defer fixed.Release()
		}

		out := array.NewData(data.DataType(), data.Len(), data.Buffers(), children, data.NullN(), data.Offset())
		defer out.Release()

		return array.MakeFromData(out)
	}

	arr.Retain()

	return arr
}

// TestRecordLinesNullListsOverValues checks RecordLines and RowsFromRecord
// on NULL list slots whose offsets still span values: both must read them
// as NULL (one line, an empty REST array), never as their range.
func TestRecordLinesNullListsOverValues(t *testing.T) {
	g := &lineGen{rng: rand.New(rand.NewPCG(13, 17)), tb: t}

	nulled := 0

	for s := range 300 {
		fields := make([]Field, 1+g.rng.IntN(4))
		for i := range fields {
			fields[i] = g.field(fmt.Sprintf("f%d_%d", s, i), 0)
		}

		base := g.record(fields, 40)

		cols := make([]arrow.Array, len(fields))
		for i := range cols {
			cols[i] = g.nullOverValues(base.Column(i), &nulled)
		}

		rec := array.NewRecordBatch(base.Schema(), cols, base.NumRows())
		for _, c := range cols {
			c.Release()
		}

		base.Release()

		checkNullArrays(t, fields, rec)
		checkRecordLines(t, fields, rec)

		sliced := rec.NewSlice(1, rec.NumRows()-1)
		checkNullArrays(t, fields, sliced)
		checkRecordLines(t, fields, sliced)
		sliced.Release()
		rec.Release()
	}

	t.Logf("%d NULL list slots span values", nulled)

	if nulled == 0 {
		t.Error("no NULL list slot spans values; the generator lost that shape")
	}
}

// checkNullArrays checks that every NULL top-level repeated slot decodes
// to an empty, non-nil slice, as REST decodes NULL arrays.
func checkNullArrays(t *testing.T, fields []Field, rec arrow.RecordBatch) {
	t.Helper()

	rows, err := RowsFromRecord(fields, rec)
	if err != nil {
		t.Fatal(err)
	}

	for c, f := range fields {
		if !f.Repeated {
			continue
		}

		col := rec.Column(c)
		for i := range col.Len() {
			if !col.IsNull(i) {
				continue
			}

			if v, ok := rows[i][c].([]any); !ok || v == nil || len(v) != 0 {
				t.Fatalf("row %d field %s: NULL array decoded as %#v, want []any{}", i, f.Name, rows[i][c])
			}
		}
	}
}
