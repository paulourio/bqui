package lineage

import (
	"fmt"
	"strings"
	"testing"
)

func TestGoldenControlFlow(t *testing.T) {
	runGoldens(t, []golden{
		{"23 design control flow", `IF full_load THEN CREATE TEMP TABLE src AS SELECT * FROM prod.events;
ELSE CREATE TEMP TABLE src AS SELECT * FROM prod.recent; END IF;
WHILE i < 3 DO
  INSERT INTO agg SELECT * FROM src UNION ALL SELECT * FROM agg;
  SET i = i + 1;
END WHILE;
SELECT * FROM agg`, `frames
  F0 IF full_load
  F1 lane IF full_load ⊂ F0
  F2 lane ELSE ⊂ F0
  F3 WHILE i < 3
nodes
  prod.events @F1
  2 · CREATE TEMP src @F1
  prod.recent @F2
  3 · CREATE TEMP src @F2
  temp src
  agg @F3
  5 · INSERT INTO agg {↻ agg} @F3
  agg #2 {written}
  7 · SELECT
  <Result>
edges
  prod.events -> 2 · CREATE TEMP src
  2 · CREATE TEMP src -> temp src
  prod.recent -> 3 · CREATE TEMP src
  3 · CREATE TEMP src -> temp src
  temp src -> 5 · INSERT INTO agg
  agg -> 5 · INSERT INTO agg
  agg -> agg #2
  5 · INSERT INTO agg -> agg #2
  agg #2 -> 7 · SELECT
  7 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"24 if without else", `CREATE TEMP TABLE t AS SELECT 1 AS x;
IF c THEN CREATE OR REPLACE TEMP TABLE t AS SELECT * FROM t; END IF;
SELECT * FROM t`, `frames
  F0 IF c
  F1 lane IF c ⊂ F0
nodes
  1 · CREATE TEMP t
  temp t
  3 · CREATE TEMP t @F1
  temp t #2
  4 · SELECT
  <Result>
edges
  1 · CREATE TEMP t -> temp t
  temp t -> 3 · CREATE TEMP t
  temp t -> temp t #2
  3 · CREATE TEMP t -> temp t #2
  temp t #2 -> 4 · SELECT
  4 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"25 lane read keeps its version", `IF c THEN CREATE TEMP TABLE t AS SELECT 1 AS x; SELECT * FROM t;
ELSE CREATE TEMP TABLE t AS SELECT 2 AS x; END IF;
SELECT * FROM t`, `frames
  F0 IF c
  F1 lane IF c ⊂ F0
  F2 lane ELSE ⊂ F0
nodes
  2 · CREATE TEMP t @F1
  temp t @F1
  3 · SELECT @F1
  <Result 3> @F1
  4 · CREATE TEMP t @F2
  temp t #2
  5 · SELECT
  <Result>
edges
  2 · CREATE TEMP t -> temp t
  temp t -> 3 · SELECT
  temp t -> temp t #2
  3 · SELECT -> <Result 3>
  4 · CREATE TEMP t -> temp t #2
  temp t #2 -> 5 · SELECT
  5 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"26 cycle trap", `IF c THEN CREATE TEMP TABLE t AS SELECT 1 AS x; CREATE TEMP TABLE u AS SELECT * FROM t;
ELSE CREATE TEMP TABLE u AS SELECT 2 AS x; CREATE TEMP TABLE t AS SELECT * FROM u; END IF;
SELECT * FROM t JOIN u USING (x)`, `frames
  F0 IF c
  F1 lane IF c ⊂ F0
  F2 lane ELSE ⊂ F0
nodes
  2 · CREATE TEMP t @F1
  temp t @F1
  3 · CREATE TEMP u @F1
  4 · CREATE TEMP u @F2
  temp u @F2
  5 · CREATE TEMP t @F2
  temp t #2
  temp u #2
  6 · SELECT
  <Result>
edges
  2 · CREATE TEMP t -> temp t
  temp t -> 3 · CREATE TEMP u
  temp t -> temp t #2
  3 · CREATE TEMP u -> temp u #2
  4 · CREATE TEMP u -> temp u
  temp u -> 5 · CREATE TEMP t
  temp u -> temp u #2
  5 · CREATE TEMP t -> temp t #2
  temp t #2 -> 6 · SELECT
  temp u #2 -> 6 · SELECT
  6 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"27 case", `CASE k WHEN 1 THEN SELECT * FROM a; WHEN 2 THEN SELECT * FROM b; WHEN 3 THEN SELECT * FROM c; ELSE SELECT * FROM d; END CASE;
CASE WHEN (SELECT COUNT(*) FROM w) > 0 THEN DELETE FROM w WHERE TRUE; END CASE`, `frames
  F0 CASE k
  F1 lane WHEN 1 ⊂ F0
  F2 lane WHEN 2 ⊂ F0
  F3 lane WHEN 3 ⊂ F0
  F4 lane ELSE ⊂ F0
  F5 CASE
  F6 lane WHEN (SELECT COUNT(*) FROM w) > 0 ⊂ F5
nodes
  a @F1
  2 · SELECT @F1
  <Result 2> @F1
  b @F2
  3 · SELECT @F2
  <Result 3> @F2
  c @F3
  4 · SELECT @F3
  <Result 4> @F3
  d @F4
  5 · SELECT @F4
  <Result> @F4
  w @F6
  6 · WHEN (SELECT COUNT(*) FROM w) > 0 @F6
  7 · DELETE w @F6
  w #2 {written}
edges
  a -> 2 · SELECT
  2 · SELECT -> <Result 2>
  b -> 3 · SELECT
  3 · SELECT -> <Result 3>
  c -> 4 · SELECT
  4 · SELECT -> <Result 4>
  d -> 5 · SELECT
  5 · SELECT -> <Result>
  w -> 6 · WHEN (SELECT COUNT(*) FROM w) > 0
  w -> w #2
  7 · DELETE w -> w #2
notes
  dynamic 0, unparsed 0, cut none
`},
		{"28 loops", `LOOP INSERT INTO l1 SELECT * FROM s1; END LOOP;
REPEAT INSERT INTO r1 SELECT * FROM s2; UNTIL (SELECT COUNT(*) FROM r1) > 9 END REPEAT;
FOR r IN (SELECT * FROM t) DO INSERT INTO f1 SELECT * FROM s3; END FOR;
WHILE (SELECT COUNT(*) FROM wc) > 0 DO DELETE FROM wc WHERE TRUE; END WHILE`, `frames
  F0 LOOP
  F1 REPEAT (SELECT COUNT(*) FROM r1) > 9
  F2 FOR r IN (SELECT * FROM t)
  F3 WHILE (SELECT COUNT(*) FROM wc) > 0
nodes
  s1 @F0
  2 · INSERT INTO l1 @F0
  l1 {written} @F0
  s2 @F1
  4 · INSERT INTO r1 @F1
  r1 {written} @F1
  3 · UNTIL (SELECT COUNT(*) FROM r1) > 9 @F1
  t
  5 · FOR r IN
  r {var}
  s3 @F2
  6 · INSERT INTO f1 @F2
  f1 {written} @F2
  wc @F3
  7 · WHILE (SELECT COUNT(*) FROM wc) > 0 {↻ wc} @F3
  8 · DELETE wc @F3
  wc #2 {written} @F3
edges
  s1 -> 2 · INSERT INTO l1
  2 · INSERT INTO l1 -> l1
  s2 -> 4 · INSERT INTO r1
  4 · INSERT INTO r1 -> r1
  r1 -> 3 · UNTIL (SELECT COUNT(*) FROM r1) > 9
  t -> 5 · FOR r IN
  5 · FOR r IN -> r
  s3 -> 6 · INSERT INTO f1
  6 · INSERT INTO f1 -> f1
  wc -> 7 · WHILE (SELECT COUNT(*) FROM wc) > 0
  wc -> wc #2
  8 · DELETE wc -> wc #2
notes
  dynamic 0, unparsed 0, cut none
`},
		{"29 condition box", "IF EXISTS (SELECT 1 FROM cond_t) THEN SELECT * FROM a; END IF", `frames
  F0 IF EXISTS (SELECT 1 FROM cond_t)
  F1 lane IF EXISTS (SELECT 1 FROM cond_t) ⊂ F0
nodes
  cond_t
  1 · IF EXISTS (SELECT 1 FROM cond_t)
  a @F1
  2 · SELECT @F1
  <Result> @F1
edges
  cond_t -> 1 · IF EXISTS (SELECT 1 FROM cond_t)
  a -> 2 · SELECT
  2 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"30 exception and plain blocks", `BEGIN INSERT INTO x SELECT * FROM a; EXCEPTION WHEN ERROR THEN INSERT INTO x SELECT * FROM b; END;
BEGIN SELECT * FROM c; END;
lbl: BEGIN SELECT * FROM d; END`, `frames
  F0 BEGIN
  F1 lane BEGIN ⊂ F0
  F2 lane EXCEPTION ⊂ F0
nodes
  a @F1
  2 · INSERT INTO x @F1
  b @F2
  3 · INSERT INTO x @F2
  x {written}
  c
  5 · SELECT
  <Result 5>
  d
  7 · SELECT
  <Result>
edges
  a -> 2 · INSERT INTO x
  2 · INSERT INTO x -> x
  b -> 3 · INSERT INTO x
  3 · INSERT INTO x -> x
  c -> 5 · SELECT
  5 · SELECT -> <Result 5>
  d -> 7 · SELECT
  7 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"31 loop reads", `WHILE TRUE DO CREATE TEMP TABLE t AS SELECT 1 AS x; SELECT * FROM t; END WHILE;
WHILE TRUE DO
  WHILE TRUE DO SELECT * FROM o; END WHILE;
  INSERT INTO o SELECT 1;
END WHILE`, `frames
  F0 WHILE TRUE
  F1 WHILE TRUE
  F2 WHILE TRUE ⊂ F1
nodes
  2 · CREATE TEMP t @F0
  temp t @F0
  3 · SELECT @F0
  <Result 3> @F0
  o @F2
  6 · SELECT {↻ o} @F2
  <Result> @F2
  7 · INSERT INTO o @F1
  o #2 {written} @F1
edges
  2 · CREATE TEMP t -> temp t
  temp t -> 3 · SELECT
  3 · SELECT -> <Result 3>
  o -> 6 · SELECT
  o -> o #2
  6 · SELECT -> <Result>
  7 · INSERT INTO o -> o #2
notes
  dynamic 0, unparsed 0, cut none
`},
		{"32 table frames", `WHILE TRUE DO SELECT * FROM only_loop; SELECT * FROM both; END WHILE;
SELECT * FROM both;
IF c THEN CREATE TEMP TABLE m AS SELECT 1 AS x; SELECT * FROM m; ELSE CREATE TEMP TABLE m AS SELECT 2 AS x; END IF`, `frames
  F0 WHILE TRUE
  F1 IF c
  F2 lane IF c ⊂ F1
  F3 lane ELSE ⊂ F1
nodes
  only_loop @F0
  2 · SELECT @F0
  <Result 2> @F0
  both
  3 · SELECT @F0
  <Result 3> @F0
  4 · SELECT
  <Result 4>
  6 · CREATE TEMP m @F2
  temp m @F2
  7 · SELECT @F2
  <Result> @F2
  8 · CREATE TEMP m @F3
  temp m #2
edges
  only_loop -> 2 · SELECT
  2 · SELECT -> <Result 2>
  both -> 3 · SELECT
  both -> 4 · SELECT
  3 · SELECT -> <Result 3>
  4 · SELECT -> <Result 4>
  6 · CREATE TEMP m -> temp m
  temp m -> 7 · SELECT
  temp m -> temp m #2
  7 · SELECT -> <Result>
  8 · CREATE TEMP m -> temp m #2
notes
  dynamic 0, unparsed 0, cut none
`},
		{"33 lazy frames", "IF c THEN SET i = 1; ELSE SET i = 2; END IF;\nSELECT 1", `nodes
  4 · SELECT
  <Result>
edges
  4 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"39 dynamic in a loop", "WHILE TRUE DO EXECUTE IMMEDIATE v; CALL p.x(); EXECUTE IMMEDIATE 'SELECT * FROM t'; END WHILE", `frames
  F0 WHILE TRUE
nodes
  2 · EXECUTE IMMEDIATE @F0
  3 · CALL p.x @F0
  t {?} @F0
  4 · SELECT {dyn} @F0
  <Result> @F0
edges
  t -> 4 · SELECT
  4 · SELECT -> <Result>
notes
  dynamic 2, unparsed 0, cut none
`},
		{"depth cut", "IF a THEN IF b THEN IF c THEN IF d THEN SELECT * FROM deep; END IF; END IF; END IF; END IF", `frames
  F0 IF a
  F1 lane IF a ⊂ F0
  F2 IF b ⊂ F1
  F3 lane IF b ⊂ F2
  F4 IF c · deeper blocks merged ⊂ F3
  F5 lane IF c ⊂ F4
nodes
  deep @F5
  5 · SELECT @F5
  <Result> @F5
edges
  deep -> 5 · SELECT
  5 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"depth control", "IF a THEN IF b THEN IF c THEN SELECT * FROM deep; END IF; END IF; END IF", `frames
  F0 IF a
  F1 lane IF a ⊂ F0
  F2 IF b ⊂ F1
  F3 lane IF b ⊂ F2
  F4 IF c ⊂ F3
  F5 lane IF c ⊂ F4
nodes
  deep @F5
  4 · SELECT @F5
  <Result> @F5
edges
  deep -> 4 · SELECT
  4 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
	})
}

// TestFramesBound: the 501st frame stops the build; 500 do not.
func TestFramesBound(t *testing.T) {
	ifs := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("IF c%d THEN SELECT 1 FROM t; END IF", i)
		}

		return out
	}

	under := buildStmts(t, docStmts(ifs(MaxFrames)...))
	if under.Notes.Cut != CutNone || len(under.Frames) != 2*MaxFrames {
		t.Fatalf("control: cut %v, %d frames", under.Notes.Cut, len(under.Frames))
	}

	over := buildStmts(t, docStmts(ifs(MaxFrames+1)...))
	if over.Notes.Cut != CutFrames || over.Notes.CutStmt != 2*MaxFrames+2 || len(over.Frames) != 2*MaxFrames {
		t.Fatalf("cross: %+v, %d frames", over.Notes, len(over.Frames))
	}
}

// TestFramePositions: frames point at their keyword, lanes at their
// branch keyword (the first lane at its body), condition boxes at their
// expression.
func TestFramePositions(t *testing.T) {
	doc := strings.Join([]string{
		"/* é😀 */ IF (SELECT 1 FROM c1) THEN",
		"  SELECT 1 FROM a;",
		"ELSEIF c2 THEN SELECT 1 FROM b;",
		"ELSE SELECT 1 FROM c; END IF;",
		"lbl: LOOP SELECT 1 FROM d; END LOOP;",
		"BEGIN SELECT 1 FROM e; EXCEPTION WHEN ERROR THEN SELECT 1 FROM f; END;",
		"CASE WHEN TRUE THEN SELECT 1 FROM g; ELSE SELECT 1 FROM h; END CASE",
	}, "\n")
	g := buildSQL(t, doc)

	frames := map[string]string{}

	for i := range g.Frames {
		p := Pos{Line: g.Frames[i].Line, Column: g.Frames[i].Column}
		frames[fmt.Sprintf("%d:%d", p.Line, p.Column)] += g.FrameTitle(i) + ";"
	}

	want := []struct{ title, sub string }{
		{"IF (SELECT 1 FROM c1);", "IF ("},
		{"IF (SELECT 1 FROM c1);", "SELECT 1 FROM a"},
		{"ELSEIF c2;", "ELSEIF"},
		{"ELSE;", "ELSE SELECT"},
		{"LOOP;", "LOOP SELECT"},
		{"BEGIN;", "BEGIN SELECT"},
		{"EXCEPTION;", "EXCEPTION"},
		{"CASE;", "CASE"},
		{"WHEN TRUE;", "WHEN TRUE"},
		{"ELSE;", "ELSE SELECT 1 FROM h"},
	}

	for _, w := range want {
		p := docPos(t, doc, w.sub, 1)
		if got := frames[fmt.Sprintf("%d:%d", p.Line, p.Column)]; !strings.Contains(got, w.title) {
			t.Errorf("no frame %q at %d:%d (%q); there: %q", w.title, p.Line, p.Column, w.sub, got)
		}
	}

	checkPositions(t, &g, doc, []posCase{
		{"1 · IF (SELECT 1 FROM c1)", "(SELECT 1 FROM c1)", 1},
		{"c1", "c1", 1},
	})
}

func TestGoldenUnknown(t *testing.T) {
	runGoldens(t, []golden{
		{"38 unknown names", `SELECT * FROM t0;
CALL p.x();
SELECT * FROM t;
SELECT * FROM ds.t;
CREATE TEMP TABLE u AS SELECT 1 AS x;
SELECT * FROM u;
SELECT * FROM t0`, `nodes
  t0 {?}
  1 · SELECT
  <Result 1>
  2 · CALL p.x
  t {?}
  3 · SELECT
  <Result 3>
  ds.t
  4 · SELECT
  <Result 4>
  5 · CREATE TEMP u
  temp u
  6 · SELECT
  <Result 6>
  7 · SELECT
  <Result>
edges
  t0 -> 1 · SELECT
  t0 -> 7 · SELECT
  1 · SELECT -> <Result 1>
  t -> 3 · SELECT
  3 · SELECT -> <Result 3>
  ds.t -> 4 · SELECT
  4 · SELECT -> <Result 4>
  5 · CREATE TEMP u -> temp u
  temp u -> 6 · SELECT
  6 · SELECT -> <Result 6>
  7 · SELECT -> <Result>
notes
  dynamic 1, unparsed 0, cut none
`},
	})
}
