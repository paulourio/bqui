package sqlmap

import (
	"strings"
	"testing"
)

// Round 2 of the review: joins and functions in a view's body, or over
// another table, box nothing of the statement's own.

const shkDates = shk + "_dates"

func noBoxIn(t *testing.T, got []string, stage, kind string) {
	t.Helper()

	for _, l := range got {
		if strings.HasPrefix(l, stage+" ") && l != stage+" -" && (kind == "" || strings.Contains(l, " "+kind+" ")) {
			t.Errorf("false box: %s", l)
		}
	}
}

// TestViewJoin: a view's body joins its base tables on the same column
// pair as the statement's JOIN; only the statement's own stage boxes it.
func TestViewJoin(t *testing.T) {
	sql := "SELECT a.word FROM `" + shk + "` a JOIN `" + shkDates + "` d ON a.corpus = d.corpus UNION ALL SELECT word FROM `proj.ds.v`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Input", "S01: Join+"}, []steps{
		{
			{"READ", "$1:word, $2:corpus", "FROM " + shk},
			{"READ", "$3:corpus", "FROM " + shkDates},
			{"JOIN", "$10 := $1", "INNER HASH JOIN EACH  WITH ALL  ON $2 = $3"},
			{"WRITE", "$10", "TO __stage00_output"},
		},
		{
			{"READ", "$21:word, $22:corpus", "FROM proj.ds.base_a"},
			{"READ", "$23:corpus", "FROM proj.ds.base_b"},
			{"JOIN", "$30 := $21", "INNER HASH JOIN EACH  WITH ALL  ON $22 = $23"},
			{"WRITE", "$30", "TO __stage01_output"},
		},
	}))

	noBoxIn(t, got, "S01", "")

	if !strings.Contains(strings.Join(got, "\n"), "S00 Join") {
		t.Errorf("control: the statement's own join = %q", got)
	}
}

// TestViewCrossJoinMixed: a view's CROSS JOIN, in a plan whose other
// stage reads the statement's table, boxes nothing.
func TestViewCrossJoinMixed(t *testing.T) {
	sql := "SELECT a.word FROM `" + shk + "` a CROSS JOIN `" + shkDates + "` d UNION ALL SELECT word FROM `proj.ds.v`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Input", "S01: Join+"}, []steps{
		{
			{"READ", "$1:word", "FROM " + shk},
			{"WRITE", "$1", "TO __stage00_output"},
		},
		{
			{"READ", "$21:word", "FROM proj.ds.base_a"},
			{"READ", "$23:corpus", "FROM proj.ds.base_b"},
			{"JOIN", "$30 := $21", "CROSS EACH WITH ALL"},
			{"WRITE", "$30", "TO __stage01_output"},
		},
	}))

	noBoxIn(t, got, "S01", "")
}

// TestViewCompute: a view's body computes UPPER over its base table; the
// statement's UPPER is boxed only by the statement's own stage.
func TestViewCompute(t *testing.T) {
	sql := "SELECT UPPER(word) AS w FROM `" + shk + "` UNION ALL SELECT w FROM `proj.ds.v`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Input", "S01: Input"}, []steps{
		{
			{"READ", "$1:word", "FROM " + shk},
			{"COMPUTE", "$10 := UPPER($1)"},
			{"WRITE", "$10", "TO __stage00_output"},
		},
		{
			{"READ", "$2:word", "FROM proj.ds.base_a"},
			{"COMPUTE", "$20 := UPPER($2)"},
			{"WRITE", "$20", "TO __stage01_output"},
		},
	}))

	noBoxIn(t, got, "S01", "Function")

	if !strings.Contains(strings.Join(got, "\n"), `S00 Function "UPPER(word)"`) {
		t.Errorf("control: the statement's own UPPER = %q", got)
	}
}

// TestComputeOtherTable: UPPER over another table of the statement does
// not box the UPPER of this one.
func TestComputeOtherTable(t *testing.T) {
	sql := "SELECT UPPER(word) AS w FROM `" + shk + "` UNION ALL SELECT word FROM `" + shkDates + "`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Input"}, []steps{{
		{"READ", "$2:word", "FROM " + shkDates},
		{"COMPUTE", "$20 := UPPER($2)"},
		{"WRITE", "$20", "TO __stage00_output"},
	}}))

	noBoxIn(t, got, "S00", "Function")
}

// TestViewComputeThroughCTE: when the statement reads its column through a
// CTE, references cannot name the table, and the view body's UPPER is
// told apart by its foreign column alone.
func TestViewComputeThroughCTE(t *testing.T) {
	sql := "WITH c AS (SELECT word FROM `" + shk + "`) SELECT UPPER(word) AS w FROM c UNION ALL SELECT w FROM `proj.ds.v`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Input", "S01: Input"}, []steps{
		{
			{"READ", "$1:word", "FROM " + shk},
			{"WRITE", "$1", "TO __stage00_output"},
		},
		{
			{"READ", "$2:word", "FROM proj.ds.base_a"},
			{"COMPUTE", "$20 := UPPER($2)"},
			{"WRITE", "$20", "TO __stage01_output"},
		},
	}))

	noBoxIn(t, got, "S01", "Function")
}
