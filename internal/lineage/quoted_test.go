package lineage

import (
	"strings"
	"testing"
)

// TestQuotedVariables: a backquoted name is a script variable's use
// (`end` is a reserved word that must be quoted), so the value it reads
// reaches the result; a backquoted path is not (control).
func TestQuotedVariables(t *testing.T) {
	for _, c := range []struct {
		name, sql, src string
		want           bool
	}{
		{
			"reserved word", "DECLARE `end` DATE DEFAULT (SELECT MAX(dt) FROM src_dates);\n" +
				"SELECT dt FROM events WHERE dt <= `end`", "src_dates", true,
		},
		{
			"SET keeps the traced value", "DECLARE cutoff INT64 DEFAULT (SELECT MAX(id) FROM seed_tbl);\n" +
				"SET cutoff = `cutoff` + 1;\nSELECT id FROM target_tbl WHERE id > cutoff", "seed_tbl", true,
		},
		{
			"control: unquoted", "DECLARE cutoff INT64 DEFAULT (SELECT MAX(id) FROM seed_tbl);\n" +
				"SET cutoff = cutoff + 1;\nSELECT id FROM target_tbl WHERE id > cutoff", "seed_tbl", true,
		},
		{
			"control: constant SET ends the value", "DECLARE cutoff INT64 DEFAULT (SELECT MAX(id) FROM seed_tbl);\n" +
				"SET cutoff = 1;\nSELECT id FROM target_tbl WHERE id > cutoff", "seed_tbl", false,
		},
		{
			"control: a quoted path is no variable", "DECLARE t INT64 DEFAULT (SELECT MAX(id) FROM seed_tbl);\n" +
				"SELECT id FROM `p.d.t`", "seed_tbl", false,
		},
	} {
		g := buildSQL(t, c.sql)
		if got := reaches(&g, nodeIndex(&g, c.src), nodeIndex(&g, "<Result>")); got != c.want {
			t.Errorf("%s: %s reaches <Result> = %v, want %v", c.name, c.src, got, c.want)
		}
	}
}

// TestDefaultInQuotedField: DEFAULT inside a quoted struct field name is
// no DEFAULT clause, so a DECLARE without one reads no variable.
func TestDefaultInQuotedField(t *testing.T) {
	text := "DECLARE s STRUCT<`default` INT64, `x` STRING, y INT64>"
	if f := textAssign(text); len(f.units) != 1 || len(f.units[0].uses) != 0 {
		t.Errorf("textAssign(%q) uses = %+v, want none", text, f.units)
	}

	g := buildSQL(t, "DECLARE z INT64 DEFAULT (SELECT MAX(id) FROM seed_tbl);\n"+
		"DECLARE s STRUCT<`default` INT64, `z` INT64>;\n"+
		"SELECT s FROM target_tbl")
	if reaches(&g, nodeIndex(&g, "seed_tbl"), nodeIndex(&g, "<Result>")) {
		t.Error("seed_tbl reaches <Result> through a DECLARE without DEFAULT")
	}

	// Control: a real DEFAULT after the quoted field reads z.
	g = buildSQL(t, "DECLARE z INT64 DEFAULT (SELECT MAX(id) FROM seed_tbl);\n"+
		"DECLARE s STRUCT<`default` INT64> DEFAULT STRUCT(z);\n"+
		"SELECT s FROM target_tbl")
	if !reaches(&g, nodeIndex(&g, "seed_tbl"), nodeIndex(&g, "<Result>")) {
		t.Error("control: seed_tbl does not reach <Result> through DEFAULT STRUCT(z)")
	}
}

// TestKeywordPastComments: a frame starts at its keyword, not at the
// word in a comment before it, and a SET's label leaves comments out.
func TestKeywordPastComments(t *testing.T) {
	doc := "lbl: -- check while condition\nWHILE c DO SELECT 1 FROM t; END WHILE"
	g := buildStmts(t, docStmts(doc))

	if len(g.Frames) == 0 {
		t.Fatal("no frame")
	}

	got := Pos{Line: g.Frames[0].Line, Column: g.Frames[0].Column}
	if want := docPos(t, doc, "WHILE c", 1); got != want {
		t.Errorf("WHILE frame at %d:%d, want %d:%d", got.Line, got.Column, want.Line, want.Column)
	}

	g = buildSQL(t, "SET /* a=1 */ x = (SELECT 1 FROM t)")
	if title := g.Title(1); strings.Contains(title, "/*") || !strings.HasSuffix(title, "SET x") {
		t.Errorf("SET title = %q, want it to end in \"SET x\"", title)
	}
}
