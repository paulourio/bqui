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

The layout cache maps a group's key and a content hash (members, expanded set, direction, interface scale) to that group's local layout. The cache holds 256 entries and evicts the least recently used one. Expanding one box therefore lays out only that box and the levels above it, and an edit inside one statement lays out only that statement's box again.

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
| Layout cache | 256 groups | Least recently used group out |
| View states | 64 documents, 1,024 expanded keys each | Oldest document out; oldest expansion forgotten |
| Labels | 80 characters, conditions 40 | Cut with an ellipsis, full text on hover |

When a build stops, everything built before the bound stays drawn, and a banner names the bound and the statement where the build stopped. Each bound has a test that crosses it and a control just under it.

The 256 KiB limit was set because a parse grows the parser's WASM memory and that memory never shrinks. The check in [WASM memory](#wasm-memory-2026-12-03) found that bqpls grows it at least as far for the same document, so the lineage parse added no pages in any shape tried. The limit stays for now; the user decides whether to drop it together with the Build Lineage button.

## Measured (2026-12-03)

The probe `zz_lineage_probe_test.go` ran in `internal/sqlorder` through `go test -overlay`, outside the tree. The machine was loaded at the time (several P-cores at 35–60%), so the table reports only deterministic counts. Timings are pending and need a pinned run, as described in the per-chain plan.

| Script | Size | AST nodes, full walk / pruned | Allocations, full / pruned |
|---|---|---|---|
| 1 statement, 3 CTEs | 2.7 KB | 952 / 112 | 0.2 / 0.03 MiB |
| 10 statements × 5 CTEs | 45 KB | 15,720 / 1,742 | 3.0 / 0.5 MiB |
| 40 statements × 10 CTEs | 355 KB | 124,880 / 13,362 | 23.7 / 3.7 MiB |

The lineage graph adds no second parser: it shares the WASM instance that bqpls already holds.

### WASM memory (2026-12-03)

The quantity is the parser's WASM linear memory in 64 KiB pages. Pages only grow, so the count after a step minus the count before it is what that step added. A probe test, kept outside the tree, ran the real in-process bqpls in `internal/editor`, one process per document. It read the page count after `initialize` (P0), after bqpls published diagnostics for the opened document and answered `bqpls/statements` (P1), and after parsing each returned statement with `sqlorder.ParseScript` plus a full AST walk (P2), which bounds the pruned walk from above. Each step ended with `bqlang.ReclaimWASM`.

| Document | Bytes | Statements | P0 | P1, after bqpls | P2, after the lineage parse |
|---|---|---|---|---|---|
| `SELECT 1` (null control) | 10 | 1 | 565 | 576 (+11) | 576 (+0) |
| 40 statements × 10 CTEs | 342,420 | 40 | 565 | 670 (+105) | 670 (+0) |
| 1 statement × 400 CTEs | 342,819 | 1 | 565 | 1,330 (+765) | 1,330 (+0) |
| 115 statements × 10 CTEs | 984,525 | 115 | 565 | 670 (+105) | 670 (+0) |
| 1 statement × 1,150 CTEs | 986,919 | 1 | 565 | 2,936 (+2,371) | 2,936 (+0) |
| 5,000 one-line `SELECT` statements | 177,780 | 5,000 | 565 | 586 (+21) | 586 (+0) |
| `SELEC;` then 1 statement × 400 CTEs | 342,826 | 2 | 565 | 1,330 (+765) | 1,330 (+0) |

The 5,000-statement document passes the 4,096 statements that bqpls parses per document, and `bqpls/statements` still returned all 5,000. Without bqpls, the same probe in `internal/sqlorder` starts at 563 pages. Parsing the 343 KB single statement there adds 240 pages (15 MiB), which shows the probe sees growth; parsing the 40 statements one at a time adds 32 pages (2 MiB), and a run with no parse adds 0. Growth follows the largest statement parsed, and bqpls has always parsed the whole document before the lineage build runs.

## Work chains

Each chain is planned, implemented and reviewed on its own worktree, then merged on one integration branch with one full `make vm-smoke` at its tip.

- **A, `internal/lineage`:** statement facts (pruned walk, scopes, range variables, temp versions, frames, dynamic literals), the link pass, the bounds, and the `Builder` memo. Linux tests use golden edge lists for every rule above, keys that stay stable across edits elsewhere, a parse counter that proves the memo, and each bound with its control. The chain also adds `BenchmarkBuild` (S, M, L and an edit to one statement) and checks whether bqpls already grows WASM memory for large documents.
- **B, `internal/dag`:** a generic layered compound layout with direction, projection of collapsed groups and the layout cache. The Execution graph's `plan.LayoutAt` becomes an adapter over it, and a golden test keeps its current layouts identical. Tests cover non-overlap, layer monotonicity, containment, the direction transpose and the caps.
- **C, UI** (after A and B): the tab, the `[ui.lineage] enabled` switch in `internal/settings/schema.go` (with the generated `docs/settings.md` table and the Settings window row), the window, drawing and culling, the menus, the minimap shared with the Execution graph, view state, the grey overlay on a fake clock, and help text. The smoke flow `lineage` (quick) opens a script, expands a box, clicks a CTE, breaks and fixes the SQL, and turns the switch off and on. The flow `lineage-window` (slow) opens, follows and closes the window.

A and B can run in parallel. The tab's name goes into `bottomTabNames`, so saved layouts, which store tab names instead of indexes, keep working.
