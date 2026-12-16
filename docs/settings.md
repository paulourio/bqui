# Settings in the bqlang user file

bqui reads its own keys from the `[ui]` table of the bqlang user file,
`~/Library/Application Support/bqlang/config.toml`. A `[ui]` table in a
folder's `.bqlang/config.toml` is ignored. bqui reads the file at launch and
again each time the app comes to the front, so an edit takes effect without a
restart.

An invalid value keeps the default. bqui logs a warning and shows the first
one in the status line, prefixed with the file's path. An unknown key in a
table below gets the same warning. The Settings window (⌘,) lists every key
below with its description. The tables are generated from bqui's settings
schema by `go run ./tools/settingsdoc`.

## `[ui.appearance]`

<!-- generated: ui.appearance -->
| Key | Values | Default | Description |
|---|---|---|---|
| `font_size` | whole number from 9 to 24 | `13` | Points of the interface text: sidebar, tabs, tables and labels. The editor and the grids follow it unless the theme sets their sizes; zoom (⌘+, ⌘−) adds to it. |
| `zebra_rows` | `true` or `false` | `true` | Alternate row backgrounds in data tables, including query results and table previews, where each record takes one band across its nested lines. |
| `icon` | `"auto"`, `"default"`, `"christmas"` | `"auto"` | Application icon in the Dock and app switcher: switch to the Christmas capybara in December (auto), or keep the default or christmas icon. |
<!-- end generated -->

The key `font_size` sets every interface text size at once. Each size bqui draws text
at is designed for 13 points and scales by `font_size / 13`; at 15, for
example, the 12-point grid text becomes about 13.8 points. A theme's
`editor_size` or `grid_size` keeps its own size. A pane's zoom level is kept
as an offset: an editor zoomed by +2 stays 2 points above the new size. Menus,
the window title and toolbar buttons follow macOS and keep the system size, and
the execution graph keeps its own. The sidebar's minimum width grows with the
size, so its filter field always shows in full.

## `[ui.folders]`

<!-- generated: ui.folders -->
| Key | Values | Default | Description |
|---|---|---|---|
| `extensions` | list of at most 16 extensions, such as `[".sql", ".bql"]` | `[".sql", ".bql"]` | File extensions the Folders section lists as queries. A new query takes the first one; a renamed or moved query keeps its own. Folders holding none of them are left out. Matching is case-sensitive. |
<!-- end generated -->

```toml
[ui.folders]
extensions = [".sql", ".bql", ".sqlx"]
```

A query's extension is part of its file name, so a change to the list never
renames a file: a query whose extension leaves the list disappears from the
Folders section and comes back when the extension returns. The column styles
and chart choices of a `.sql` query live in `<stem>.json` under
`.bqlang/bqui/queries/`; those of a query with any other extension live in
`<name><extension>.json`, such as `top.bql.json`, so two queries that differ
only in extension never share them. A new query never takes a name that
another listed extension already uses in that folder.

## `[ui.editor]`

<!-- generated: ui.editor -->
| Key | Values | Default | Description |
|---|---|---|---|
| `font_family` | the name of an installed font family, such as `"Menlo"` | Default (Fira Code) | Font family of the query editor: the name of an installed family. The Settings list offers the monospaced ones. A family that is not installed falls back to Fira Code, with a warning. |
| `minimap` | `true` or `false` | `true` | Show a narrow overview of the query beside the editor. |
| `word_wrap` | `"off"`, `"on"`, `"bounded"` | `"off"` | How long lines wrap in the query editor: off, at the window edge (on), or at the editor's own width limit (bounded), which is not [format] Line Width. |
| `rulers` | list of whole numbers from 1 to 1000, such as `[80, 120]` | `[]` | Columns at which the editor draws vertical guide lines. |
| `tab_size` | whole number from 1 to 16 | `2` | Spaces the Tab key inserts and a tab character spans. The SQL's own indentation is [format] Indentation, which this does not change. |
| `line_numbers` | `"on"`, `"off"`, `"relative"` | `"on"` | Line numbers in the gutter: absolute (on), none (off), or counted from the cursor (relative). |
| `render_whitespace` | `"none"`, `"boundary"`, `"selection"`, `"trailing"`, `"all"` | `"selection"` | Which spaces and tabs the editor draws as dots and arrows. |
| `sticky_scroll` | `true` or `false` | `false` | Keep the enclosing statement's first lines at the top while scrolling through it. |
| `cursor_style` | `"line"`, `"block"`, `"underline"`, `"line-thin"`, `"block-outline"`, `"underline-thin"` | `"line"` | Shape of the text cursor. |
| `cursor_blinking` | `"blink"`, `"smooth"`, `"phase"`, `"expand"`, `"solid"` | `"blink"` | Animation style of the text cursor. Vim Normal, Visual and Replace modes always use a steady cursor. |
| `bracket_pair_colorization` | `true` or `false` | `true` | Color matching brackets by nesting depth. |
| `hover` | `true` or `false` | `true` | Show type, documentation and diagnostic popups when the pointer rests over the query; when off, ⌃J still shows them at the cursor. |
| `suggest_as_you_type` | `true` or `false` | `true` | Open the completion list while typing; when off, Ctrl-Space still opens it. |
| `suggest_delay` | whole number from 0 to 2000 | `10` | Milliseconds of typing pause before the completion list opens. |
| `align_on_type` | `true` or `false` | `true` | Line up new lines and clause keywords the way Format does, as you type: Enter, a line's first word, ) and ;. Backspace and Tab in a line's indentation move between its alignment columns. The project's format settings apply. |
| `trim_trailing_whitespace` | `true` or `false` | `true` | Remove trailing spaces and tabs from each line on Save (⌘S, Save As, or Vim :w). Background autosaves leave the text as typed. |
<!-- end generated -->

