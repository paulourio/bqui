package lineage

import (
	"slices"
	"strings"
	"testing"
)

func TestLiteralFacts(t *testing.T) {
	cases := []struct {
		name, sql, want string
		parses          int
	}{
		{"single quoted", "EXECUTE IMMEDIATE 'SELECT * FROM t'", `count 1
1 "SELECT" query dynamic
  reads [t]
`, 2},
		{"double quoted temp", `EXECUTE IMMEDIATE "CREATE TEMP TABLE x AS SELECT 1 AS c"`, `count 1
1 "CREATE TEMP x" dynamic temp → x
`, 2},
		{"triple quoted", "EXECUTE IMMEDIATE '''SELECT 1 FROM tq''' INTO y", `count 1
1 "SELECT" query dynamic
  reads [tq]
`, 2},
		{"raw", `EXECUTE IMMEDIATE r'SELECT * FROM rt WHERE x = "\\d"'`, `count 1
1 "SELECT" query dynamic
  reads [rt]
`, 2},
		{"two statements", "EXECUTE IMMEDIATE 'CREATE TEMP TABLE x AS SELECT * FROM s; INSERT INTO y SELECT * FROM x'", `count 1
1 "CREATE TEMP x" dynamic temp → x
  reads [s]
1 "INSERT INTO y" dynamic → y
  reads [x]
`, 2},
		{"nested literal", `EXECUTE IMMEDIATE 'EXECUTE IMMEDIATE \'SELECT 1 FROM inner_t\''`, `count 1
1 "EXECUTE IMMEDIATE" unknown dynamic
`, 2},
		{"third level", `EXECUTE IMMEDIATE "EXECUTE IMMEDIATE 'EXECUTE IMMEDIATE \"SELECT 1 FROM deep\"'"`, `count 1
1 "EXECUTE IMMEDIATE" unknown dynamic
`, 2},
		{"broken literal", "EXECUTE IMMEDIATE 'SELEC * FROM t'", `count 1
1 "EXECUTE IMMEDIATE" unknown
`, 2},
		{"not literals", `EXECUTE IMMEDIATE v;
EXECUTE IMMEDIATE 'SELECT ' || 'b';
EXECUTE IMMEDIATE FORMAT('SELECT * FROM %s', 't');
EXECUTE IMMEDIATE b'SELECT 1'`, `count 4
1 "EXECUTE IMMEDIATE" unknown
2 "EXECUTE IMMEDIATE" unknown
3 "EXECUTE IMMEDIATE" unknown
4 "EXECUTE IMMEDIATE" unknown
`, 1},
		{"using reads", "EXECUTE IMMEDIATE 'SELECT * FROM t WHERE x = @p' USING (SELECT 1 FROM u) AS p", `count 1
1 "EXECUTE IMMEDIATE"
  reads [u]
1 "SELECT" query dynamic
  reads [t]
`, 2},
		{"in a loop", "WHILE TRUE DO SELECT 1; EXECUTE IMMEDIATE 'IF a THEN SELECT * FROM t; END IF'; END WHILE", `count 3
frame 0 WHILE "TRUE" ⊂ -1 depth 1
frame 1 IF "a" ⊂ 0 depth 2
frame 2 IF "a" ⊂ 1 depth 2 lane 0
2 "SELECT" @0 query
3 "SELECT" @2 query dynamic
  reads [t]
`, 2},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := parse(c.sql)
			if got := dumpFacts(f); got != c.want {
				t.Errorf("facts of %q:\n%s\nwant:\n%s", c.sql, got, c.want)
			}

			if f.parses != c.parses {
				t.Errorf("parses = %d, want %d", f.parses, c.parses)
			}
		})
	}
}

// TestLiteralPositions: units of a literal point inside it, through its
// quote and its escapes.
func TestLiteralPositions(t *testing.T) {
	cases := []struct{ sql, stmt, cte, read, final string }{
		{
			"SELECT 1;\nEXECUTE IMMEDIATE 'WITH a AS (SELECT x FROM s) SELECT x FROM a'",
			"WITH", "a AS", "s)", "SELECT x FROM a",
		},
		{
			`EXECUTE IMMEDIATE 'WITH a AS (SELECT \'\\n\' FROM s) SELECT x FROM a'`,
			"WITH", "a AS", "s)", "SELECT x FROM a",
		},
	}

	for _, c := range cases {
		f := parse(c.sql)

		var lit *unit

		for i := range f.units {
			if f.units[i].dynamic {
				lit = &f.units[i]
			}
		}

		if lit == nil {
			t.Fatalf("%s: no literal unit", c.sql)
		}

		at := func(sub string) int32 { return int32(strings.Index(c.sql, sub)) }
		want := []int32{at(c.stmt), at(c.cte), at(c.read), at(c.final)}
		got := []int32{lit.offset, lit.ctes[0].offset, lit.ctes[0].reads[0].offset, lit.finalOff}

		if !slices.Equal(got, want) {
			t.Errorf("%s: literal offsets %v, want %v", c.sql, got, want)
		}
	}
}

func TestMapLiteral(t *testing.T) {
	cases := []struct {
		src, value string
		probe      int   // value offset
		want       int32 // statement offset (the literal starts at 100)
	}{
		{"'abc'", "abc", 1, 102},
		{`"abc"`, "abc", 2, 103},
		{"'''abc'''", "abc", 0, 103},
		{`r'a\nb'`, `a\nb`, 3, 105},
		{`'a\nb'`, "a\nb", 2, 104},
		{`'\x41b'`, "Ab", 1, 105},
		{`'\u00e9b'`, "éb", 2, 107},
		{`'\U0001F600b'`, "😀b", 4, 111},
		{`'\101b'`, "Ab", 1, 105},
		{`'a' 'b'`, "ab", 1, 100}, // adjacent literals: the start
		{`'\q'`, "?", 0, 100},     // unknown escape: the start
	}

	for _, c := range cases {
		if got := mapLiteral(c.src, c.value, 100).at(c.probe); got != c.want {
			t.Errorf("mapLiteral(%s).at(%d) = %d, want %d", c.src, c.probe, got, c.want)
		}
	}
}
