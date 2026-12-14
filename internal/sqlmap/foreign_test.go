package sqlmap

import (
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

// These cases come from the review of feat/ji-sqlmap: plans whose stages
// compute things the SQL text does not hold.

type steps = [][]string // kind, substeps...

func stagesPlan(names []string, stages []steps) *plan.Plan {
	var qp []*bigquery.ExplainQueryStage

	for i, s := range stages {
		st := &bigquery.ExplainQueryStage{Id: int64(i), Name: names[i]}
		for _, k := range s {
			st.Steps = append(st.Steps, &bigquery.ExplainQueryStep{Kind: k[0], Substeps: k[1:]})
		}

		qp = append(qp, st)
	}

	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: qp}}})
}

func mapLines(t *testing.T, sql string, p *plan.Plan) []string {
	t.Helper()

	m, err := Build(t.Context(), sql, p)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	return lines(sql, p, m)
}

const shk = "bigquery-public-data.samples.shakespeare"

// TestViewBody: a view's body runs in the plan (S01 reads the view's base
// table) but is not in the SQL: its SUM, GROUP BY and filter box nothing,
// while S00 still boxes the statement's own aggregation.
func TestViewBody(t *testing.T) {
	sql := "SELECT word, SUM(word_count) AS n FROM `" + shk + "` GROUP BY word UNION ALL SELECT word, n FROM `proj.ds.v`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Aggregate", "S01: Aggregate"}, []steps{
		{
			{"READ", "$1:word, $2:word_count", "FROM " + shk},
			{"AGGREGATE", "GROUP BY $10 := $1", "$11 := SUM($2)"},
			{"WRITE", "$10, $11", "TO __stage00_output"},
		},
		{
			{"READ", "$3:word, $4:word_count", "FROM proj.ds.base_table"},
			{"AGGREGATE", "GROUP BY $20 := $3", "$21 := SUM($4)"},
			{"FILTER", "greater($21, 100)"},
			{"SORT", "$20 ASC", "LIMIT 3"},
			{"WRITE", "$20, $21", "TO __stage01_output"},
		},
	}))

	for _, l := range got {
		if strings.HasPrefix(l, "S01 ") && l != "S01 -" {
			t.Errorf("view body boxed the statement: %s", l)
		}
	}

	if !containsLine(got, `S00 Aggregate "SUM(word_count)" @13`) {
		t.Errorf("control: S00 lost its own SUM: %q", got)
	}
}

// TestViewBodyThroughCTE: when the statement reads its columns through a
// CTE, references cannot name the table; the view body's values are
// still foreign and box nothing, in a stage that also reads the
// statement's own table.
func TestViewBodyThroughCTE(t *testing.T) {
	sql := "WITH c AS (SELECT word, word_count FROM `" + shk + "`) SELECT word, SUM(word_count) AS n FROM c GROUP BY word " +
		"UNION ALL SELECT word, n FROM `proj.ds.v`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Aggregate"}, []steps{{
		{"READ", "$1:word, $2:word_count", "FROM " + shk},
		{"READ", "$3:word, $4:word_count", "FROM proj.ds.base_table"},
		{"AGGREGATE", "GROUP BY $20 := $3", "$21 := SUM($4)"},
		{"WRITE", "$20, $21", "TO __stage00_output"},
	}}))

	for _, l := range got {
		if strings.Contains(l, "Aggregate") || strings.Contains(l, "GroupBy") {
			t.Errorf("the view body's aggregation boxed the statement's: %s", l)
		}
	}
}

// TestOtherTableSameColumn: a stage aggregating another table of the SQL
// with the same column names boxes nothing of this table's aggregation.
func TestOtherTableSameColumn(t *testing.T) {
	sql := "SELECT corpus, SUM(word_count) AS n FROM `" + shk + "` GROUP BY corpus UNION ALL SELECT corpus, word_count FROM `" + shk + "_dates`"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Aggregate"}, []steps{{
		{"READ", "$1:corpus, $2:word_count", "FROM " + shk + "_dates"},
		{"AGGREGATE", "GROUP BY $10 := $1", "$11 := SUM($2)"},
		{"WRITE", "$10, $11", "TO __stage00_output"},
	}}))

	for _, l := range got {
		if strings.Contains(l, "Aggregate") || strings.Contains(l, "GroupBy") {
			t.Errorf("another table's aggregation boxed: %s", l)
		}
	}
}

