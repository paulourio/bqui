package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

// stmtAt is a bqpls statement starting at 0-based line, character.
func stmtAt(kind lsp.StatementKind, line, char int, text string) lsp.StatementInfo {
	return lsp.StatementInfo{
		Kind:  kind,
		Text:  text,
		Range: lsp.Range{Start: lsp.Position{Line: line, Character: char}},
	}
}

func tempScript() []lsp.StatementInfo {
	return []lsp.StatementInfo{
		stmtAt(lsp.StatementKindDDL, 0, 0, "CREATE TEMP TABLE stage AS SELECT 1 x;"),
		stmtAt(lsp.StatementKindScript, 2, 0, "FOR r IN (SELECT 1 n) DO\n  CREATE OR REPLACE TEMP TABLE looped AS SELECT r.n;\nEND FOR;"),
		stmtAt(lsp.StatementKindDML, 5, 0, "INSERT INTO stage VALUES (2);"),
		stmtAt(lsp.StatementKindDDL, 6, 4, "create temporary table stage as select 3 x;"),
		stmtAt(lsp.StatementKindDDL, 7, 0, "CREATE TABLE d.kept AS SELECT 1 x;"),
		// Names are case-sensitive: Stage is another table.
		stmtAt(lsp.StatementKindDDL, 8, 0, "CREATE TEMP TABLE Stage (x INT64);"),
		stmtAt(lsp.StatementKindQuery, 9, 0, "SELECT x FROM stage"),
	}
}

func TestTempFinderTemps(t *testing.T) {
	var f TempFinder

	got := f.Temps(tempScript())

	want := []DocTemp{
		{Name: "stage", Statement: 0, Line: 1, Column: 1, Statements: []int{0, 3}},
		{Name: "looped", Statement: 1, Line: 4, Column: 3, Statements: []int{1}},
		{Name: "Stage", Statement: 5, Line: 9, Column: 1, Statements: []int{5}},
	}

	if len(got.Tables) != len(want) {
		t.Fatalf("tables = %+v", got.Tables)
	}

	for i := range want {
		if got.Tables[i].TempRef != want[i].TempRef || !slices.Equal(got.Tables[i].Statements, want[i].Statements) {
			t.Errorf("table %d = %+v, want %+v", i, got.Tables[i], want[i])
		}
	}

	if r := got.Result; r == nil || *r != (TempRef{Statement: 6, Line: 10, Column: 1}) {
		t.Errorf("result = %+v", r)
	}

	if got.Unparsed != 0 {
		t.Errorf("unparsed = %d", got.Unparsed)
	}
}

func TestTempFinderPositionsUTF16(t *testing.T) {
	var f TempFinder

	// "é" is 2 bytes and 1 UTF-16 unit; "😀" 4 bytes and 2 units.
	got := f.Temps([]lsp.StatementInfo{
		stmtAt(lsp.StatementKindScript, 3, 5, "BEGIN /* é😀 */ CREATE TEMP TABLE u AS SELECT 1 x; END;"),
	})

	if len(got.Tables) != 1 {
		t.Fatalf("tables = %+v", got.Tables)
	}

	// Column: 5 (start) + len("BEGIN /* é😀 */ ") in UTF-16 (16) + 1.
	if r := got.Tables[0].TempRef; r.Line != 4 || r.Column != 5+16+1 {
		t.Errorf("position = %d:%d", r.Line, r.Column)
	}
}