Removing a key returns the editor to its default.

## `[ui.vim]`

<!-- generated: ui.vim -->
| Key | Values | Default | Description |
|---|---|---|---|
| `editor` | `true` or `false` | `false` | Modal Vim editing in the SQL editor: Normal, Insert and Visual modes, multi-cursor motions, operators, search and Ex commands. |
| `navigation` | `true` or `false` | `false` | Vimium-style keyboard navigation across the sidebar, tabs, tables and inspector: hjkl motions, pane switching (⌃H/J/K/L, ⌃W), quick return to editor (e, Esc), tab cycling (gt/gT) and link hints (f outside text fields, <leader>f in the editor, ⌃; anywhere). |
| `hint_chars` | 4 to 26 unique ASCII letters a-z, such as `"asdfghjkl"` | `"asdfghjkl"` | Alphabet for Vimium and Hop hint badges: 4 to 26 unique lowercase ASCII letters (a-z). Digits are left out so numeric counts stay unambiguous. |
| `leader` | `" "` (`"space"`) or any single printable non-digit ASCII character | `" "` | Leader key in the SQL editor for system clipboard (<leader>y, <leader>p), Hop motions (<leader>h) and GUI hints (<leader>f). Use " " or "space" for Space. |
<!-- end generated -->

```toml
[ui.vim]
editor = true
navigation = true
hint_chars = "asdfghjkl"
leader = " "
```

Both switches default to `false`, so leaving `[ui.vim]` unset leaves the standard editor and shortcuts unchanged. Turning `editor` on activates modal editing in the SQL editor (Normal, Insert and Visual modes, operators, `/` search, `gd` Go to Definition, `K` Show Hover, and Ex commands `:w`, `:<line>`, `:s` and `:noh`) while keeping multi-cursor shortcuts (⌘D, ⇧⌘L, ⌥⌘↑/↓).

The `leader` key defaults to Space (`" "`, also written `"space"`) and works in Normal, Visual and operator-pending modes:

- System clipboard: `<leader>y` and `<leader>Y` yank to the macOS clipboard (`"+y` / `"+Y`), and `<leader>p` and `<leader>P` paste after or before from it (`"+p` / `"+P`).
- Hop viewport jumps (`<leader>h`): `<leader>hh` or `<leader>hw` jump to any visible word, `<leader>hj` and `<leader>hk` jump to visible words below or above the cursor, `<leader>hl` jumps to visible line starts, `<leader>hf`/`<leader>hF` and `<leader>ht`/`<leader>hT` jump to or before a character on the current line, and `<leader>ha` jumps to a character anywhere in view.
- GUI link hints: `<leader>f` opens Hint Mode from Editor Normal mode when `navigation = true`.

