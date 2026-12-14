package sqlmap

import (
	"slices"
	"strings"
	"testing"
)

// hasBox reports a mapped line of stage and kind whose text is text.
func hasBox(got []string, stage, kind, text string) bool {
	return slices.ContainsFunc(got, func(l string) bool {
		return strings.HasPrefix(l, stage+" "+kind+" "+`"`+text+`"`)
	})
}

// TestPipeWriteTarget: |> INSERT INTO and |> CREATE TABLE name the
// statement's target, which the WRITE step boxes; it is no source and
// no column.
func TestPipeWriteTarget(t *testing.T) {
	for _, c := range []struct{ sql, target, word string }{
		{"FROM proj.ds.my_view |> INSERT INTO proj.ds.audit_log", "proj.ds.audit_log", "INSERT"},
		{"FROM proj.ds.src |> CREATE TABLE proj.ds.out_tbl", "proj.ds.out_tbl", "CREATE"},
	} {
		d, err := Index(c.sql)
		if err != nil {
			t.Fatal(err)
		}

		if got := strings.Join(d.Target.Path, "."); got != c.target {
			t.Errorf("%s: Target = %q, want %q", c.word, got, c.target)
		}

		if len(d.Sources) != 1 {
			t.Errorf("%s: sources = %+v, want only the FROM table", c.word, d.Sources)
		}

		for _, r := range d.Refs {
			t.Errorf("%s: the target read as column %q", c.word, r.Path())
		}

		got := mapLines(t, c.sql, stagesPlan([]string{"S00: Input", "S01: Write"}, []steps{
			{{"READ", "$1", "FROM " + strings.Join(d.Sources[0].Path, ".")}, {"WRITE", "$1", "TO __stage00_output"}},
			{{"READ", "$1", "FROM __stage00_output"}, {"WRITE", "$1", "TO " + c.target}},
		}))

		if !hasBox(got, "S01", "Target", c.target) {
			t.Errorf("%s: the WRITE does not box the target: %q", c.word, got)
		}
	}
}

// TestCrossJoinOtherBranch: a stage reading one UNION operand does not
// box the other operand's CROSS JOIN; the operand's own CROSS JOIN is
// boxed (control).
func TestCrossJoinOtherBranch(t *testing.T) {
	sql := "SELECT a.word FROM proj.ds.alpha1 a CROSS JOIN proj.ds.alpha2 b\n" +
		"UNION ALL\n" +
		"SELECT c.word FROM proj.ds.beta1 c JOIN proj.ds.beta2 d ON c.x < d.y"
	got := mapLines(t, sql, stagesPlan([]string{"S01: Branch2"}, []steps{{
		{"READ", "$1:word, $2:x", "FROM proj.ds.beta1"},
		{"READ", "$10:y", "FROM proj.ds.beta2"},
		{"JOIN", "$20 := $1, $21 := $2, $22 := $10", "CROSS ALL  WITH ALL"},
		{"FILTER", "less($21, $22)"},
		{"WRITE", "$20", "TO __stage01_output"},
	}}))

	noBoxIn(t, got, "S01", "Join")

	control := mapLines(t, sql, stagesPlan([]string{"S00: Branch1"}, []steps{{
		{"READ", "$1:word", "FROM proj.ds.alpha1"},
		{"READ", "$10:word", "FROM proj.ds.alpha2"},
		{"JOIN", "$20 := $1", "CROSS ALL  WITH ALL"},
		{"WRITE", "$20", "TO __stage00_output"},
	}}))

	if !hasBox(control, "S00", "Join", "CROSS JOIN proj.ds.alpha2 b") {
		t.Errorf("control: branch 1's own CROSS JOIN = %q", control)
	}
}

// TestLimitOtherBranch: a LIMIT a view's body adds does not box the
// LIMIT of another UNION operand; the operand's own LIMIT is boxed
// (control).
func TestLimitOtherBranch(t *testing.T) {
	sql := "(SELECT a.word FROM proj.ds.alpha a LIMIT 10)\n" +
		"UNION ALL\n" +
		"SELECT b.word FROM proj.ds.beta b JOIN proj.ds.some_view v ON b.id = v.id"
	got := mapLines(t, sql, stagesPlan([]string{"S01: Branch2"}, []steps{{
		{"READ", "$1:id, $2:word", "FROM proj.ds.beta"},
		{"READ", "$10:id", "FROM proj.ds.hidden_view_base"},
		{"LIMIT", "LIMIT 10"},
		{"WRITE", "$2", "TO __stage01_output"},
	}}))

	noBoxIn(t, got, "S01", "Limit")

	control := mapLines(t, sql, stagesPlan([]string{"S00: Branch1"}, []steps{{
		{"READ", "$1:word", "FROM proj.ds.alpha"},
		{"LIMIT", "LIMIT 10"},
		{"WRITE", "$1", "TO __stage00_output"},
	}}))

	if !hasBox(control, "S00", "Limit", "LIMIT 10") {
		t.Errorf("control: branch 1's own LIMIT = %q", control)
	}
}

