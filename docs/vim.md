# Vim Mode

bqui includes an opt-in Vim engine for the SQL editor and keyboard navigation across the sidebar, results grid, bottom tabs, and inspector. Both features are off by default and can be enabled independently or together in `[ui.vim]`.

## Enabling and configuring

Add a `[ui.vim]` table to your user `config.toml` (`bqui > Open bqlang Settings File`, `~/Library/Application Support/bqlang/config.toml`):

```toml
[ui.vim]
editor = true
navigation = true
leader = " "
hint_chars = "asdfghjkl"
```

| Key | Default | Effect |
|---|---|---|
| `editor` | `false` | Modal Vim editing in the SQL editor (`NORMAL`, `INSERT`, `VISUAL`, `V-LINE`, `V-BLOCK`, `REPLACE`, `HOP`). |
| `navigation` | `false` | Keyboard navigation across the sidebar, bottom tabs, grids, outlines, canvases, and inspector, plus spatial pane switching and link hints. |
| `leader` | `" "` | Single printable non-digit ASCII leader key (`" "` or `"space"` for Space, shown as `␣` in the status bar). |
| `hint_chars` | `"asdfghjkl"` | 4 to 26 unique ASCII letters (`a`–`z`) used to generate prefix-free labels for GUI link hints and editor Hop badges. |

Saving `config.toml` applies `[ui.vim]` changes immediately without restarting bqui. See [Settings Reference](settings.md) for validation rules and defaults.

When either switch is enabled, the right side of the status bar shows the active mode pill (`NORMAL`, `INSERT`, `VISUAL`, `V-LINE`, `V-BLOCK`, `HOP`, `NAV · SIDEBAR`, `NAV · RESULTS`, `NAV · INSPECTOR`, `WINDOW`, or `HINTS`) alongside any pending count, register, operator, or prefix (`2d`, `"a`, `␣s`, `gr`).

## Discovering keymaps

Three built-in tools expose every active shortcut from the same keymap registry:

- **Keymaps picker (`<leader>sk`):** opens a searchable Keymaps panel listing all active `bqui.*` menu commands (including live overrides from [Keyboard Shortcuts](keybindings.md) in `keybindings.json`), SQL editor Vim chords, and pane Vim bindings. When the search field is empty, bindings for the pane you opened it from appear first. Filter by key (`␣sk`, `space sk`, `gra`), action (`partition`, `hover`), pane (`inspector`), or command ID (`bqui.format`). Press `Return` to run the selected command or copy a passive motion key.
- **Pending prefix popup (`which-key`):** pausing 250 ms after pressing a prefix key (`<leader>`, `<leader>s`, `<leader>c`, `<leader>p`, `<leader>l`, `<leader>h`, `g`, `gr`, `y`, `d`, or `⌃W`) shows a bottom card listing valid next keys and subgroups. Typing the next key before or after the card appears dispatches immediately without shifting focus.
- **Local keymaps sheet (`?` and `<leader>?`):** press `?` in any non-editor pane, or `<leader>?` anywhere (including SQL editor Normal and Visual modes), to open the full keymap card for the focused surface immediately. Press `Esc`, `q`, or `?` to close it.

## Global `<leader>` chords and window navigation

With `leader = " "` (the default), `<leader>` chords work identically in SQL editor Normal/Visual modes and in every navigated GUI pane:

| Chord | Action |
|---|---|
| `<leader><leader>` | Open Telescope (`bqui.searchEverywhere`) in `All` scope |
| `<leader>sk` | Open the searchable Keymaps picker |
| `<leader>sf` | Open Telescope scoped to saved queries (`Find by Name`) |
| `<leader>sg` | Open Telescope scoped to `Grep SQL` across queries and jobs |
| `<leader>sw` | Open Telescope `Grep SQL` pre-filled with the word or selection under the editor cursor |
| `<leader>s.` | Open Telescope scoped to recent queries and jobs |
| `<leader>sr` | Resume the last Telescope search with its prompt, mode, and sources intact |
| `<leader>sd` / `<leader>lt` | Reveal and focus the `Diagnostics` bottom tab |
| `<leader>sh` | Open this Vim Mode Help page (`bqui.helpVim`) |
| `<leader>cf` | Format the open SQL query (`bqui.format`) |
| `<leader>pv` / `<leader>po` | Reveal the sidebar and focus the `Folders` (`Queries`) tree |
| `<leader>pe` | Reveal the sidebar and focus the `Explorer` catalog tree |
| `<leader>?` | Open the local keymaps sheet (`which-key`) for the active pane or editor mode |
| `<leader>f` | Toggle GUI link hints (`navigation = true`) |