Turning `navigation` on adds Vimium-style controls across the sidebar, tabs, tables and inspector: `hjkl` motions, `gg`/`G` and ⌃D/⌃U jumps, `Enter` or `o` to open or inspect the selected item, `i` in the sidebar to insert a SQL reference, `%`, `A`, `r` and `dd` in the sidebar Folders tree to create a query, create a folder, rename or move an item to the Trash (with confirmation), `v` with `y` or `yy` to copy grid cells or rows, `+`, `-` and `0` to zoom or fit a graph canvas, ⌃H/⌃J/⌃K/⌃L and ⌃W (`h`/`j`/`k`/`l`/`w`/`W`/`p`) to switch panes (⌃J yields `bqui.showHover` while `navigation = true`), `e` or clean Escape in a GUI pane to return straight to the SQL editor, `gt`/`gT` to cycle tabs, and hint badges (`f` outside text fields, `<leader>f` in the editor, or ⌃; via `bqui.vimHints` from anywhere). Unbound plain keys in focused GUI panes are consumed instead of triggering macOS type-to-select.

The `hint_chars` key takes 4 to 26 unique ASCII letters (`a`–`z`), folded to lowercase. Digits, spaces, control characters, non-ASCII letters and duplicate letters are rejected so numeric counts stay unambiguous; an invalid value logs a warning and keeps `"asdfghjkl"`. An invalid `leader` logs a warning and keeps `" "`. Saving `config.toml` applies `[ui.vim]` changes at once without a restart.

## `[ui.completion]`

Ghost text, the grey suggestion after the cursor, is described in [ghost-text.md](ghost-text.md). The status bar's Compose pull-down and Query ▸ Ghost Text set `ai` and `ai_source`.

`match` governs the suggestion list: tables, columns, functions and keywords. With the default, `FROM 3040` lists the tables whose names start with `3040`, then those that contain it, such as `sales_3040_daily`, then those that contain its characters in order. A table also matches through its full path, after the tables whose own name matches. Leave a mode out to turn it off:

```toml
[ui.completion]
match = ["prefix", "substring"]
```

<!-- generated: ui.completion -->
| Key | Values | Default | Description |
|---|---|---|---|
| `bqpls` | `"automatic"`, `"off"` | `"automatic"` | Show suggestions from the local SQL language server while typing, unless AI Ghost Text is off. |
| `ai` | `"off"`, `"on_request"`, `"automatic"` | `"on_request"` | Ask the AI source with ⌃\ (on_request), also after a typing pause when local ghost text has nothing (automatic), or never; off also hides local ghost text. |
| `ai_source` | `"compose"`, `"kiro_api"` | `"compose"` | Who writes AI ghost text: the Compose agent, with the GoogleSQL guide and multi-line answers (compose), or Kiro's autocomplete API, faster but with 10,240 characters of context (kiro_api). |
| `match` | list of `"prefix"`, `"substring"` and `"fuzzy"`, in priority order | `["prefix", "substring", "fuzzy"]` | How the suggestion list matches what you typed, in priority order: prefix (the name starts with it), substring (the name contains it) and fuzzy (the name contains its characters in order). Suggestions that match an earlier mode come first; a mode left out of the list matches nothing. |
| `bqpls_delay` | string | `"150ms"` | Typing pause before asking the local language server (0s to 2s). |
| `ai_delay` | string | `"300ms"` | Typing pause before asking Kiro's autocomplete API in automatic mode (100ms to 5s). |
| `agent_delay` | string | `"1s"` | Typing pause before asking the Compose agent in automatic mode, longer since each request spends agent credits (500ms to 10s). |
<!-- end generated -->

## `[ui.compose]`

Compose, the inline AI edit (⇧⌘I), is described in [compose.md](compose.md). The Settings window's Compose section edits these keys, except `agents`, which its TOML view edits, and lists the running agents with a Stop button. Query ▸ Compose Agent and the status bar set `agent`. Both write only the lines they change.