// TestLambdaBody: a lambda's body is walked, so the CAST inside it is a
// candidate and the stage's INT64 cast no longer boxes the STRING one;
// the lambda's argument is no column.
func TestLambdaBody(t *testing.T) {
	sql := "SELECT SAFE_CAST(corpus_date AS STRING), ARRAY_TRANSFORM([1], x -> SAFE_CAST(corpus_date AS INT64)) FROM `" + shk + "`"

	d, err := Index(sql)
	if err != nil {
		t.Fatal(err)
	}

	cols := 0

	for _, r := range d.Refs {
		switch r.Path() {
		case "x":
			t.Errorf("the lambda's argument read as a column")
		case "corpus_date":
			cols++
		}
	}

	if cols != 2 {
		t.Errorf("corpus_date references = %d, want 2 (one in the lambda)", cols)
	}

	got := mapLines(t, sql, stagesPlan([]string{"S00: LambdaIntCast"}, []steps{{
		{"READ", "$1:corpus_date", "FROM " + shk},
		{"COMPUTE", "$10 := SAFE_EXPR(CAST($1 AS INT64))"},
		{"WRITE", "$10", "TO __stage00_output"},
	}}))

	if hasBox(got, "S00", "Function", "SAFE_CAST(corpus_date AS STRING)") {
		t.Errorf("the INT64 cast boxes the STRING one: %q", got)
	}
}

// TestDottedAlias: ORDER BY `t.word_count` sorts by the item of that
// name (t.word), so a SORT on the column t.word_count is not boxed; a
// sort by the item is (control).
func TestDottedAlias(t *testing.T) {
	sql := "SELECT t.word AS `t.word_count`, t.word_count FROM `" + shk + "` AS t ORDER BY `t.word_count` DESC"
	read := []string{"READ", "$1:word, $2:word_count", "FROM " + shk}
	write := []string{"WRITE", "$1, $2", "TO __stage00_output"}

	got := mapLines(t, sql, stagesPlan([]string{"S00: Sort"}, []steps{{read, {"SORT", "$2 DESC"}, write}}))
	noBoxIn(t, got, "S00", "Sort")

	control := mapLines(t, sql, stagesPlan([]string{"S00: Sort"}, []steps{{read, {"SORT", "$1 DESC"}, write}}))
	if !hasBox(control, "S00", "Sort", "ORDER BY `t.word_count` DESC") {
		t.Errorf("control: the sort by the item = %q", control)
	}
}

// pipeBranch is a plan stage that reads tables t1 and t2, joins them
// with a CROSS JOIN, maybe limits, and writes its output.
func pipeBranch(t1, t2, limit string) steps {
	s := steps{
		{"READ", "$1:word, $2:x", "FROM " + t1},
		{"READ", "$3:y", "FROM " + t2},
		{"JOIN", "$20 := $1", "CROSS ALL  WITH ALL"},
	}
	if limit != "" {
		s = append(s, []string{"LIMIT", limit})
	}

	return append(s, []string{"WRITE", "$20", "TO __stage00_output"})
}

// TestPipeSetOperationBranches: in FROM … |> UNION ALL (FROM …), the
// pipe input and each parenthesized operand are branches of one set
// operation. A stage reading one branch boxes its own CROSS JOIN and
// LIMIT and never another branch's, in both directions and for
// INTERSECT and EXCEPT too.
func TestPipeSetOperationBranches(t *testing.T) {
	const (
		in    = "FROM proj.ds.alpha1 a CROSS JOIN proj.ds.alpha2 b |> SELECT a.word |> LIMIT 10\n"
		other = "(FROM proj.ds.beta1 c JOIN proj.ds.beta2 d ON c.x = d.y |> SELECT c.word)"
		cross = "(FROM proj.ds.gamma1 e CROSS JOIN proj.ds.gamma2 f |> SELECT e.word |> LIMIT 10)"
	)

	for _, op := range []string{"UNION ALL", "INTERSECT DISTINCT", "EXCEPT DISTINCT"} {
		sql := in + "|> " + op + " " + other + ", " + cross
		stage := func(t1, t2 string) []string {
			return mapLines(t, sql, stagesPlan([]string{"S00: Branch"}, []steps{pipeBranch(t1, t2, "LIMIT 10")}))
		}

		alpha := stage("proj.ds.alpha1", "proj.ds.alpha2")
		if !hasBox(alpha, "S00", "Join", "CROSS JOIN proj.ds.alpha2 b") {
			t.Errorf("%s: the input's own CROSS JOIN = %q", op, alpha)
		}

		if !slices.Contains(alpha, `S00 Limit "LIMIT 10" @70 weak`) {
			t.Errorf("%s: the input's own LIMIT = %q", op, alpha)
		}

		beta := stage("proj.ds.beta1", "proj.ds.beta2")
		noBoxIn(t, beta, "S00", "Join")
		noBoxIn(t, beta, "S00", "Limit")

		gamma := stage("proj.ds.gamma1", "proj.ds.gamma2")
		if !hasBox(gamma, "S00", "Join", "CROSS JOIN proj.ds.gamma2 f") {
			t.Errorf("%s: the operand's own CROSS JOIN = %q", op, gamma)
		}

		limits := 0

		for _, l := range gamma {
			if !strings.Contains(l, " Limit ") {
				continue
			}

			limits++

			if strings.Contains(l, "@70") {
				t.Errorf("%s: an operand's stage boxes the input's LIMIT: %s", op, l)
			}
		}

		if limits != 1 {
			t.Errorf("%s: the operand's own |> LIMIT = %q", op, gamma)
		}
	}
}

