# Lineage tab

A Lineage bottom tab, placed right after Chart, draws the open query's table lineage from its SQL alone. Source tables, temp tables and written tables are nodes. Each statement is a box, and a box with a top-level `WITH` expands into the DAG of its CTEs. bqui reads no job history and calls no BigQuery API to draw it, and it builds nothing while the tab and the lineage window are both closed. The feature is experimental: `[ui.lineage] enabled = false` removes it completely.

**Status:** planned 2026-12-03 on master `a772849`, branch `worktree-lineage`; the user agreed to the decisions below in chat the same day. All three chains are built (2026-12-04): chain A, the builder `internal/lineage`, on `feat/lineage-core`; chain B, the layout `internal/dag`, on `feat/lineage-dag`; chain C, the tab, the window and the `[ui.lineage]` switch, on `feat/lineage-ui`. They are merged on `integrate/2026-12-04-lineage-b`, not yet in master. Lineage from job history is not built. [Built in chain A](#built-in-chain-a), [Layout decisions](#layout-decisions-2026-12-03) and [Built in chain C](#built-in-chain-c) list where the build differs from the plan below; [Layout](#layout-2026-12-04) under Measured gives the layout timings.

## Decisions (2026-12-03)

- **Where:** a bottom tab named Lineage, right after Chart. The bottom tabs run Results, JSON, Chart, Lineage, Exec Details, Exec Graph, Job info, History. A button at the tab's top-right opens the same graph in a window. The Workbooks context menu gets no Lineage item.
- **Default tab:** with nothing in Results, a new query, a query opened with no tab of its own, a first launch and Reset Interface show Lineage; with lineage off they show Results. A run moves Lineage to Results, as it does every tab but Results, JSON and Chart.
- **Switch:** `[ui.lineage] enabled` (default `true`) in the user file and in the Settings window. With `false`, bqui shows no tab, no View menu item and no window, and it parses nothing for lineage. Turning the switch off while bqui runs closes the lineage windows and drops the cached facts, layouts and view states.
- **Static only:** the graph comes from parsing the SQL. Job history stays a separate, later feature (see the roadmap's Extras).
- **Written tables:** permanent tables a statement writes (`INSERT`, `MERGE`, `UPDATE`, `DELETE`, `CREATE TABLE`, `CREATE VIEW`) are output nodes, drawn apart from temp tables.
- **CTEs:** only a statement's top-level `WITH` expands. A CTE nested in another CTE or in a subquery belongs to its parent: its table reads count as the parent's reads.
- **Control flow:** dashed frames, with one lane per `IF` or `CASE` branch and one frame per loop. A ↻ badge replaces back edges.
- **`EXECUTE IMMEDIATE`:** partial lineage, never a refusal. See [Dynamic SQL](#dynamic-sql).
- **Broken SQL:** after 2 s of failing to parse, the last good graph turns grey under a banner.
- **Zoom and minimap:** as in the Execution graph. The zoom, the expanded boxes, the selection and the node in view survive every rebuild.
- **Direction:** top to bottom by default. The canvas menu's Layout › Left to Right / Top to Bottom switches it for every query, and bqui remembers the choice.
- **Table names (2026-12-04):** a table node shows its name alone by default (`orders`). The canvas menu's Names › Name / Dataset and Name / Full ID switches every query, and bqui remembers the choice. Full ID puts the billing project in front of a two-part name. When two different tables would show the same short name, each of them gets one more part of its path until they differ, so `a.sales.orders` and `b.raw.orders` show as `sales.orders` and `raw.orders`. The tooltip and Copy Name always give the full ID. A statement box that writes a table names it the same way (`CREATE TABLE daily`); the builder marks such labels with `FlagTargetLabel`. Temp tables, CTEs and the paths in other labels (`CREATE MODEL`, `CALL`) stay as written.
- **No live limit (decided later the same day):** the graph follows edits for documents up to the parser's 1 MiB. The 256 KiB live limit and its Build Lineage button are gone, because the lineage parse adds no WASM memory beyond what bqpls already holds (see [WASM memory](#wasm-memory-2026-12-03)). A larger document stops the build at the statement that crosses 1 MiB, with a banner like any other bound.
- **Click goes to the innermost element (decided later the same day):** a click anywhere in the graph moves the editor to the source of the innermost element under the pointer, so every node, frame and lane carries its own position. [Interaction](#interaction) lists them.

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
| Variable | the variable's name in an orange capsule with a `var` badge, then `#2`, `#3` for reassignments | a `DECLARE`, `SET` or `FOR … IN` whose value reads a table or a traced variable (see [Variables](#variables-2026-12-04)) |

A query with a single statement opens with its box expanded, because the box would otherwise hide the whole graph.

### Edges and versions

An edge runs from what a statement reads to the statement, and from the statement to what it writes. A write to a name that already has a node creates a new version node (`temp t #2`), so a statement that reads and rewrites one table, such as `CREATE OR REPLACE TEMP TABLE t AS SELECT * FROM t`, never closes a cycle. Writes in different branches of one `IF` or `CASE` feed a single version, because either branch may produce it; when some way through the block writes nothing (no `ELSE`, a handler that leaves the table alone), the version from before the block feeds it too. An in-place write (`INSERT`, `UPDATE`, `MERGE`, `DELETE`, pipe `|> INSERT`, `LOAD DATA INTO`) keeps the old rows, so its new version gets a version edge from the old one. A replacing write (`CREATE [OR REPLACE] … AS`, `CREATE TEMP`, `TRUNCATE`, `LOAD DATA OVERWRITE`) starts a version without it. No write draws a read edge from its own target into its box.

### Control flow

```
┌╌ IF full ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┐
╎ ┌─────────────┐   ┌──────────────────┐   ╎
╎ │ prod.events │──▶│ ▸ 2 CREATE TEMP  │───╎──┐
╎ └─────────────┘   └──────────────────┘   ╎  │  ┌──────────┐
├╌ ELSE ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┤  ├─▶│ temp src │──┐
╎ ┌─────────────┐   ┌──────────────────┐   ╎  │  └──────────┘  │
╎ │ prod.recent │──▶│ ▸ 3 CREATE TEMP  │───╎──┘                │
╎ └─────────────┘   └──────────────────┘   ╎                   │
└╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┘                   │
   ┌───────────────────────────────────────────────────────────┘
   │  ┌╌ WHILE i < 3 ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┐
   │  ╎            ┌──────────────────────┐        ╎  ┌────────┐  ┌────────────┐  ┌──────────┐
   └──╎───────────▶│ ▸ 5 INSERT INTO agg ↻│────────╎─▶│ agg #2 │─▶│ ▸ 7 SELECT │─▶│ <Result> │
      ╎ ┌─────┐  ┌▶└──────────────────────┘        ╎  └────────┘  └────────────┘  └──────────┘
      ╎ │ agg │──┤                                 ╎       ▲
      ╎ └─────┘  └─────────────────────────────────╎───────┘
      └╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┘
```

- `IF … ELSEIF … ELSE` and `CASE` draw one frame with a lane per branch. `LOOP`, `WHILE`, `REPEAT` and `FOR … IN` draw one frame labelled with the loop's condition, cut at 40 characters. A `BEGIN … EXCEPTION` block draws a lane for the handler, while a plain `BEGIN … END` draws no frame.
- A frame holds its statement boxes. A table node sits in the innermost frame or lane that holds every statement reading or writing it, and at the top level when no single frame holds them all. A table read in one branch only sits inside that branch's lane (confirmed by the user on 2026-12-03), and the version that merges several branches sits outside the frame. The table `agg` is read only inside the loop, so it sits there; the loop's write makes `agg #2`, with a version edge from `agg`.
- Inside a loop, a statement that reads what the same loop writes gets a ↻ badge ("reads agg from the previous iteration") instead of an edge back to an earlier node.
- Frames nest at most 3 deep. A deeper statement joins the third frame, which names the cut in its label.
- A `DECLARE` or `SET` whose value reads no table and no traced variable draws nothing. See [Variables](#variables-2026-12-04) for the others.

### Variables (2026-12-04)

The user's report: a `DECLARE … DEFAULT (WITH … SELECT …)` drew a box with its reads and nothing else, neither its CTEs nor where the variable is used.

```
 external.src_table                         external_table
        │                                         │
 ┌─ 1 · DECLARE sample_keys ─┐                    ▼
 │ trimmed → clients → final │          ┌─ 2 · SELECT ──────────┐
 └─────────────┬─────────────┘          │ rows_sample → SELECT  │──▶ <Result>
               ▼                        └───────────────────────┘
      ( var  sample_keys ) ─ ─ ─ ─ ─ ─ ─ ─ ─▶ rows_sample
```

- **Value with CTEs.** A `DECLARE` default or `SET` value that is a subquery (also `ARRAY(…)` and `EXISTS(…)`) walks as the statement's query, so a top-level `WITH` inside it expands into CTE nodes and a final query, as a query statement's does.
- **Variable nodes.** A `DECLARE`, `SET` or `FOR … IN` whose value reads a table, or a variable that has a node, draws a variable node per name it assigns (`SET (a, b) = …` draws two), after its box. A reassignment draws the next version (`d #2`). Assignments in the lanes of one `IF` or `CASE` feed one merged version, as table writes do. A variable declared inside `BEGIN … END` carries the block flag, and its tooltip says "Block variable (BEGIN … END)" instead of "Script variable". A plain `BEGIN … END` still draws no frame.
- **Uses.** A dashed orange edge runs from the variable's current version to the innermost element that names it: the CTE whose query names it, else the final query of a box with CTEs, else the box. Conditions (`IF`, `WHILE`, `UNTIL`), other `DECLARE` and `SET` values, `EXECUTE IMMEDIATE` and `CALL` count as uses too. Inside a loop, a use that runs before the loop reassigns the variable gets the ↻ badge.
- **Constants.** A variable whose value reads nothing traced draws nothing, and an assignment of a constant (`SET d = NULL`) ends the traced value: later uses draw no edge.
- **How uses are found.** The walker stores, per statement, CTE and condition, the text spans of its expressions (its value only, for `DECLARE` and `SET`). The linker, which knows the variables traced so far, scans those spans for bare names that match one, case-insensitively, skipping strings, comments, backquoted names, field and path parts after `.`, `@` parameters, function names before `(` and aliases after `AS`. It scans nothing until a script traces a variable. The SQL alone cannot tell a column from a variable of the same name, so such a column draws an edge too.
- **Statements without table words.** The prefilter skips statements that name no table keyword (`SET d = d + 1`), so they are not parsed. A `DECLARE` or `SET` among them is read from its text instead (`textAssign`): its names and its value's span. Inside an `EXECUTE IMMEDIATE` literal, variables are not traced.
- **Cost (measured 2026-12-04).** An A/B of `BenchmarkBuild` against `d435bc2` ran on one idle P-core thread (CPU 3, re-pinned by `pinwatch.py`, no re-pins needed), with 6 alternating runs per side. Cold builds stayed within 3%: `Many` +2.3%, `Typical` +1.5%, and a 80-statement variable script (`Vars`) +3.0%. The warm rebuild of that script (`VarsUnchanged`) went from 78 to 125 µs: that is the use scan. Allocations rose by 1–6%, from the kept units and spans. The same change made `lineBreaks` use `strings.Count` when a span holds no `\r`. Alone, on L's text, the old byte loop took 127 µs in one binary and 250 µs in another with identical code, so its speed depended on where the loop landed in the binary; the new code takes 6.3 µs. `Unchanged` went from 411 to 248 µs and `Edit` from 3.91 to 3.75 ms. Part of that gain is the base binary's unlucky loop placement.

### Dynamic SQL

- When `EXECUTE IMMEDIATE` takes a string literal, bqui parses the literal after the outer parse returns, because the parser lock is not reentrant. The literal's statements are drawn as usual, each with a "dynamic" badge. Literals nested in those literals are not parsed.
- Any other `EXECUTE IMMEDIATE` (a variable, `||`, `FORMAT`) and every `CALL` become a grey dashed box labelled "reads and writes unknown", placed in its frame.
- A banner reports the count, such as "Partial lineage: 2 dynamic statements". Clicking it moves the editor to the first one.
- After the first unknown box, an unqualified name that no static statement creates gets a "?" badge, because the dynamic statement may have created it as a temp table. A qualified name such as `project.dataset.table` cannot be a temp table and gets no badge.

### Names

- A CTE name hides a table of the same name in its scope. Table names are matched as written, with backquotes removed and `` `p.d.t` `` equal to `` `p`.`d`.`t` ``. bqui does not yet prefix the default project or dataset, so `ds.t` and `proj.ds.t` draw two nodes.
- A path whose first part is a range variable in scope, as in `FROM orders o, o.items` or `JOIN o.items`, is an array scan, not a table. A path can use an alias from an earlier item in the same `FROM`. A subquery used as a `FROM` item cannot see those sibling aliases. An explicit `UNNEST` needs its own alias to introduce a range variable.
- Temp table names are case-sensitive, as in the Temp Tables group: `Stage` and `stage` are two tables.
- `TABLE t` arguments of table-valued functions, such as `ML.PREDICT(MODEL m, TABLE t)`, are reads. Function and model names draw no node.
- Pipe syntax counts: `FROM t |> JOIN u` reads both tables.

## Interaction

- **Hit test:** a click goes to the innermost element under the pointer: a CTE inside an expanded box inside a loop frame inside an `IF` lane is the CTE, and a point in a box's title bar or padding is the box. Where two rectangles touch, the deeper one wins, and at equal depth the one with the larger node index wins. The canvas must paint the elements of each depth in node index order, so that the element that wins is the one drawn on top.
- **Click** anywhere moves the editor to the source of the innermost element under the pointer and focuses it. A double click or the ▸ disclosure expands or collapses a box. The positions, 1-based lines and UTF-16 columns as Monaco counts them:

  | Element | Position |
  |---|---|
  | Statement box | its first token (after an optimizer hint, the statement's keyword) |
  | CTE | its name |
  | Final query | its `SELECT`, or `FROM` in pipe syntax |
  | Condition box | the condition expression, or the `FOR` query |
  | Dynamic box | the `EXECUTE IMMEDIATE` or `CALL` keyword |
  | Read-only table | its first read |
  | Temp table or written table version | the written name in the statement that writes it |
  | Version merged from `IF` branches | the written name in the first branch that writes it |
  | Result | its statement's first token |
  | Frame | its keyword: `IF`, `CASE`, `WHILE`, `LOOP`, `REPEAT`, `FOR`, `BEGIN` |
  | Lane | its branch keyword (`ELSEIF`, `ELSE`, `WHEN`, `EXCEPTION`); the first lane of an `IF` or `BEGIN` block points at its first statement |

  A statement parsed from an `EXECUTE IMMEDIATE` literal points inside the literal: bqui maps the literal's value back through its prefix, quotes and escapes. When it cannot follow an escape, or the literal is two adjacent strings, every position falls back to the literal's opening quote.
- **Node menu:** Go to Source on every element; Copy Name (the full ID) and Preview on tables, where Preview opens the inspector's Preview tab as the explorer's Preview does; Copy Name on variables; Expand or Collapse on statement boxes.
- **Canvas menu:** Expand All, Collapse All, Layout ›, Names ›, Zoom to Fit, Copy Image. It opens anywhere off the nodes, also on the background past a graph smaller than the view: the canvas is always at least the view's size (`lineageview.Fit`).
- **Placement:** a graph smaller than the view is centred across its layers, horizontally top to bottom and vertically left to right. Along the layers it starts at the top or left edge. The canvas moves its bounds origin to centre the graph, so layout coordinates stay the canvas's own for drawing, clicks and scrolling.
- **Zoom:** pinch and ⌘-scroll between 0.2× and 2×, as `appkit.MagnifyingScroll` gives the Execution graph. The minimap appears when the graph overflows the view (`plan.Overflows`).
- **Window:** the button opens one lineage window per editor window, and pressing it again brings that window forward. The window draws the same graph as its editor window's tab with its own view state, follows that editor window to whichever query it opens, and closes with it. With the lineage window in front, editor commands such as Run, Save and Format act on its editor window, and View > Zoom In, Zoom Out and Actual Size zoom its canvas around the centre of the view, in steps of 1.25×, from 0.2× to 2×.

## Broken SQL

The graph rebuilds after bqpls publishes diagnostics, the trigger the Workbooks tables loader already uses. A statement that fails to parse keeps the last good graph on screen. If parsing still fails 2 s later, the graph turns grey at 45% opacity under the banner "SQL does not parse (line 14): showing the version from 14:02:31". Zoom, scrolling and the minimap keep working, while clicks that move the editor stay off because the stored positions may be stale. The next successful parse clears the grey. A document that has never parsed shows a note in place of the graph.

## Pipeline

1. **Trigger.** The Workbooks tables loader, `app.DocTablesLoader`, already fetches `bqpls/statements` after each diagnostics push, debounced and one request at a time. When lineage is enabled and the tab or the window is visible, the same fetch also builds the lineage graph. Becoming visible calls `Refresh` once. Besides that fetch, lineage adds one goroutine, a single-flight worker that lays the kept graph out again after a toggle, a direction change or a rescale, and one timer, the 2 s stale timer.
2. **Facts per statement.** The builder, `lineage.Builder`, keeps a memo from statement text to `StmtFacts`, holding only the current statements' entries, like `app.TempFinder`. An edit therefore reparses only the statements whose text changed. An `IF` or a loop is one top-level statement, so an edit inside it reparses the whole block.
3. **Pruned walk.** Inside `sqlorder.ParseScript`'s callback, the walk descends into select lists, `WHERE`, `ON`, `GROUP BY`, `HAVING`, `QUALIFY` and `ORDER BY` only when their source text contains `SELECT` or `FROM`. `FROM` covers pipe subqueries. The callback copies plain Go values out and keeps no AST handle, as bqlang's lifetime contract requires.
4. **Link.** A pass in Go alone, with no parse, walks the facts in statement order. It keeps the current version of each written name, assigns the nodes to frames and emits the `Graph`. The pass is linear in the number of facts.
5. **Project.** Collapsed boxes are a view of the graph: an edge whose end sits inside a collapsed box moves to the box, and duplicates merge. Expanding a box changes the projection without rebuilding the graph.
6. **Lay out.** The layout is layered and compound. It lays out each expanded box and each frame first, which gives that group's size. The enclosing level then places the group as one node of that size. Layers and orders are computed without axes, and a final step maps them to x and y for either direction.
7. **Draw.** One canvas draws only the nodes and edges that meet the area AppKit asks it to draw (`appkit.DirtyRect`; the whole graph when it copies an image). That area can reach past the visible one: AppKit draws ahead of a scroll and shows what it kept, so a canvas that drew only the visible area left a node below the fold cut off. Nodes are kept sorted along the layer axis, so drawing and hit testing find them by binary search.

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
	Key     uint64 // stable identity (FNV-1a, see below)
	Name    uint32 // index into Strings
	Kind    NodeKind
	Op      Op        // a box's statement kind
	Flags   NodeFlags // dynamic, unknown, ↻, written
	Version uint16
	Stmt    int32 // a box's or result's statement number
	Parent  int32 // enclosing statement box, or -1
	Frame   int32 // enclosing frame or lane, or -1
	Line    int32 // editor position for clicks (1-based, UTF-16 columns)
	Column  int32
}
```

The graph holds no pointers, so the garbage collector does not scan its arrays. At the caps below it takes about 80 KB for nodes and 16 KB for edges. The `Key` field lets the view keep its state when an edit renumbers the nodes. A table or temp table's key is its kind, name and version. A box's key is its kind, statement kind and target, plus, for a box that writes nothing, a signature (its first CTE's name, else its first read, else its label), and its position among earlier boxes with all of these equal. A CTE's key is its box's key plus its name, and a result's or fold node's key is its box's key.

The layout cache keeps each group's ordering, the costly part of a layout: the layering and up to twelve barycenter sweeps, which stop once a level has no crossings. Its key is the group's key plus a 64-bit hash of the group's member keys and of the edges between its members. An ordering does not depend on the direction, the interface size, the node sizes or which member boxes are collapsed. Switching direction or text size therefore reuses every entry, expanding a box orders only that box, and an edit inside one statement orders only that statement's box again. Geometry is computed again on every layout, in time linear in the nodes and edges. The cache holds 256 orderings and 65,536 indices, and the least recently used ordering goes first.

## Layout decisions (2026-12-03)

Package `internal/dag` holds the layout; it knows nothing about lineage or plans. The coordinator accepted these choices for chain B, and the user has not objected:

- **Scale outside the layout.** The view passes node sizes, insets and gaps already scaled to the interface size, because text measured at 18 pt is not a fixed multiple of its width at 13 pt.
- **Execution graph.** The function `plan.LayoutAt` is an adapter over `dag`, checked against the code it replaced on 400 random plans and on three plans at the caps (a 2,000-stage chain, a 2,000-stage layer and a 1,999-consumer star), at every size from 9 to 24 pt. Layers, orders, edges and crossings are identical for acyclic plans without repeated inputs. Coordinates are identical at 13 pt. At other sizes they differ by less than 1e-7 pt up to the caps, because `dag` adds sizes along a row or a column where the old code multiplied them, and the rounding grows with the drawing: about 1e-10 pt at 250 stages and 4.4e-8 pt for the 2,000-stage layer at 21 pt.
- **Plans BigQuery does not return.** In a cycle, the edge that closes it no longer adds a layer. A stage listed as its own input draws no edge, and an input listed twice draws one edge. Two stages with one ID each get a node of their own, where the old code put both in the first layer; `plan.Layout.Nodes` keeps the last one listed.
- **Caps.** The layout keeps the first 2,000 nodes and 4,000 edges in input order and reports what it cut in `dag.Dropped`, which names each limit reached. In the Execution graph, `plan.Layout.Dropped` counts the stages left out, for a "Showing N of M stages" note, and `DroppedInputs` counts the inputs left out. Groups nest at most 16 levels in the layout; a deeper node joins its ancestor's level. The 3-deep frame rule above is the builder's and comes first. Past 2,000 stages the Execution graph draws the first 2,000 without a note for now; chain C adds the note for both graphs.
- **Back edges.** An edge whose lifted ends close a cycle inside one level, such as a frame that writes a top-level table and reads it again, is marked `Back`. An edge between two lanes stays in one layer and is not. Such an edge leaves the bottom of one lane and enters the top of the next (in Top to Bottom), so its curve crosses both lanes; chain C decides how to draw it before the canvas relies on it.

The type `lineageview.View` holds one view's state: the magnification, the key of the node in view with its offset, the expanded keys and the selected key. Views live in memory per document URI, for up to 64 documents (least recently used first out). Only the direction is saved, as `UIState.LineageLayout`.

## Bounds

| Bound | Value | At the bound |
|---|---|---|
| Document | 1 MiB of statement text (`MaxDocBytes` = `sqlorder.MaxSQLBytes`) | The build stops at the statement that crosses it |
| One statement | 1 MiB (`sqlorder.MaxSQLBytes`) | That statement counts as unparsed; the rest builds |
| AST nodes visited per build | 100,000 (`MaxWalkNodes`), remembered statements included | The build stops at that statement, cold or warm alike; a statement that alone crosses it keeps what was walked before the stop |
| Walk depth | 1,000 levels (`MaxWalkDepth`) | As for the visited nodes; the parser accepts 5,000 nested subqueries, and the walk recurses. A flat `JOIN` list does not count as depth |
| Literals parsed per statement | 256 (`MaxLiterals`) | Later `EXECUTE IMMEDIATE` literals stay dynamic boxes |
| Graph nodes, edges | 2,000 and 4,000 (`MaxNodes`, `MaxEdges`) | The statement that crosses them draws its box, final query, result and written version, then its CTEs and reads in source order while they fit, folds the rest, and the build stops at the first item left out |
| Tables per box | 300 (`MaxReadsPerBox`) | The rest fold into a "+N more tables" node |
| CTEs per box | 300 (`MaxCTEs`) | The rest fold into a "+N more" node |
| Frame depth, frames | 3 and 500 (`MaxFrameDepth`, `MaxFrames`) | Deeper statements join the third frame, whose label names the cut; the build stops at the unit that needs the 501st frame |
| Dynamic literal depth | 1 | Nested literals stay unparsed |
| Layout input | 2,000 nodes, 4,000 edges, 16 nesting levels (`dag.MaxNodes`, `MaxEdges`, `MaxDepth`) | The rest is cut in input order and reported; deeper nodes join the 16th level |
| Layout cache | 256 orderings, 65,536 indices (`dag.MaxCacheEntries`, `MaxCacheInts`) | Least recently used ordering out |
| View states | 64 documents, 1,024 expanded keys each | Oldest document out; oldest expansion forgotten |
| Labels | 80 characters, conditions 40 (`Title`, `FrameTitle`) | Cut with an ellipsis, full text on hover |
| Stored names, labels, conditions | 1 KiB each (`MaxText`) | Cut with an ellipsis at a character boundary |
| Variables per assignment | 64 (`MaxVarsPerUnit`) | The names past it are not traced: they draw no node and their uses no edge |
| Variable name | 128 bytes (`MaxVarName`) | A longer name is not traced |

When a build stops, everything built before the bound stays drawn, and a banner names the bound and the statement where the build stopped. Each bound has a test that crosses it and a control just under it.

The plan first had a 256 KiB live limit, because a parse grows the parser's WASM memory and that memory never shrinks. The check in [WASM memory](#wasm-memory-2026-12-03) found that bqpls grows it at least as far for the same document, so the lineage parse added no pages in any shape tried, and the user dropped the limit. The 1 MiB document bound holds a one-statement edit of a 1 MiB statement to one 1 MiB parse under the shared parser lock, about 0.4 s on a P-core; see [Build measurements](#build-measurements-2026-12-03).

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

### Build measurements (2026-12-03)

The benchmark `BenchmarkBuild` in `internal/lineage` builds the probe's generated scripts, the editor's typical buffer and its 3,000-statement workload buffer. Each row is one build. The counts do not depend on the machine. Each time is the median of 12 runs on one P-core thread, with the spread across runs, for the first chain A tip (`61e5288`) and after the performance commits (`9b2098e`). The two builds ran in alternation, and every row's change has p = 0.000 to 0.001 (benchstat).

| Case | Input | Parses | Nodes walked | Graph nodes, edges | Allocations | Time before | Time after |
|---|---|---|---|---|---|---|---|
| S | 1 statement × 3 CTEs, cold | 1 | 87 | 13, 11 | 1,382 | 1.13 ms ± 1% | 1.11 ms ± 1% |
| M | 10 × 5, cold | 10 | 1,390 | 100, 170 | 20,830 | 18.4 ms ± 0% | 18.0 ms ± 1% |
| L | 40 × 10 (342 KB), cold | 40 | 10,760 | 580, 1,280 | 158,500 | 145 ms ± 1% | 142 ms ± 1% |
| Edit | L, one statement changed | 1 | 10,760 | 580, 1,280 | 4,923 | 4.41 ms ± 1% | 3.87 ms ± 1% |
| Unchanged | L, nothing changed | 0 | 10,760 | 580, 1,280 | 985 | 734 µs ± 1% | 246 µs ± 1% |
| OneBig | 1 statement × 400 CTEs (343 KB), cold | 1 | 10,409 | 605, 754 | 151,200 | 141 ms ± 1% | 139 ms ± 1% |
| EditOneBig | 1 statement × 1,150 CTEs (987 KB), changed | 1 | 29,909 | 605, 754 | 432,400 | 397 ms ± 1% | 391 ms ± 0% |
| Many | 3,000 one-line statements, cold | 976 | 27,000 | 2,000, 1,950 (node bound) | 163,200 | 74.9 ms ± 1% | 37.5 ms ± 1% |
| Typical | `workload.Typical`, 40 statements (11 KB), cold | 40 | 568 | 113, 96 | 9,643 | 5.10 ms ± 2% ¹ | 3.47 ms ± 1% |

¹ Measured at `0a76ca8`, the first commit with this case, against `ab05c3b` in a separate run.

The allocation column is after the change; before it, each case allocated 4% to 11% more (L 166,700, Many 183,800). The pruned walk visits 87, 1,390 and 10,760 nodes for S, M and L, against the probe's 112, 1,742 and 13,362. OneBig and EditOneBig fold their reads past 300 into one node each, so a 1 MiB statement draws 605 nodes. Many stops at statement 976, where the node bound stops the graph; the parse column counts the statements a build reached.

Where the time goes, from CPU profiles of the same runs:

- **The parse** inside the WASM parser is 85% to 89% of L, OneBig and EditOneBig, and 76% of Edit. An edit to a 1 MiB statement holds the shared parser lock for about 0.4 s.
- **AST accessors** called by the walk take 8% to 10% of those cases. Each visited node costs one `Child` call (two crossings into the parser and about seven allocations), and 80% to 95% of a build's allocations come from these calls.
- **Forced collections.** bqlang runs two Go collections every 32 parses or 48 KiB parsed to reclaim parser memory. They were 36% of Many and 23% of Typical when each statement parsed alone; small statements now parse in batches (see [Built in chain A](#built-in-chain-a)), which leaves 6% and 5.5%.
- **Positions.** Turning offsets into editor positions decoded every rune up to each statement's last node, 60% of Unchanged. It now counts newlines and decodes only the last line.

Our own Go code, the walk, scopes, link and memo, is under 2% of every cold case. Profiles, the attribution table and the per-commit A/B runs are in `~/.cache/bqui-wt/lineage-core-perf/`, outside the tree.

**Pinning.** The host resets the CPU affinity of these agent processes to the E-cores (CPUs 16 to 31) about every 2 s, so a plain `taskset -c 3` holds for the first 2 s of a run only. The numbers in an earlier version of this section (L 362 ms, Edit 12 ms, Unchanged 1.6 ms) were E-core times for that reason. These runs re-pinned every thread of the benchmark to CPU 3 every 10 ms, which leaves at most 10 ms per sweep elsewhere (5 to 7 sweeps in each 11 s run). CPU 3 and its sibling, CPU 2, stayed under 5% busy outside the benchmark. The only other busy P-core was CPU 8, at 100% during some rounds, from another session's pinned benchmark. The E-cores ran a virtual machine and other sessions' builds at 10% to 60%. The CPU pressure (`some avg10` in `/proc/pressure/cpu`) read 1 to 6 between rounds, part of it the benchmark's own threads queued on one CPU. The command:

```sh
D=$(mktemp -d)
go test -c -o "$D/lineage.test" ./internal/lineage
cd internal/lineage
for i in $(seq 12); do
  taskset -c 3 "$D/lineage.test" -test.run '^$' -test.bench '^BenchmarkBuild$' \
    -test.benchmem -test.cpu 1 -test.count 1 -test.benchtime 1s >> "$D/bench.txt" &
  pid=$!
  while kill -0 "$pid" 2>/dev/null; do taskset -a -p -c 3 "$pid" >/dev/null 2>&1; sleep 0.01; done
done
benchstat "$D/bench.txt"
```

For comparison, bqpls published diagnostics for the 987 KB statement 2.7 s after the document opened, and 3.1 s to 3.6 s after each one-character edit (6 edits). That run used a plain `taskset`, so it likely ran on the E-cores as well; its P-core time is pending a re-run with the re-pinning loop above.

### Layout (2026-12-04)

`BenchmarkLayout`, `BenchmarkCull` and `BenchmarkNewGraph` in `internal/dag`, and `BenchmarkLayoutAt` against `BenchmarkRefLayoutAt` in `internal/plan`, ran at commit 45fe496 on an i9-13900K. Each run was pinned to P-core CPU 8, whose SMT sibling is offline, and a watchdog re-pinned every thread every 10 ms, because this host moves pinned processes back to the E-cores. Each benchmark ran in 10 rounds of 300 ms, and a round started only when CPU 8 and all but one other P-core thread were under 10% busy and CPU pressure (`some avg10`) was under 5. During the runs the other P-core threads peaked at 11% (27% on CPU 0 during the plan rounds), and the E-cores at 32%. The table gives medians; every spread is within ±12%.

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

Two changes in this round lowered cold layouts without changing any result. The sweeps now stop at zero crossings, and levels of more than 64 edges count crossings with counting sorts. On 52 fixtures and random graphs, the crossings and a hash of every rectangle, layer and order matched the earlier code. In the A/B against commit c1c6647, cold layouts at the caps fell by 53% to 69%, the 13-stage fixture by 55%, and the chain and star by 69% and 75%. Three cases rose by less than 1% (p ≈ 0.04), and none of the warm cases runs the sweeps.

## Built in chain A

The package `internal/lineage` follows the design above with these differences, each covered by tests.

- **API.** `Builder.Build(ctx, stmts)` returns a `Graph` and checks `ctx` between parses (statements and literals); `Reset` forgets the memo and never waits for a running build, which then does not store its memo. There is no build mode. `Build` links each statement as it reaches it. A statement that no build has parsed parses in one batch with the small statements after it (at most 32 statements of 2 KiB each and 16 KiB in all); each is walked alone and its literals parse when the build reaches it, and a batch that does not parse into one statement per text falls back to one parse per text. A build therefore parses at most one batch past the statement where a bound stops it, and `Notes.Parsed` counts the statements and literals it reached. `Node` adds `Op` (the statement kind) and `Stmt` (the statement number); `Frame` is its own type with `Label`, `Text`, `Kind`, `Flags`, `Parent` and a position; each lane of an `IF`, `CASE` or `BEGIN … EXCEPTION` frame is a frame of kind `FrameLane`; `Graph.LoopReads` names what each ↻ box reads; the node kind `KindMoreTables` holds a box's folded reads; `Notes` adds the first dynamic and unparsed positions, the cut statement and position, and the parse count. `Title` and `FrameTitle` hold every label rule, so every view shows one label.
- **Numbering.** Statements are numbered in pre-order, nested ones included, as in the control-flow picture. Statements parsed from a literal share their `EXECUTE IMMEDIATE`'s number.
- **Prefilter.** A statement that mentions none of the lineage keywords (`SELECT`, `FROM`, `INSERT`, `IF`, …) is not parsed and counts as one statement: `SET i = 0` costs nothing.
- **Condition boxes.** A table read in an `IF`, `ELSEIF` or `WHEN` condition, a `CASE` operand, a `FOR` query, or a `WHILE` or `UNTIL` condition draws a box of kind condition. The `IF` condition, the `CASE` operand and the `FOR` query sit in the enclosing frame; an `ELSEIF` or `WHEN` condition opens its own lane; `WHILE` and `UNTIL` conditions sit inside the loop.
- **More statement kinds.** `TRUNCATE` and `LOAD DATA` write; `EXPORT DATA`, `CREATE MODEL` and `ASSERT` read without output; `CLONE` and `COPY` sources are reads and `LIKE` is not; pipe `|> INSERT`, `|> EXPORT DATA` and `|> CREATE TABLE` are sinks; `CALL` arguments draw edges into the `CALL` box; function, table function and procedure bodies are ignored.
- **Branch merge.** A name that every way through a frame writes, in one lane, takes that lane's version after the frame; written in several lanes, it gets one merged version. When some way does not write it (no `ELSE`, a handler that leaves it alone), the version from before the frame is one more input of the merge. A lane's last version that nothing in its lane read merges into the merged node; one that its lane read, and the version from before the frame, keep their nodes and get a version edge into it, because merging them could close a cycle or lose their sources. The merged node sits outside the frame it merges.
- **In-place writes.** `INSERT`, `UPDATE`, `MERGE`, `DELETE`, pipe `|> INSERT` and `LOAD DATA INTO` draw a version edge from the version they modify to the new one; `CREATE [OR REPLACE] … AS`, `CREATE TEMP`, `TRUNCATE` and `LOAD DATA OVERWRITE` do not.
- **Loops.** A box gets ↻ when it reads a name that the same loop writes, and no write of that name comes before the read in the loop body (the read's own statement counts as after it), in the order the loop runs them. A read after a write in the same iteration, or an `UNTIL` condition after a body that writes, gets none.
- **Lazy frames.** A frame or lane that holds no box is not drawn: an `IF` that only sets variables has no frame.
- **Table placement.** A table, temp or result node sits in the innermost frame holding every box it touches, lifted out of an `IF`, `CASE` or `BEGIN` frame so it never sits between lanes. A table read in one branch only therefore sits in that lane, as the user confirmed on 2026-12-03. One function, `placeNode`, holds this rule.
- **Range variables.** Each `SELECT`, and so each set-operation arm, has its own range variables; an alias in one arm never hides a table in the next.
- **Positions.** A table read by a CTE and by the final query points at the CTE's read, the first in the source. The `ELSE` lane's keyword is searched forward from the previous branch, outside comments.
- **"?" at read time.** An unqualified name gets "?" when, at a read after the first dynamic box, it is not a temp table known from earlier statements. A table read both before and after the dynamic box carries it too.
- **Keys.** See [Data structures](#data-structures): boxes count only earlier boxes with the same kind, target and signature, so adding a query above another keeps the other's key unless both read the same thing first. Two queries with the same first read are still told apart by their order: adding one of them above the other shifts its key, a known limitation.
- **Partial statements.** A statement over a cap draws what fits instead of nothing, and reads past 300 per box fold into one node (see [Bounds](#bounds)).

## Built in chain C

Package `internal/lineageview` joins the builder and the layout, so neither imports the other; `internal/ui` draws what it returns. Its data is immutable and every function in it is tested on Linux.

- **Tab IDs.** The bottom tab constants are stable IDs, and `bottomTabOrder` maps them to segments. Lineage has ID 7 and sits fourth, after Chart, so saved tab names and results windows, which have no Lineage tab, keep working. The ⌃⌘ digits follow the positions, as the user chose: with the switch on, Lineage takes ⌃⌘4 and the four tabs after it move up one.
- **Scene.** The type `Scene` gives the layout the frames and lanes first, then the nodes, parents before members. Frames count toward `dag.MaxNodes`, so past the cap the last statement boxes lose their members and stay collapsed, and only then does the layout cut nodes; a banner names the limit either way. A laned frame that holds anything but lanes is laid out as a plain group and counted.
- **Pipeline.** The Workbooks tables fetch runs `Pipeline.Run` after it reads the statements, and posts the result itself; `Run` returns at once while no surface shows. Expanding, collapsing, the direction and the interface size lay the kept scene out again on a single-flight worker with no rebuild.
- **Label metrics.** The view measures the canvas fonts' advances once, on the main thread, so labels are measured on the build goroutine; kerning is ignored and non-ASCII characters count as the widest advance.
- **Stale rule.** A build counts as broken only when more statements fail to parse than in the last good build, so a script that always holds one statement bqlang cannot read keeps updating, with a banner naming the skipped statements (accepted by the user).
- **Disabled state.** With the switch off, the segment, the View item and the window go; the command does nothing; the builder memo, layout cache, scenes and view states are dropped. Saving the user file applies the switch at once.
- **Edges.** A route between two table versions is dashed, a route into or out of a dynamic box is grey and dashed, and a route between sibling lanes, which the builder does not emit today, would be a dashed elbow outside the lanes. Back routes are not drawn: their target gets a ↻ badge.
- **Builder fix.** A box after an `IF` merge had CTEs whose `Parent` still used the provisional numbering; `finish` now maps it through the merge renumbering.

## Work chains

Each chain is planned, implemented and reviewed on its own worktree, then merged on one integration branch with one full `make vm-smoke` at its tip.

- **A, `internal/lineage`:** statement facts (pruned walk, scopes, range variables, temp versions, frames, dynamic literals), the link pass, the bounds, and the `Builder` memo. Linux tests use golden edge lists for every rule above, keys that stay stable across edits elsewhere, a parse counter that proves the memo, and each bound with its control. The chain also adds `BenchmarkBuild` (S, M, L and an edit to one statement) and checks whether bqpls already grows WASM memory for large documents.
- **B, `internal/dag`:** a generic layered compound layout with direction, projection of collapsed groups and the layout cache. The Execution graph's `plan.LayoutAt` becomes an adapter over it, and a golden test keeps its current layouts identical. Tests cover non-overlap, layer monotonicity, containment, the direction transpose and the caps.
- **C, UI** (after A and B): the tab, the `[ui.lineage] enabled` switch in `internal/settings/schema.go` (with the generated `docs/settings.md` table and the Settings window row), the window, drawing and culling, the menus, the minimap shared with the Execution graph, view state, the grey overlay on a fake clock, and help text. The smoke flow `lineage` (quick) opens a script, expands a box, clicks a CTE, breaks and fixes the SQL, and turns the switch off and on. The flow `lineage-window` (slow) opens, follows and closes the window.

A and B can run in parallel. The tab's name goes into `bottomTabNames`, so saved layouts, which store tab names instead of indexes, keep working.
