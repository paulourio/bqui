package lineage

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// dumpFacts is a compact text form of f for facts-level goldens.
func dumpFacts(f *facts) string {
	var b strings.Builder

	fmt.Fprintf(&b, "count %d", f.count)

	if f.failed {
		b.WriteString(" failed")
	}

	if f.cut != CutNone {
		fmt.Fprintf(&b, " cut %v", f.cut)
	}

	b.WriteString("\n")

	for i, fr := range f.frames {
		fmt.Fprintf(&b, "frame %d %s %q ⊂ %d depth %d", i, fr.label, fr.text, fr.parent, fr.depth)

		if fr.kind == FrameLane {
			fmt.Fprintf(&b, " lane %d", fr.branch)
		}

		if fr.cut {
			b.WriteString(" cut")
		}

		b.WriteString("\n")
	}

	for _, u := range f.units {
		// Units kept only as possible variable users draw nothing alone;
		// TestVarUses covers their spans.
		if !u.draws() && len(u.vars) == 0 {
			continue
		}

		fmt.Fprintf(&b, "%d %q", u.seq, u.label)

		if u.frame >= 0 {
			fmt.Fprintf(&b, " @%d", u.frame)
		}

		for _, flag := range []struct {
			on   bool
			name string
		}{{u.query, "query"}, {u.unknown, "unknown"}, {u.dynamic, "dynamic"}, {u.tempWrite, "temp"}} {
			if flag.on {
				b.WriteString(" " + flag.name)
			}
		}

		if u.target.name != "" {
			b.WriteString(" → " + refText(u.target))
		}

		if len(u.vars) > 0 {
			fmt.Fprintf(&b, " vars %s", refsText(u.vars))

			if u.block {
				b.WriteString(" block")
			}
		}

		b.WriteString("\n")

		for _, c := range u.ctes {
			fmt.Fprintf(&b, "  cte %s deps %v reads %s", c.name, c.deps, refsText(c.reads))

			if c.loop {
				b.WriteString(" loop")
			}

			b.WriteString("\n")
		}

		if u.hasWith {
			fmt.Fprintf(&b, "  final deps %v reads %s\n", u.finalDeps, refsText(u.reads))
		} else if len(u.reads) > 0 {
			fmt.Fprintf(&b, "  reads %s\n", refsText(u.reads))
		}
	}

	return b.String()
}

func refText(r ref) string {
	switch {
	case r.session:
		return "_SESSION:" + r.name
	case r.qualified:
		return r.name + "(q)"
	default:
		return r.name
	}
}

func refsText(rs []ref) string {
	parts := make([]string, len(rs))
	for i, r := range rs {
		parts[i] = refText(r)
	}

	return "[" + strings.Join(parts, " ") + "]"
}

