package sqlmap

import (
	"strings"
	"testing"
)

func TestBug_S1_5_ScanStringEscapeFalsePositiveWrongBranch(t *testing.T) {
	sql := "SELECT word FROM `" + shk + "` WHERE corpus = 'anb'\n" +
		"UNION ALL\n" +
		"SELECT word FROM `" + shk + "` WHERE corpus = 'a\\nb'"

	// Stage S01 executes branch 2 ('a\nb'), NOT branch 1 ('anb').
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

func TestBug_S1_6_SortAndWindowFalsePositiveAcrossTablesAndForeignViews(t *testing.T) {
	// Part A: Stage S00 reads proj.ds.alpha only, but draws strong KWindow and KSort boxes on proj.ds.beta's SQL.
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

	// Part B: Mixed stage reads proj.ds.alpha and foreign hidden_view_base, sorting/windowing on foreign columns.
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

func TestBug_S1_7_UnnestNonPathSingleRefFalsePositiveColumnBox(t *testing.T) {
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

func TestBug_S1_8_NormNumberOctalFalsePositiveAndTimestampOverflow(t *testing.T) {
	// In GoogleSQL, 010 is decimal 10 (GoogleSQL has no octal literals).
	sql := "SELECT word FROM `" + shk + "` WHERE word_count = 010"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Filter8"}, []steps{{
		{"READ", "$1:word, $2:word_count", "FROM " + shk},
		{"FILTER", "equal($2, 8)"},
		{"WRITE", "$1", "TO __stage00_output"},
	}}))
	for _, line := range got {
		if strings.Contains(line, `"word_count = 010"`) {
			t.Errorf("FILTER equal($2, 8) drew false-positive box on decimal literal 010 (10):\n  %v", got)
		}
	}

	if ep := epochOf("9999-12-31 23:59:59"); ep != "253402300799" {
		t.Fatalf("epochOf(\"9999-12-31 23:59:59\") overflowed int64 UnixNano: got %q, want \"253402300799\"", ep)
	}
}
