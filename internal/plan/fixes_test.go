package plan

import (
	"reflect"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// TestFromJobStageBudget crosses MaxStageBytes with 4 KiB substeps and a
// one-byte second step: a stage of exactly the budget is kept whole
// (control), one byte more cuts the second step and says so.
func TestFromJobStageBudget(t *testing.T) {
	t.Parallel()

	stage := func(last int) Stage {
		subs := make([]string, 64)
		for i := range subs {
			subs[i] = strings.Repeat("a", 4<<10)
		}

		subs[63] = strings.Repeat("a", last)

		return FromJob(capJob(&bigquery.ExplainQueryStep{Kind: "COMPUTE", Substeps: subs},
			&bigquery.ExplainQueryStep{Kind: "COMPUTE", Substeps: []string{"x"}})).Stages[0]
	}

	at := stage(4<<10 - 1) // 256 KiB with the second step's byte
	if at.TextCut || at.CutSteps != 0 || len(at.Steps) != 2 {
		t.Errorf("at the budget: cut %v, %d steps cut, %d kept", at.TextCut, at.CutSteps, len(at.Steps))
	}

	over := stage(4 << 10)
	if !over.TextCut || over.CutSteps != 1 || len(over.Steps) != 1 || over.Steps[0].CutSubsteps != 0 {
		t.Errorf("over the budget: cut %v, %d steps cut, %d kept", over.TextCut, over.CutSteps, len(over.Steps))
	}

	// A substep that crosses the budget is cut at it.
	big := make([]string, 40)
	for i := range big {
		big[i] = strings.Repeat("b", 8<<10)
	}

	st := FromJob(capJob(&bigquery.ExplainQueryStep{Kind: "COMPUTE", Substeps: big})).Stages[0]
	if !st.TextCut || len(st.Steps[0].Substeps) != 32 || st.Steps[0].CutSubsteps != 8 {
		t.Errorf("40 × 8 KiB: cut %v, %d kept, %d cut", st.TextCut, len(st.Steps[0].Substeps), st.Steps[0].CutSubsteps)
	}
}

// TestParseQuoted checks that commas, brackets and $ inside string
// literals and backquoted names are text, and that an upper-case word
// other than a type name before "<" is a comparison.
func TestParseQuoted(t *testing.T) {
	t.Parallel()

	// A comma in a literal does not split the item.
	sv := mustStage(t, oneStage(Step{Kind: "COMPUTE", Substeps: []string{"$5 := CASE WHEN $1 = 'a, b' THEN $2 ELSE $3 END, $6 := $7"}}), 0)
	if d := sv.Defs[5]; d.Expr != "CASE WHEN $1 = 'a, b' THEN $2 ELSE $3 END" || sv.Defs[6].Alias != 7 {
		t.Errorf("quoted comma: $5 %q, $6 %+v", d.Expr, sv.Defs[6])
	}

	// An unbalanced bracket in a literal does not swallow the next item.
	sv = mustStage(t, oneStage(Step{Kind: "COMPUTE", Substeps: []string{`$5 := REGEXP_CONTAINS($1, '\\('), $6 := $7`}}), 0)
	if _, ok := sv.Defs[6]; !ok || sv.Defs[5].Expr != `REGEXP_CONTAINS($1, '\\(')` {
		t.Errorf("bracket in a literal: $5 %q, $6 defined %v", sv.Defs[5].Expr, ok)
	}

	// '$100' in a literal and `$2` in a backquoted name are text.
	var vars []int

	for _, pc := range Pieces("$8 := concat($1, '$100', `t$2`, \"$3\")") {
		if pc.Var != NoVar {
			vars = append(vars, pc.Var)
		}
	}

	if !reflect.DeepEqual(vars, []int{8, 1}) {
		t.Errorf("variables %v, want [8 1]", vars)
	}

	// A<B is a comparison; ARRAY<…> stays a type list (control).
	if got := SplitTopLevel("$5 := A<B, $6 := $7"); len(got) != 2 {
		t.Errorf("A<B split %q", got)
	}

	if got := SplitTopLevel("$5 := ARRAY<STRUCT<a INT64, b STRING>>[], $6"); len(got) != 2 {
		t.Errorf("type list split %q", got)
	}

	if name, args, ok := call("f($1, ')')"); !ok || name != "f" || len(args) != 2 {
		t.Errorf("call with ) in a literal: %q %q %v", name, args, ok)
	}
}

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