// TestPipeSetOperationAfterSteps: a pipe set operation's input is every
// step before it, so a second |> UNION ALL takes the first one's operand
// into its input; a CROSS JOIN after the set operation reads the union
// and belongs to no branch.
func TestPipeSetOperationAfterSteps(t *testing.T) {
	sql := "FROM proj.ds.alpha1 a CROSS JOIN proj.ds.alpha2 b |> SELECT a.word\n" +
		"|> UNION ALL (FROM proj.ds.beta1 c CROSS JOIN proj.ds.beta2 d |> SELECT c.word)\n" +
		"|> UNION ALL (FROM proj.ds.gamma1 e JOIN proj.ds.gamma2 f ON e.x = f.y |> SELECT e.word)"

	beta := mapLines(t, sql, stagesPlan([]string{"S00: Branch"}, []steps{pipeBranch("proj.ds.beta1", "proj.ds.beta2", "")}))
	if !hasBox(beta, "S00", "Join", "CROSS JOIN proj.ds.beta2 d") {
		t.Errorf("the first operand's own CROSS JOIN = %q", beta)
	}

	gamma := mapLines(t, sql, stagesPlan([]string{"S00: Branch"}, []steps{pipeBranch("proj.ds.gamma1", "proj.ds.gamma2", "")}))
	noBoxIn(t, gamma, "S00", "Join")
}

// TestPipeRecursiveUnionBranches: |> RECURSIVE UNION ALL (…) is a set
// operation too; the base's CROSS JOIN is not the recursive term's.
func TestPipeRecursiveUnionBranches(t *testing.T) {
	sql := "WITH RECURSIVE r AS (SELECT 1 AS n)\n" +
		"FROM proj.ds.alpha1 a CROSS JOIN proj.ds.alpha2 b |> SELECT a.word\n" +
		"|> RECURSIVE UNION ALL (FROM proj.ds.beta1 c JOIN proj.ds.beta2 d ON c.x = d.y |> SELECT c.word) AS r2"

	beta := mapLines(t, sql, stagesPlan([]string{"S00: Branch"}, []steps{pipeBranch("proj.ds.beta1", "proj.ds.beta2", "")}))
	noBoxIn(t, beta, "S00", "Join")

	alpha := mapLines(t, sql, stagesPlan([]string{"S00: Branch"}, []steps{pipeBranch("proj.ds.alpha1", "proj.ds.alpha2", "")}))
	if !hasBox(alpha, "S00", "Join", "CROSS JOIN proj.ds.alpha2 b") {
		t.Errorf("control: the base's own CROSS JOIN = %q", alpha)
	}
}

// TestFilterEscapedStringOtherBranch: a filter on 'a\nb' boxes the branch that has that literal,
// not the branch with 'anb'.
func TestFilterEscapedStringOtherBranch(t *testing.T) {
	sql := "SELECT word FROM `" + shk + "` WHERE corpus = 'anb'\n" +
		"UNION ALL\n" +
		"SELECT word FROM `" + shk + "` WHERE corpus = 'a\\nb'"

	// S01 runs branch 2 ('a\nb').
	got := mapLines(t, sql, stagesPlan([]string{"S01: Branch2"}, []steps{{
		{"READ", "$1:word, $2:corpus", "FROM " + shk, "WHERE equal($2, 'a\\nb')"},
		{"WRITE", "$1", "TO __stage01_output"},
	}}))

	for _, line := range got {
		if strings.Contains(line, `"corpus = 'anb'"`) || strings.Contains(line, "@7") || strings.Contains(line, "@17") {
			t.Fatalf("Stage S01 (executing WHERE corpus = 'a\\nb' in branch 2) drew false-positive boxes on branch 1 ('anb'):\n  %v", got)
		}
	}
}
