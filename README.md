# bqui

A native macOS BigQuery client in pure Go: AppKit through
[purego](https://github.com/ebitengine/purego), with no cgo, and one binary. The editor is
Monaco, backed by the in-process [bqls](https://github.com/paulourio/bqlang) language
server.

**Features**
- **Explorer:** projects, datasets, tables, views, routines and models, with schemas, details and previews. Previews read through the Storage Read API at no query cost.
- **Editor:** completion, hover, diagnostics, formatting, and dry-run cost estimates from bqls. You can run the selection, the statement at the cursor, or the whole script.
- **Results:** a console-style grid. Nested and repeated fields expand into sub-rows and never into JSON cells. There is also a memory-safe JSON view and a value inspector. Large results stream through the Storage Read API and spill to disk.
- **Jobs:**
  - Your jobs or the whole project's.
  - Job details, execution details (stages), and an execution graph.
  - Local run history with full-text search.
- **Export:** CSV (console-style lines or JSON cells), NDJSON and Parquet. Open in Excel writes the results to an XLSX workbook and opens it.
- **Workspace:**
  - Saved queries are `.sql` and `.bql` files (the extensions `[ui.folders] extensions` names) in `~/Documents/bqui/libraries/default`, or in any folder that File > Open Folder… opens.
  - The editor autosaves, and survives a crash.
  - BigQuery session mode (temp tables and variables persist between runs).
- **Themes:** built-in themes, TOML themes and VS Code theme import.

## Install

Download `bqui-<version>-darwin-arm64.zip` from CI artifacts or releases, unzip it, and move
`bqui.app` to `/Applications`. The build is ad-hoc signed, not notarized, so clear the
quarantine flag once:

```sh
xattr -dr com.apple.quarantine /Applications/bqui.app
```

Or install from source with `go install` and build a user bundle in `~/Applications/bqui.app`
once (for a persistent Dock icon and Spotlight entry):

```sh
go install github.com/paulourio/bqui/cmd/bqui@latest
bqui --install-app
```

Pin `~/Applications/bqui.app` to the Dock. Later `go install` upgrades are picked up
automatically the next time you open `bqui.app`. Launching `bqui` while it is already running
opens a new window in the running instance; pass `--new-instance` to start a separate process.

You need macOS 26 (Tahoe) and Google credentials. Use Application Default Credentials
(`gcloud auth application-default login`) or a logged-in `gcloud`.

## Where things live

| What | Path |
|---|---|
| Settings (billing project, pinned projects, theme, query guards) | `~/Library/Application Support/bqui/settings.json` |
| Editor state and run history (SQLite) | `~/Library/Application Support/bqui/bqui.db` |
| Saved queries | `~/Documents/bqui/libraries/default`: files with the extensions `[ui.folders] extensions` names, `.sql` and `.bql` by default |
| A query's column formats, titles and chart choices | `.bqlang/bqui/` at the enclosing Git repository's root, else at the library or opened folder's root; Rename, Move and Duplicate update it. An older `<query>.bqui.json` beside a query is read and moved there on the next write |
| Themes | `~/Library/Application Support/bqui/themes/*.toml` |
| Keyboard shortcuts | `~/Library/Application Support/bqlang/keybindings.json` (see [docs/keybindings.md](docs/keybindings.md)) |
| Result spill files | `~/Library/Caches/bqui/results` |
| Logs and crash reports | `~/Library/Logs/bqui` |

**Settings (⌘,):**
- Default location and default dataset.

The rest lives in the bqlang user file, which the Settings window edits too: the maximum bytes
billed and the cost warning threshold (`[cost]`), the result spill limit and the currency symbol
(`[cost] currency_symbol`) are there, next to the `[ui]` keys for editor options and query
snapshots. [docs/settings.md](docs/settings.md) lists them.

## Logs and crash reports

bqui writes `~/Library/Logs/bqui/bqui.log` at Info level and above; the verbose mode below
adds Debug records. Each launch opens with a `bqui
started` line that names the build: version, commit (`+dirty` for uncommitted changes), the
commit's time, Go version and platform. Each line carries its time stamp
and source line, and a stack or other multi-line value follows its line as a tab-indented
block. The file rotates at 5 MiB, during a run as well as at launch, and keeps 3 older files.

A terminal that started bqui shows warnings and errors only, with the time of day and a line
count in place of each stack. The terminal never slows the app: when it stops reading, bqui
drops records for it and later prints how many it dropped. The file keeps them all.

An app started from Finder has its stderr on `/dev/null`. bqui points that descriptor at
`bqui.log`, so an uncaught Objective-C exception (name, reason and native stack) and the Go
runtime's fatal errors land in the log.

A Go crash also writes its full trace to `crash.log`, below a first line that names the build,
so a report sent on its own still says which build crashed. The next launch renames that file
to `crash-<time>.log`, keeps the 5 newest, and logs "the previous run crashed" with the
report's first line and the build that crashed.

## Verbose log

When bqui freezes or loads slowly, launch one instance in verbose mode:

```sh
open -n --env BQUI_LOG=debug /Applications/bqui.app
```

A terminal then shows every level, and the file `bqui.log` also records:

- Debug records: the SQL bqui sends, Compose prompts and replies, and the AI agents' stderr.

- Each network connection: dial time, the first reply, a warning when a reply is still
  missing after 5 seconds, and connections closed without one. Through an HTTP proxy, the
  log names the target host and says whether the proxy or the server is not answering.
- Slow and failed token requests, and the Storage Read API's connection states.
- For a main-thread stall, a native stack sample in `stall-<time>.txt` next to the log.
  bqui takes at most 3 samples per launch and keeps the 10 newest files.

The log never contains request headers or tokens. The `--verbose` flag does the same.
Without it, bqui installs none of these hooks. It only reports main-thread stalls longer
than one second, from launch on, and inspector shows that take 250 ms or more. bqui's
main-thread work goes on while a context menu is open, so an open menu is not a stall.

A slow inspector show is logged as `inspector show was slow`. The record gives the total
time, each step's time, how many row-height passes ran, and the size of the largest SQL
row: bytes, lines, longest line and highlight spans. It never holds the SQL itself.

To try measuring the inspector's rows once per shown object instead of once per step,
start bqui with `BQUI_INSPECTOR_ONE_PASS=1`:

```sh
BQUI_INSPECTOR_ONE_PASS=1 bqui                                  # go install build
open -n --env BQUI_INSPECTOR_ONE_PASS=1 /Applications/bqui.app  # app bundle
```

The switch is off by default while it is tried. The slow-show record says whether it was on
(`one_pass`).

## Build and test

Everything cross-compiles from Linux with `CGO_ENABLED=0`:

```sh
make test                         # app, results, plan, export, store, theme, … (Linux)
make lint                         # golangci-lint for linux, darwin/arm64, darwin/amd64; a direct GOOS=darwin run needs CGO_ENABLED=0 too
make release-arm64                # dist/bqui-<version>-darwin-arm64.zip
make vm-smoke                     # scripted UI smoke test in the macOS VM (fixture backend)
make vm-smoke-quick               # the same without its slow flows; FLOWS=compose,undo adds some back
make vm-smoke-only FLOWS=plan     # only the named flows and the flows they need, while iterating
BQUI_LIVE_PROJECT=my-project go test -tags live ./internal/app/   # against BigQuery
```

`bqui -fake` runs against recorded fixtures, with no credentials and no network.

The make targets compile the GoogleSQL analyzer (`github.com/goccy/googlesqlwasm2go`) from its
pure-Go sources. Plain `go build` links the module's prebuilt amd64 and arm64 assembly instead,
which makes a darwin binary about 35 MB larger and runs the bqlang benchmarks slower.
The tool `tools/puregomod` writes a copy of the module without that assembly under `dist/puregomod`,
together with a go.mod that points the module at the copy, and make passes that go.mod with
`-modfile`. The project's own go.mod never changes, so `go build` and `go test` still work.

Builds and CI download only Go modules, through `GOPROXY`. Monaco and the Fira Code font
are vendored under `internal/editor/web`. `make update-assets` refreshes them, and you run it
by hand only.

See [docs/ROADMAP.md](docs/ROADMAP.md) for what is done, what was deferred, and the known
issues.
