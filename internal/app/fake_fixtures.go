package app

import (
	"strconv"
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"
)

// Fake script fixtures replay child job lists BigQuery produced for
// scripts the fake cannot interpret (loops, BREAK, CONTINUE, RETURN,
// EXCEPTION handlers): a script holding the marker "-- fake-fixture:
// <name>" runs as that list (live checks of 2026-12-06), whatever its
// text says.
const fakeFixtureMarker = "-- fake-fixture: "

// fakeRows are a job's own result rows (a script's child job, a
// partitions listing): one value per field in each row, nil for NULL.
type fakeRows struct {
	fields []*bigquery.TableFieldSchema
	values [][]any
}

// oneColumn is rows of one column, one value per row.
func oneColumn(column, typ string, values ...string) *fakeRows {
	r := &fakeRows{fields: []*bigquery.TableFieldSchema{{Name: column, Type: typ}}}
	for _, v := range values {
		r.values = append(r.values, []any{v})
	}

	return r
}

func (r *fakeRows) schema() *bigquery.TableSchema {
	return &bigquery.TableSchema{Fields: r.fields}
}

func (r *fakeRows) tableRows() []*bigquery.TableRow {
	out := make([]*bigquery.TableRow, 0, len(r.values))
	for _, row := range r.values {
		cells := make([]*bigquery.TableCell, len(row))
		for i, v := range row {
			cells[i] = &bigquery.TableCell{V: v}
		}

		out = append(out, &bigquery.TableRow{F: cells})
	}

	return out
}

// fakeFixture is the statements a fixture script runs as, or nil.
func fakeFixture(sql string) []fakeStmt {
	_, rest, ok := strings.Cut(sql, fakeFixtureMarker)
	if !ok {
		return nil
	}

	name, _, _ := strings.Cut(rest, "\n")

	switch name = strings.TrimSpace(name); name {
	case "loop-handled":
		return fakeLoopHandled()
	case "loop-150":
		return fakeLoop150()
	case "dynamic-sql":
		return fakeDynamicSQL()
	}

	if n, err := strconv.Atoi(strings.TrimPrefix(name, "many-")); err == nil && strings.HasPrefix(name, "many-") {
		return fakeMany(min(n, fakeMaxFixtureJobs))
	}

	return nil
}

// fakeMaxFixtureJobs bounds the many-N fixture.
const fakeMaxFixtureJobs = 5_000

// fakeMany is n statements, each on its own line: a long script that can
// pass MaxChildJobs.
func fakeMany(n int) []fakeStmt {
	out := make([]fakeStmt, 0, n)

	for k := range n {
		sql := "SELECT " + strconv.Itoa(k) + " AS k"
		out = append(out, fakeStmt{sql: sql, pos: at(k+2, 1), end: at(k+2, 1+len(sql))})
	}

	return out
}

func at(line, col int) SQLPos { return SQLPos{Line: line, Column: col} }

// fakeLoopHandled replays the LOOP with BREAK, CONTINUE, a failing SELECT
// an EXCEPTION handler catches, and RETURN: three odd turns of three
// statements each, then the SELECT after the loop; the parent succeeds.
func fakeLoopHandled() []fakeStmt {
	var out []fakeStmt

	for _, i := range []string{"1", "3", "5"} {
		out = append(out,
			fakeStmt{sql: "SELECT i AS odd", pos: at(6, 3), end: at(6, 18), rows: oneColumn("odd", "INTEGER", i)},
			fakeStmt{
				sql: "SELECT ERROR(CONCAT('boom ', CAST(i AS STRING))) AS e", pos: at(8, 5), end: at(8, 58),
				fail: &bigquery.ErrorProto{Reason: "invalidQuery", Message: "boom " + i},
			},
			fakeStmt{sql: "SELECT @@error.message AS handled", pos: at(10, 5), end: at(10, 38), rows: oneColumn("handled", "STRING", "boom "+i)},
		)
	}

	return append(out, fakeStmt{sql: "SELECT 'after' AS done", pos: at(13, 1), end: at(13, 23), rows: oneColumn("done", "STRING", "after")})
}

// fakeLoop150 replays a 150-turn FOR loop: the loop's own query (an
// expression), then per turn its body's SELECT and an IF condition that
// reads data (an expression), then the final SELECT: 302 child jobs.
func fakeLoop150() []fakeStmt {
	out := []fakeStmt{{sql: "SELECT n FROM UNNEST(GENERATE_ARRAY(1, 150)) AS n", pos: at(2, 11), end: at(2, 59), expression: true}}

	for n := 1; n <= 150; n++ {
		out = append(out,
			fakeStmt{sql: "SELECT r.n AS i", pos: at(3, 3), end: at(3, 18), rows: oneColumn("i", "INTEGER", strconv.Itoa(n))},
			fakeStmt{sql: "(SELECT COUNT(*) FROM UNNEST([r.n])) > 0", pos: at(4, 6), end: at(4, 46), expression: true},
		)
	}

	return append(out, fakeStmt{sql: "SELECT 'done' AS d", pos: at(8, 1), end: at(8, 19), rows: oneColumn("d", "STRING", "done")})
}

// fakeDynamicSQL replays four EXECUTE IMMEDIATE statements (live check
// 2026-12-06): one at line 2, one at line 3, and the one in a WHILE loop
// at 6:3 twice. Each child's leaf frame is "Dynamic SQL" at 1:1; only the
// outer frame says where it ran.
func fakeDynamicSQL() []fakeStmt {
	dyn := func(sql string, line, col int, rows *fakeRows) fakeStmt {
		return fakeStmt{sql: sql, pos: at(line, col), end: at(line, col+40), outer: at(line, col), rows: rows}
	}

	return []fakeStmt{
		dyn("SELECT 1 AS a", 2, 1, oneColumn("a", "INTEGER", "1")),
		dyn("SELECT 2 AS b", 3, 1, oneColumn("b", "INTEGER", "2")),
		dyn("SELECT 1 AS loop_1", 6, 3, oneColumn("loop_1", "INTEGER", "1")),
		dyn("SELECT 2 AS loop_2", 6, 3, oneColumn("loop_2", "INTEGER", "2")),
	}
}
