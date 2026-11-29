# Multiple windows

bqui opens up to eight query windows in one process. Each window has its own editor, bqpls server, results, inspector and sidebar views. The app shares one copy of the settings, the library, the local database, the BigQuery clients, the result cache budget and a total spill quota.

**Status:** planned 2026-11-29 on master `716580d`; the user agreed to every decision on the same day (see [Decisions](#decisions-2026-11-29)). Step 1, releasing resources, is a prerequisite: the current single-window code never frees anything, and windows cannot be added until it does. The other steps start after the rest of the 2026-11-28 backlog has merged, because they move code in `internal/ui/shell_darwin.go`, the restore code, the explorer, the editor bridge and the run path, and every open branch edits those files.

## What the user sees

- **⌘N** opens a new window holding a new query in the workbook of the current window's query. **⌘T** creates a new query in the current window, which replaces the window's query because bqui has no editor tabs. The keyboard shortcuts item in the roadmap already assigns both keys.
- **⌘W** closes the window. If the window has a run or an export in progress, bqui asks first and then stops it. Closing the last window quits the app, as it does today.
- The window title is the query's name, so the standard Window menu lists the windows by query. New windows cascade from the current one.
- The main menu acts on the main window (`NSApp mainWindow`), so Run, Format and Export keep working while Settings or a sheet is key.
- At the cap, ⌘N leaves the window set alone and the status line says: "bqui keeps at most 8 windows open. Close one to open another."

### One query in two windows

Opening a query in a window always opens it there, even when another window already shows it. Several windows can show one query, but only one of them edits it at a time: the query's **owner**.

- The owner is the window that most recently became main while showing the query. The other windows **follow** it: their editors are read-only, and a note under the editor says "Also open in "<other window's title>": click to edit here".
- **Handover.** When a following window becomes main, the old owner flushes its text, the new window takes the latest text, becomes editable, and the old owner starts following. Only the owner autosaves, so a query file never has two writers.
- **Text.** The owner sends its edits to the followers in batches of at most 100 ms. Monaco applies them as edits, so a follower's cursor, selection and folds stay on the same text, and a line inserted above its cursor moves the cursor down.
- **Scroll.** A follower keeps its first visible line: an edit above the viewport adjusts its scroll position by the inserted or removed height.
- **Cursor.** Each window keeps its own cursor and scroll. A follower does not draw the owner's cursor; a gutter marker for it is a possible later addition.
- **Undo.** Edits arrive in a follower as undoable steps, one per batch. After a handover, undo in the new owner undoes the latest edit made in either window, as Xcode's shared undo does.
- **bqpls.** A follower's server receives the same changes, so diagnostics and highlighting stay current there. Its cost estimation is off (`cost_estimation_enabled: false` through `workspace/didChangeConfiguration`) and comes back on at handover, so one edit costs one dry run. The follower shows the owner's estimate meanwhile.
- **Races.** A batch carries the version it applies to. A follower whose model version differs takes the owner's full text instead. A message lost or reordered therefore costs one full-text copy and never loses text.
- Results, run history and the bottom tabs stay per window: two windows on one query can run it and show different results.

## What each window owns, and what is shared

| Part | Scope | Notes |
|---|---|---|
| Editor (`EditorPane`, WKWebView) | window | One web content process per window |
| bqpls server (`editor.Bridge`, `lsp.Server`) | window | Shares the `bqconfig.Loader` and the catalog's disk cache. See [bqpls](#bqpls-one-server-per-window) |
| Open query (`app.Workspace`) | window | One row of the existing `tabs` table per window; the text is shared through [ownership](#one-query-in-two-windows) |
| Runner, results, JSON, plan, graph, job, History | window | Run IDs are per window |
| Inspector | window | |
| Explorer tree and Workbooks tree | window | Per-window expansion, filter and selection over shared data |
| Billing project, pinned and starred projects, theme | app | `store.Settings`; a change applies to every window |
| Project list (`ListProjects`) | app | Loaded once; every picker rebuilds from it |
| Library (`store.Library`) and query owners | app | A change made in one window reloads the trees of all windows |
| Local database, `app.State` | app | `app.State` holds a layout per window |
| BigQuery REST and Storage Read clients | app | Already safe for concurrent use |
| Grid chunk and row cache budgets | app | Already process-wide: 128 MiB of chunks and 32 MiB of rendered rows (`internal/results/grid.go`) |
| Spill files | app | A new total quota over all windows. See [Bounds](#bounds) |
| Settings window, stall watchdog, logs | app | |

The billing project is app-wide. A per-window billing project would also need a per-window bqpls default project and project picker state, and the roadmap has no request for one.

## Code structure

### Releasing resources (prerequisite)

A closed window must free its object graph: grids, spill files, the bqpls goroutines and the closures that capture the `Shell`. Today nothing is ever released, because the app never closes its window. The Go-side registries keyed by Objective-C IDs keep every closure alive: `targets` and `commands` (`internal/objc`, `internal/appkit/command_darwin.go`), `outlines`, `outlineViews`, `tables`, `tableByView`, `rowSeparators`, `canvases`, `toolbars`, and the `webkit` scheme and message owners. A closure kept alive by one of them keeps the `Shell` reachable. A reachable grid never leaves the shared cache budget, whose shard accounts drop only when the grid is collected.

Two mechanisms release a window:

1. **Registry entries die with their object.** `objc` gains `Tie(owner, fn)`: it attaches a sentinel object to `owner` with `objc_setAssociatedObject` (retain policy), and the sentinel's `dealloc` runs `fn`. The sentinel class is registered once, so no `purego` callback slot is spent per object. Every registry `Put` ties its key, so the entry is deleted when AppKit frees the view or controller. A target is tied to the control or menu item that uses it, and the creator drops its own reference, so the target lives exactly as long as its control. This fix also closes the open item "each main-menu rebuild leaks its command targets".
2. **`Shell.Close` releases what does not depend on the collector:** it cancels runs and exports, calls `Grid.Release` on every grid it shows, deletes its runs' spill files, closes the `Bridge` (which stops bqpls), calls `Explorer.Close`, removes its `NSNotificationCenter` observers, removes the script message handler from the `WKUserContentController`, flushes its `Workspace` and view states, and removes itself from `App`.

A smoke check opens and closes a window 20 times. It then requires that the registry sizes, `runtime.NumGoroutine`, the budget totals and the spill directory return to their values before the first open, with a small tolerance for the goroutines. A negative control runs the same loop with `Tie` turned off and must fail.

### `ui.App` and `ui.Shell`

`Shell` today holds both the window and the app (`internal/ui/shell_darwin.go`, about 1,100 lines, plus about 20 files of methods). The split keeps the name `Shell` for one window, because the smoke harness reaches about 110 fields and methods through `*ui.Shell`, and adds `ui.App` for the shared parts:

- `ui.App` owns `Options`, the settings, themes, project list, Settings window, main menu, `app.State`, library notifications, query owners, the spill quota and the list of windows. It builds the main menu once; each item resolves `App.Main()` (the `Shell` of `NSApp mainWindow`) when it runs and when it validates.
- `Shell` keeps its panes and per-window fields, and gains a pointer to its `App`. The methods that change settings (`SetBillingProject`, `UnpinProject`, `ApplyTheme`, `ApplyUserSettings`, `LoadProjects`, `RefreshAllMetadata`) move to `App`, which calls a per-window method on each `Shell`.
- `cmd/bqui/main_darwin.go` creates the `App`. The app delegate's quit path (`PrepareQuit`) flushes every window's editor, with one shared timeout.
- The smoke harness takes `App.Main()` wherever it takes a `Shell` today. A smoke check for several windows uses `App.Windows()`.

### bqpls: one server per window

Each window runs its own `lsp.Server`, as the single window does today. All servers share the `bqconfig.Loader`, and their catalog stores share the SQLite disk cache, which bqlang opens in WAL mode with a 5 s busy timeout (`catalog/diskcache.go`).

One multiplexed server was considered and rejected. bqui would have to remap request IDs for each page, answer every page's `initialize` from one result, route server-to-client requests and refreshes, and keep `didOpen`/`didClose` consistent when two pages name one URI. A bug in that relay would break every window at once.

The cost of separate servers is memory. Each server builds its own in-memory catalog stores, keyed by `storeCacheKey` (default project, dataset, schema folders, API switch, cache folder and TTLs). Injecting one `ServerOptions.Store` does not help after a billing change, because the new key makes each server build a server-owned store. Two follow-ups:

- **Refresh fans out.** `App.RefreshTable` and `App.RefreshAllMetadata` send `bqpls.refreshTable` and `bqpls.refreshCatalog` to every window's bridge, so no window keeps a stale schema in memory.
- **A shared store pool in bqlang (later, measured first).** A `ServerOptions.Stores` provider would hand out reference-counted stores by key, so all servers share one in-memory catalog. It goes into bqlang's `docs/TODO.md` only if a measurement with 8 windows shows that the duplicate stores cost enough to matter.

`ConfigureLSP` (billing project, default dataset, cost warning) is sent to every bridge.

### Explorer

Each window keeps its own `app.Explorer` and outline. Expansion, filter, starred-only mode and selection are view state, and two windows should be able to browse different projects. To keep a second window from repeating the first window's listings, the explorer's backend goes through a shared listing cache:

- It is keyed by container (project, or project and dataset), holds at most 256 listings for at most 5 minutes, and merges concurrent requests for the same container into one fetch.
- Refresh on a container bypasses the cache and replaces the entry. The other windows learn the new listing the next time they expand that container.
- Object details (the inspector's `tables.get`) are not cached here, so the inspector always shows fresh metadata.

### Library and query owners

`App` keeps, for each open query path, its owner window and its followers. Every library change (create, rename, move, delete, a new workbook) goes through `App`, which:

- reloads the Workbooks tree of every window, debounced to one reload per main-loop turn;
- relinks every window that shows a renamed or moved query (`Workspace.Relink`);
- applies the existing rule for deleting the open query to every window that shows the deleted query.

### Runs and spill files

Each window has its own `app.Runner`, so run IDs, editor run marks and the `recorded` and `runFiles` maps stay per window. The runners share the BigQuery clients, the spill directory and a new `results.SpillQuota`, which counts the bytes of all live spill files. The per-run cap (`defaultMaxSpillBytes`, 8 GiB, or `spill_limit` in `[ui.results]`) still applies to each run. A run whose next batch would cross the total quota stops fetching and says so, as the per-run cap does today, naming the total limit. Closing a window or replacing its results returns their bytes to the quota.

## Saved state and restore

### Format

The `meta` row `ui_state` holds a new JSON layout:

```json
{"version": 2, "key": "w-3f2a",
 "windows": [{"id": "w-3f2a", "tab": "w-3f2a", "frame": "120 80 1280 800 0 0 1728 1080",
              "splits": {"sidebar": 240, "inspector": 440, "editor": 412,
                         "sidebarCollapsed": false, "inspectorCollapsed": false},
              "ui": {"sidebar": "workbooks", "bottomTab": "results"}}]}
```

- `windows` is in front-to-back order at quit, at most 8 entries. `ui` is today's `store.UIState`, unchanged. `tab` names the window's row in `tabs`.
- The window frame and split positions move from AppKit autosave into this row. With autosave, each window would need its own autosave names, and their keys would pile up in the user defaults as windows open and close. Keeping them in `ui_state` puts the whole layout in one place, which Reset Layout already clears.
- `view_states` gains the window ID in its key, so two windows on one query keep their own cursor and scroll. A query opened in a window that has no view state for it takes the newest one any window saved, which is what switching queries restores today. The table keeps its cap of 500 rows.

### Migration

A version 1 row (today's `UIState` object) becomes one window. Its frame and splits are read once from the old AppKit keys (`BQUIMainWindow`, `BQUIMainSplit`, `BQUIEditorResults`, with the autosave suffix), and those keys are then removed. The `main` tab row becomes that window's tab, and existing `view_states` rows become that window's.

### Launch

- **Restore all:** reopen every saved window in order and make the saved key window key. Only the key window reopens its last results at launch. Every other window reopens them the first time it becomes main, so a launch reads at most one window of rows.
- **Restore safe** (a launch that did not finish): reopen every window with its query text and layout, without the parts `launchState` already drops (results, explorer expansion, inspected object, view states).
- **Restore none** (Shift at launch, `--reset-state`, Reset Layout): open one window with the default layout, showing the saved key window's query. The other windows' `tabs` rows are deleted. Their queries stay in the library.
- Closing a window (not the last) removes it from the saved layout and deletes its `tabs` row. Quitting, or closing the last window, saves every open window.

## Bounds

| Resource | Bound | At the bound |
|---|---|---|
| Open windows | 8 (`maxWindows`) | ⌘N does nothing, and the status line says why |
| Windows restored at launch | 8 | Extra saved entries are dropped, with a warning in the log |
| Results reopened at launch | 1 (the key window) | The other windows reopen theirs when first made main |
| Spill bytes of all runs | `total_spill_limit` in `[ui.results]`, default 16 GiB | The run stops fetching and names the limit |
| Shared listing cache | 256 listings, 5 min | Least recently used listing is evicted; expired entries refetch |
| Edit batches to followers | one per 100 ms per query | Later edits join the pending batch; a version mismatch sends the full text once |
| Registries after a close | baseline | Entries are removed on `dealloc` (`objc.Tie`) |
| Grid caches | 128 MiB chunks, 32 MiB rows, all windows | Unchanged LRU eviction across windows |
| Library reloads | one per main-loop turn | Further changes in the same turn join that reload |

## Build steps

Each step lands on its own with the gate (`make lint test`, both darwin targets), and with `make vm-test`, `make vm-smoke` and `make vm-restore` in the VM.

1. **Release resources (prerequisite).** Add `objc.Tie`, tie every registry entry and every target, and add `Shell.Close` for the single window. Add a smoke probe that rebuilds the main menu 50 times, a release counter for each registry, and the negative control. This step changes no behavior, fixes the menu target leak, and lives mostly in `internal/objc`, `internal/appkit` and `internal/webkit`.
2. **`ui.App` split, one window.** Move the shared state and the settings fan-out to `App`. Menus resolve the main window. The smoke harness goes through `App.Main()`. Behavior does not change. `vm-smoke` must pass unchanged.
3. **Layout format v2.** Add per-window frames and splits in `ui_state`, the window ID in `view_states`, the migration from v1, and the removal of the AppKit autosave keys. `vm-restore` gains a phase that starts from a v1 row.
4. **Several windows.** Add ⌘N, ⌘W with the running-query prompt, the cap, the library fan-out, refresh and `ConfigureLSP` fan-out, and cascading. Smoke checks: two windows run different queries at the same time; a rename in one window updates the other's tree and title; a billing change retargets both bqpls servers; a theme change reaches both editors; the open/close loop from step 1 runs with real windows.
5. **One query in two windows.** Add query owners, handover, the follower note, edit batches with versions, and the cost switch. Smoke checks: text typed in the owner reaches the follower within 200 ms; the follower's cursor stays on its line after an insert above it; handover makes the follower editable and the old owner read-only; a forced version mismatch ends with identical text; only the owner writes the file.
6. **Restore of several windows.** Save and reopen several windows, open results lazily in background windows, and handle the safe and none modes. `vm-restore` saves 3 windows (two of them on one query) with different frames, splits and bottom tabs, then checks all of them, then runs the safe phase.
7. **Shared listing cache and spill quota.** These are independent of each other and could go before step 4. Each gets a host test that crosses its bound, with a control just under it.
8. **Measure.** Record RSS and goroutine counts for 1, 4 and 8 windows in the VM, idle and after one run each, and decide whether the bqlang store pool is worth adding.

## Interaction with other roadmap items

- **Status bar:** one per window. Its billing project field reads from `App`.
- **Keyboard shortcuts:** ⌘N and ⌘T are bound in that item. This plan only makes ⌘N open a window.
- **Run Again:** a library match opens in the current window, which takes ownership if another window shows it.
- **Destination and Reference Tables:** per window, because they follow the window's query.
- **Compose (M17) and ghost text (M18):** the Compose box belongs to one window's editor and works only in the query's owner. The `acp.Supervisor` that runs the CLI and the Kiro client are app-wide, and one window closing cancels only its own requests.
- **Snapshots:** keyed by query file, so they do not depend on the window.

## Rejected: a process per window

Running each window as its own bqui process would remove step 1 and step 2: the OS frees a closed window, and a crash or a hung main thread stays inside one window. The user-visible cost decided against it:

- Each process gets its own Dock icon and ⌘Tab entry, as `open -n` does.
- ⌘\` and the Window menu see only their own process, so they never switch windows.
- ⌘Q quits one window unless every process forwards the quit to the others.

The processes would also have to coordinate through files: `settings.json` is read once at launch, library changes would reach other trees only on activation, the cache budget would apply per process, and the spill quota would need a folder scan. bqui chose real AppKit to behave like a native Mac app, and these costs are permanent, where the costs of one process are paid once.

## Decisions (2026-11-29)

The user agreed to the following:

1. One process for all windows.
2. One query can be open in several windows, with one owner that edits and followers that receive its edits in 100 ms batches and keep their own cursor and scroll.
3. No marker for the owner's cursor in followers for now.
4. A total spill quota, `total_spill_limit` in `[ui.results]`, default 16 GiB.
5. At most 8 windows.
6. Closing the last window quits the app.
7. One billing project for all windows.
8. Each window has its own explorer tree, served from a shared listing cache (256 listings, 5 min).
9. Safe restore reopens every window without its data.
