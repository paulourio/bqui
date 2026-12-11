package sidebar

import (
	"slices"
	"testing"
	"time"
)

// Each row's parent is the nearest earlier row one level up.
func TestOutlineShape(t *testing.T) {
	rows := []Row[int]{
		{Key: "a", Depth: 0},
		{Key: "b", Depth: 1},
		{Key: "c", Depth: 2},
		{Key: "d", Depth: 1},
		{Key: "e", Depth: 0},
		{Key: "f", Depth: 1},
	}

	roots, children := Outline(rows)

	if !slices.Equal(roots, []int{0, 4}) {
		t.Errorf("roots = %v, want [0 4]", roots)
	}

	want := [][]int{{1, 3}, {2}, nil, nil, {5}, nil}
	for i := range rows {
		if !slices.Equal(children[i], want[i]) {
			t.Errorf("children[%d] = %v, want %v", i, children[i], want[i])
		}
	}
}

// A row deeper than its predecessor attaches to the nearest open ancestor, so
// a malformed depth never drops a row.
func TestOutlineSkippedDepth(t *testing.T) {
	rows := []Row[int]{{Key: "a", Depth: 0}, {Key: "b", Depth: 3}}

	roots, children := Outline(rows)

	if !slices.Equal(roots, []int{0}) || !slices.Equal(children[0], []int{1}) {
		t.Errorf("roots=%v children=%v, want b under a", roots, children)
	}
}

// Build output pairs with Outline: the filtered shape keeps the path to a
// match.
func TestOutlineOfBuild(t *testing.T) {
	tree := []Item[int]{{Key: "p", Kind: 0, Title: "proj", Children: []Item[int]{
		{Key: "d", Kind: 1, Title: "sales", Children: []Item[int]{{Key: "t", Kind: 2, Title: "orders", Table: true}}},
		{Key: "u", Kind: 1, Title: "other"},
	}}}

	rows := Build(tree, Parse("orders", time.Time{}))
	roots, children := Outline(rows)

	if len(roots) != 1 || len(rows) != 3 || len(children[0]) != 1 || len(children[1]) != 1 {
		t.Fatalf("rows=%+v roots=%v children=%v, want proj > sales > orders", rows, roots, children)
	}
}
