package lineage

import (
	"os"
	"testing"
)

type golden struct {
	name, sql, want string
}

// runGoldens builds each case and compares its dump. With
// LINEAGE_GOLDEN_PRINT set, it prints every dump instead (to review a
// new case by eye before pasting it in).
func runGoldens(t *testing.T, cases []golden) {
	t.Helper()

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := buildSQL(t, c.sql)
			got := dump(&g)

			if os.Getenv("LINEAGE_GOLDEN_PRINT") != "" {
				t.Logf("%s:\n%s", c.name, got)

				return
			}

			if got != c.want {
				t.Errorf("graph of\n%s\ngot:\n%s\nwant:\n%s", c.sql, got, c.want)
			}

			checkBatched(t, docStmts(split(c.sql)...))
		})
	}
}

func TestGoldenNames(t *testing.T) {
	runGoldens(t, []golden{
		{"01 join", "SELECT * FROM a JOIN b USING (id)", `nodes
  a
  b
  1 · SELECT
  <Result>
edges
  a -> 1 · SELECT
  b -> 1 · SELECT
  1 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"02 design example", `CREATE TEMP TABLE active AS
SELECT u.id FROM prod.users u JOIN prod.events e USING (id);
WITH daily AS (SELECT * FROM active),
     spend AS (SELECT * FROM billing.invoices),
     joined AS (SELECT * FROM daily JOIN spend USING (id))
SELECT * FROM joined`, `nodes
  prod.users
  prod.events
  1 · CREATE TEMP active
  temp active
  billing.invoices
  2 · SELECT
  2 · SELECT › daily
  2 · SELECT › spend
  2 · SELECT › joined
  2 · SELECT › SELECT
  <Result>
edges
  prod.users -> 1 · CREATE TEMP active
  prod.events -> 1 · CREATE TEMP active
  1 · CREATE TEMP active -> temp active
  temp active -> 2 · SELECT › daily
  billing.invoices -> 2 · SELECT › spend
  2 · SELECT › daily -> 2 · SELECT › joined
  2 · SELECT › spend -> 2 · SELECT › joined
  2 · SELECT › joined -> 2 · SELECT › SELECT
  2 · SELECT › SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"03 backquotes", "SELECT * FROM `p.d.t`;\nSELECT * FROM `p`.`d`.`t`;\nSELECT * FROM p.d.t", `nodes
  p.d.t
  1 · SELECT
  <Result 1>
  2 · SELECT
  <Result 2>
  3 · SELECT
  <Result>
edges
  p.d.t -> 1 · SELECT
  p.d.t -> 2 · SELECT
  p.d.t -> 3 · SELECT
  1 · SELECT -> <Result 1>
  2 · SELECT -> <Result 2>
  3 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"04 qualification", "SELECT * FROM ds.t;\nSELECT * FROM proj.ds.t", `nodes
  ds.t
  1 · SELECT
  <Result 1>
  proj.ds.t
  2 · SELECT
  <Result>
edges
  ds.t -> 1 · SELECT
  1 · SELECT -> <Result 1>
  proj.ds.t -> 2 · SELECT
  2 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"05 cte hides table", "WITH t AS (SELECT 1 AS x) SELECT * FROM t;\nSELECT * FROM t", `nodes
  1 · SELECT
  1 · SELECT › t
  1 · SELECT › SELECT
  <Result 1>
  t
  2 · SELECT
  <Result>
edges
  1 · SELECT › t -> 1 · SELECT › SELECT
  1 · SELECT › SELECT -> <Result 1>
  t -> 2 · SELECT
  2 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"06 cte case", "WITH Daily AS (SELECT * FROM src) SELECT * FROM daily", `nodes
  src
  1 · SELECT
  1 · SELECT › Daily
  1 · SELECT › SELECT
  <Result>
edges
  src -> 1 · SELECT › Daily
  1 · SELECT › Daily -> 1 · SELECT › SELECT
  1 · SELECT › SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"07 nested cte", "WITH a AS (WITH inner_c AS (SELECT * FROM deep) SELECT * FROM inner_c) SELECT * FROM a", `nodes
  deep
  1 · SELECT
  1 · SELECT › a
  1 · SELECT › SELECT
  <Result>
edges
  deep -> 1 · SELECT › a
  1 · SELECT › a -> 1 · SELECT › SELECT
  1 · SELECT › SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"08 subquery with", "SELECT * FROM (WITH t AS (SELECT * FROM src) SELECT * FROM t) AS s JOIN t USING (id)", `nodes
  src
  t
  1 · SELECT
  <Result>
edges
  src -> 1 · SELECT
  t -> 1 · SELECT
  1 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"09 recursive", "WITH RECURSIVE r AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM r WHERE n < 3) SELECT * FROM r;\nWITH RECURSIVE a AS (SELECT * FROM b), b AS (SELECT * FROM a) SELECT * FROM b", `nodes
  1 · SELECT
  1 · SELECT › r {↻}
  1 · SELECT › SELECT
  <Result 1>
  2 · SELECT
  2 · SELECT › a {↻}
  2 · SELECT › b
  2 · SELECT › SELECT
  <Result>
edges
  1 · SELECT › r -> 1 · SELECT › SELECT
  1 · SELECT › SELECT -> <Result 1>
  2 · SELECT › a -> 2 · SELECT › b
  2 · SELECT › b -> 2 · SELECT › SELECT
  2 · SELECT › SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"10 range variables", `SELECT * FROM orders o, o.items;
SELECT * FROM orders o JOIN o.items i ON TRUE;
SELECT * FROM ds.orders2, orders2.items;
SELECT * FROM orders o, UNNEST(o.items) AS it;
WITH b AS (SELECT 1 AS x) SELECT * FROM b, b.items;
SELECT (SELECT COUNT(*) FROM o.items) AS n FROM orders o;
UPDATE t SET x = 1 FROM s WHERE EXISTS (SELECT 1 FROM s.arr);
SELECT * FROM ` + "`o.items`" + ` AS z`, `nodes
  orders
  1 · SELECT
  <Result 1>
  2 · SELECT
  <Result 2>
  ds.orders2
  3 · SELECT
  <Result 3>
  4 · SELECT
  <Result 4>
  5 · SELECT
  5 · SELECT › b
  5 · SELECT › SELECT
  <Result 5>
  6 · SELECT
  <Result 6>
  s
  7 · UPDATE t
  t {written}
  o.items
  8 · SELECT
  <Result>
edges
  orders -> 1 · SELECT
  orders -> 2 · SELECT
  orders -> 4 · SELECT
  orders -> 6 · SELECT
  1 · SELECT -> <Result 1>
  2 · SELECT -> <Result 2>
  ds.orders2 -> 3 · SELECT
  3 · SELECT -> <Result 3>
  4 · SELECT -> <Result 4>
  5 · SELECT › b -> 5 · SELECT › SELECT
  5 · SELECT › SELECT -> <Result 5>
  6 · SELECT -> <Result 6>
  s -> 7 · UPDATE t
  7 · UPDATE t -> t
  o.items -> 8 · SELECT
  8 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"11 temp case", "CREATE TEMP TABLE Stage AS SELECT 1 AS x;\nSELECT * FROM stage;\nSELECT * FROM Stage", `nodes
  1 · CREATE TEMP Stage
  temp Stage
  stage
  2 · SELECT
  <Result 2>
  3 · SELECT
  <Result>
edges
  1 · CREATE TEMP Stage -> temp Stage
  temp Stage -> 3 · SELECT
  stage -> 2 · SELECT
  2 · SELECT -> <Result 2>
  3 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"12 session", "CREATE TEMP TABLE _SESSION.tt AS SELECT 1 AS c;\nSELECT * FROM _SESSION.tt;\nSELECT * FROM tt", `nodes
  1 · CREATE TEMP tt
  temp tt
  2 · SELECT
  <Result 2>
  3 · SELECT
  <Result>
edges
  1 · CREATE TEMP tt -> temp tt
  temp tt -> 2 · SELECT
  temp tt -> 3 · SELECT
  2 · SELECT -> <Result 2>
  3 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"13 tvf", "SELECT * FROM ML.PREDICT(MODEL m, TABLE t);\nSELECT * FROM f(TABLE g(TABLE inner_t));\nWITH c AS (SELECT * FROM src) SELECT * FROM f(TABLE c)", `nodes
  t
  1 · SELECT
  <Result 1>
  inner_t
  2 · SELECT
  <Result 2>
  src
  3 · SELECT
  3 · SELECT › c
  3 · SELECT › SELECT
  <Result>
edges
  t -> 1 · SELECT
  1 · SELECT -> <Result 1>
  inner_t -> 2 · SELECT
  2 · SELECT -> <Result 2>
  src -> 3 · SELECT › c
  3 · SELECT › c -> 3 · SELECT › SELECT
  3 · SELECT › SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"14 pipe", `FROM t |> JOIN u USING (id) |> WHERE x IN (SELECT y FROM v) |> CALL tvf(TABLE w) |> UNION ALL (SELECT * FROM z) |> AS q |> EXTEND (SELECT 1 FROM e) AS k;
FROM s3 |> WITH w AS (FROM ww) |> JOIN w USING (id);
FROM s |> INSERT INTO dst;
FROM s4 |> EXPORT DATA OPTIONS (uri = 'gs://x/*', format = 'CSV')`, `nodes
  t
  u
  v
  w
  z
  e
  1 · SELECT
  <Result 1>
  s3
  ww
  2 · SELECT
  <Result>
  s
  3 · INSERT INTO dst
  dst {written}
  s4
  4 · EXPORT DATA
edges
  t -> 1 · SELECT
  u -> 1 · SELECT
  v -> 1 · SELECT
  w -> 1 · SELECT
  z -> 1 · SELECT
  e -> 1 · SELECT
  1 · SELECT -> <Result 1>
  s3 -> 2 · SELECT
  ww -> 2 · SELECT
  2 · SELECT -> <Result>
  s -> 3 · INSERT INTO dst
  3 · INSERT INTO dst -> dst
  s4 -> 4 · EXPORT DATA
notes
  dynamic 0, unparsed 0, cut none
`},
		{"15 wildcard and information schema", "SELECT * FROM `proj.ds.events_*`;\nCALL p.x();\nSELECT * FROM `region-us`.INFORMATION_SCHEMA.JOBS", `nodes
  proj.ds.events_*
  1 · SELECT
  <Result 1>
  2 · CALL p.x
  region-us.INFORMATION_SCHEMA.JOBS
  3 · SELECT
  <Result>
edges
  proj.ds.events_* -> 1 · SELECT
  1 · SELECT -> <Result 1>
  region-us.INFORMATION_SCHEMA.JOBS -> 3 · SELECT
  3 · SELECT -> <Result>
notes
  dynamic 1, unparsed 0, cut none
`},
	})
}

func TestGoldenStatements(t *testing.T) {
	runGoldens(t, []golden{
		{"16 create", `CREATE TABLE p.d.x AS SELECT * FROM a;
CREATE TEMP TABLE e (x INT64);
CREATE VIEW v AS SELECT * FROM b;
CREATE MATERIALIZED VIEW mv AS SELECT * FROM c;
CREATE TABLE cl CLONE src;
CREATE TABLE cp COPY src3;
CREATE TABLE l LIKE src2;
CREATE SNAPSHOT TABLE snap CLONE src5;
CREATE MODEL mdl OPTIONS (model_type = 'linear_reg') AS SELECT * FROM train;
CREATE TEMP FUNCTION f() AS ((SELECT 1 FROM fsrc));
CREATE PROCEDURE p.pr() BEGIN SELECT * FROM prsrc; END`, `nodes
  a
  1 · CREATE TABLE p.d.x
  p.d.x {written}
  2 · CREATE TEMP e
  temp e
  b
  3 · CREATE VIEW v
  v {written}
  c
  4 · CREATE MATERIALIZED VIEW mv
  mv {written}
  src
  5 · CREATE TABLE cl
  cl {written}
  src3
  6 · CREATE TABLE cp
  cp {written}
  7 · CREATE TABLE l
  l {written}
  src5
  8 · CREATE SNAPSHOT TABLE snap
  snap {written}
  train
  9 · CREATE MODEL mdl
edges
  a -> 1 · CREATE TABLE p.d.x
  1 · CREATE TABLE p.d.x -> p.d.x
  2 · CREATE TEMP e -> temp e
  b -> 3 · CREATE VIEW v
  3 · CREATE VIEW v -> v
  c -> 4 · CREATE MATERIALIZED VIEW mv
  4 · CREATE MATERIALIZED VIEW mv -> mv
  src -> 5 · CREATE TABLE cl
  5 · CREATE TABLE cl -> cl
  src3 -> 6 · CREATE TABLE cp
  6 · CREATE TABLE cp -> cp
  7 · CREATE TABLE l -> l
  src5 -> 8 · CREATE SNAPSHOT TABLE snap
  8 · CREATE SNAPSHOT TABLE snap -> snap
  train -> 9 · CREATE MODEL mdl
notes
  dynamic 0, unparsed 0, cut none
`},
		{"17 insert", `INSERT INTO t (a) SELECT a FROM s;
INSERT t VALUES ((SELECT 1 FROM q));
INSERT INTO ` + "`p.d.t2`" + ` WITH w AS (SELECT 1 FROM ws) SELECT x FROM w`, `nodes
  s
  1 · INSERT INTO t
  t {written}
  q
  2 · INSERT INTO t
  t #2 {written}
  ws
  3 · INSERT INTO p.d.t2
  3 · INSERT INTO p.d.t2 › w
  3 · INSERT INTO p.d.t2 › SELECT
  p.d.t2 {written}
edges
  s -> 1 · INSERT INTO t
  1 · INSERT INTO t -> t
  t -> t #2
  q -> 2 · INSERT INTO t
  2 · INSERT INTO t -> t #2
  ws -> 3 · INSERT INTO p.d.t2 › w
  3 · INSERT INTO p.d.t2 › w -> 3 · INSERT INTO p.d.t2 › SELECT
  3 · INSERT INTO p.d.t2 › SELECT -> p.d.t2
notes
  dynamic 0, unparsed 0, cut none
`},
		{"18 merge", `SELECT * FROM t;
MERGE t T USING (SELECT * FROM s) S ON T.id = S.id WHEN MATCHED THEN UPDATE SET x = (SELECT 1 FROM q) WHEN NOT MATCHED THEN INSERT ROW`, `nodes
  t
  1 · SELECT
  <Result>
  s
  q
  2 · MERGE t
  t #2 {written}
edges
  t -> 1 · SELECT
  t -> t #2
  1 · SELECT -> <Result>
  s -> 2 · MERGE t
  q -> 2 · MERGE t
  2 · MERGE t -> t #2
notes
  dynamic 0, unparsed 0, cut none
`},
		{"19 dml", `UPDATE t SET x = 1 FROM s WHERE t.id = s.id;
DELETE FROM t2 WHERE id IN (SELECT id FROM s2);
TRUNCATE TABLE t4;
LOAD DATA INTO ld.t FROM FILES (format = 'CSV', uris = ['gs://x']);
LOAD DATA INTO TEMP TABLE lt FROM FILES (format = 'CSV', uris = ['gs://x']);
EXPORT DATA OPTIONS (uri = 'gs://x/*', format = 'CSV') AS SELECT * FROM ex;
ASSERT (SELECT COUNT(*) FROM chk) > 0 AS 'nonempty'`, `nodes
  s
  1 · UPDATE t
  t {written}
  s2
  2 · DELETE t2
  t2 {written}
  3 · TRUNCATE t4
  t4 {written}
  4 · LOAD DATA ld.t
  ld.t {written}
  5 · LOAD DATA lt
  temp lt
  ex
  6 · EXPORT DATA
  chk
  7 · ASSERT
edges
  s -> 1 · UPDATE t
  1 · UPDATE t -> t
  s2 -> 2 · DELETE t2
  2 · DELETE t2 -> t2
  3 · TRUNCATE t4 -> t4
  4 · LOAD DATA ld.t -> ld.t
  5 · LOAD DATA lt -> temp lt
  ex -> 6 · EXPORT DATA
  chk -> 7 · ASSERT
notes
  dynamic 0, unparsed 0, cut none
`},
		{"20 script statements", `DECLARE y INT64;
DECLARE x INT64 DEFAULT (SELECT COUNT(*) FROM a);
SET y = 3;
SET x = (SELECT 1 FROM b);
SET (x, y) = (SELECT AS STRUCT 1, 2 FROM c);
SET @@dataset_id = 'ds';
DROP TABLE t5;
BEGIN TRANSACTION;
COMMIT TRANSACTION;
@{optimizer_hint = 1} SELECT * FROM hinted`, `nodes
  a
  2 · DECLARE x
  x {var}
  b
  4 · SET x
  x #2 {var}
  c
  5 · SET (x, y)
  x #3 {var}
  y {var}
  hinted
  10 · SELECT
  <Result>
edges
  a -> 2 · DECLARE x
  2 · DECLARE x -> x
  b -> 4 · SET x
  4 · SET x -> x #2
  c -> 5 · SET (x, y)
  5 · SET (x, y) -> x #3
  5 · SET (x, y) -> y
  hinted -> 10 · SELECT
  10 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"21 versions", `CREATE TEMP TABLE t AS SELECT 1 AS x;
CREATE OR REPLACE TEMP TABLE t AS SELECT * FROM t;
INSERT INTO agg SELECT * FROM t;
INSERT INTO agg SELECT * FROM t;
SELECT * FROM agg`, `nodes
  1 · CREATE TEMP t
  temp t
  2 · CREATE TEMP t
  temp t #2
  3 · INSERT INTO agg
  agg {written}
  4 · INSERT INTO agg
  agg #2 {written}
  5 · SELECT
  <Result>
edges
  1 · CREATE TEMP t -> temp t
  temp t -> 2 · CREATE TEMP t
  2 · CREATE TEMP t -> temp t #2
  temp t #2 -> 3 · INSERT INTO agg
  temp t #2 -> 4 · INSERT INTO agg
  3 · INSERT INTO agg -> agg
  agg -> agg #2
  4 · INSERT INTO agg -> agg #2
  agg #2 -> 5 · SELECT
  5 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"22 results", "SELECT 1;\nSELECT 2", `nodes
  1 · SELECT
  <Result 1>
  2 · SELECT
  <Result>
edges
  1 · SELECT -> <Result 1>
  2 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
	})
}

func TestGoldenDynamic(t *testing.T) {
	runGoldens(t, []golden{
		{"34 literals", `EXECUTE IMMEDIATE 'SELECT * FROM t';
EXECUTE IMMEDIATE "CREATE TEMP TABLE x AS SELECT 1 AS c";
SELECT * FROM x;
EXECUTE IMMEDIATE '''SELECT 1 FROM tq''';
EXECUTE IMMEDIATE r'SELECT 1 FROM tr'`, `nodes
  t
  1 · SELECT {dyn}
  <Result 1>
  2 · CREATE TEMP x {dyn}
  temp x
  3 · SELECT
  <Result 3>
  tq
  4 · SELECT {dyn}
  <Result 4>
  tr
  5 · SELECT {dyn}
  <Result>
edges
  t -> 1 · SELECT
  1 · SELECT -> <Result 1>
  2 · CREATE TEMP x -> temp x
  temp x -> 3 · SELECT
  3 · SELECT -> <Result 3>
  tq -> 4 · SELECT
  4 · SELECT -> <Result 4>
  tr -> 5 · SELECT
  5 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut none
`},
		{"35 not literals", `SELECT 1;
EXECUTE IMMEDIATE v;
EXECUTE IMMEDIATE 'SELECT ' || 'b';
EXECUTE IMMEDIATE FORMAT('SELECT * FROM %s', 't');
EXECUTE IMMEDIATE b'SELECT 1'`, `nodes
  1 · SELECT
  <Result>
  2 · EXECUTE IMMEDIATE
  3 · EXECUTE IMMEDIATE
  4 · EXECUTE IMMEDIATE
  5 · EXECUTE IMMEDIATE
edges
  1 · SELECT -> <Result>
notes
  dynamic 4, unparsed 0, cut none
`},
		{"36 call", "CALL p.proc(1, (SELECT 1 FROM ct))", `nodes
  ct
  1 · CALL p.proc
edges
  ct -> 1 · CALL p.proc
notes
  dynamic 1, unparsed 0, cut none
`},
		{"37 broken literal", "EXECUTE IMMEDIATE 'SELEC 1'", `nodes
  1 · EXECUTE IMMEDIATE
edges
notes
  dynamic 1, unparsed 0, cut none
`},
	})
}