### Moving between panes, tabs, and controls

When `[ui.vim] navigation = true`:

| Key | Action |
|---|---|
| `⌃H` / `⌃J` / `⌃K` / `⌃L` | Move focus spatially to the visible pane left, down, up, or right (`⌃J` yields `bqui.showHover` to pane motion; use `K` or `<leader>ld` for hover) |
| `⌃W h` / `j` / `k` / `l` | Same spatial pane focus via Vim's window prefix |
| `⌃W w` / `⌃W p` (`⌃W W`) | Cycle focus forward or backward through visible panes |
| `gt` / `gT` / `[count]gt` | Next, previous, or Nth enabled tab (switches Inspector tabs when focus is inside the Inspector; switches Bottom Pane tabs otherwise) |
| `e` or `Esc` | From any GUI pane in clean Normal mode, return focus straight to the SQL editor (`Esc` clears visual selection, filter focus, or pending prefixes first) |
| `f` / `<leader>f` / `⌃;` | Show prefix-free hint badges over visible toolbar buttons, tabs, rows, and DAG nodes; type a badge's letters to click or focus it (`⌫` edits, `Esc` cancels) |

## SQL editor

Enabling `[ui.vim] editor = true` runs a synchronous multi-cursor Vim engine inside the SQL editor:

- **Modes and cursor styles:** Normal and Visual modes use a steady (non-blinking) block cursor, Replace (`r`) uses a steady underline cursor, and Insert (`i`, `I`, `a`, `A`, `o`, `O`, `c`, `s`, `C`, `S`) restores your configured `cursor_style` and `cursor_blinking`. `Esc`, `⌃[`, or `⌃C` exits active popups first (completion, signature help, code actions, hover, Compose, inline search), then returns to `NORMAL`, and on a clean `NORMAL` press collapses secondary cursors and clears search highlights.
- **Motions and counts:** `h`, `j`, `k`, `l`, `w`, `W`, `b`, `B`, `e`, `E`, `0`, `^`, `_` (first non-blank character on the line, or `[count]_` downward), `$`, `%` (matching parenthesis/bracket), `{`, `}`, `gg`, `G`, `[count]G`, `f`/`F`/`t`/`T` with `;` and `,`, viewport scrolling `⌃D`, `⌃U`, `⌃F`, `⌃B`, and alignment `zz`, `zt`, `zb`. Numeric counts clamp at `10,000`.
- **Operators and SQL text objects:** `d`, `c`, `y`, `>`, `<`, `gU`, `gu`, `g~` (`~`), `J`, `x`, `X`, `D`, `C`, `Y`, `p`, `P`, `.` (dot-repeat), `u` (undo), and `⌃R` (redo). Text objects cover words (`iw`/`aw`, `iW`/`aW`), backtick-quoted BigQuery identifiers (`` ci` ``, `` da` ``, `` yi` ``), single and double quotes (`i'`, `i"`), and nested delimiters (`i(`/`a(`, `ib`, `i[`/`a[`, `i{`/`a{`, `iB`).
- **Comments:** `gcc` (or `[count]gcc`) toggles `--` SQL line comments on the cursor line(s); `gc` in `VISUAL`, `V-LINE`, or `V-BLOCK` toggles comments across selected lines.
- **Visual Block (`⌃V`):** `⌃V` enters rectangular `V-BLOCK` mode (`v`, `V`, and `⌃V` switch freely between character, line, and block selection; `o` swaps diagonal corners and `O` swaps horizontal corners; `$` extends every row to its own end-of-line). `I` inserts before the block and `A` appends after the block (padding short lines on rectangular selections) with live multi-line preview in a single undo step; `c`/`s` changes the block, `d`/`x` deletes it, `C`/`D` changes or deletes from the block's left column to end-of-line on each row, `r<char>` fills every selected cell, `~`/`u`/`U` and `>`/`<` transform case or indentation, and `y` + `p`/`P` yank and paste rectangular blocks vertically.
- **Multi-cursor editing:** `⌘D` (add next case-insensitive match) and `⇧⌘L` (select all occurrences) transition cleanly into `VISUAL` mode while keeping every cursor. Motions, operators (`c`, `dw`, `ciw`, `>`, `J`, `r`), Insert typing, `.` dot-repeat, and `u` undo execute across all cursors in a single atomic undo step.
- **Registers, system clipboard, and black-hole delete:** named registers `"a`–`"z` (`"A`–`"Z` append), yank register `"0`, numbered delete history `"1`–`"9`, system clipboard `"+` / `"*`, and black-hole `"_` (capped at 16 MiB). Press `<leader>y` or `<leader>Y` to yank to the macOS clipboard, `<leader>p` or `<leader>P` to paste after or before from it, and `<leader>D` to delete into `"_` without overwriting your yank register (`<leader>Dw`, `<leader>Dd`, or Visual `<leader>D`).
- **Hop viewport jumps (`<leader>h`):** `<leader>hh` / `<leader>hw` (any visible word), `<leader>hj` / `<leader>hk` (words below or above cursor), `<leader>hl` (visible line starts), `<leader>hf` / `<leader>hF` and `<leader>ht` / `<leader>hT` (character on current line), and `<leader>ha` (character anywhere in view). Works in Normal, Visual, and operator-pending modes (`d<leader>hw`).
- **Search and Ex commands:** `/` and `?` run incremental regex search with match counters (`n` / `N` step matches, `*` / `#` search the identifier under the cursor). In Ex mode, `:w` saves, `:<line>` jumps to a line, `:noh` clears highlights, and `:[range]s/pattern/replacement/[gi]` runs bounded substitutions across `.`, `%`, line numbers, or `'<,'>`.
- **LSP and diagnostics:**
  - `K` or `<leader>ld`: show hover documentation (table schema, column types, function signatures, and lint rules). Press `K` a second time at the same position to focus inside the scrollable hover card (`j` / `k` and `⌃E` / `⌃Y` line scroll, `⌃D` / `⌃U` half-page, `⌃F` / `⌃B` and `Space` full-page, `gg` / `G` top and bottom, `h` / `l` / `0` / `$` horizontal scroll, and `q` or `Esc` to close and return to the editor); moving the cursor dismisses an unfocused hover automatically.
  - `gd` or `grd`: Go to Definition (opens catalog tables/views in the Inspector or jumps to CTE and variable declarations).
  - `gra`: Code Action / Quick Fix (`editor.action.quickFix`, useful since `⌘.` is bound to `Query > Stop`).
  - `grn`: Rename symbol (`editor.action.rename`).
  - `grr`: Go to References (`editor.action.goToReferences`).
  - `gO`: Document Symbols outline (`editor.action.quickOutline`).

## Pane workflows

When `[ui.vim] navigation = true`, unbound printable keys inside GUI panes are absorbed rather than triggering macOS type-to-select. Every list, tree, grid, and canvas shares a consistent set of single-key verbs:

- **`m`** opens the active item's native context menu anchored at the selected row, cell, or canvas.
- **`c`** opens the active column's header menu in any data grid (`Results`, `Preview`, `Partitions`).
- **`/`** focuses the pane's filter field (`Esc` returns focus to the pane).
- **`?`** shows all local bindings for the current pane.

### Sidebar (`Folders`, `Current Query`, `Explorer`)

Use `{` and `}` to jump directly between the `Folders`, `Current Query`, and `Explorer` sections, `j` / `k` / `gg` / `G` / `⌃D` / `⌃U` to move, and `h` / `l` to collapse or expand containers.

| Key | In `Folders` (`Queries`) | In `Explorer` & `Current Query` |
|---|---|---|
| `Return` / `o` | Open query in editor and focus editor (or toggle folder) | Inspect catalog object and focus Inspector (or toggle project/dataset) |
| `%` / `A` | Create new query (`%`) or new folder (`A`) | — |
| `r` / `dd` | Rename (`r`) or move to Trash with confirmation (`dd`) | — |
| `i` | — | Insert SQL reference at editor cursor |
| `q` / `Q` | — | Append `SELECT *` to current query (`q`) or open in a new query (`Q`) |
| `p` | — | Preview table rows in Inspector |
| `yy` / `Y` | Copy query or folder file path | Copy SQL reference (`yy`) or full `project.dataset.name` ID (`Y`) |
| `R` | Reload folders from disk | Refresh project, dataset, or object metadata |
| `W` | — | Open object in a detached Inspector window |
| `m` | Context menu (Duplicate, Move, Snapshots, Finder…) | Context menu (Star, Billing Project, Export, Console…) |

### Inspector (`Partitions`, `Schema`, `Details`, `Preview`, `Row`)

Focus the Inspector with `⌃L` (or `Return` on an Explorer table) and switch its tabs with `gt` / `gT` or `1gt`–`4gt`.

- **Partitions:**
  - `Return` or `q`: **Query Partition(s)** — inserts or updates the `WHERE` partition filter on the matching `SELECT *` statement in the open query (or appends a new filtered query) and focuses the editor.
  - `Q`: query the selected partition(s) in a **new** query.
  - `V`: enter `V-LINE` row visual selection; move with `j` / `k` to highlight multiple partitions, then press `Return`, `q`, or `Q` to generate a combined `BETWEEN` or `IN (...)` partition filter.
  - `t`: on a view reading multiple partitioned base tables, pop open the base-table picker menu.
  - `R`: refresh the partition listing. `c`: column format/precision menu. `m`: row context menu.
- **Schema:**
  - `Return` / `o`: insert the selected column's dotted path at the editor cursor and focus the editor.
  - `i`: insert the column path while **keeping focus in Schema**, so you can step down with `j` and insert multiple fields in sequence.
  - `h` / `l`: collapse or expand `STRUCT` / `RECORD` fields.
  - `yy`: copy field name. `Y`: copy dotted field path. `yj`: copy field or table schema as BigQuery JSON.
  - `q` / `Q`: query the inspected table in the current or a new query. `R`: refresh metadata. `W`: pop out Inspector window. `m`: context menu.
- **Details and Job Info:**
  - `{` / `}`: jump between detail section headers (`Table`, `Storage`, `Partitioning`, `SQL`, `Job`, `Stages`).
  - `Return` / `o`: on a `SQL` / `DDL` row, open the full SQL in a new query; on a referenced table row, inspect that table; on an execution plan step, cycle highlighted `$n` variables.
  - `p`: preview a referenced table row.
  - `=`: on a `SQL` / `DDL` row, toggle `Format SQL` and `Show as Written`.
  - `yy`: copy the row's value (full SQL, table ID, or formatted step). `Y`: copy `Property: Value`. `m`: context menu.
- **Preview:**
  - When inspecting a view, the dry-run estimate prompt is focusable; press `Return` or `r` to run the preview query. Once rows load, all data-grid commands below apply.
- **Row Inspector (Tree and JSON):**
  - Pressing `Return` on a cell in `Results` or `Preview` opens that row and highlights the active column's field.
  - In **Tree** view: `h` / `l` collapse or expand nested structs and arrays, `i` inserts the field path into the editor, `yy` copies the raw value, `Y` copies the path, `yj` copies the whole row, and `m` opens the context menu.
  - In **JSON** view (when inspecting from the `JSON` bottom tab): `j` / `k`, `h` / `l`, `gg` / `G`, and `⌃D` / `⌃U` scroll the formatted JSON document, and `yy` copies the row JSON.
  - Press **`-` or `⌫`** to close the Row Inspector and return to the previously inspected table/job (or collapse the row drawer in detached windows). Press `e` or `Esc` to jump straight back to the SQL editor.

### Results grid and bottom tabs

| Key | Action in `Results` (and `Preview`) |
|---|---|
| `h` / `j` / `k` / `l` | Move the active cell focus (`0` / `$` first/last column, `gg` / `G` / `[count]G` first/last/Nth row, `⌃D` / `⌃U` half-page) |
| `v` | Enter 2D cell `VISUAL` mode anchored on the active cell; move to select a rectangular block, then `y` to copy as TSV |
| `V` | Enter whole-row `V-LINE` mode; move with `j` / `k` to select rows, then `y` (`yy`) for TSV or `yj` for NDJSON |
| `yy` / `[count]yy` | Copy whole row(s) as TSV |
| `Y` | Copy the active cell's raw value (or the selected block in `VISUAL`) |
| `yj` / `[count]yj` | Copy one row as JSON, or multiple selected/counted rows as NDJSON |
| `Return` / `o` | Open the active row and column in the Row Inspector |
| `=` | Auto-fit column widths |
| `c` | Open the active column's header menu (Sort, Format, Precision, Align, Background scale, Add Derived Column, Rename, Reset) |
| `m` | Open the cell/row context menu (Copy Cell/Formatted/JSON/Image, Export Results, Open in Excel) |
| `W` | Open Results in a detached window |

In other bottom tabs: `JSON`, `Diagnostics`, and `History` support `j` / `k`, `gg` / `G`, `⌃D` / `⌃U`, `/` filter, `Return` to open/jump, `yy` to copy, and `m` for the context menu; `Execution Details` (`Plan`) adds `h` / `l` stage folding and `{` / `}` stage-to-stage jumps; `Chart`, `Execution Graph`, and `Lineage` support `hjkl` panning, `+` / `-` / `0` zooming, `m` context/options menu, and `f` link hints to click any node or picker.