func TestFacts(t *testing.T) {
	cases := []struct {
		name, sql, want string
	}{
		{"select join", "SELECT * FROM a JOIN p.d.b USING (id)", `count 1
1 "SELECT" query
  reads [a p.d.b(q)]
`},
		{"top with", "WITH a AS (SELECT * FROM t), b AS (SELECT * FROM a JOIN `p.d.u` u ON TRUE) SELECT * FROM b, b.items", `count 1
1 "SELECT" query
  cte a deps [] reads [t]
  cte b deps [0] reads [p.d.u(q)]
  final deps [1] reads []
`},
		{"recursive", "WITH RECURSIVE r AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM r WHERE n < 3) SELECT * FROM r", `count 1
1 "SELECT" query
  cte r deps [] reads [] loop
  final deps [0] reads []
`},
		{"recursive forward", "WITH RECURSIVE a AS (SELECT * FROM b), b AS (SELECT * FROM a) SELECT * FROM b", `count 1
1 "SELECT" query
  cte a deps [] reads [] loop
  cte b deps [0] reads []
  final deps [1] reads []
`},
		{"pipe", "FROM t |> JOIN u USING (id) |> WHERE x IN (SELECT y FROM v) |> CALL tvf(TABLE w) |> UNION ALL (SELECT * FROM z) |> AS q |> EXTEND (SELECT 1 FROM e) AS k", `count 1
1 "SELECT" query
  reads [t u v w z e]
`},
		{"pipe with", "FROM s3 |> WITH w AS (FROM ww) |> JOIN w USING (id)", `count 1
1 "SELECT" query
  reads [s3 ww]
`},
		{"pipe insert", "FROM s |> WHERE TRUE |> INSERT INTO dst", `count 1
1 "INSERT INTO dst" → dst
  reads [s]
`},
		{"pipe export", "FROM s4 |> EXPORT DATA OPTIONS (uri = 'gs://x/*', format = 'CSV')", `count 1
1 "EXPORT DATA"
  reads [s4]
`},
		{"pipe create", "FROM s2 |> CREATE TEMP TABLE pt", `count 1
1 "CREATE TEMP pt" temp → pt
  reads [s2]
`},
		{"tvf", "SELECT * FROM ML.PREDICT(MODEL m.mm, TABLE ds.t), UNNEST([1]) AS x, orders o JOIN o.items i ON TRUE, ds.orders2, orders2.items", `count 1
1 "SELECT" query
  reads [ds.t(q) orders ds.orders2(q)]
`},
		{"names", "SELECT * FROM `proj.ds.events_*`, `region-us`.INFORMATION_SCHEMA.JOBS, my-proj.ds.t, `p`.`d`.`t`, `p.d.t`", `count 1
1 "SELECT" query
  reads [proj.ds.events_*(q) region-us.INFORMATION_SCHEMA.JOBS(q) my-proj.ds.t(q) p.d.t(q)]
`},
		{"session", "CREATE TEMPORARY TABLE _SESSION.tt AS SELECT * FROM _SESSION.src", `count 1
1 "CREATE TEMP tt" temp → _SESSION:tt
  reads [_SESSION:src]
`},
		{"correlated", "SELECT (SELECT COUNT(*) FROM o.items) AS n, (SELECT 1 FROM x) FROM orders o", `count 1
1 "SELECT" query
  reads [orders x]
`},
		{"quoted dotted", "SELECT * FROM orders o, `o.items` AS z", `count 1
1 "SELECT" query
  reads [orders o.items(q)]
`},
		{"subquery with", "SELECT * FROM (WITH t AS (SELECT * FROM src) SELECT * FROM t), t", `count 1
1 "SELECT" query
  reads [src t]
`},
		{"create kinds", `CREATE TABLE c CLONE src;
CREATE TABLE l LIKE src2;
CREATE TABLE cp COPY src3;
CREATE MATERIALIZED VIEW mv AS SELECT * FROM src4;
CREATE SNAPSHOT TABLE snap CLONE src5;
CREATE TEMP FUNCTION f() AS ((SELECT 1 FROM fsrc));
CREATE MODEL mdl OPTIONS (model_type = 'linear_reg') AS SELECT * FROM train;
CREATE TEMP TABLE e (x INT64)`, `count 8
1 "CREATE TABLE c" → c
  reads [src]
2 "CREATE TABLE l" → l
3 "CREATE TABLE cp" → cp
  reads [src3]
4 "CREATE MATERIALIZED VIEW mv" → mv
  reads [src4]
5 "CREATE SNAPSHOT TABLE snap" → snap
  reads [src5]
7 "CREATE MODEL mdl"
  reads [train]
8 "CREATE TEMP e" temp → e
`},
		{"dml", `MERGE t T USING (SELECT * FROM s) S ON T.id = S.id WHEN MATCHED THEN UPDATE SET x = (SELECT 1 FROM q) WHEN NOT MATCHED THEN INSERT ROW;
UPDATE t SET x = 1 FROM s WHERE EXISTS (SELECT 1 FROM s.arr);
DELETE FROM t2 WHERE id IN (SELECT id FROM s2);
TRUNCATE TABLE t4;
DROP TABLE t5;
INSERT t VALUES ((SELECT 1 FROM q));
LOAD DATA INTO TEMP TABLE ld FROM FILES (format = 'CSV', uris = ['gs://x']);
EXPORT DATA OPTIONS (uri = 'gs://x/*', format = 'CSV') AS SELECT * FROM ex;
ASSERT (SELECT COUNT(*) FROM chk) > 0 AS 'nonempty'`, `count 9
1 "MERGE t" → t
  reads [s q]
2 "UPDATE t" → t
  reads [s]
3 "DELETE t2" → t2
  reads [s2]
4 "TRUNCATE t4" → t4
6 "INSERT INTO t" → t
  reads [q]
7 "LOAD DATA ld" temp → ld
8 "EXPORT DATA"
  reads [ex]
9 "ASSERT"
  reads [chk]
`},
		{"variables", `DECLARE x, z INT64 DEFAULT (SELECT COUNT(*) FROM a);
DECLARE y INT64;
SET x = (SELECT 1 FROM b);
SET (x, y) = (SELECT AS STRUCT 1, 2 FROM c);
SET y = 3;
SET @@dataset_id = 'ds';
BEGIN TRANSACTION;
COMMIT TRANSACTION;
@{optimizer_hint = 1} SELECT * FROM hinted`, `count 9
1 "DECLARE x, z" vars [x z]
  reads [a]
2 "DECLARE y" vars [y]
3 "SET x" vars [x]
  reads [b]
4 "SET (x, y)" vars [x y]
  reads [c]
5 "SET y" vars [y]
9 "SELECT" query
  reads [hinted]
`},
		{"execute and call", `EXECUTE IMMEDIATE v USING (SELECT 1 FROM u) AS p;
CALL p.proc(1, (SELECT 1 FROM ct))`, `count 2
1 "EXECUTE IMMEDIATE" unknown
  reads [u]
2 "CALL p.proc" unknown
  reads [ct]
`},
		{"if", "IF EXISTS (SELECT 1 FROM cond_t) THEN SELECT 1; ELSEIF (SELECT 1 FROM c2) THEN SELECT 2; ELSE SELECT * FROM e; END IF", `count 4
frame 0 IF "EXISTS (SELECT 1 FROM cond_t)" ⊂ -1 depth 1
frame 1 IF "EXISTS (SELECT 1 FROM cond_t)" ⊂ 0 depth 1 lane 0
frame 2 ELSEIF "(SELECT 1 FROM c2)" ⊂ 0 depth 1 lane 1
frame 3 ELSE "" ⊂ 0 depth 1 lane 2
1 "IF EXISTS (SELECT 1 FROM cond_t)"
  reads [cond_t]
2 "SELECT" @1 query
1 "ELSEIF (SELECT 1 FROM c2)" @2
  reads [c2]
3 "SELECT" @2 query
4 "SELECT" @3 query
  reads [e]
`},
		{"loops", `WHILE (SELECT COUNT(*) FROM wc) > 0 DO DELETE FROM wc WHERE TRUE; END WHILE;
LOOP BREAK; END LOOP;
REPEAT SET i = i + 1; UNTIL (SELECT 1 FROM rc) END REPEAT;
FOR r IN (SELECT * FROM t) DO SELECT r.x; END FOR`, `count 8
frame 0 WHILE "(SELECT COUNT(*) FROM wc) > 0" ⊂ -1 depth 1
frame 1 LOOP "" ⊂ -1 depth 1
frame 2 REPEAT "(SELECT 1 FROM rc)" ⊂ -1 depth 1
frame 3 FOR "r IN (SELECT * FROM t)" ⊂ -1 depth 1
1 "WHILE (SELECT COUNT(*) FROM wc) > 0" @0
  reads [wc]
2 "DELETE wc" @0 → wc
6 "SET i" @2 vars [i]
5 "UNTIL (SELECT 1 FROM rc)" @2
  reads [rc]
7 "FOR r IN" vars [r]
  reads [t]
8 "SELECT" @3 query
`},
		{"case and block", `CASE (SELECT k FROM ck) WHEN 1 THEN SELECT 1; ELSE SELECT 2; END CASE;
BEGIN SELECT 1; EXCEPTION WHEN ERROR THEN SELECT 2; END;
lbl: BEGIN SELECT 9; END`, `count 8
frame 0 CASE "(SELECT k FROM ck)" ⊂ -1 depth 1
frame 1 WHEN "1" ⊂ 0 depth 1 lane 0
frame 2 ELSE "" ⊂ 0 depth 1 lane 1
frame 3 BEGIN "" ⊂ -1 depth 1
frame 4 BEGIN "" ⊂ 3 depth 1 lane 0
frame 5 EXCEPTION "" ⊂ 3 depth 1 lane 1
1 "CASE (SELECT k FROM ck)"
  reads [ck]
2 "SELECT" @1 query
3 "SELECT" @2 query
5 "SELECT" @4 query
6 "SELECT" @5 query
8 "SELECT" query
`},
		{"frame depth", "IF a THEN IF b THEN IF c THEN IF d THEN SELECT 1; END IF; END IF; END IF; END IF", `count 5
frame 0 IF "a" ⊂ -1 depth 1
frame 1 IF "a" ⊂ 0 depth 1 lane 0
frame 2 IF "b" ⊂ 1 depth 2
frame 3 IF "b" ⊂ 2 depth 2 lane 0
frame 4 IF "c" ⊂ 3 depth 3 cut
frame 5 IF "c" ⊂ 4 depth 3 lane 0
5 "SELECT" @5 query
`},
		{"definitions", "CREATE PROCEDURE p.pr() BEGIN SELECT * FROM prsrc; END;\nCREATE TABLE FUNCTION tf(x INT64) AS SELECT * FROM tfsrc", "count 2\n"},
		{"broken", "SELECT * FROM t WHERE x = 'abc", "count 1 failed\n"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := dumpFacts(parse(c.sql))
			if got != c.want {
				t.Errorf("facts of %q:\n%s\nwant:\n%s", c.sql, got, c.want)
			}
		})
	}
}

