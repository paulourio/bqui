# Settings in the bqlang user file

bqui reads its own keys from the `[ui]` table of the bqlang user file,
`~/Library/Application Support/bqlang/config.toml`. A `[ui]` table in a
folder's `.bqlang/config.toml` is ignored. bqui reads the file at launch and
again each time the app comes to the front, so an edit takes effect without a
restart.

An invalid value keeps the default. bqui logs a warning and shows the first
one in the status line, prefixed with the file's path. An unknown key in a
table below gets the same warning.

## `[ui.editor]`

| Key | Values | Default |
|---|---|---|
| `minimap` | `true` or `false` | `true` |
| `word_wrap` | `"off"`, `"on"`, `"bounded"` | `"off"` |
| `rulers` | list of columns from 1 to 1000, such as `[80, 120]` | `[]` |
| `tab_size` | whole number from 1 to 16 | `2` |
| `line_numbers` | `"on"`, `"off"`, `"relative"` | `"on"` |
| `render_whitespace` | `"none"`, `"boundary"`, `"selection"`, `"trailing"`, `"all"` | `"selection"` |
| `sticky_scroll` | `true` or `false` | `false` |
| `cursor_style` | `"line"`, `"block"`, `"underline"`, `"line-thin"`, `"block-outline"`, `"underline-thin"` | `"line"` |
| `bracket_pair_colorization` | `true` or `false` | `true` |
| `suggest_as_you_type` | `true` or `false`: whether the completion list opens while typing; with `false`, Ctrl-Space still opens it | `true` |
| `suggest_delay` | milliseconds from 0 to 2000 before the completion list opens while typing | `10` |

Removing a key returns the editor to its default.

## `[ui.compose]`

Compose, the inline AI edit (⇧⌘I), is described in [compose.md](compose.md). Settings ▸ Compose and Query ▸ Compose Agent change the first four keys and write them back to this file, changing only those lines.

| Key | Values | Default |
|---|---|---|
| `agent` | `"auto"`, `"kiro"`, `"agy"`, a key under `[ui.compose.agents]`, or `"off"` | `"auto"` |
| `keep_warm` | duration from `"0s"` to `"24h"`: how long an agent CLI keeps running after its last box closes; `"0s"` stops it at once | `"30m"` |
| `send_schemas` | `true` or `false`: send the metadata of the query's tables | `true` |
| `format_result` | `true` or `false`: format an answer when the original was formatted | `true` |
| `first_text_timeout` | duration from `"1s"` to `"30m"` until the first text of an answer | `"60s"` |
| `silence_timeout` | duration from `"1s"` to `"30m"` between chunks of an answer | `"30s"` |
| `total_timeout` | duration from `"1s"` to `"30m"` for a whole answer | `"180s"` |
| `rules` | path of a file of the user's own rules, at most 64 KiB; `~/` is the home folder | none |

A table `[ui.compose.agents.<key>]` takes `command`, a list such as `["/usr/local/bin/kiro-cli", "acp"]`, and `model`. For `kiro` and `agy` it overrides the built-in profile; any other key adds an ACP agent.

```toml
[ui.compose]
agent = "kiro"
keep_warm = "10m"

[ui.compose.agents.kiro]
model = "claude-haiku-4.5"
```

## `[ui.results]`

The key `spill_limit` caps the spill file of one large result. It takes a size
string such as `"20 GB"`. Without the key, bqui uses the limit from
Settings (⌘,), or 8 GiB when none is set.

## `[ui.snapshots]`

The key `keep` sets how many earlier versions of each query bqui keeps, as a whole
number from 0 to 100. The default is 20.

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
