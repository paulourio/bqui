package lineage

import (
	"slices"
	"strings"
	"testing"
)

// The user's script (2026-12-04): a DECLARE whose default is a query
// with CTEs, used by a later statement's CTE.
const sampleKeys = `DECLARE sample_keys ARRAY<STRING> DEFAULT (
  WITH trimmed AS (SELECT TRIM(cd) AS cd FROM external.src_table),
  clients AS (SELECT DISTINCT cd FROM trimmed)
  SELECT ARRAY_AGG(cd) FROM clients
);
WITH rows_sample AS (
  SELECT cd FROM external_table WHERE cd IN (SELECT SPLIT(k, '|')[OFFSET(0)] FROM UNNEST(sample_keys) AS k)
)
SELECT cd FROM rows_sample`

func TestGoldenVariables(t *testing.T) {
	runGoldens(t, []golden{
		{"v01 declare with CTEs used in a CTE", sampleKeys, `nodes
  external.src_table
  1 · DECLARE sample_keys
  1 · DECLARE sample_keys › trimmed
  1 · DECLARE sample_keys › clients
  1 · DECLARE sample_keys › SELECT
  sample_keys {var}
  external_table
  2 · SELECT
  2 · SELECT › rows_sample
  2 · SELECT › SELECT
  <Result>
edges
  external.src_table -> 1 · DECLARE sample_keys › trimmed
  1 · DECLARE sample_keys › trimmed -> 1 · DECLARE sample_keys › clients
  1 · DECLARE sample_keys › clients -> 1 · DECLARE sample_keys › SELECT
  1 · DECLARE sample_keys › SELECT -> sample_keys
  sample_keys -> 2 · SELECT › rows_sample
  external_table -> 2 · SELECT › rows_sample
  2 · SELECT › rows_sample -> 2 · SELECT › SELECT
  2 · SELECT › SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"v02 versions, chains and constants", `DECLARE d DATE DEFAULT (SELECT MAX(day) FROM p.d.orders);
DECLARE e DATE DEFAULT DATE_ADD(d, INTERVAL 1 DAY);
DECLARE n INT64 DEFAULT 1;
SET d = (SELECT MIN(day) FROM p.d.backfill WHERE day > d);
CREATE TEMP TABLE x AS SELECT day FROM p.d.events WHERE day BETWEEN d AND e AND n > 0;
SET e = NULL;
SELECT day FROM x WHERE day < e`, `nodes
  p.d.orders
  1 · DECLARE d
  d {var}
  2 · DECLARE e
  e {var}
  p.d.backfill
  4 · SET d
  d #2 {var}
  p.d.events
  5 · CREATE TEMP x
  temp x
  7 · SELECT
  <Result>
edges
  p.d.orders -> 1 · DECLARE d
  1 · DECLARE d -> d
  d -> 2 · DECLARE e
  d -> 4 · SET d
  2 · DECLARE e -> e
  e -> 5 · CREATE TEMP x
  p.d.backfill -> 4 · SET d
  4 · SET d -> d #2
  d #2 -> 5 · CREATE TEMP x
  p.d.events -> 5 · CREATE TEMP x
  5 · CREATE TEMP x -> temp x
  temp x -> 7 · SELECT
  7 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"v03 IF lanes merge a variable", `DECLARE k INT64 DEFAULT (SELECT 1 FROM a);
IF TRUE THEN
  SET k = (SELECT 2 FROM b);
ELSE SET k = (SELECT 3 FROM c);
END IF;
SELECT k`, `frames
  F0 IF TRUE
  F1 lane IF TRUE ⊂ F0
  F2 lane ELSE ⊂ F0
nodes
  a
  1 · DECLARE k
  k {var}
  b @F1
  3 · SET k @F1
  c @F2
  4 · SET k @F2
  k #2 {var}
  5 · SELECT
  <Result>
edges
  a -> 1 · DECLARE k
  1 · DECLARE k -> k
  b -> 3 · SET k
  3 · SET k -> k #2
  c -> 4 · SET k
  4 · SET k -> k #2
  k #2 -> 5 · SELECT
  5 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"v04 a loop reads the next iteration's value", `DECLARE i INT64 DEFAULT (SELECT 0 FROM s);
WHILE TRUE DO
  INSERT INTO t SELECT i;
  SET i = (SELECT i + 1 FROM s);
END WHILE`, `frames
  F0 WHILE TRUE
nodes
  s
  1 · DECLARE i
  i {var}
  3 · INSERT INTO t {↻ i} @F0
  t {written} @F0
  4 · SET i {↻ i} @F0
  i #2 {var} @F0
edges
  s -> 1 · DECLARE i
  s -> 4 · SET i
  1 · DECLARE i -> i
  i -> 3 · INSERT INTO t
  i -> 4 · SET i
  3 · INSERT INTO t -> t
  4 · SET i -> i #2
notes
  dynamic 0, unparsed 0, cut none
`},
		{"v05 block variables and FOR", `BEGIN
  DECLARE b DATE DEFAULT (SELECT MAX(day) FROM p.d.t);
  FOR row IN (SELECT id FROM p.d.u WHERE day = b) DO
    INSERT INTO p.d.out SELECT row.id;
  END FOR;
END`, `frames
  F0 FOR row IN (SELECT id FROM p.d.u WHERE day …
nodes
  p.d.t
  2 · DECLARE b
  b {var, block}
  p.d.u
  3 · FOR row IN
  row {var}
  4 · INSERT INTO p.d.out @F0
  p.d.out {written} @F0
edges
  p.d.t -> 2 · DECLARE b
  2 · DECLARE b -> b
  b -> 3 · FOR row IN
  p.d.u -> 3 · FOR row IN
  3 · FOR row IN -> row
  row -> 4 · INSERT INTO p.d.out
  4 · INSERT INTO p.d.out -> p.d.out
notes
  dynamic 0, unparsed 0, cut none
`},
	})
}

// TestVarUsesControl is the negative control: names that only look like
// the variable (a string, a comment, a field, a function, an alias, a
// parameter, a backquoted path) draw no edge, and a variable holding a
// constant draws nothing.
func TestVarUsesControl(t *testing.T) {
	g := buildSQL(t, `DECLARE v INT64 DEFAULT (SELECT 1 FROM a);
DECLARE c INT64 DEFAULT 5;
SELECT 'v', "v", r'v', t.v, v(1), x AS v, @v, `+"`t.v`"+`, c -- v
FROM b /* v */`)

	for i := range g.Nodes {
		if g.Nodes[i].Kind == KindVar && g.Title(i) == "c" {
			t.Errorf("constant c has a node\n%s", dump(&g))
		}

		for _, d := range g.Edges(i) {
			if g.Nodes[i].Kind == KindVar && g.Nodes[d].Kind == KindBox && g.Nodes[d].Op == OpSelect {
				t.Errorf("edge %s -> %s from a look-alike\n%s", g.Title(i), g.Title(int(d)), dump(&g))
			}
		}
	}

	// The control's control: a real use draws the edge.
	g = buildSQL(t, "DECLARE v INT64 DEFAULT (SELECT 1 FROM a);\nSELECT v FROM b")
	if !strings.Contains(dump(&g), "v -> 2 · SELECT") {
		t.Errorf("no edge for a real use\n%s", dump(&g))
	}
}

// TestTextAssign covers DECLARE and SET that the prefilter skips: they
// are read without a parse, and a constant SET ends the traced value.
func TestTextAssign(t *testing.T) {
	for _, c := range []struct {
		text  string
		vars  []string
		label string
		value string
	}{
		{"DECLARE a, `b` INT64 DEFAULT x + 1", []string{"a", "b"}, "DECLARE a, `b`", " x + 1"},
		{"declare n int64", []string{"n"}, "DECLARE n", ""},
		{"SET d = d + 1", []string{"d"}, "SET d", " d + 1"},
		{"SET (a, b) = (1, 2)", []string{"a", "b"}, "SET (a, b)", " (1, 2)"},
		{"-- note\nSET d = 'x'", []string{"d"}, "SET d", " 'x'"},
		{"SET @@dataset_id = 'ds'", nil, "", ""},
		{"BEGIN TRANSACTION", nil, "", ""},
	} {
		f := textAssign(c.text)

		if len(c.vars) == 0 {
			if f != skipped {
				t.Errorf("%q: facts %+v, want skipped", c.text, f)
			}

			continue
		}

		if len(f.units) != 1 {
			t.Fatalf("%q: %d units", c.text, len(f.units))
		}

		u := f.units[0]

		var names []string
		for _, v := range u.vars {
			names = append(names, v.name)
		}

		if !slices.Equal(names, c.vars) || u.label != c.label {
			t.Errorf("%q: vars %q label %q, want %q %q", c.text, names, u.label, c.vars, c.label)
		}

		value := ""
		if len(u.uses) == 1 {
			value = c.text[u.uses[0].lo:u.uses[0].hi]
		}

		if value != c.value {
			t.Errorf("%q: value %q, want %q", c.text, value, c.value)
		}
	}

	// A skipped SET (no table words, so no parse) both uses and ends
	// the value: d's edge goes in, and the constant e ends e.
	g := buildSQL(t, `DECLARE d INT64 DEFAULT (SELECT 1 FROM a);
DECLARE e INT64 DEFAULT (SELECT 2 FROM a);
SET d = d + 1;
SET e = 0;
SELECT d, e FROM b`)

	want := `nodes
  a
  1 · DECLARE d
  d {var}
  2 · DECLARE e
  e {var}
  3 · SET d
  d #2 {var}
  b
  5 · SELECT
  <Result>
edges
  a -> 1 · DECLARE d
  a -> 2 · DECLARE e
  1 · DECLARE d -> d
  d -> 3 · SET d
  2 · DECLARE e -> e
  3 · SET d -> d #2
  d #2 -> 5 · SELECT
  b -> 5 · SELECT
  5 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`
	if got := dump(&g); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestVarBounds: one statement assigning more than MaxVarsPerUnit
// variables traces the first MaxVarsPerUnit (the control just under the
// bound traces all), and a name past MaxVarName is not traced.
func TestVarBounds(t *testing.T) {
	names := func(n int) string {
		out := make([]string, n)
		for i := range out {
			out[i] = "v" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + itoa(i)
		}

		return strings.Join(out, ", ")
	}

	for _, n := range []int{MaxVarsPerUnit, MaxVarsPerUnit + 5} {
		g := buildSQL(t, "DECLARE "+names(n)+" INT64 DEFAULT (SELECT 1 FROM a)")

		vars := 0

		for i := range g.Nodes {
			if g.Nodes[i].Kind == KindVar {
				vars++
			}
		}

		if want := min(n, MaxVarsPerUnit); vars != want {
			t.Errorf("%d names: %d variable nodes, want %d", n, vars, want)
		}
	}

	long := strings.Repeat("l", MaxVarName+1)
	short := strings.Repeat("s", MaxVarName)

	for _, c := range []struct {
		name string
		edge bool
	}{{short, true}, {long, false}} {
		g := buildSQL(t, "DECLARE "+c.name+" INT64 DEFAULT (SELECT 1 FROM a);\nSELECT "+c.name+" FROM b")
		if got := strings.Contains(dump(&g), " -> 2 · SELECT\n") && hasVarEdge(&g); got != c.edge {
			t.Errorf("name of %d bytes: edge %v, want %v", len(c.name), got, c.edge)
		}
	}
}

func TestMinus(t *testing.T) {
	sp := func(lo, hi int32) span { return span{lo: lo, hi: hi} }

	for _, c := range []struct {
		spans, cuts, want []span
	}{
		{[]span{sp(0, 100)}, nil, []span{sp(0, 100)}},
		{[]span{sp(0, 100)}, []span{sp(10, 20), sp(30, 40)}, []span{sp(0, 10), sp(20, 30), sp(40, 100)}},
		{[]span{sp(0, 100)}, []span{sp(0, 100)}, []span{}},
		{[]span{sp(10, 20)}, []span{sp(0, 5), sp(25, 30)}, []span{sp(10, 20)}},
		{[]span{sp(0, 10), sp(20, 30)}, []span{sp(5, 25)}, []span{sp(0, 5), sp(25, 30)}},
		{[]span{sp(0, 100)}, []span{sp(0, 10), sp(90, 100)}, []span{sp(10, 90)}},
	} {
		if got := minus(c.spans, c.cuts); !slices.Equal(got, c.want) {
			t.Errorf("minus(%v, %v) = %v, want %v", c.spans, c.cuts, got, c.want)
		}
	}
}

func hasVarEdge(g *Graph) bool {
	for i := range g.Nodes {
		if g.Nodes[i].Kind == KindVar && len(g.Edges(i)) > 0 {
			return true
		}
	}

	return false
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}

	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}

	return string(b)
}

// TestVariableUseSkipsQuotedText: the scan for variable uses skips quoted identifiers and strings
// with escaped quotes: a name inside them is no use, and a use after
// them still counts.
func TestVariableUseSkipsQuotedText(t *testing.T) {
	// my_var inside a quoted identifier is no use.
	gFalsePos := buildSQL(t, "DECLARE my_var INT64 DEFAULT (SELECT MAX(id) FROM src_tbl);\n"+
		"SELECT `col\\`my_var` FROM dst;")
	if d := dump(&gFalsePos); strings.Contains(d, "my_var -> 2 · SELECT") {
		t.Errorf("eachName falsely matched my_var inside backtick-quoted column `col\\`my_var`:\n%s", d)
	}

	// A use after an escaped backtick or an escaped quote in a
	// triple-quoted string counts.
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
