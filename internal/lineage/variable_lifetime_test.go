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

func TestVariableScopeAndDropEdges(t *testing.T) {
	t.Run("begin exception shadow preserves outer", func(t *testing.T) {
		g := buildSQL(t, `DECLARE x INT64 DEFAULT (SELECT MAX(id) FROM outer_tbl);
BEGIN
  DECLARE x INT64 DEFAULT (SELECT MAX(id) FROM inner_tbl);
  SELECT x;
EXCEPTION WHEN ERROR THEN
  SELECT x;
END;
SELECT x;`)
		checkVariableFlow(t, &g, "outer_tbl", "<Result>", true)
		checkVariableFlow(t, &g, "inner_tbl", "<Result>", false)
	})

	t.Run("for loop shadows and restores outer", func(t *testing.T) {
		g := buildSQL(t, `DECLARE r INT64 DEFAULT (SELECT MAX(id) FROM outer_tbl);
FOR r IN (SELECT id FROM loop_tbl) DO
  INSERT INTO log_tbl VALUES (r.id);
END FOR;
SELECT r;`)
		checkVariableFlow(t, &g, "outer_tbl", "log_tbl", false)
		checkVariableFlow(t, &g, "loop_tbl", "log_tbl", true)
		checkVariableFlow(t, &g, "outer_tbl", "<Result>", true)
		checkVariableFlow(t, &g, "loop_tbl", "<Result>", false)
	})

	t.Run("conditional drop temp table", func(t *testing.T) {
		gKeep := buildSQL(t, `CREATE TEMP TABLE stage AS SELECT id FROM raw_tbl;
IF TRUE THEN
  DROP TABLE stage;
END IF;
SELECT id FROM stage;`)
		if d := dump(&gKeep); !strings.Contains(d, "temp stage -> 4 · SELECT") {
			t.Errorf("one-sided IF DROP TABLE should keep temp stage:\n%s", d)
		}

		gDrop := buildSQL(t, `CREATE TEMP TABLE stage AS SELECT id FROM raw_tbl;
IF TRUE THEN
  DROP TABLE stage;
ELSE
  DROP TABLE stage;
END IF;
SELECT id FROM stage;`)
		if d := dump(&gDrop); strings.Contains(d, "temp stage -> 5 · SELECT") {
			t.Errorf("all-branch DROP TABLE should expire temp stage:\n%s", d)
		}
	})
}

// TestBlockDeclareAndLoopVariableScope: a DECLARE inside BEGIN … END shadows an outer variable only
// until END, and a FOR loop's variable ends at END FOR.
func TestBlockDeclareAndLoopVariableScope(t *testing.T) {
	// The outer x is traced again after END.
	g1 := buildSQL(t, "DECLARE x INT64 DEFAULT (SELECT MAX(id) FROM outer_tbl);\n"+
		"BEGIN\n  DECLARE x INT64 DEFAULT 0;\nEND;\n"+
		"SELECT id FROM dst WHERE id = x;")
	d1 := dump(&g1)
	if !strings.Contains(d1, "x -> 4 · SELECT") {
		t.Errorf("BEGIN...END inner DECLARE x wiped outer traced variable x after END:\n%s", d1)
	}

	// r is no variable after END FOR.
	g2 := buildSQL(t, "FOR r IN (SELECT id FROM src_tbl) DO\n"+
		"  INSERT INTO log_tbl VALUES (r.id);\n"+
		"END FOR;\n"+
		"SELECT r FROM unrelated_tbl;")
	d2 := dump(&g2)
	if strings.Contains(d2, "r -> 3 · SELECT") {
		t.Fatalf("FOR loop variable r leaked past END FOR into unrelated SELECT:\n%s", d2)
	}
}
