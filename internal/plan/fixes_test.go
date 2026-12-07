package plan

import (
	"testing"
)

// TestLabelUserIf checks that a user's SUM(IF(status = 1, amount, NULL))
// keeps its condition: the flag is a column, so the COUNT(DISTINCT)
// helper rule does not apply. The fixture's helpers (control) still read
// as their value (TestLabelFixture: S09 $110 is "word").
func TestLabelUserIf(t *testing.T) {
	t.Parallel()

	p := oneStage(
		Step{Kind: "READ", Substeps: []string{"$1:status, $2:amount", "FROM ds.orders"}},
		Step{Kind: "COMPUTE", Substeps: []string{"$90 := if(equal($1, 1), $2, NULL)"}},
		Step{Kind: "AGGREGATE", Substeps: []string{"$80 := SUM($90)"}},
	)
	r := NewResolver(p)

	if got := r.Label(0, 90); got != "if(equal(status, 1), amount, NULL)" {
		t.Errorf("$90 label = %q", got)
	}

	if got := r.Label(0, 80); got == "SUM(amount)" {
		t.Errorf("$80 label %q drops the condition", got)
	}

	if got := NewResolver(fixture(t)).Label(9, 110); got != "word" {
		t.Errorf("fixture helper $110 = %q, want word", got)
	}
}
