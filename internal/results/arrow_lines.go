package results

import (
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// liner returns the visual lines of element i of an Arrow array, mirroring
// Lines over the value RowsFromRecord would build. A nil liner means one
// line for every element (scalars, RANGE, STRUCT without fields).
type liner func(i int) int

// RecordLines returns, for every row of rec, the visual line count Lines
// gives for the row RowsFromRecord builds, reading only validity bitmaps
// and list offsets: no values are materialized. It fails exactly when
// RowsFromRecord would.
func RecordLines(fields []Field, rec arrow.RecordBatch) ([]int, error) {
	if err := CheckArrowSchema(fields, rec.Schema()); err != nil {
		return nil, err
	}

	liners := make([]liner, 0, len(fields))

	for i, f := range fields {
		if l := fieldLiner(f, rec.Column(i)); l != nil {
			liners = append(liners, l)
		}
	}

	counts := make([]int, rec.NumRows())

	for r := range counts {
		n := 1
		for _, l := range liners {
			n = max(n, l(r))
		}

		counts[r] = min(n, MaxLinesPerRow)
	}

	return counts, nil
}

// fieldLiner mirrors fieldLines. Intermediate sums stop at MaxLinesPerRow:
// max and sum are monotone, so the row's final cap gives the same result.
func fieldLiner(f Field, arr arrow.Array) liner {
	f.Type = NormalizeType(f.Type)
	if !f.Repeated {
		return elemLiner(f, arr)
	}

	list, ok := arr.(*array.List)
	if !ok {
		return nil // unreachable: recordGetters checked the type
	}

	elem := elemLiner(f, list.ListValues())

	return func(i int) int {
		if list.IsNull(i) {
			return 1
		}

		start, end := list.ValueOffsets(i)
		if start == end {
			return 1 // empty array
		}

		if elem == nil {
			return int(min(end-start, MaxLinesPerRow))
		}

		n := 0
		for j := start; j < end && n < MaxLinesPerRow; j++ {
			n += elem(int(j))
		}

		return n
	}
}

// elemLiner mirrors elemLines: a STRUCT takes the most lines of its
// children, and one line when NULL.
func elemLiner(f Field, arr arrow.Array) liner {
	f.Type = NormalizeType(f.Type)
	if f.Type != TypeStruct || len(f.Fields) == 0 {
		return nil
	}

	st, ok := arr.(*array.Struct)
	if !ok {
		return nil // unreachable: recordGetters checked the type
	}

	subs := make([]liner, 0, len(f.Fields))

	for j, sf := range f.Fields {
		if l := fieldLiner(sf, st.Field(j)); l != nil {
			subs = append(subs, l)
		}
	}

	if len(subs) == 0 {
		return nil
	}

	return func(i int) int {
		if st.IsNull(i) {
			return 1
		}

		n := 1
		for _, l := range subs {
			n = max(n, l(i))
		}

		return n
	}
}
