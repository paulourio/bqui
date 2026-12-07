package plan

import (
	"reflect"
	"testing"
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