<!-- generated: ui.compose -->
| Key | Values | Default | Description |
|---|---|---|---|
| `agent` | `"auto"`, `"kiro"`, `"agy"`, `"codex"`, a key under `[ui.compose.agents]`, or `"off"` | `"auto"` | The CLI that answers Compose boxes; auto tries Kiro, then Antigravity, then Codex. |
| `keep_warm` | duration from `"0s"` to `"24h"` | `"30m"` | How long an agent CLI keeps running after its last box closes; 0s stops it at once. |
| `send_schemas` | `true` or `false` | `true` | Send the metadata of the query's tables with each request. |
| `format_result` | `true` or `false` | `true` | Format an answer with bqlang's formatter; one that does not parse stays as written. |
| `tools` | `true` or `false` | `true` | Give the agent read-only describe_table and search_tables tools over MCP to look up schemas the prompt lacks. |
| `first_text_timeout` | duration from `"1s"` to `"30m"` | `"60s"` | How long a request waits for the first text of an answer. |
| `silence_timeout` | duration from `"1s"` to `"30m"` | `"30s"` | How long a request waits between chunks of an answer. |
| `total_timeout` | duration from `"1s"` to `"30m"` | `"180s"` | How long a whole answer may take. |
| `rules` | a file path | none | A file of your own rules added to every request, at most 64 KiB; ~/ is the home folder. |
| `path` | list of at most 64 absolute folders, such as `["~/.local/bin"]` | none | Folders searched first for the agent CLIs and put first on their PATH, which an app started from Finder lacks; ~/ is the home folder. |
| `agents` | tables `[ui.compose.agents.<key>]` | none | Profiles by key: command (a list such as ["/usr/local/bin/kiro-cli", "acp"]), model, and effort (none, minimal, low, medium, high, xhigh, max or ultra) for a model with levels (ghost text always uses low); kiro, agy and codex override the built-in ones. |
<!-- end generated -->

