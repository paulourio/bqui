package plan

import (
	"reflect"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// TestParseQuotedForms checks each kind of literal as the item before
// "$6 := $7": a triple-quoted string holding its quote character must
// not swallow the rest; escaped quotes, raw and bytes strings,
// backquoted names and two adjacent strings are controls that parsed
// before.
func TestParseQuotedForms(t *testing.T) {
	t.Parallel()

	lits := []string{
		`'''it's'''`, `"""a"b"""`, // the fix
		`'a\'b'`, `r'\d+'`, `r'a\\'`, `b'\x00'`, "`a,b`", `'a''b'`, `"x"`, // controls
	}
	for _, lit := range lits {
		sub := "$5 := concat($1, " + lit + "), $6 := $7"

		sv := mustStage(t, oneStage(Step{Kind: "COMPUTE", Substeps: []string{sub}}), 0)
		if d, ok := sv.Defs[6]; !ok || d.Alias != 7 || sv.Defs[5].Expr != "concat($1, "+lit+")" {
			t.Errorf("%s: $5 %q, $6 %+v (defined %v)", lit, sv.Defs[5].Expr, d, ok)
		}

		var vars []int

		for _, pc := range Pieces(sub) {
			if pc.Var != NoVar {
				vars = append(vars, pc.Var)
			}
		}

		if !reflect.DeepEqual(vars, []int{5, 1, 6, 7}) {
			t.Errorf("%s: variables %v", lit, vars)
		}
	}
}

// TestParseStageEscapedBacktickIdentifier: a backtick identifier with an escaped backtick (`col\`$99`)
// holds no variable, and the definitions after it still parse.
func TestParseStageEscapedBacktickIdentifier(t *testing.T) {
	j := &bigquery.Job{
		Statistics: &bigquery.JobStatistics{
			Query: &bigquery.JobStatistics2{
				QueryPlan: []*bigquery.ExplainQueryStage{
					{
						Id:   0,
						Name: "S00: Compute",
						Steps: []*bigquery.ExplainQueryStep{
							{Kind: "COMPUTE", Substeps: []string{"$10 := `col\\`$99`, $20 := 42"}},
						},
					},
				},
			},
		},
	}
	p := FromJob(j)
	sv, ok := p.ParseStage(0)
	if !ok {
		t.Fatal("ParseStage(0) failed")
	}
	for _, pc := range sv.Lines[0][0] {
		if pc.Var == 99 {
			t.Errorf("Pieces falsely extracted $99 from inside backtick identifier `col\\`$99`: %+v", sv.Lines[0][0])
		}
	}
	if _, ok := sv.Defs[20]; !ok {
		t.Fatalf("ParseStage dropped definition of $20 after escaped backtick identifier; got Defs=%+v", sv.Defs)
	}
}
