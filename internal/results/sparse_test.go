package results

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// randField returns a random column: a scalar, a struct of up to four
// children (up to depth 3), either possibly repeated.
func randField(rng *rand.Rand, depth int) Field {
	f := Field{Name: fmt.Sprintf("f%d", rng.IntN(1000)), Type: TypeString, Repeated: rng.IntN(3) == 0}
	if depth < 3 && rng.IntN(2) == 0 {
		f.Type = TypeStruct
		for range 1 + rng.IntN(4) {
			f.Fields = append(f.Fields, randField(rng, depth+1))
		}
	}

	return f
}

// randValue returns a random value for f: NULLs, empty and long arrays.
func randValue(rng *rand.Rand, f Field, long bool) any {
	if rng.IntN(8) == 0 {
		return nil
	}

	if f.Repeated {
		n := rng.IntN(4)
		if long && rng.IntN(4) == 0 {
			n = MaxLinesPerRow + 50 // past the line cap
		}

		items := make([]any, n)
		for i := range items {
			items[i] = randElem(rng, f, false)
		}

		return items
	}

	return randElem(rng, f, long)
}

func randElem(rng *rand.Rand, f Field, long bool) any {
	if !IsStructType(f.Type) {
		if rng.IntN(8) == 0 {
			return nil
		}

		return fmt.Sprintf("v%d", rng.IntN(100))
	}

	s := make([]any, len(f.Fields))
	for i, c := range f.Fields {
		s[i] = randValue(rng, c, long)
	}

	return s
}

// The grid's sparse columns hold exactly what Render lays out densely.
func TestRenderColumnsMatchesRender(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))

	check := func(fields []Field, row []any) {
		t.Helper()

		dense, sparse := Render(fields, row), renderColumns(fields, row)
		if len(dense) != len(sparse) {
			t.Fatalf("columns: dense %d, sparse %d", len(dense), len(sparse))
		}

		for c := range dense {
			for l := range len(dense[c]) + 2 {
				want := Cell{Kind: Blank}
				if l < len(dense[c]) {
					want = dense[c][l]
				}

				if got := sparse[c].at(l); got != want {
					t.Fatalf("col %d line %d: sparse %+v, dense %+v (fields %+v, row %v)", c, l, got, want, fields, row)
				}
			}
		}
	}

	check(ordersFields(), order(1, "ann", "gold", item("a", 1, "x", "y"), item("b", 2)))
	check(ordersFields(), order(2, "bob", nil))
	check(ordersFields(), []any{int64(3), nil, nil})

	for i := range 3000 {
		fields := make([]Field, 1+rng.IntN(5))
		for j := range fields {
			fields[j] = randField(rng, 0)
		}

		row := make([]any, len(fields))
		for j, f := range fields {
			row[j] = randValue(rng, f, i%50 == 0)
		}

		check(fields, row)
	}
}

// A mostly blank row (500 scalars beside a 10k-element array) renders to
// its values, not 501 × 10k cells.
func TestRenderColumnsSparseSize(t *testing.T) {
	fields := []Field{{Name: "tags", Type: TypeString, Repeated: true}}
	row := []any{make([]any, 10_000)}

	for i := range 500 {
		fields = append(fields, Field{Name: fmt.Sprintf("c%d", i), Type: TypeString})
		row = append(row, "v")
	}

	for i := range row[0].([]any) {
		row[0].([]any)[i] = "t"
	}

	rr := &renderedRow{cols: renderColumns(fields, row), lines: Lines(fields, row)}
	if b, dense := rr.bytes(), int64(cellSize*501*10_000); b > dense/100 {
		t.Fatalf("rendered row holds %d B; dense would be %d B", b, dense)
	}
}
