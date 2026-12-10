package sqlmap

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/plan"
)

// Two UNNEST sources whose element references resolve to each other form
// a cycle. Their columns are unknown; the matcher must answer nil, not
// recurse until the goroutine stack overflows.
func TestUnnestCycleKnowsNothing(t *testing.T) {
	d, err := Index("SELECT 1 FROM UNNEST(x) AS a, UNNEST(y) AS b")
	if err != nil {
		t.Fatal(err)
	}

	m := newMatcher(d, &plan.Plan{})

	for i := range d.Refs {
		m.resolve(i)
	}

	for s := range d.Sources {
		if got := m.knownCols(int32(s)).names; got != nil {
			t.Errorf("source %d: knownCols = %v, want nil (unknown)", s, got)
		}
	}
}

// Control: an UNNEST of a table's array knows the fields its READs list.
func TestUnnestKnowsFields(t *testing.T) {
	d, err := Index("SELECT 1 FROM t, UNNEST(t.arr) AS a")
	if err != nil {
		t.Fatal(err)
	}

	m := newMatcher(d, &plan.Plan{})

	var table, unnest int32 = -1, -1

	for s, src := range d.Sources {
		if src.Kind == SrcTable {
			table = int32(s)
		}

		if src.Kind == SrcUnnest {
			unnest = int32(s)
		}
	}

	if table < 0 || unnest < 0 {
		t.Fatalf("want a table and an UNNEST source, got %+v", d.Sources)
	}

	m.known[table] = columnSet{names: []string{"arr.f", "other"}}

	if got := m.knownCols(unnest).names; !slices.Equal(got, []string{"f"}) {
		t.Errorf("knownCols(UNNEST) = %v, want [f]", got)
	}
}
