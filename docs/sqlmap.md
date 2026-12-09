# Statement boxes in the execution graph

Clicking a stage in the Exec Graph tab boxes the parts of the statement's SQL that the stage computes, as the BigQuery console does in its execution graph. BigQuery's plan (`ExplainQueryStage`) carries no source positions, so bqui infers the boxes from the plan's step text and the parsed statement. The package `internal/sqlmap` holds that inference. It has no UI and no I/O, and it is tested on Linux.

**Status:** built on `feat/ji-sqlmap` (2026-12-07), not merged. Phase A is the mapping. Phase B is the statement pane on the left of the Exec Graph tab, in main windows and Results windows. The test corpus holds 36 captured plans (34 captured from BigQuery for this work, plus the recorded fixture and a null control over it), with expectations written by hand (see [Tests](#tests)).

## How a stage maps to SQL

The function `Build(ctx, sql, plan)` parses the statement once (`Index`) and maps every stage (`MapPlan`). The result gives each stage a list of boxes: byte offsets, UTF-16 offsets for `NSTextView`, a kind, the step that drew the box, and a weak flag.

The index records, with byte spans: each SELECT block and its select items; FROM sources (tables, CTEs, subqueries, `UNNEST`, table functions) with their range variables; column references resolved against those scopes; function, aggregate and analytic calls with their shapes (`DISTINCT`, `ORDER BY` and `LIMIT` inside the call, literal arguments, window partition and order); `GROUP BY` clauses, whose ordinals, select-list names and `GROUP BY ALL` resolve to the columns they stand for; joins with their equality pairs; the conjuncts of `WHERE`, `HAVING`, `QUALIFY` and `ON`; query-level `ORDER BY` and `LIMIT`; and the table a DDL or DML statement writes. A pipe query is one block whose references are never boxed.

The plan side reads variables through `internal/plan` (`ParseStage`, `Resolver.Explain`), the same parser the stage panel uses. A tracer follows each variable to the columns it derives from. Two BigQuery rewrites need care:

- **Grouping-flag wrappers.** When a block mixes `COUNT(DISTINCT x)` with other aggregates, BigQuery groups by `x` and wraps values as `if(equal($g, 1), $x, NULL)`, where the flag `$g` is defined nowhere. The tracer sees through such a wrapper and marks the value as deduplicated. An `IF` whose test reads a real column is the user's own and is traced as a call.
- **Two-phase aggregates.** `SHARD_X`/`ROOT_X`, `X_SHARD`/`X_ROOT` and `SUM_OF_COUNTS` over `COUNT` are phases of one SQL call, so later phases box the same call. An `ANY_VALUE` that carries another aggregate through a stage draws nothing.

The captured plans write several steps in their own forms: `COUNT(*)` is `COUNT_STAR()`; `STRING_AGG` runs as `SHARD_ARRAY_AGG` and `MULTI_KEY_STRING_ARRAY_AGG`; `SORT` puts its `LIMIT` in a substep of its own; JOIN keys come after commas, and a cross join reads `CROSS ALL WITH ALL`; filters use `is_null`, `not`, `between` and `in`; a TIMESTAMP literal appears as epoch seconds; struct fields appear as paths (`totals.visits`); a table read twice in a stage gets a copy suffix (`shakespeare__1_`); and a READ of identical tables says "(1 similar table omitted)".

Each step kind has one rule:

| Step | Boxes |
|---|---|
| READ of a table | the FROM path whose name is a suffix of the READ's table, and the column references that source owns |
| AGGREGATE | each aggregate's SQL call; the `GROUP BY` whose items equal the traced keys; the `COUNT(DISTINCT x)` a key deduplicates |
| COMPUTE | a non-aggregate call with the same name and traced columns |
| FILTER | the conjunct with the same operator, literal and traced columns |
| JOIN | the join of the same family whose pairs hold the traced `ON` columns |
| ANALYTIC_FUNCTION | the analytic call with the same name and window shape |
| SORT | the window or query-level `ORDER BY` with the same directions and, when the keys trace, the same columns |
| LIMIT | the query-level `LIMIT` with the same number |
| WRITE to a table | the statement's target |

A qualified reference follows its named source. A bare column belongs to the single source in scope that can provide it. For a bare column in a correlated subquery, the matcher checks the inner sources first. It can follow the column to an outer source when the inner sources are known to exclude it. A table gets its known columns from its READ steps and a CTE from its output names. Both `UNNEST(t.arr) AS e` and the shorthand `t.arr AS e` map `e.field` to `arr.field` on `t`. An unknown projection, an ambiguous match or a shared `USING` column leaves the reference unowned. BigQuery lists at most 16 columns per READ. Once a READ reaches that limit, a missing column could still belong to that source. [BigQuery query plan](https://docs.cloud.google.com/bigquery/docs/query-plan-explanation#step_overview)

## Ambiguity

A rule draws a box only when exactly one part of the statement fits. When several fit, or none, the stage gets no box for that step. Two refinements apply:

- **Weak matches.** When the plan side does not trace to columns, a call, window or filter still matches by name and shape when that shape occurs once in the statement. Weak matches are drawn like the others. Names BigQuery uses in its own rewrites (`ANY_VALUE`, `IF`, `COUNT` of an untraced value, `ARRAY_AGG` without `ORDER BY` or `LIMIT`) never match this way, nor do filters on `0`, `1`, `NULL`, `TRUE`, `FALSE` or `''`.
- **Affinity.** A step with several fits settles on the SQL block that the stage's other steps matched, and only when it has exactly one option there. In the fixture, stage S01 reads a table that two CTEs read and groups by keys that fit two blocks; only one block appears in both lists, and both steps take it. READ steps also claim sources exclusively: a READ left with one candidate takes it and leaves the others, and a READ's `WHERE` picks the source it names. Several strong candidates of one aggregate settle on the block of the step's own `GROUP BY`. Identical calls in one block count as one computation, and a stage with as many same-shape window calls as the SQL holds computes them all.

A plan can compute things the statement text does not hold: a view's body reads the view's base tables. A trace records the READ tables its columns come from. A column from a table the SQL does not name makes every value built on it foreign, and a foreign value matches nothing. A strong match also requires the references inside the SQL part to resolve to a table with that path, so `SUM(x)` over one table does not stand for `SUM(x)` over another. A stage that reads, itself or through its inputs, only tables the SQL lacks draws no weak box.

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

Steps, substeps and variables per stage are bounded by `internal/plan`. The method `MapPlan` checks its context before each step, so the 5 s limit of the app's mapper holds inside a large stage too.

## Tests

The test `TestCorpus` maps every case under `internal/sqlmap/testdata/corpus`. Each case holds a statement, a plan and the boxes a reader expects, worked out by hand from the SQL and the plan's steps. The `want` lines list what a perfect mapper draws; the `nested` lines list true parts inside a wanted part, which the mapper drops when it draws the outer one. A drawn box that is in neither list is false and fails the test, so precision must stay at 100%. A wanted box the mapper does not draw is a miss, and recall is reported, not gated. Each case's `.golden` file records what the mapper draws, to catch regressions.

The test `TestLiveCapture` (build tag `live`) captured 34 of the cases from BigQuery on 2026-12-07. It ran each statement that reads only `bigquery-public-data`, with the cache off and at most 20 MiB billed, and wrote the plan's stages after replacing identifiers with placeholders; a grep for the project ID, job IDs and email addresses finds none. Two statements were not captured: one names a table that does not exist, and the other was rewritten after BigQuery rejected it, then captured.

| Mapper | Source | Cases | Wanted | Drawn | True | Wanted drawn | Precision | Recall |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| before the captured formats (`bd2a18bd`) | captured | 36 | 207 | 167 | 167 | 153 | 100% | 74% |
| `d42f4a6a` and later | captured | 36 | 207 | 214 | 214 | 199 | 100% | 96% |
| `d42f4a6a` and later | synthetic | 5 | 24 | 24 | 24 | 24 | 100% | 100% |

The misses left on the captured set: the joins of a three-way self-join (their keys trace, but both joins hold the same column pairs), a boolean column as a filter, the second branch of a `UNION ALL` whose READ the plan folds into the first, a `QUALIFY` on a window, `SAFE_CAST`, `COALESCE` over an omitted read, and a filter between two copies of one table.

The review's false-box cases are tests of their own: a view's body (`TestViewBody`, `TestViewBodyThroughCTE`), another table with the same column names (`TestOtherTableSameColumn`), a SORT on another column (`TestSortColumns`) and a symmetric self-join (`TestSymmetricSelfJoin`). Before the fix they drew five false boxes; now they draw none.

Negative controls run through `go test -overlay`. Without the wrapper rule, the uniqueness check, qualifier scopes, UTF-16 offsets, the mismatch check, the foreign flag, the table fit, the sort columns, the one-option rule of affinity, or the per-step time check, a test fails.

## Cost

Indexing walks the syntax tree under bqlang's shared parser lock, and every node visit calls into the WASM parser. Unpinned runs on the Linux host gave about 0.85 ms to index the fixture, 63 ms for 64 KiB of generated analytic SQL and 0.3 ms to map the fixture's plan. These numbers carry no load record, so they are indicative only. Controlled timings, and timings on the test Macs, are pending:

```
go test ./internal/sqlmap -run '^$' -bench . -count 5
```

## Known misses and later work

- `ANY_VALUE(t.words)` in the fixture gets no box, because its argument traces to an aggregate and not to a column.
- A CTE's output alias is not resolved to its expression, so `ORDER BY shared` and `n > 30` match by shape (weak) instead of by columns.
- `SELECT DISTINCT` and semi and anti joins (`IN` and `EXISTS` subqueries) draw no box.
- A join's keys are compared by column name, not by the source each side reads, so joins that pair the same columns between different aliases stay ambiguous.
- Clicking a box to select the stages that compute it is not built.