// TestFactsDump prints the facts of $LINEAGE_SQL (a debugging aid).
func TestFactsDump(t *testing.T) {
	sql := os.Getenv("LINEAGE_SQL")
	if sql == "" {
		t.Skip("LINEAGE_SQL not set")
	}

	t.Log("\n" + dumpFacts(parse(sql)))
}

func TestMayDraw(t *testing.T) {
	for _, s := range []string{"SET i = 0", "DECLARE x INT64 DEFAULT 0", "SET y = 'a' || 'b'"} {
		if mayDraw(s) {
			t.Errorf("mayDraw(%q) = true", s)
		}
	}

	for _, s := range []string{"select 1", "Insert t values (1)", "if x then end if", "set x = (from t)"} {
		if !mayDraw(s) {
			t.Errorf("mayDraw(%q) = false", s)
		}
	}
}

func TestContainsFold(t *testing.T) {
	cases := []struct {
		s, kw string
		want  bool
	}{
		{"x from y", "FROM", true},
		{"FrOm", "FROM", true},
		{"fro", "FROM", false},
		{"", "FROM", false},
		{"seleCT", "SELECT", true},
	}

	for _, c := range cases {
		if got := containsFold(c.s, c.kw); got != c.want {
			t.Errorf("containsFold(%q, %q) = %v", c.s, c.kw, got)
		}
	}
}