// TestSortColumns: a SORT whose key traces to another column than the one
// ORDER BY's boxes nothing; a SORT on that column boxes it, not weak.
func TestSortColumns(t *testing.T) {
	sql := "SELECT word, word_count FROM `" + shk + "` ORDER BY word_count DESC"
	sort := func(key string) []string {
		return mapLines(t, sql, stagesPlan([]string{"S00: Sort"}, []steps{{
			{"READ", "$1:word, $2:word_count, $3:corpus", "FROM " + shk},
			{"SORT", key + " DESC"},
			{"WRITE", "$1, $2", "TO __stage00_output"},
		}}))
	}

	for _, l := range sort("$3") {
		if strings.Contains(l, " Sort ") {
			t.Errorf("a sort on corpus boxed ORDER BY word_count: %s", l)
		}
	}

	if got := sort("$2"); !containsLine(got, `S00 Sort "ORDER BY word_count DESC" @72`) {
		t.Errorf("control: a sort on word_count = %q", got)
	}
}

// TestSymmetricSelfJoin: two READs of one table in one stage, each fitting
// both aliases of a self-join in one block, attribute nothing: no READ may
// take an alias the other could equally be (review P2-2).
func TestSymmetricSelfJoin(t *testing.T) {
	sql := "SELECT a.word, b.word FROM `" + shk + "` a JOIN `" + shk + "` b ON a.corpus = b.corpus"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:word, $2:corpus", "FROM " + shk},
		{"READ", "$10:word, $11:corpus", "FROM " + shk + "__1_"},
		{"JOIN", "$20 := $1, $21 := $10", "INNER HASH JOIN ALL  WITH ALL  ON $2 = $11"},
		{"WRITE", "$20, $21", "TO __stage00_output"},
	}}))

	for _, l := range got {
		if strings.Contains(l, " Table ") || strings.Contains(l, " Column ") {
			t.Errorf("an alias attributed without evidence: %s", l)
		}
	}

	if !containsLine(got, "S00 Join \"JOIN `"+shk+"` b ON a.corpus = b.corpus\" @72") {
		t.Errorf("control: the join itself = %q", got)
	}
}

func containsLine(lines []string, want string) bool {
	for _, l := range lines {
		if strings.TrimSuffix(l, " weak") == want {
			return true
		}
	}

	return false
}

// TestSortWindowOtherTableAndForeignColumns: a stage that reads alpha boxes no sort or window of the beta
// branch, and a sort or window on a foreign view's columns boxes none in
// the statement.
func TestSortWindowOtherTableAndForeignColumns(t *testing.T) {
	// S00 reads proj.ds.alpha only.
	sql := "SELECT a.x, 0 AS rn FROM proj.ds.alpha a\n" +
		"UNION ALL\n" +
		"(SELECT b.x, ROW_NUMBER() OVER (PARTITION BY b.x ORDER BY b.y) AS rn FROM proj.ds.beta b ORDER BY b.x)"
	got := mapLines(t, sql, stagesPlan([]string{"S00: AlphaOnly"}, []steps{{
		{"READ", "$1:x, $2:y", "FROM proj.ds.alpha"},
		{"SORT", "$1 ASC"},
		{"ANALYTIC_FUNCTION", "$10 := ROW_NUMBER() OVER (PARTITION BY $1 ORDER BY $2 ASC)"},
		{"WRITE", "$1, $10", "TO __stage00_output"},
	}}))
	for _, line := range got {
		if strings.Contains(line, "Window") || strings.Contains(line, "Sort") {
			t.Errorf("Alpha stage drew false-positive Window/Sort boxes on Beta query:\n  %v", got)
			break
		}
	}

	// A stage reads alpha and a view's base table, and sorts and windows
	// on the view's columns.
	sqlMixed := "SELECT a.x, ROW_NUMBER() OVER (PARTITION BY a.x ORDER BY a.y) FROM proj.ds.alpha a ORDER BY a.x"
	gotMixed := mapLines(t, sqlMixed, stagesPlan([]string{"S00: MixedView"}, []steps{{
		{"READ", "$1:x", "FROM proj.ds.alpha"},
		{"READ", "$2:secret_col, $3:secret_ts", "FROM proj.ds.hidden_view_base"},
		{"SORT", "$2 ASC"},
		{"ANALYTIC_FUNCTION", "$10 := ROW_NUMBER() OVER (PARTITION BY $2 ORDER BY $3 ASC)"},
		{"WRITE", "$1, $10", "TO __stage00_output"},
	}}))
	for _, line := range gotMixed {
		if strings.Contains(line, "Window") || strings.Contains(line, "Sort") {
			t.Fatalf("Foreign view columns ($2, $3) degraded to weak match and drew false-positive boxes on user SQL:\n  %v", gotMixed)
		}
	}
}
