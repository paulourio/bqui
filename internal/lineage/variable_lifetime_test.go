package lineage

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestVariableConstantBranchExit(t *testing.T) {
	const before = "DECLARE local_val INT64 DEFAULT (SELECT MAX(seed_val) FROM seed_fact);\n"
	const after = ";\nSELECT local_val"

	tests := []struct {
		name, branch string
		seedSurvives bool
		replacement  bool
	}{
		{"all constants", "IF TRUE THEN SET local_val = 1; ELSE SET local_val = 2; END IF", false, false},
		{"mixed", "IF TRUE THEN SET local_val = 1; ELSE SET local_val = (SELECT MAX(new_val) FROM new_fact); END IF", false, true},
		{"implicit fallthrough", "IF TRUE THEN SET local_val = 1; END IF", true, false},
		{"nested constants", "IF TRUE THEN IF TRUE THEN SET local_val = 1; ELSE SET local_val = 2; END IF; ELSE SET local_val = 3; END IF", false, false},
		{"case constants", "CASE WHEN TRUE THEN SET local_val = 1; ELSE SET local_val = 2; END CASE", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildSQL(t, before+tt.branch+after)
			checkVariableFlow(t, &g, "seed_fact", "<Result>", tt.seedSurvives)
			if tt.replacement {
				checkVariableFlow(t, &g, "new_fact", "<Result>", true)
			}
		})
	}
}

func TestVariableNestedBlockScope(t *testing.T) {
	g := buildSQL(t, `DECLARE copied_val INT64;
BEGIN
  DECLARE outer_val INT64 DEFAULT (SELECT MAX(seed_val) FROM outer_fact);
  BEGIN
    DECLARE inner_val INT64 DEFAULT 0;
    IF TRUE THEN
      SET inner_val = (SELECT MAX(seed_val) FROM inner_fact);
    END IF;
    CREATE TABLE inside_fact AS SELECT inner_val AS saved_val;
  END;
  SET copied_val = outer_val;
  CREATE TABLE between_fact AS SELECT outer_val, inner_val FROM columns_fact;
END;
CREATE TABLE after_fact AS SELECT outer_val, inner_val FROM columns_fact;
SELECT copied_val`)
	checkVariableFlow(t, &g, "inner_fact", "inside_fact", true)
	checkVariableFlow(t, &g, "inner_fact", "between_fact", false)
	checkVariableFlow(t, &g, "outer_fact", "between_fact", true)
	checkVariableFlow(t, &g, "inner_fact", "after_fact", false)
	checkVariableFlow(t, &g, "outer_fact", "after_fact", false)
	checkVariableFlow(t, &g, "columns_fact", "after_fact", true)
	checkVariableFlow(t, &g, "outer_fact", "<Result>", true)
}

func TestVariableBlockScopeAtAssignmentLimit(t *testing.T) {
	for _, count := range []int{MaxVarsPerUnit, MaxVarsPerUnit + 1} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			names := make([]string, count)
			for i := range names {
				names[i] = fmt.Sprintf("v%d", i)
			}

			g := buildSQL(t, fmt.Sprintf(`BEGIN
  DECLARE %s INT64;
  SET %[2]s = (SELECT MAX(seed_val) FROM seed_fact);
  CREATE TABLE inside_fact AS SELECT %[2]s;
END;
SELECT %[2]s FROM columns_fact`, strings.Join(names, ", "), names[count-1]))
			checkVariableFlow(t, &g, "seed_fact", "inside_fact", true)
			checkVariableFlow(t, &g, "seed_fact", "<Result>", false)
		})
	}
}

func TestVariableExceptionScope(t *testing.T) {
	g := buildSQL(t, `BEGIN
  DECLARE body_val INT64 DEFAULT (SELECT MAX(seed_val) FROM body_fact);
  CREATE TABLE inside_fact AS SELECT body_val AS saved_val;
EXCEPTION WHEN ERROR THEN
  BEGIN
    DECLARE handler_val INT64 DEFAULT (SELECT MAX(seed_val) FROM handler_fact);
    CREATE TABLE caught_fact AS SELECT body_val, handler_val FROM columns_fact;
  END;
END;
SELECT body_val, handler_val FROM columns_fact`)
	checkVariableFlow(t, &g, "body_fact", "inside_fact", true)
	checkVariableFlow(t, &g, "body_fact", "caught_fact", false)
	checkVariableFlow(t, &g, "handler_fact", "caught_fact", true)
	checkVariableFlow(t, &g, "columns_fact", "caught_fact", true)
	checkVariableFlow(t, &g, "body_fact", "<Result>", false)
	checkVariableFlow(t, &g, "handler_fact", "<Result>", false)
	checkVariableFlow(t, &g, "columns_fact", "<Result>", true)
}

func checkVariableFlow(t *testing.T, g *Graph, from, to string, want bool) {
	t.Helper()
	if g.Notes.Unparsed != 0 || g.Notes.Cut != CutNone {
		t.Fatalf("incomplete lineage\n%s", dump(g))
	}

	src, dst := nodeIndex(g, from), nodeIndex(g, to)
	if src < 0 || dst < 0 {
		t.Fatalf("missing endpoint for %s -> %s\n%s", from, to, dump(g))
	}
	if reaches(g, src, dst) != want {
		t.Errorf("reachability %s -> %s: want %t\n%s", from, to, want, dump(g))
	}
}
