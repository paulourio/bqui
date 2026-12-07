# Statement boxes in the execution graph

Clicking a stage in the Exec Graph tab boxes the parts of the statement's SQL that the stage computes, as the BigQuery console does in its execution graph. BigQuery's plan (`ExplainQueryStage`) carries no source positions, so bqui infers the boxes from the plan's step text and the parsed statement. The package `internal/sqlmap` holds that inference. It has no UI and no I/O, and it is tested on Linux.

**Status:** phase A, the mapping, is built on `feat/ji-sqlmap` (2026-12-07). Phase B, the SQL pane in the Exec Graph tab, is in progress. The test corpus holds one captured plan; the rest are written by hand or wait for the live capture (see [Tests](#tests)).

## How a stage maps to SQL

The function `Build(ctx, sql, plan)` parses the statement once (`Index`) and maps every stage (`MapPlan`). The result gives each stage a list of boxes: byte offsets, UTF-16 offsets for `NSTextView`, a kind, the step that drew the box, and a weak flag.

The index records, with byte spans: each SELECT block and its select items; FROM sources (tables, CTEs, subqueries, `UNNEST`, table functions) with their range variables; column references resolved against those scopes; function, aggregate and analytic calls with their shapes (`DISTINCT`, `ORDER BY` and `LIMIT` inside the call, literal arguments, window partition and order); `GROUP BY` clauses, whose ordinals, select-list names and `GROUP BY ALL` resolve to the columns they stand for; joins with their equality pairs; the conjuncts of `WHERE`, `HAVING`, `QUALIFY` and `ON`; query-level `ORDER BY` and `LIMIT`; and the table a DDL or DML statement writes. A pipe query is one block whose references are never boxed.

The plan side reads variables through `internal/plan` (`ParseStage`, `Resolver.Explain`), the same parser the stage panel uses. A tracer follows each variable to the columns it derives from. Two BigQuery rewrites need care:

- **Grouping-flag wrappers.** When a block mixes `COUNT(DISTINCT x)` with other aggregates, BigQuery groups by `x` and wraps values as `if(equal($g, 1), $x, NULL)`, where the flag `$g` is defined nowhere. The tracer sees through such a wrapper and marks the value as deduplicated. An `IF` whose test reads a real column is the user's own and is traced as a call.
- **Two-phase aggregates.** `SHARD_X`/`ROOT_X`, `X_SHARD`/`X_ROOT` and `SUM_OF_COUNTS` over `COUNT` are phases of one SQL call, so later phases box the same call. An `ANY_VALUE` that carries another aggregate through a stage draws nothing.

Each step kind has one rule:

| Step | Boxes |
|---|---|
| READ of a table | the FROM path whose name is a suffix of the READ's table, and the column references that source owns |
| AGGREGATE | each aggregate's SQL call; the `GROUP BY` whose items equal the traced keys; the `COUNT(DISTINCT x)` a key deduplicates |
| COMPUTE | a non-aggregate call with the same name and traced columns |
| FILTER | the conjunct with the same operator, literal and traced columns |
| JOIN | the join of the same family whose pairs hold the traced `ON` columns |
| ANALYTIC_FUNCTION | the analytic call with the same name and window shape |
| SORT | the window or query-level `ORDER BY` with the same directions |
| LIMIT | the query-level `LIMIT` with the same number |
| WRITE to a table | the statement's target |

A reference belongs to a source when its qualifier names that source, or when it is unqualified and no other source of its block can hold that name. A table's known columns are the names its READ steps list; a CTE's are its output names. A source with unknown columns (`SELECT *`, an unaliased `UNNEST`) leaves the block's unqualified names unowned, and so does a `USING` column.

## Ambiguity

A rule draws a box only when exactly one part of the statement fits. When several fit, or none, the stage gets no box for that step. Two refinements apply:

- **Weak matches.** When the plan side does not trace to columns, a call, window or filter still matches by name and shape when that shape occurs once in the statement. Weak matches are drawn like the others. Names BigQuery uses in its own rewrites (`ANY_VALUE`, `IF`, `COUNT` of an untraced value, `ARRAY_AGG` without `ORDER BY` or `LIMIT`) never match this way, nor do filters on `0`, `1`, `NULL`, `TRUE`, `FALSE` or `''`.
- **Affinity.** A step with several fits settles on the SQL block that the stage's other steps matched. In the fixture, stage S01 reads a table that two CTEs read and groups by keys that fit two blocks; only one block appears in both lists, and both steps take it.

When the plan reads tables and none of them appears in the SQL, the SQL is not this plan's statement. Then no stage gets a box, and the map's note says so.

A box inside another box of the same stage is dropped, so `SUM(word_count)` is boxed and `word_count` inside it is not.

## Bounds

| Input | Bound | At the bound |
|---|---|---|
| Statement text | 1 MiB (`MaxSQLBytes`, BigQuery's own limit) | no boxes; the note names the limit |
| Syntax nodes visited | 100,000 (`MaxIndexNodes`) | no boxes: a part cannot be proven unique on part of the tree |
| Syntax depth | 1,000 (`MaxIndexDepth`) | as for nodes |
| Plan expression | depth 64, 4,096 nodes | the expression matches nothing |
| Trace | 32 nested expansions, 64 columns | the value counts as untraced |
| Stages | 2,000 (`MaxMapStages`) | later stages get no boxes; note |
| Boxes per stage | 256 (`MaxBoxesPerStage`) | the first 256 in source order; `More` counts the rest |
| Boxes per map | 65,536 (`MaxBoxes`) | later stages get none; note |

Steps, substeps and variables per stage are bounded by `internal/plan`. The method `MapPlan` checks its context once per stage.

## Tests

The test `TestCorpus` maps every case under `internal/sqlmap/testdata/corpus`. Each case holds a statement, a plan and the boxes a reader expects, worked out by hand from the rules above. A box that is not expected fails the test, so precision must stay at 100%. A missed box is reported, and recall is not gated. Each case's `.golden` file records what the mapper draws, to catch regressions.

| Source | Cases | Expected boxes | Drawn | Right |
|---|---:|---:|---:|---:|
| captured (the fixture `internal/plan/testdata/job.json`) | 1 | 38 | 38 | 38 |
| synthetic (plans written by hand) | 12 | 64 | 64 | 64 |
| pending (SQL only) | 24 | — | — | — |

The synthetic plans follow the format of the captured one, and several formats in them are guesses. They count as evidence only after the live capture replaces them:

```
BQUI_LIVE_PROJECT=<project> go test -tags live ./internal/sqlmap -run TestLiveCapture -v -count=1
go test ./internal/sqlmap -run TestCorpus -update
```

The capture runs each statement that reads only `bigquery-public-data` with the cache off and at most 20 MiB billed. It writes the plan's stages after replacing the project ID, script dataset names and email addresses with placeholders. Cases captured from SQL only have no expectations yet: `TestCorpus` lists them as unreviewed until someone writes their `want` lines.

Negative controls run through `go test -overlay`. Without the wrapper rule, without the uniqueness check, without qualifier scopes, with byte counts for UTF-16 offsets, or without the mismatch check, the corpus or `TestUTF16` fails.

## Cost

Indexing walks the syntax tree under bqlang's shared parser lock, and every node visit calls into the WASM parser. Unpinned runs on the Linux host gave about 0.85 ms to index the fixture, 63 ms for 64 KiB of generated analytic SQL and 0.3 ms to map the fixture's plan. These numbers carry no load record, so they are indicative only. Controlled timings, and timings on the test Macs, are pending:

```
go test ./internal/sqlmap -run '^$' -bench . -count 5
```

## Known misses and later work

- `ANY_VALUE(t.words)` in the fixture gets no box, because its argument traces to an aggregate and not to a column.
- A CTE's output alias is not resolved to its expression, so `ORDER BY shared` and `n > 30` match by shape (weak) instead of by columns.
- `SELECT DISTINCT`, semi and anti joins (`IN` and `EXISTS` subqueries) and `AVG` draw no box.
- Clicking a box to select the stages that compute it is not built.
