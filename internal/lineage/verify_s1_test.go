package lineage

import (
	"strings"
	"testing"
)

func TestBug_S1_9_BeginEndShadowingAndForLoopVarScopeLeak(t *testing.T) {
	// Part A: Block-local DECLARE x inside BEGIN...END permanently wipes out outer traced variable x at END.
	g1 := buildSQL(t, "DECLARE x INT64 DEFAULT (SELECT MAX(id) FROM outer_tbl);\n"+
		"BEGIN\n  DECLARE x INT64 DEFAULT 0;\nEND;\n"+
		"SELECT id FROM dst WHERE id = x;")
	d1 := dump(&g1)
	if !strings.Contains(d1, "x -> 4 · SELECT") {
		t.Errorf("BEGIN...END inner DECLARE x wiped outer traced variable x after END:\n%s", d1)
	}

	// Part B: FOR r IN (...) DO ... END FOR leaks loop variable r to statements after END FOR.
	g2 := buildSQL(t, "FOR r IN (SELECT id FROM src_tbl) DO\n"+
		"  INSERT INTO log_tbl VALUES (r.id);\n"+
		"END FOR;\n"+
		"SELECT r FROM unrelated_tbl;")
	d2 := dump(&g2)
	if strings.Contains(d2, "r -> 3 · SELECT") {
		t.Fatalf("FOR loop variable r leaked past END FOR into unrelated SELECT:\n%s", d2)
	}
}

func TestBug_S1_10_DropTableNeverExpiresTempTable(t *testing.T) {
	g := buildSQL(t, "CREATE TEMP TABLE stage AS SELECT id FROM raw_input;\n"+
		"DROP TABLE stage;\n"+
		"SELECT id FROM stage;")
	d := dump(&g)
	if strings.Contains(d, "temp stage -> 3 · SELECT") {
		t.Fatalf("DROP TABLE stage did not expire temp stage; post-DROP SELECT linked to dropped temp table instead of permanent table stage:\n%s", d)
	}
}

func TestBug_S1_11_GraphTableMissingSourceAndPhantomAliasTable(t *testing.T) {
	g := buildSQL(t, "SELECT gt.id, item FROM GRAPH_TABLE(my_dataset.fin_graph MATCH (a:Account) COLUMNS (a.id, a.items AS arr_col)) AS gt, gt.arr_col AS item;")
	d := dump(&g)
	if strings.Contains(d, "gt.arr_col ->") {
		t.Errorf("GRAPH_TABLE alias gt was not registered as a range variable, creating phantom table gt.arr_col:\n%s", d)
	}
	if !strings.Contains(d, "my_dataset.fin_graph") {
		t.Fatalf("GRAPH_TABLE source my_dataset.fin_graph was omitted from lineage:\n%s", d)
	}
}

func TestBug_S1_17_EscapedBacktickAndTripleQuoteCorruptVarUseScan(t *testing.T) {
	// Part A: Escaped backtick inside identifier causes false-positive variable edge.
	gFalsePos := buildSQL(t, "DECLARE my_var INT64 DEFAULT (SELECT MAX(id) FROM src_tbl);\n"+
		"SELECT `col\\`my_var` FROM dst;")
	if d := dump(&gFalsePos); strings.Contains(d, "my_var -> 2 · SELECT") {
		t.Errorf("eachName falsely matched my_var inside backtick-quoted column `col\\`my_var`:\n%s", d)
	}

	// Part B: Escaped backtick (or escaped ''' inside triple-quoted string) swallows rest of query, missing real my_var use.
	gFalseNeg1 := buildSQL(t, "DECLARE my_var INT64 DEFAULT (SELECT MAX(id) FROM src_tbl);\n"+
		"SELECT `col\\`a`, my_var FROM dst;")
	if d := dump(&gFalseNeg1); !strings.Contains(d, "my_var -> 2 · SELECT") {
		t.Errorf("eachName missed real variable my_var after escaped backtick `col\\`a`:\n%s", d)
	}

	gFalseNeg2 := buildSQL(t, "DECLARE my_var INT64 DEFAULT (SELECT MAX(id) FROM src_tbl);\n"+
		"SELECT '''quote \\''' end''', my_var FROM dst;")
	if d := dump(&gFalseNeg2); !strings.Contains(d, "my_var -> 2 · SELECT") {
		t.Fatalf("skipString missed real variable my_var after escaped quote inside triple-quoted literal:\n%s", d)
	}
}
