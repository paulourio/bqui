package app

import (
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
)

func TestCollapseSQL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		sql  string
		n    int
		want string
	}{
		{
			name: "multiline paren expression",
			sql:  "(\n  SELECT MAX(dt)\n  FROM analytics.orders\n)",
			n:    200,
			want: "(SELECT MAX(dt) FROM analytics.orders)",
		},
		{
			name: "parenthesized union",
			sql:  "(\n  SELECT id FROM a\n)\nUNION ALL\n(\n  SELECT id FROM b\n)",
			n:    200,
			want: "(SELECT id FROM a) UNION ALL (SELECT id FROM b)",
		},
		{
			name: "multiline with cte",
			sql:  "WITH\n  cte AS (\n    SELECT 1\n  )\nSELECT * FROM cte",
			n:    200,
			want: "WITH cte AS (SELECT 1) SELECT * FROM cte",
		},
		{
			name: "leading block and line comments skipped",
			sql:  "/*\n * step 4\n */\n-- load table\n# hash comment\nSELECT 1",
			n:    200,
			want: "SELECT 1",
		},
		{
			name: "inline comment inside paren expression",
			sql:  "(\n  -- latest date\n  SELECT MAX(dt)\n  FROM t\n)",
			n:    200,
			want: "(SELECT MAX(dt) FROM t)",
		},
		{
			name: "comment tokens inside string literals preserved",
			sql:  "SELECT '-- not a comment', /* strip */ \"/* keep */\", `#keep`\nFROM t",
			n:    200,
			want: "SELECT '-- not a comment', \"/* keep */\", `#keep` FROM t",
		},
		{
			name: "triple quoted multiline string flattened",
			sql:  "SELECT '''line1\nline2''' AS s",
			n:    200,
			want: "SELECT '''line1 line2''' AS s",
		},
		{
			name: "escaped quote inside string",
			sql:  `SELECT 'it\'s -- ok' AS s`,
			n:    200,
			want: `SELECT 'it\'s -- ok' AS s`,
		},
		{
			name: "comment only falls back to collapsed comment",
			sql:  "  -- only a comment\n  -- second line\n",
			n:    200,
			want: "-- only a comment -- second line",
		},
		{
			name: "blank and empty",
			sql:  "  \n\t  ",
			n:    200,
			want: "",
		},
		{
			name: "cut at rune boundary without trailing space",
			sql:  "SELECT éééé",
			n:    9,
			want: "SELECT é…",
		},
		{
			name: "cut avoids trailing space before ellipsis",
			sql:  "SELECT abc",
			n:    7,
			want: "SELECT…",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := collapseSQL(tc.sql, tc.n); got != tc.want {
				t.Errorf("collapseSQL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCollapseSQLBounds(t *testing.T) {
	t.Parallel()

	// Exact bound and control just under/over statementLabelBytes.
	for _, n := range []int{statementLabelBytes - 1, statementLabelBytes, statementLabelBytes + 1} {
		sql := strings.Repeat("a", n)
		got := collapseSQL(sql, statementLabelBytes)
		wantCut := n > statementLabelBytes

		if strings.HasSuffix(got, "…") != wantCut {
			t.Errorf("len %d: got %q (cut %v, want %v)", n, got, strings.HasSuffix(got, "…"), wantCut)
		}
	}

	// Past MaxStatementTextBytes: stops at the bound cleanly.
	huge := strings.Repeat("-- comment\n", 100) + "SELECT " + strings.Repeat("x", MaxStatementTextBytes+1024)
	got := collapseSQL(huge, statementLabelBytes)

	if len(got) != statementLabelBytes+len("…") || !strings.HasPrefix(got, "SELECT ") || !strings.HasSuffix(got, "…") {
		t.Errorf("huge input: len %d, prefix %q", len(got), got[:min(len(got), 20)])
	}
}

func TestSemanticLabelsFromSQL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		sql  string
		want string
	}{
		{"CREATE TABLE `project.dataset.foo` AS SELECT 1", "CREATE foo"},
		{"CREATE OR REPLACE TABLE `project.dataset.foo` AS\nSELECT 1", "CREATE foo"},
		{"CREATE TABLE IF NOT EXISTS `p`.`d`.`foo` (x INT64)", "CREATE foo"},
		{"CREATE TABLE my-proj-123.dataset.foo AS SELECT 1", "CREATE foo"},
		{"CREATE OR REPLACE TEMP TABLE staging_users AS\nWITH a AS (SELECT 1) SELECT * FROM a", "CREATE TEMP staging_users"},
		{"CREATE TEMPORARY TABLE IF NOT EXISTS tmp_x (id INT64)", "CREATE TEMP tmp_x"},
		{"CREATE OR REPLACE VIEW `p.d.v_active` AS SELECT 1", "CREATE VIEW v_active"},
		{"CREATE MATERIALIZED VIEW p.d.mv_sales AS SELECT 1", "CREATE MV mv_sales"},
		{"CREATE SNAPSHOT TABLE p.d.snap_orders CLONE p.d.orders", "CREATE SNAPSHOT snap_orders"},
		{"CREATE EXTERNAL TABLE p.d.ext_logs OPTIONS(format='JSON')", "CREATE EXTERNAL ext_logs"},
		{"CREATE SCHEMA IF NOT EXISTS `p.analytics`", "CREATE SCHEMA analytics"},
		{"CREATE TEMP FUNCTION add_one(x INT64) AS (x + 1)", "CREATE TEMP FN add_one"},
		{"CREATE OR REPLACE TABLE FUNCTION p.d.active_rows() AS SELECT 1", "CREATE FN active_rows"},
		{"CREATE OR REPLACE PROCEDURE p.d.run_etl() BEGIN SELECT 1; END", "CREATE PROC run_etl"},
		{"CREATE MODEL p.d.churn_model OPTIONS(model_type='logistic_reg')", "CREATE MODEL churn_model"},
		{"CREATE SEARCH INDEX idx_logs ON p.d.logs(ALL COLUMNS)", "CREATE INDEX idx_logs"},
		{"CREATE ROW ACCESS POLICY pol_us ON p.d.orders GRANT TO ('group:us')", "CREATE POLICY pol_us"},
		{"DROP TABLE IF EXISTS `p.d.foo`", "DROP foo"},
		{"DROP TEMP TABLE staging_users", "DROP staging_users"},
		{"DROP VIEW IF EXISTS p.d.v_active", "DROP VIEW v_active"},
		{"ALTER TABLE `p.d.foo` ADD COLUMN c STRING", "ALTER foo"},
		{"UNDROP SCHEMA IF NOT EXISTS p.analytics", "UNDROP SCHEMA analytics"},
		{"TRUNCATE TABLE `p.d.foo`", "TRUNCATE foo"},
		{"INSERT INTO `p.d.daily_kpi` (dt, n) SELECT CURRENT_DATE(), 1", "INSERT daily_kpi"},
		{"INSERT `p.d.daily_kpi` VALUES (1)", "INSERT daily_kpi"},
		{"MERGE INTO `p.d.orders` AS t USING src AS s ON t.id = s.id WHEN MATCHED THEN DELETE", "MERGE orders"},
		{"UPDATE `p.d.orders` SET status = 'done' WHERE TRUE", "UPDATE orders"},
		{"DELETE FROM `p.d.orders` WHERE dt < '2026-01-01'", "DELETE orders"},
		{"DELETE `p.d.orders` WHERE TRUE", "DELETE orders"},
		{"LOAD DATA OVERWRITE `p.d.raw_events` FROM FILES(uris=['gs://b/f'])", "LOAD raw_events"},
		{"LOAD DATA INTO p.d.raw_events FROM FILES(uris=['gs://b/f'])", "LOAD raw_events"},
		{"CALL `p.d.refresh_metrics`(CURRENT_DATE())", "CALL refresh_metrics"},
		// Leading comment before DDL still extracts the semantic label.
		{"/* build staging */\nCREATE OR REPLACE TABLE `p.d.foo` AS SELECT 1", "CREATE foo"},
		// Plain queries fall back to collapsed SQL.
		{"SELECT 1 AS a", "SELECT 1 AS a"},
		{"WITH\n  a AS (SELECT 1)\nSELECT * FROM a", "WITH a AS (SELECT 1) SELECT * FROM a"},
		{"(\n  SELECT 1\n) UNION ALL (\n  SELECT 2\n)", "(SELECT 1) UNION ALL (SELECT 2)"},
	}

	for _, tc := range cases {
		st := Statement{Number: 1, Text: tc.sql}
		if got := st.Label(); got != "1  "+tc.want {
			t.Errorf("sql %q:\n  got  %q\n  want %q", tc.sql, got, "1  "+tc.want)
		}
	}
}

func TestSemanticLabelsFromMetadata(t *testing.T) {
	t.Parallel()

	child := listChild("c1", "DONE", "", frame(1, 1, 2, 10, "", "CREATE OR REPLACE TABLE `proj.ds.foo` AS\nSELECT 1"))
	child.Statistics.Query.StatementType = "CREATE_TABLE_AS_SELECT"
	child.Statistics.Query.DdlTargetTable = &bigquery.TableReference{ProjectId: "proj", DatasetId: "ds", TableId: "foo"}

	st := StatementFromList(child)
	st.Number = 1

	if st.Target != "foo" || st.TargetTemp {
		t.Fatalf("metadata target: %q temp %v", st.Target, st.TargetTemp)
	}

	if got := st.Label(); got != "1  CREATE foo" {
		t.Errorf("table label %q, want %q", got, "1  CREATE foo")
	}

	// Temporary table in BigQuery's hidden _script dataset.
	child.Statistics.Query.DdlTargetTable.DatasetId = "_script123"
	child.Statistics.Query.DdlTargetTable.TableId = "staging_users"
	st = StatementFromList(child)
	st.Number = 2

	if !st.TargetTemp || st.Label() != "2  CREATE TEMP staging_users" {
		t.Errorf("temp table: temp=%v label=%q", st.TargetTemp, st.Label())
	}

	// Rename uses DdlDestinationTable.
	child.Statistics.Query.StatementType = "ALTER_TABLE"
	child.Statistics.Query.DdlDestinationTable = &bigquery.TableReference{ProjectId: "proj", DatasetId: "ds", TableId: "bar"}
	st = StatementFromList(child)
	st.Number = 3

	if got := st.Label(); got != "3  ALTER bar" {
		t.Errorf("rename label %q, want %q", got, "3  ALTER bar")
	}
}

func TestExpressionContextLabels(t *testing.T) {
	t.Parallel()

	script := strings.Join([]string{
		"SET max_dt = (",
		"  SELECT MAX(dt) FROM analytics.orders",
		");",
		"SET (a, b) = (",
		"  SELECT AS STRUCT 1, 2",
		");",
		"SET @@query_label = (",
		"  SELECT 'nightly'",
		");",
		"DECLARE rows ARRAY<STRUCT<id INT64, name STRING>> DEFAULT (",
		"  SELECT ARRAY_AGG(STRUCT(id, name)) FROM t",
		");",
		"DECLARE x, y INT64 DEFAULT (",
		"  SELECT 1",
		");",
		"IF (",
		"  SELECT COUNT(*) FROM t",
		") > 0 THEN",
		"  SELECT 1;",
		"ELSEIF (",
		"  SELECT EXISTS(SELECT 1 FROM t)",
		") THEN",
		"  SELECT 2;",
		"END IF;",
		"WHILE (",
		"  SELECT remaining > 0 FROM state",
		") DO",
		"  SELECT 3;",
		"END WHILE;",
		"FOR r IN (SELECT n FROM UNNEST([1, 2]) AS n) DO",
		"  SELECT r.n;",
		"END FOR;",
		"FOR item IN (",
		"  SELECT id FROM items",
		") DO",
		"  SELECT item.id;",
		"END FOR;",
		"EXECUTE IMMEDIATE (",
		"  SELECT 'SELECT 1'",
		");",
		"RAISE USING MESSAGE = (",
		"  SELECT 'boom'",
		");",
	}, "\n")

	stmtAt := func(num int, needle, text string) Statement {
		off := strings.Index(script, needle)
		if off < 0 {
			t.Fatalf("needle %q not found", needle)
		}

		// Point at the start of text inside needle.
		delta := strings.Index(needle, text)
		if delta < 0 {
			t.Fatalf("text %q not in needle %q", text, needle)
		}

		pos := googleSQLPos(script, off+delta)

		return Statement{Number: num, Expression: true, Pos: pos, Leaf: pos, Text: text, State: StatementDone}
	}

	parent := &bigquery.Job{
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: script}},
		Statistics:    &bigquery.JobStatistics{NumChildJobs: 11, Query: &bigquery.JobStatistics2{StatementType: "SCRIPT"}},
	}

	s := Script{Statements: []Statement{
		stmtAt(1, "SET max_dt = (\n  SELECT MAX(dt) FROM analytics.orders\n)", "(\n  SELECT MAX(dt) FROM analytics.orders\n)"),
		stmtAt(2, "SET (a, b) = (\n  SELECT AS STRUCT 1, 2\n)", "(\n  SELECT AS STRUCT 1, 2\n)"),
		stmtAt(3, "SET @@query_label = (\n  SELECT 'nightly'\n)", "(\n  SELECT 'nightly'\n)"),
		stmtAt(4, "DEFAULT (\n  SELECT ARRAY_AGG(STRUCT(id, name)) FROM t\n)", "(\n  SELECT ARRAY_AGG(STRUCT(id, name)) FROM t\n)"),
		stmtAt(5, "DECLARE x, y INT64 DEFAULT (\n  SELECT 1\n)", "(\n  SELECT 1\n)"),
		stmtAt(6, "IF (\n  SELECT COUNT(*) FROM t\n) > 0", "(\n  SELECT COUNT(*) FROM t\n) > 0"),
		stmtAt(7, "ELSEIF (\n  SELECT EXISTS(SELECT 1 FROM t)\n)", "(\n  SELECT EXISTS(SELECT 1 FROM t)\n)"),
		stmtAt(8, "WHILE (\n  SELECT remaining > 0 FROM state\n)", "(\n  SELECT remaining > 0 FROM state\n)"),
		stmtAt(9, "FOR r IN (SELECT n FROM UNNEST([1, 2]) AS n)", "SELECT n FROM UNNEST([1, 2]) AS n"),
		stmtAt(10, "FOR item IN (\n  SELECT id FROM items\n)", "(\n  SELECT id FROM items\n)"),
		stmtAt(11, "EXECUTE IMMEDIATE (\n  SELECT 'SELECT 1'\n)", "(\n  SELECT 'SELECT 1'\n)"),
		stmtAt(12, "RAISE USING MESSAGE = (\n  SELECT 'boom'\n)", "(\n  SELECT 'boom'\n)"),
	}}

	want := []string{
		"1  SET max_dt = (SELECT MAX(dt) FROM analytics.orders)",
		"2  SET (a, b) = (SELECT AS STRUCT 1, 2)",
		"3  SET @@query_label = (SELECT 'nightly')",
		"4  DECLARE rows = (SELECT ARRAY_AGG(STRUCT(id, name)) FROM t)",
		"5  DECLARE x, y = (SELECT 1)",
		"6  IF (SELECT COUNT(*) FROM t) > 0",
		"7  ELSEIF (SELECT EXISTS(SELECT 1 FROM t))",
		"8  WHILE (SELECT remaining > 0 FROM state)",
		"9  FOR r IN (SELECT n FROM UNNEST([1, 2]) AS n)",
		"10  FOR item IN (SELECT id FROM items)",
		"11  EXECUTE IMMEDIATE (SELECT 'SELECT 1')",
		"12  RAISE (SELECT 'boom')",
	}

	rows := JobListRows(parent, s, time.Now())
	if len(rows) != len(want)+1 {
		t.Fatalf("%d rows, want %d", len(rows), len(want)+1)
	}

	for i, w := range want {
		if got := rows[i+1].Label; got != w {
			t.Errorf("row %d:\n  got  %q\n  want %q", i+1, got, w)
		}
	}

	if got := rows[1].ToolTip; got != "Expression: SET max_dt = (SELECT MAX(dt) FROM analytics.orders)" {
		t.Errorf("expression tooltip %q", got)
	}
}

