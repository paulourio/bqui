package sqlmap

import (
	"strings"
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

// TestUnnestSubqueryOuterField: a stage that reads a table inside UNNEST(ARRAY(SELECT …)) boxes
// no column of the outer constant field e.val.
func TestUnnestSubqueryOuterField(t *testing.T) {
	sql := "SELECT e.val FROM (SELECT 1), UNNEST(ARRAY(SELECT AS STRUCT 10 AS val FROM `" + shk + "` u WHERE u.word_count = 42)) AS e"
	got := mapLines(t, sql, stagesPlan([]string{"S00: ReadU"}, []steps{{
		{"READ", "$1:word_count", "FROM " + shk, "WHERE equal($1, 42)"},
		{"WRITE", "$1", "TO __stage00_output"},
	}}))
	for _, line := range got {
		if strings.Contains(line, `"e.val"`) {
			t.Fatalf("Stage reading u.word_count inside subquery drew false-positive KColumn box on outer constant field e.val:\n  %v", got)
		}
	}
}
