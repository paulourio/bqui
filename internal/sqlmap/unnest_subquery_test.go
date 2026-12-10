package sqlmap

import (
	"testing"

	"github.com/paulourio/bqui/internal/plan"
)

// A correlated subquery whose FROM has two UNNESTs of unqualified array
// columns, each element reference resolving to the other UNNEST, used to
// recurse until the goroutine stack overflowed. The statement is indexed
// and matched without any plan stage: the matcher must finish and find
// no owner for the unqualified references.
func TestUnnestPairInSubqueryTerminates(t *testing.T) {
	const sql = "SELECT dt_base, sys_nm, COUNT(*) AS op_qty, " +
		"SUM((SELECT SUM(amt) FROM UNNEST(ops), UNNEST(vencs))) " +
		"FROM `proj.ds.events` WHERE dt_base >= '2026-01-01' " +
		"GROUP BY 1, 2 ORDER BY 1"

	d, err := Index(sql)
	if err != nil {
		t.Fatal(err)
	}

	m := newMatcher(d, &plan.Plan{})

	for i := range d.Refs {
		m.resolve(i)
	}

	for s, src := range d.Sources {
		if src.Kind != SrcUnnest {
			continue
		}

		if got := m.knownCols(int32(s)).names; got != nil {
			t.Errorf("UNNEST source %d: knownCols = %v, want nil (unknown)", s, got)
		}
	}
}