A table `[ui.compose.agents.<key>]` takes `command`, a list such as `["/usr/local/bin/kiro-cli", "acp"]`, `model` and `effort`. For `kiro`, `agy` and `codex` it overrides the built-in profile; any other key adds an ACP agent. The `effort` key is `"none"`, `"minimal"`, `"low"`, `"medium"`, `"high"`, `"xhigh"`, `"max"` or `"ultra"`, and applies to a model with effort levels. Antigravity and Codex list such a model once per level, so `model` names it without the level, such as `"claude-opus-5-5"` for Antigravity's `claude-opus-5-5-high` or `"gpt-9-mini"` for Codex's `gpt-9-mini[low]`. Kiro lists the model once with the levels it accepts, so `model` is its ID, such as `"claude-haiku-4.5"`. A model that lacks the level gets its nearest one. With no `effort`, a Kiro model starts on its own default level, and an Antigravity or Codex model on `"high"`. A model without levels ignores `effort`. Ghost text uses the same model at `"low"`, or the nearest level below it, whatever `effort` says ([ghost-text.md](ghost-text.md#agent-backend)). Without a `model`, Codex runs `gpt-6-luna`, else `gpt-5.6-luna`, at its highest level; when the account lists neither, Codex's own default runs at low effort.

```toml
[ui.compose]
agent = "kiro"
keep_warm = "10m"

[ui.compose.agents.kiro]
model = "claude-haiku-5.5"
effort = "high"
```

## `[ui.results]`

<!-- generated: ui.results -->
| Key | Values | Default | Description |
|---|---|---|---|
| `font_family` | the name of an installed font family, such as `"Menlo"` | Default (System) | Font family of query data: the results grid, the JSON view, table previews and the inspector's row values. The Settings list offers the families whose digits have one width, so numbers line up. A family that is not installed falls back to the system font, with a warning. A family whose digits vary is used, with a warning that numbers may not line up. |
| `spill_limit` | a size such as `"20 GB"` | none | Largest spill file one big result may write to disk. |
| `json_width` | whole number from 40 to 1000 | `320` | Widest line, in characters, of a row's JSON in the inspector, which lays rows out 5% wider than it shows and scrolls sideways past its edge; the line width of Copy ▸ Row as Indented JSON in Results and Copy Row as Indented JSON in JSON. |
| `sort_edits_query` | `"always"`, `"sort-jobs"`, `"never"` | `"always"` | Whether sorting a result column also writes that order into the query's ORDER BY, so the next run comes back sorted: always, only for sorts that run a job on the server (sort-jobs), or never. |
<!-- end generated -->

Without `spill_limit`, bqui uses the limit an earlier version kept in its own
settings, or 8 GiB when there is none.

The `json_width` key sets how wide Copy ▸ Row as Indented JSON (in
Results; Copy Row as Indented JSON in JSON) lays out a row's JSON, and
the widest the inspector does. The inspector lays a row out at 5% more
characters than it shows across, so a line that almost
fits scrolls a little instead of breaking, and lays the row out again
when its width or font changes; its copy button copies the row as it is
laid out there. Copy ▸ Row as JSON copies one line and ignores the key.
Containers that fit the width stay on one line, long arrays pack into
columns, and arrays of similar objects become tables. The inspector does
not wrap lines; it scrolls sideways, and a line over 4,096 characters
shows that many, then how many more there are. It shows a laid-out row
up to 8 MiB, with colors while the row has at most 100,000 keys and
values and as plain text past that; over 8 MiB, a note gives the row's
size and line count. The layout falls
back to compact JSON for a row over 8 MiB, or for one whose layout would
exceed 16 times its compact size plus 1 MiB, and the log names the
limit.

The `sort_edits_query` key decides what a sort does to the query. With
`always`, a ▲ or ▼ on a result's column title also writes that order
into the query in the editor: it rewrites or adds an `ORDER BY`, or
appends `|> ORDER BY` after a `LIMIT` or a pipe step. The edit is one
undo step, and it is skipped, with a message in the status bar, when the
query changed since the run or bqui cannot be sure which statement
produced the result. The value `sort-jobs` edits only when the sort runs a job on
the server, and `never` leaves the query alone. The result on screen is
sorted either way.

## `[ui.preview]`

<!-- generated: ui.preview -->
| Key | Values | Default | Description |
|---|---|---|---|
| `rows` | whole number from 1 to 10000 | `128` | Rows a table or view preview shows; a view's preview query asks for as many. |
<!-- end generated -->

The `rows` key sets the most rows a preview shows on the inspector's
Preview tab, which the explorer's Preview also opens, for tables and
views alike.
A table preview reads the table's rows without a query, through the
Storage Read API or `tabledata.list`. It loads up to 1,000 rows, or
32 MiB of rows, at first, then more as you scroll, and never more than
`rows`. A view stores no rows, so its preview runs
`SELECT * … LIMIT rows`. The query is billed to the billing project. It
obeys the lower of two byte limits: the `max_bytes_billed` of the query's
configuration, and the one bqui reads with no query open, from this file or
from a `.bqlang/config.toml` found from the folder bqui started in. It
carries the job labels from that same configuration, and it is cancelled
after 10 seconds. LIMIT does not reduce what a view's query
reads, so the Preview tab first shows a dry-run estimate of the scan,
which costs nothing.

## `[ui.lineage]`

<!-- generated: ui.lineage -->
| Key | Values | Default | Description |
|---|---|---|---|
| `enabled` | `true` or `false` | `true` | Show the Lineage tab and window, drawn from the query's SQL alone. Experimental: false removes them and parses nothing for them. |
<!-- end generated -->

```toml
[ui.lineage]
enabled = true
```

The Lineage tab, right after Chart, draws the open query's tables,
statements and CTEs from its SQL alone, and its button opens the same
graph in a window. The feature is experimental. With `enabled = false`,
bqui shows no Lineage tab, menu item or window, and it parses nothing
to draw them. Saving the file applies the switch at once: turning it off
closes the lineage windows and forgets the graphs and their view states.
The ⌃⌘ keys of the bottom tabs follow the tabs' positions, so with the
switch on ⌃⌘4 shows Lineage, Diagnostics moves to ⌃⌘5, and Execution Details moves to ⌃⌘6.

## `[ui.catalog]`

<!-- generated: ui.catalog -->
| Key | Values | Default | Description |
|---|---|---|---|
| `index` | `true` or `false` | `true` | Keep a local index of the projects, datasets and tables you can reach, so the explorer's filter finds tables in projects and datasets you have not opened. It refreshes in the background with BigQuery list calls, at most 3 a second and 2 at a time, and only while the BigQuery API is enabled for the editor (bigquery_api_enabled). |
| `information_schema` | `true` or `false` | `false` | Also load the tables of a whole region with one INFORMATION_SCHEMA.TABLES query, in the billing project, when many datasets there need refreshing, and read every table's partitioning and clustering columns from INFORMATION_SCHEMA.COLUMNS, once per metadata lifetime for each project and location. Opening Telescope also reads dataset times (SCHEMATA), table modification times (TABLE_STORAGE, or each dataset's __TABLES__ where that is refused) and view definitions (VIEWS), at most once a day per project and location and only the rows newer than the last read, so past: and between: match catalog objects on when they last changed. Each query bills at least 10 MB on demand, or uses slots, and stops at 100 MiB billed. |
| `information_schema_locations` | globs | none | The locations whose INFORMATION_SCHEMA the refresh and the partitioning and clustering load read, such as ["US"] or ["europe-west2"]. Empty: the locations of the datasets you have listed, in every indexed project. Each bills at least 10 MB per location and project, and stops at 100 MiB billed per query. |
| `exclude_projects` | globs | none | Projects the index skips, as patterns such as *-dev or *-sandbox. A project you open in the explorer still loads. |
| `information_schema_columns_table` | string | `""` | A table or view, such as project.dataset.columns, holding a copy of INFORMATION_SCHEMA.COLUMNS across your projects. The editor reads each table's partitioning and clustering columns from it once per metadata lifetime, with one query billed at most 5 GiB, and trusts them over what it finds by probing views with dry runs. Empty: off. |
| `information_schema_columns_partition` | string | `""` | The partition column of that copy, such as updated_at: only yesterday's partition is read, or the day before when yesterday's is empty. Empty: the copy is read whole. |
| `information_schema_partitions_table` | string | `""` | A table or view, such as project.dataset.partitions, holding a copy of INFORMATION_SCHEMA.PARTITIONS across your projects: project_id, dataset_id, table_id and partition_id, with records and bytes or INFORMATION_SCHEMA's total_rows and total_logical_bytes, and partition_column, partition_type and cluster_column when it has them. The inspector's Partitions tab reads it for a view's base table you cannot read, such as behind an authorized view, with one query when the tab first shows that table and one per refresh, under the preview's byte limit. With a last_modified_time column, or a time-partitioning column such as updated_at holding when a partition's records last changed, opening Telescope also reads each table's latest time from it, at most once a day, with one aggregated query of the rows newer than the last read, under the preview's byte limit. That gives tables behind authorized views, and the views that read them, their modification times. A failure to read it shows under this setting and in the status bar. Empty: off. |
<!-- end generated -->

```toml
[ui.catalog]
index = true
information_schema = false
exclude_projects = ["*-dev", "*-sandbox"]
```

The catalog index lets the explorer's filter find tables in projects
and datasets you have not opened. bqui keeps it in bqlang's catalog
cache (`cache.db`), which keeps entries for 30 days and refreshes them
in the background: hourly for datasets you use often, daily or weekly
for the rest. Your billing project, pinned projects and starred
datasets come first. Only one bqui process indexes at a time, through a
lease in the cache. The index needs the editor's BigQuery API calls
(`bigquery_api_enabled`); without them the filter searches what is
already cached.

With `information_schema = true`, a region with many stale datasets is
loaded with one `INFORMATION_SCHEMA.TABLES` query instead of one list
call per dataset. That query runs in the billing project and is billed.
The same setting reads each table's partitioning and clustering columns
from `INFORMATION_SCHEMA.COLUMNS`, one billed query per project and
location each time the metadata expires. The inspector then marks those
columns (P, C1…) on views too, which BigQuery describes without them.
Set `information_schema_locations` to the locations your data lives in:
left empty, both loads read every location where an indexed project has
a dataset, public projects included, and each of those queries is billed.

Some teams keep a daily copy of `INFORMATION_SCHEMA.COLUMNS` for all
their projects in one table. Name it in
`information_schema_columns_table`, and its partition column, if it has
one, in `information_schema_columns_partition`:

```toml
[ui.catalog]
information_schema_columns_table = "my-project.metadata.columns"
information_schema_columns_partition = "updated_at"
```

The editor then takes each table's partitioning and clustering columns
from that copy, which it reads with one query per metadata lifetime
(billed at most 5 GiB), and trusts them over what it would guess by
probing a view with dry runs. Views over those tables get their real
partition column for filter warnings, previews and the inspector's
schema marks. bqlang's
`view-partition-discovery.md` lists the column names the copy may use.

## `[ui.labels]`

<!-- generated: ui.labels -->
| Key | Values | Default | Description |
|---|---|---|---|
| `automatic` | `true` or `false` | `true` | Add run-by = bqui and bqui-workbook = the query's workbook to the labels of each job bqui runs. A label you set with either key keeps your value. |
<!-- end generated -->

```toml
[ui.labels]
automatic = true
```

With `automatic` on, bqui adds two labels to each job it runs, on top of
the `[labels]` and `[billing_labels]` of the configuration:

| Label | Value |
|---|---|
| `run-by` | `bqui` |
| `bqui-workbook` | The workbook of the query that ran |

A query that is not in a workbook, such as a job opened from Job History
or a table or view preview, gets `run-by` alone. The Folders section's
Run labels the job with the workbook of the query it runs, which need not
be the open one. BigQuery accepts only lowercase letters, digits,
underscores and dashes in a label value, at most 63 characters, so
`bqui-workbook` holds the name in lowercase, with a dot as `-`, any other
character as `_`, and only the first 63 characters: the workbook
`Q4 Revenue` gives `q4_revenue`. Previews also carry `bqui-op` and
`bqui-object`.

A label you set with either key keeps your value, so `run-by = "airflow"`
under `[labels]` wins over `bqui`. BigQuery takes at most 64 labels on one
job: when yours fill them, bqui leaves its own out, `bqui-workbook` first.
In the Settings window, the switch sits in the Labels section of the User
tab.

## `[ui.snapshots]`

<!-- generated: ui.snapshots -->
| Key | Values | Default | Description |
|---|---|---|---|
| `keep` | whole number from 0 to 100 | `20` | Earlier versions of each query to keep; 0 takes no snapshots. |
<!-- end generated -->

```toml
[ui.snapshots]
keep = 20
```

bqui takes a snapshot of the open query after a run from the editor
succeeds and after File ▸ Save (⌘S), whenever the text differs from the
newest snapshot. Only the newest is compared, so saving A, then B, then A
again keeps three. Autosaves, failed or cancelled runs, previews, the Runs
tab's rerun and the Folders section's Run take none. Right-click a
query in Folders and open Snapshots to restore one. A restore replaces the
editor text as one edit, so Edit ▸ Undo brings back the replaced text.

With `keep = 0`, bqui takes no new snapshots, and the menu says snapshots
are off.
Lowering `keep` shows fewer at once. A query's extra snapshots are deleted at
its next snapshot; the settings edit itself deletes nothing.

Snapshots live in bqui's local database and have fixed bounds:

| Bound | Limit | At the limit |
|---|---|---|
| One snapshot's text | 1 MiB | Not kept; Save says so in the status line |
| One query's snapshots | 16 MiB | The query's oldest go; its newest stays |
| All snapshots | 128 MiB and 10,000 snapshots | The oldest of any query go |

A snapshot belongs to the query file's stable ID in bqui's local database (or
an explicit `id` in the file's header when present), so plain `.sql` files stay
free of injected headers on disk. Renaming or moving
a query in bqui keeps its snapshots, and Duplicate starts with none. Moving a query
to the Trash keeps them, so restoring the file to its path brings them
back.

## `[ui.usage]`

<!-- generated: ui.usage -->
| Key | Values | Default | Description |
|---|---|---|---|
| `price_per_slot_hour` | number from 0 to 1000 | `0.06` | Price of one slot-hour, in the currency of [cost] Currency Symbol, used to price finished queries and daily usage totals (BigQuery Enterprise pay-as-you-go is 0.06 USD; 0 hides slot-time costs). |
<!-- end generated -->

```toml
[cost]
currency_symbol = "R$"       # the symbol of every cost bqui shows (see below)

[ui.usage]
price_per_slot_hour = 0.33   # in reais: the symbol does not convert prices
```

bqui tracks total slot milliseconds (`statistics.totalSlotMs`) for every query
it starts (including failed and cancelled runs) per local calendar day in its
local database, pruning days older than 400 days. Today starts at local
midnight. Dry-run estimates before a
run still use `[cost] price_per_tib` (estimated bytes), while finished jobs and
the status bar's 30-day usage chart price slot time as
`totalSlotMs / 3,600,000 × price_per_slot_hour`. Setting `price_per_slot_hour = 0`
shows slot time without a cost.

The symbol is `[cost] currency_symbol`, the one setting for it. An older
`[ui.usage] currency_symbol` still applies, with a warning, until `[cost]`
sets its own. The usage
figures and finished jobs take it from the user file, where bqui writes it
before every cost (`3.2 slot-s · R$0.42` on a finished job, `Today R$3.10`;
a letter code such as `EUR` gets a space). The editor's estimates take it
from the query's own configuration, as bqlang does for every `[cost]` key: a
`.bqlang/config.toml` in the query's folder decides them on its own, so it
must set `currency_symbol` too if it should show `R$`. The results grid's
Format › Currency and Short Currency column formats also use it, and their menu
items name it (`Currency (R$)`, `Short Currency (R$)`).
Those formats take the separators and the symbol's place from the Mac's region
settings (`R$ 1.234,50` and `R$ 1,2k` on a Brazilian Mac). Changing the symbol
changes the text of every column already formatted as Currency or Short
Currency; it does not convert any amount.
