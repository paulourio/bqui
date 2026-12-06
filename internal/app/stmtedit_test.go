package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// A middle statement's sort edits, planned on its span and applied to
// the whole text, leave every other statement byte for byte; the chain
// of edits still finds each statement in the edited text.
func TestStatementSpanThroughEdits(t *testing.T) {
	sql := "CREATE TEMP TABLE a AS SELECT 1 AS x;\nSELECT order_id, total\nFROM orders LIMIT 40;\n\tSELECT 1 AS y;\nSELECT 2 AS z;\n"
	stmt := func(text string, line, col int) Statement {
		return Statement{Text: text, Pos: SQLPos{Line: line, Column: col}}
	}
	s2 := stmt("SELECT order_id, total\nFROM orders LIMIT 40", 2, 1)
	s3 := stmt("SELECT 1 AS y", 4, 9) // after a tab: column 9
	s1 := stmt("CREATE TEMP TABLE a AS SELECT 1 AS x", 1, 1)

	var steps EditSteps

	text := sql

	for _, desc := range []bool{false, true} {
		start, end, ok := StatementSpan(sql, steps, text, s2)
		if !ok {
			t.Fatalf("statement 2 not found in %q", text)
		}

		edits, err := sqlorder.Plan(text[start:end], []string{"total"}, desc)
		if err != nil {
			t.Fatal(err)
		}

		for i := range edits {
			edits[i].Start += start
			edits[i].End += start
		}

		text = sqlorder.Apply(text, edits)
		steps, _ = steps.Then(edits)
	}

	want := "CREATE TEMP TABLE a AS SELECT 1 AS x;\nSELECT order_id, total\nFROM orders LIMIT 40\n|> ORDER BY total DESC;\n\tSELECT 1 AS y;\nSELECT 2 AS z;\n"
	if text != want {
		t.Errorf("edited text\n%q\nwant\n%q", text, want)
	}

	for _, st := range []Statement{s1, s3} {
		start, end, ok := StatementSpan(sql, steps, text, st)
		if !ok || text[start:end] != st.Text {
			t.Errorf("%q maps to %q (%v)", st.Text, text[start:min(end, len(text))], ok)
		}
	}

	if start, end, _ := StatementSpan(sql, steps, text, s2); text[start:end] != "SELECT order_id, total\nFROM orders LIMIT 40\n|> ORDER BY total DESC" {
		t.Errorf("statement 2 spans %q", text[start:end])
	}

	// Control: a position that does not hold the statement's text.
	if _, _, ok := StatementSpan(sql, nil, sql, stmt("SELECT 1 AS y", 4, 1)); ok {
		t.Error("found a statement off its position")
	}
}

// Inserting at a span's edge: an end takes the insertion, a start does
// not; a replaced range's inside lands on its edges.
func TestEditStepsMap(t *testing.T) {
	steps := EditSteps{{{Start: 5, End: 5, Text: "abc"}, {Start: 10, End: 14, Text: "xy"}}}

	cases := []struct {
		off   int
		start bool
		want  int
	}{
		{4, true, 4},
		{5, true, 5},
		{5, false, 8},
		{7, true, 10},
		{10, false, 13},
		{12, true, 13},
		{12, false, 15},
		{14, true, 15},
		{20, false, 21},
	}

	for _, c := range cases {
		if got := steps.Map(c.off, c.start); got != c.want {
			t.Errorf("Map(%d, %v) = %d, want %d", c.off, c.start, got, c.want)
		}
	}

	long := EditSteps{}
	for range MaxEditSteps {
		long, _ = long.Then(nil)
	}

	if _, ok := long.Then(nil); ok {
		t.Error("a chain past MaxEditSteps")
	}
}

func TestStatementEditRefusal(t *testing.T) {
	s := loopScript()

	cases := map[int]string{0: ReasonStatementInLoop, 9: ""}
	for i, want := range cases {
		if got := StatementEditRefusal(s, i); got != want {
			t.Errorf("statement %d: %q, want %q", i+1, got, want)
		}
	}

	s.Statements[9].Procedure = "p.d.proc"
	if got := StatementEditRefusal(s, 9); got != ReasonStatementInProcedure {
		t.Errorf("procedure statement: %q", got)
	}
}
