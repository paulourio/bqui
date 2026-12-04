# Lineage tab

A Lineage bottom tab, placed before History, draws the open query's table lineage from its SQL alone. Source tables, temp tables and written tables are nodes. Each statement is a box, and a box with a top-level `WITH` expands into the DAG of its CTEs. bqui reads no job history and calls no BigQuery API to draw it, and it builds nothing while the tab and the lineage window are both closed. The feature is experimental: `[ui.lineage] enabled = false` removes it completely.

**Status:** planned 2026-12-03 on master `442eb1c`, branch `worktree-lineage`. The user agreed to the decisions below in chat the same day. Nothing is built yet.

## Decisions (2026-12-03)

- **Where:** a bottom tab named Lineage, between Job info and History. A button at the tab's top-right opens the same graph in a window. The Workbooks context menu gets no Lineage item.
- **Switch:** `[ui.lineage] enabled` (default `true`) in the user file and in the Settings window. With `false`, bqui shows no tab, no View menu item and no window, and it parses nothing for lineage. Turning the switch off while bqui runs closes the lineage windows and drops the cached facts, layouts and view states.
- **Static only:** the graph comes from parsing the SQL. Job history stays a separate, later feature (see the roadmap's Extras).
- **Written tables:** permanent tables a statement writes (`INSERT`, `MERGE`, `UPDATE`, `DELETE`, `CREATE TABLE`, `CREATE VIEW`) are output nodes, drawn apart from temp tables.
- **CTEs:** only a statement's top-level `WITH` expands. A CTE nested in another CTE or in a subquery belongs to its parent: its table reads count as the parent's reads.
- **Control flow:** dashed frames, with one lane per `IF` or `CASE` branch and one frame per loop. A ↻ badge replaces back edges.
- **`EXECUTE IMMEDIATE`:** partial lineage, never a refusal. See [Dynamic SQL](#dynamic-sql).
- **Broken SQL:** after 2 s of failing to parse, the last good graph turns grey under a banner.
- **Zoom and minimap:** as in the Execution graph. The zoom, the expanded boxes, the selection and the node in view survive every rebuild.
- **Direction:** left to right by default. The canvas menu's Layout › Left to Right / Top to Bottom switches it for every query, and bqui remembers the choice.

## What the graph shows

For a script with two statements, the second holding three CTEs, the collapsed graph is:

```
┌─────────────┐
│ prod.users  │──┐  ┌────────────────────┐   ┌─────────────┐
└─────────────┘  ├─▶│ ▸ 1 CREATE TEMP    │──▶│ temp active │──┐
┌─────────────┐  │  └────────────────────┘   └─────────────┘  │  ┌──────────────────┐  ┌──────────┐
│ prod.events │──┘                                            ├─▶│ ▸ 2 SELECT       │─▶│ <Result> │
└─────────────┘                                               │  │   3 CTEs         │  └──────────┘
┌──────────────────┐                                          │  └──────────────────┘
│ billing.invoices │──────────────────────────────────────────┘
└──────────────────┘
```

Expanding statement 2 routes each read to the CTE that makes it:

```
                       ┌ ▾ 2 SELECT ─────────────────────────────────┐
┌─────────────┐        │  ┌───────┐                                  │
│ temp active │────────┼─▶│ daily │──┐                               │
└─────────────┘        │  └───────┘  │  ┌────────┐   ┌──────────┐    │  ┌──────────┐
┌──────────────────┐   │  ┌───────┐  ├─▶│ joined │──▶│ final    │────┼─▶│ <Result> │
│ billing.invoices │───┼─▶│ spend │──┘  └────────┘   │ SELECT   │    │  └──────────┘
└──────────────────┘   │  └───────┘                  └──────────┘    │
                       └─────────────────────────────────────────────┘
```

### Nodes

| Kind | Label | Made by |
|---|---|---|
| Table | the name as written, without backquotes | a read of a table, view, wildcard table or `INFORMATION_SCHEMA` view |
| Temp table | `temp name`, then `#2`, `#3` for rewrites | `CREATE TEMP TABLE`, or a write to an existing temp table |
| Written table | the name, drawn with a heavier border | a write to a permanent table or view |
| Statement box | statement number, kind and target (`3 · INSERT INTO agg`) | every statement that reads or writes a table |
| CTE | the CTE's name | a top-level `WITH` entry, visible while its box is expanded |
| Final query | `SELECT` | the query body after the `WITH`, visible while its box is expanded |
| Result | `<Result>` for the last query statement, `<Result 4>` for an earlier one | each statement of query kind |
| Dynamic box | `EXECUTE IMMEDIATE` or `CALL name` | dynamic SQL that bqui cannot read, and procedure calls |

A query with a single statement opens with its box expanded, because the box would otherwise hide the whole graph.

### Edges and versions

An edge runs from what a statement reads to the statement, and from the statement to what it writes. A write to a name that already has a node creates a new version node (`temp t #2`), so a statement that reads and rewrites one table, such as `CREATE OR REPLACE TEMP TABLE t AS SELECT * FROM t`, never closes a cycle. Writes in different branches of one `IF` or `CASE` feed a single version, because either branch may produce it. `UPDATE`, `MERGE` and `DELETE` read their own target implicitly, and the graph draws no edge for that read.

### Control flow

```
               ┌╌ IF full ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┐
┌─────────────┐╎ ┌──────────────────┐      ╎
│ prod.events │╎▶│ ▸ 2 CREATE TEMP  │──────╎──┐
└─────────────┘╎ └──────────────────┘      ╎  │  ┌──────────┐
               ├╌ ELSE ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┤  ├─▶│ temp src │──┐
┌─────────────┐╎ ┌──────────────────┐      ╎  │  └──────────┘  │
│ prod.recent │╎▶│ ▸ 3 CREATE TEMP  │──────╎──┘                │
└─────────────┘╎ └──────────────────┘      ╎                   │
               └╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┘                   │
   ┌───────────────────────────────────────────────────────────┘
   │  ┌╌ WHILE i < 3 ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┐
   │  ╎ ┌──────────────────────┐     ╎  ┌──────────┐  ┌────────────┐  ┌──────────┐
   └──╎▶│ ▸ 5 INSERT INTO agg ↻│─────╎─▶│ temp agg │─▶│ ▸ 7 SELECT │─▶│ <Result> │
      ╎ └──────────────────────┘     ╎  └──────────┘  └────────────┘  └──────────┘
      └╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┘
```

- `IF … ELSEIF … ELSE` and `CASE` draw one frame with a lane per branch. `LOOP`, `WHILE`, `REPEAT` and `FOR … IN` draw one frame labelled with the loop's condition, cut at 40 characters. A `BEGIN … EXCEPTION` block draws a lane for the handler, while a plain `BEGIN … END` draws no frame.
- A frame holds its statement boxes. A table node sits in the innermost frame that holds every statement reading or writing it, and at the top level when no single frame holds them all.
- Inside a loop, a statement that reads what the same loop writes gets a ↻ badge ("reads agg from the previous iteration") instead of an edge back to an earlier node.
- Frames nest at most 3 deep. A deeper statement joins the third frame, which names the cut in its label.
- `DECLARE` and `SET` without a subquery draw nothing. With a subquery, they draw a box with its reads and no output.

### Dynamic SQL

- When `EXECUTE IMMEDIATE` takes a string literal, bqui parses the literal after the outer parse returns, because the parser lock is not reentrant. The literal's statements are drawn as usual, each with a "dynamic" badge. Literals nested in those literals are not parsed.
- Any other `EXECUTE IMMEDIATE` (a variable, `||`, `FORMAT`) and every `CALL` become a grey dashed box labelled "reads and writes unknown", placed in its frame.
- A banner reports the count, such as "Partial lineage: 2 dynamic statements". Clicking it moves the editor to the first one.
- After the first unknown box, an unqualified name that no static statement creates gets a "?" badge, because the dynamic statement may have created it as a temp table. A qualified name such as `project.dataset.table` cannot be a temp table and gets no badge.

### Names

- A CTE name hides a table of the same name in its scope. Table names are matched as written, with backquotes removed and `` `p.d.t` `` equal to `` `p`.`d`.`t` ``. bqui does not yet prefix the default project or dataset, so `ds.t` and `proj.ds.t` draw two nodes.
- A path whose first part is a range variable in scope, as in `FROM orders o, o.items` or `JOIN o.items`, is an array scan, not a table. Range variables are the aliases, explicit or implicit, of the `FROM` items to the left, plus those of enclosing queries.
- Temp table names are case-sensitive, as in the Temp Tables group: `Stage` and `stage` are two tables.
- `TABLE t` arguments of table-valued functions, such as `ML.PREDICT(MODEL m, TABLE t)`, are reads. Function and model names draw no node.
- Pipe syntax counts: `FROM t |> JOIN u` reads both tables.

## Interaction

- **Click** goes to the innermost element under the pointer: a CTE inside an expanded box inside a loop frame inside an `IF` lane is the CTE, and a point in a box's title bar or padding is the box. Where two rectangles touch, the deeper one wins, and at equal depth the one with the larger node index wins. The canvas must paint the elements of each depth in node index order, so that the element that wins is the one drawn on top.
- **Click** on a box, a CTE or a temp table moves the editor to its SQL (the statement, the CTE's name, the `CREATE`) and focuses it. A double click or the ▸ disclosure expands or collapses a box.
- **Table node menu:** Copy Name, and Preview, which opens the inspector's Preview tab as the explorer's Preview does.
- **Canvas menu:** Expand All, Collapse All, Layout ›, Zoom to Fit, Copy Image.
- **Zoom:** pinch and ⌘-scroll between 0.2× and 2×, as `appkit.MagnifyingScroll` gives the Execution graph. The minimap appears when the graph overflows the view (`plan.Overflows`).
- **Window:** the button opens one lineage window per editor window, and pressing it again brings that window forward. The window draws the same graph as its editor window's tab with its own view state, follows that editor window to whichever query it opens, and closes with it.

## Broken SQL

The graph rebuilds after bqpls publishes diagnostics, the trigger the Workbooks tables loader already uses. A statement that fails to parse keeps the last good graph on screen. If parsing still fails 2 s later, the graph turns grey at 45% opacity under the banner "SQL does not parse (line 14): showing the version from 14:02:31". Zoom, scrolling and the minimap keep working, while clicks that move the editor stay off because the stored positions may be stale. The next successful parse clears the grey. A document that has never parsed shows a note in place of the graph.

## Pipeline

1. **Trigger.** The Workbooks tables loader, `app.DocTablesLoader`, already fetches `bqpls/statements` after each diagnostics push, debounced and one request at a time. When lineage is enabled and the tab or the window is visible, the same fetch also builds the lineage graph. Becoming visible calls `Refresh` once. No other goroutine or timer is added.
2. **Facts per statement.** The builder, `lineage.Builder`, keeps a memo from statement text to `StmtFacts`, holding only the current statements' entries, like `app.TempFinder`. An edit therefore reparses only the statements whose text changed. An `IF` or a loop is one top-level statement, so an edit inside it reparses the whole block.
3. **Pruned walk.** Inside `sqlorder.ParseScript`'s callback, the walk descends into select lists, `WHERE`, `ON`, `GROUP BY`, `HAVING`, `QUALIFY` and `ORDER BY` only when their source text contains `SELECT` or `FROM`. `FROM` covers pipe subqueries. The callback copies plain Go values out and keeps no AST handle, as bqlang's lifetime contract requires.
4. **Link.** A pass in Go alone, with no parse, walks the facts in statement order. It keeps the current version of each written name, assigns the nodes to frames and emits the `Graph`. The pass is linear in the number of facts.
5. **Project.** Collapsed boxes are a view of the graph: an edge whose end sits inside a collapsed box moves to the box, and duplicates merge. Expanding a box changes the projection without rebuilding the graph.
6. **Lay out.** The layout is layered and compound. It lays out each expanded box and each frame first, which gives that group's size. The enclosing level then places the group as one node of that size. Layers and orders are computed without axes, and a final step maps them to x and y for either direction.
7. **Draw.** One canvas draws only the nodes and edges that meet the dirty rectangle. Nodes are kept sorted along the layer axis, so drawing and hit testing find them by binary search.

### Data structures

```go
// Package lineage: pure Go, no AppKit.
type Graph struct {
	Strings []string // interned names and labels
	Nodes   []Node
	Out     []int32 // CSR: edges of node i are Adj[Out[i]:Out[i+1]]
	Adj     []int32
	Frames  []Frame
	Notes   Notes // dynamic count, unparsed statements, the bound that cut the build
}

type Node struct {
	Key     uint64 // stable identity (FNV-1a of kind, name, statement ordinal)
	Name    uint32 // index into Strings
	Kind    NodeKind
	Flags   NodeFlags // dynamic, unknown, ↻, written
	Version uint16
	Parent  int32 // enclosing statement box, or -1
	Frame   int32 // enclosing frame, or -1
	Line    int32 // editor position for clicks (1-based, UTF-16 columns)
	Column  int32
}
```

The graph holds no pointers, so the garbage collector does not scan its arrays. At the caps below it takes about 80 KB for nodes and 16 KB for edges. The `Key` field lets the view keep its state when an edit renumbers the nodes: a table's key is its name, a box's key is its kind, target and position among boxes of that kind, and a CTE's key is its box's key plus its name.

The layout cache keeps each group's ordering, the costly part of a layout: the layering and up to twelve barycenter sweeps, which stop once a level has no crossings. Its key is the group's key plus a 64-bit hash of the group's member keys and of the edges between its members. An ordering does not depend on the direction, the interface size, the node sizes or which member boxes are collapsed. Switching direction or text size therefore reuses every entry, expanding a box orders only that box, and an edit inside one statement orders only that statement's box again. Geometry is computed again on every layout, in time linear in the nodes and edges. The cache holds 256 orderings and 65,536 indices, and the least recently used ordering goes first.

## Layout decisions (2026-12-03)

Package `internal/dag` holds the layout; it knows nothing about lineage or plans. The coordinator accepted these choices for chain B, and the user has not objected:

- **Scale outside the layout.** The view passes node sizes, insets and gaps already scaled to the interface size, because text measured at 18 pt is not a fixed multiple of its width at 13 pt.
- **Execution graph.** The function `plan.LayoutAt` is an adapter over `dag`, checked against the code it replaced on 400 random plans and on three plans at the caps (a 2,000-stage chain, a 2,000-stage layer and a 1,999-consumer star), at every size from 9 to 24 pt. Layers, orders, edges and crossings are identical for acyclic plans without repeated inputs. Coordinates are identical at 13 pt. At other sizes they differ by less than 1e-7 pt up to the caps, because `dag` adds sizes along a row or a column where the old code multiplied them, and the rounding grows with the drawing: about 1e-10 pt at 250 stages and 4.4e-8 pt for the 2,000-stage layer at 21 pt.
- **Plans BigQuery does not return.** In a cycle, the edge that closes it no longer adds a layer. A stage listed as its own input draws no edge, and an input listed twice draws one edge. Two stages with one ID each get a node of their own, where the old code put both in the first layer; `plan.Layout.Nodes` keeps the last one listed.
- **Caps.** The layout keeps the first 2,000 nodes and 4,000 edges in input order and reports what it cut in `dag.Dropped`, which names each limit reached. In the Execution graph, `plan.Layout.Dropped` counts the stages left out, for a "Showing N of M stages" note, and `DroppedInputs` counts the inputs left out. Groups nest at most 16 levels in the layout; a deeper node joins its ancestor's level. The 3-deep frame rule above is the builder's and comes first. Past 2,000 stages the Execution graph draws the first 2,000 without a note for now; chain C adds the note for both graphs.
- **Back edges.** An edge whose lifted ends close a cycle inside one level, such as a frame that writes a top-level table and reads it again, is marked `Back`. An edge between two lanes stays in one layer and is not. Such an edge leaves the bottom of one lane and enters the top of the next (in Top to Bottom), so its curve crosses both lanes; chain C decides how to draw it before the canvas relies on it.

The type `lineage.View` holds one view's state: the magnification, the key of the node in view with its offset, the expanded keys and the selected key. Views live in memory per document URI, for up to 64 documents (least recently used first out). Only the direction is saved, as `UIState.LineageLayout`.

## Bounds

| Bound | Value | At the bound |
|---|---|---|
| Live document | 256 KiB (`lineage.MaxLiveBytes`) | The tab stops following edits and offers a Build Lineage button, which builds once up to the parser's 1 MiB (`sqlorder.MaxSQLBytes`) |
| AST nodes visited per build | 100,000 (`MaxWalkNodes`) | The build stops at that statement |
| Graph nodes, edges | 2,000 and 4,000 (`MaxNodes`, `MaxEdges`) | The build stops at that statement |
| CTEs per box | 300 (`MaxCTEs`) | The rest fold into a "+N more" node |
| Frame depth, frames | 3 and 500 | Deeper statements join the third frame; the build stops at the 501st frame |
| Dynamic literal depth | 1 | Nested literals stay unparsed |
| Layout input | 2,000 nodes, 4,000 edges, 16 nesting levels (`dag.MaxNodes`, `MaxEdges`, `MaxDepth`) | The rest is cut in input order and reported; deeper nodes join the 16th level |
| Layout cache | 256 orderings, 65,536 indices (`dag.MaxCacheEntries`, `MaxCacheInts`) | Least recently used ordering out |
| View states | 64 documents, 1,024 expanded keys each | Oldest document out; oldest expansion forgotten |
| Labels | 80 characters, conditions 40 | Cut with an ellipsis, full text on hover |

When a build stops, everything built before the bound stays drawn, and a banner names the bound and the statement where the build stopped. Each bound has a test that crosses it and a control just under it.

The 256 KiB limit comes from the probe below: parsing a 355 KB script grew the parser's WASM memory by 43.5 MiB, and that memory never shrinks. bqpls parses the same text on every edit, so the growth may happen anyway; checking that is the first task of chain A.

## Measured (2026-12-03)

The probe `zz_lineage_probe_test.go` ran in `internal/sqlorder` through `go test -overlay`, outside the tree. The machine was loaded at the time (several P-cores at 35–60%), so the table reports only deterministic counts. Timings are pending and need a pinned run, as described in the per-chain plan.

| Script | Size | AST nodes, full walk / pruned | Allocations, full / pruned |
|---|---|---|---|
| 1 statement, 3 CTEs | 2.7 KB | 952 / 112 | 0.2 / 0.03 MiB |
| 10 statements × 5 CTEs | 45 KB | 15,720 / 1,742 | 3.0 / 0.5 MiB |
| 40 statements × 10 CTEs | 355 KB | 124,880 / 13,362 | 23.7 / 3.7 MiB |

The parser's WASM instance holds 44 MiB after its first parse, and bqpls already pays that cost in every window. The lineage graph adds no second parser.

### Layout (2026-12-04)

`BenchmarkLayout`, `BenchmarkCull` and `BenchmarkNewGraph` in `internal/dag`, and `BenchmarkLayoutAt` against `BenchmarkRefLayoutAt` in `internal/plan`, ran at commit 9654ab2 on an i9-13900K. Each run was pinned to P-core CPU 8, whose SMT sibling is offline, and a watchdog re-pinned every thread every 10 ms, because this host moves pinned processes back to the E-cores. Each benchmark ran in 10 rounds of 300 ms, and a round started only when CPU 8 and all but one other P-core thread were under 10% busy and CPU pressure (`some avg10`) was under 5. During the runs the other P-core threads peaked at 11% (27% on CPU 0 during the plan rounds), and the E-cores at 32%. The table gives medians; every spread is within ±12%.

"Caps" graphs have 2,000 nodes. The graph `flatCap` has 4,000 random edges, `compoundCap` nests groups up to 8 levels deep under 4,000 random edges, and `lineageCap` has 124 statements of 12 CTEs with 2,582 edges. "Warm" reuses every cached ordering, and "expand one" expands a box whose ordering is not cached yet.

| Case | Cold | Warm | Expand one box |
|---|---|---|---|
| Execution graph fixture, 13 stages | 2.2 µs | | |
| Lineage S, M, L | 1.0 µs, 25 µs, 113 µs | 0.9 µs, 4.7 µs, 25 µs | |
| `lineageCap` | 0.58 ms | 94 µs | 116 µs |
| `compoundCap` | 1.94 ms | 347 µs | 344 µs |
| `flatCap` | 3.77 ms | 358 µs | |
| Complete bipartite 63 × 63, star, chain | 1.42 ms, 176 µs, 163 µs | | |

A warm layout at the caps and the first expansion of a box each take at most 0.36 ms, below the 2 ms target. With a warm cache, a direction switch costs the same as a warm layout, because only the geometry is computed again. The method `Hit` takes 361 ns, or 332 ns when the point misses every node. The method `NodesIn` takes 196 ns for a 1,200 × 800 pt view. Neither allocates. The function `NewGraph` takes 0.20 to 0.31 ms at the caps.

| Execution graph | `plan.LayoutAt` over `dag` | Code it replaced | Allocations, new / old |
|---|---|---|---|
| Fixture, 13 stages | 6.9 µs | 23.4 µs | 116 / 308 |
| 200 crossed stages | 77 µs | 474 µs | 359 / 2,652 |
| 2,000 random stages | 3.05 ms | 32.6 ms | 2,327 / 13,227 |

Two changes in this round lowered cold layouts without changing any result. The sweeps now stop at zero crossings, and levels of more than 64 edges count crossings with counting sorts. On 52 fixtures and random graphs, the crossings and a hash of every rectangle, layer and order matched the earlier code. In the A/B against commit 0acd3e3, cold layouts at the caps fell by 53% to 69%, the 13-stage fixture by 55%, and the chain and star by 69% and 75%. Three cases rose by less than 1% (p ≈ 0.04), and none of the warm cases runs the sweeps.

## Work chains

Each chain is planned, implemented and reviewed on its own worktree, then merged on one integration branch with one full `make vm-smoke` at its tip.

- **A, `internal/lineage`:** statement facts (pruned walk, scopes, range variables, temp versions, frames, dynamic literals), the link pass, the bounds, and the `Builder` memo. Linux tests use golden edge lists for every rule above, keys that stay stable across edits elsewhere, a parse counter that proves the memo, and each bound with its control. The chain also adds `BenchmarkBuild` (S, M, L and an edit to one statement) and checks whether bqpls already grows WASM memory for large documents.
- **B, `internal/dag`:** a generic layered compound layout with direction, projection of collapsed groups and the layout cache. The Execution graph's `plan.LayoutAt` becomes an adapter over it, and a golden test keeps its current layouts identical. Tests cover non-overlap, layer monotonicity, containment, the direction transpose and the caps.
- **C, UI** (after A and B): the tab, the `[ui.lineage] enabled` switch in `internal/settings/schema.go` (with the generated `docs/settings.md` table and the Settings window row), the window, drawing and culling, the menus, the minimap shared with the Execution graph, view state, the grey overlay on a fake clock, and help text. The smoke flow `lineage` (quick) opens a script, expands a box, clicks a CTE, breaks and fixes the SQL, and turns the switch off and on. The flow `lineage-window` (slow) opens, follows and closes the window.

A and B can run in parallel. The tab's name goes into `bottomTabNames`, so saved layouts, which store tab names instead of indexes, keep working.