func TestTempFinderUnparsedAndResult(t *testing.T) {
	var f TempFinder

	got := f.Temps([]lsp.StatementInfo{
		stmtAt(lsp.StatementKindDDL, 0, 0, "CREATE TEMP TABLE {{ name }} AS SELECT 1 x;"),
		stmtAt(lsp.StatementKindDDL, 1, 0, "CREATE TEMP TABLE ok AS SELECT 1 x;"),
	})

	if got.Unparsed != 1 || len(got.Tables) != 1 || got.Tables[0].Name != "ok" {
		t.Errorf("temps = %+v", got)
	}

	if got.Result != nil {
		t.Errorf("last statement is DDL: result = %+v", got.Result)
	}

	// A pipe query is a query: it has a result.
	if got := f.Temps([]lsp.StatementInfo{stmtAt(lsp.StatementKindQuery, 0, 0, "FROM t |> WHERE x")}); got.Result == nil {
		t.Error("pipe query: no result")
	}
}

// The memo keeps only the last call's statements: it never outgrows the
// open document.
func TestTempFinderMemoBound(t *testing.T) {
	var f TempFinder

	f.Temps(tempScript())

	if n := len(f.memo); n != 4 { // the statements that mention TEMP
		t.Fatalf("memo = %d entries, want 4", n)
	}

	f.Temps(tempScript()[:1])

	if n := len(f.memo); n != 1 {
		t.Errorf("memo after a shorter document = %d entries, want 1", n)
	}
}

func flatTitles(g TableTreeNode) []string {
	var out []string
	for _, k := range g.Children {
		out = append(out, k.Title)
	}

	return out
}

func TestTempTableGroup(t *testing.T) {
	var f TempFinder

	ready := DocTablesView{Status: DocTablesReady, Temps: f.Temps(tempScript())}

	g := TempTableGroup(ready, "")
	if g.Title != "Temp Tables" || !slices.Equal(flatTitles(g), []string{"stage", "looped", "Stage", ResultTitle}) {
		t.Fatalf("group %q rows %q", g.Title, flatTitles(g))
	}

	stage := g.Children[0]
	if stage.Temp == nil || stage.Temp.Name != "stage" || stage.Temp.Line != 1 ||
		!strings.Contains(stage.Detail, "statements 1, 4") || stage.Key != TableKey(RoleTemp, "stage") {
		t.Errorf("stage row = %+v", stage)
	}

	if c := g.Children[2]; c.Key != TableKey(RoleTemp, "Stage") || c.Key == stage.Key {
		t.Errorf("Stage row key %q, stage %q", c.Key, stage.Key)
	}

	if r := g.Children[3]; r.Temp == nil || !r.Temp.Result() || r.Key != TableKey(RoleTemp, ResultTitle) {
		t.Errorf("result row = %+v", r)
	}

	if got := flatTitles(TempTableGroup(ready, "loo")); !slices.Equal(got, []string{"looped"}) {
		t.Errorf("filtered = %q", got)
	}

	if got := flatTitles(TempTableGroup(ready, "zzz")); !slices.Equal(got, []string{"No matches"}) {
		t.Errorf("no match = %q", got)
	}

	cases := []struct {
		v    DocTablesView
		want []string
	}{
		{DocTablesView{}, []string{"No query open"}},
		{DocTablesView{Status: DocTablesWaiting}, []string{"Analyzing…"}},
		{DocTablesView{Status: DocTablesReady}, []string{"This query creates no temp tables"}},
		{
			DocTablesView{Status: DocTablesReady, Temps: DocTemps{Unparsed: 2}},
			[]string{"No temp tables found", "2 statements that mention TEMP do not parse"},
		},
	}

	for _, tc := range cases {
		if got := flatTitles(TempTableGroup(tc.v, "")); !slices.Equal(got, tc.want) {
			t.Errorf("view %+v: rows %q, want %q", tc.v, got, tc.want)
		}
	}

	// A CREATE that moved changes the row, so the group reloads.
	moved := tempScript()
	moved[0].Range.Start.Line = 1

	if SameTableTree(g, TempTableGroup(DocTablesView{Status: DocTablesReady, Temps: f.Temps(moved)}, "")) {
		t.Error("a moved CREATE kept the same tree")
	}

	if !SameTableTree(g, TempTableGroup(ready, "")) {
		t.Error("the same view built a different tree")
	}
}