func TestExpressionContextFallbacksAndBounds(t *testing.T) {
	t.Parallel()

	// CRLF script still matches LF frame text.
	crlf := "SET dt = (\r\n  SELECT CURRENT_DATE()\r\n);"
	pos := googleSQLPos(crlf, strings.Index(crlf, "("))
	st := Statement{Number: 1, Expression: true, Pos: pos, Text: "(\n  SELECT CURRENT_DATE()\n)"}

	if got := treeDesc(st, crlf); got != "SET dt = (SELECT CURRENT_DATE())" {
		t.Errorf("CRLF expr: %q", got)
	}

	// Procedure expression does not look up the outer script.
	stProc := st
	stProc.Procedure = "p.d.my_proc"

	if got := treeDesc(stProc, crlf); got != "(SELECT CURRENT_DATE())" {
		t.Errorf("procedure expr: %q", got)
	}

	// Stale/mismatched script does not attach a bogus prefix.
	if got := treeDesc(st, "DROP TABLE unrelated;\nSELECT 1;"); got != "(SELECT CURRENT_DATE())" {
		t.Errorf("mismatched script: %q", got)
	}

	// Lookback bound: just under exprLookbackBytes attaches context; well over falls back cleanly.
	for _, pad := range []int{exprLookbackBytes - 40, exprLookbackBytes + 40} {
		sql := "SET x = " + strings.Repeat(" ", pad) + "(\n  SELECT 1\n);"
		p := googleSQLPos(sql, strings.Index(sql, "("))
		e := Statement{Number: 1, Expression: true, Pos: p, Text: "(\n  SELECT 1\n)"}
		got := treeDesc(e, sql)

		if wantPrefix := pad < exprLookbackBytes; strings.HasPrefix(got, "SET x = ") != wantPrefix {
			t.Errorf("pad %d: got %q (want SET prefix: %v)", pad, got, wantPrefix)
		}
	}

	// Cut block comment and cut multiline string literal straddling the
	// lookback boundary still recover the trailing clause cleanly.
	cutComment := "/* " + strings.Repeat("c", exprLookbackBytes) + " */\nSET a = (\n  SELECT 1\n);"
	pC := googleSQLPos(cutComment, strings.Index(cutComment, "("))
	if got := treeDesc(Statement{Expression: true, Pos: pC, Text: "(\n  SELECT 1\n)"}, cutComment); got != "SET a = (SELECT 1)" {
		t.Errorf("cut block comment: %q", got)
	}

	cutStr := "SELECT '" + strings.Repeat("s", exprLookbackBytes) + "\nend';\nSET b = (\n  SELECT 2\n);"
	pS := googleSQLPos(cutStr, strings.Index(cutStr, "("))
	if got := treeDesc(Statement{Expression: true, Pos: pS, Text: "(\n  SELECT 2\n)"}, cutStr); got != "SET b = (SELECT 2)" {
		t.Errorf("cut string literal: %q", got)
	}

	// Grouped repeated expression carries enclosing context in the group label.
	loop := "WHILE (\n  SELECT n > 0 FROM t\n) DO\n  SELECT 1;\nEND WHILE;"
	p := googleSQLPos(loop, strings.Index(loop, "("))
	expr := Statement{Number: 1, Expression: true, Pos: p, Leaf: p, Text: "(\n  SELECT n > 0 FROM t\n)", State: StatementDone}
	expr2 := expr
	expr2.Number = 2
	parent := &bigquery.Job{
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: loop}},
		Statistics:    &bigquery.JobStatistics{NumChildJobs: 2, Query: &bigquery.JobStatistics2{StatementType: "SCRIPT"}},
	}

	rows := JobListRows(parent, Script{Statements: []Statement{expr, expr2}}, time.Now())
	if rows[1].Label != "×2  WHILE (SELECT n > 0 FROM t)" {
		t.Errorf("grouped expr label %q", rows[1].Label)
	}
}
