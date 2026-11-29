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

## `[ui.editor]`

<!-- generated: ui.editor -->
| Key | Values | Default | Description |
|---|---|---|---|
| `minimap` | `true` or `false` | `true` | Show a narrow overview of the query beside the editor. |
| `word_wrap` | `"off"`, `"on"`, `"bounded"` | `"off"` | How long lines wrap in the query editor: off, at the window edge (on), or at the editor's width limit (bounded). |
| `rulers` | list of whole numbers from 1 to 1000, such as `[80, 120]` | `[]` | Columns at which the editor draws vertical guide lines. |
| `tab_size` | whole number from 1 to 16 | `2` | Spaces the Tab key inserts and a tab character spans. |
| `line_numbers` | `"on"`, `"off"`, `"relative"` | `"on"` | Line numbers in the gutter: absolute (on), none (off), or counted from the cursor (relative). |
| `render_whitespace` | `"none"`, `"boundary"`, `"selection"`, `"trailing"`, `"all"` | `"selection"` | Which spaces and tabs the editor draws as dots and arrows. |
| `sticky_scroll` | `true` or `false` | `false` | Keep the enclosing statement's first lines at the top while scrolling through it. |
| `cursor_style` | `"line"`, `"block"`, `"underline"`, `"line-thin"`, `"block-outline"`, `"underline-thin"` | `"line"` | Shape of the text cursor. |
| `bracket_pair_colorization` | `true` or `false` | `true` | Color matching brackets by nesting depth. |
<!-- end generated -->

Removing a key returns the editor to its default.

## `[ui.results]`

<!-- generated: ui.results -->
| Key | Values | Default | Description |
|---|---|---|---|
| `spill_limit` | a size such as `"20 GB"` | none | Largest spill file one big result may write to disk. |
<!-- end generated -->

Without `spill_limit`, bqui uses the limit an earlier version kept in its own
settings, or 8 GiB when there is none.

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
tab's rerun and the Workbooks tree's Run take none. Right-click a
query in Workbooks and open Snapshots to restore one. A restore replaces the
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

A snapshot belongs to the ID in the query file's header. Renaming or moving
a query keeps its snapshots, and Duplicate starts with none. Moving a query
to the Trash keeps them, so restoring the file from the Trash brings them
back. A file copied in Finder keeps the same ID and shares its original's
snapshots and runs.
