# Multiple windows

bqui opens up to eight query windows in one process. Each window has its own editor, bqpls server, results, inspector and sidebar views. Each window also works in a library of its choice, and windows on the same library share it. The app shares one copy of the settings, each open library, the local database, the BigQuery clients, the result cache budget and a total spill quota.

**Status:** planned 2026-11-29 on master `716580d`; the user agreed to every decision on the same day (see [Decisions](#decisions-2026-11-29)). Step 1, releasing resources, is a prerequisite: the current single-window code never frees anything, and windows cannot be added until it does. The other steps start after the rest of the 2026-11-28 backlog has merged, because they move code in `internal/ui/shell_darwin.go`, the restore code, the explorer, the editor bridge and the run path, and every open branch edits those files.

## What the user sees

- **⇧⌘N** opens a new window holding a new query in the workbook of the current window's query. **⌘N** creates a new query in the current window, which replaces the window's query because bqui has no editor tabs.
- **⌘W** closes the window. If the window has a run or an export in progress, bqui asks first and then stops it. Closing the last window quits the app, as it does today.
- **⌘Q**, and closing the last window, ask once for the whole app when any window has a run or an export in progress: "Stop the running queries and quit?", with Stop and Quit or Cancel. Cancel keeps the app and its queries. Stop and Quit stops every run and export and saves the query texts.
- Before it exits, a quit waits until BigQuery has the cancel of every stopped job, also for a query stopped just before ⌘Q. BigQuery names a job only when `jobs.query` answers, up to 10 s after the request, so a query stopped earlier keeps its request open until the job is named and then cancels it (`app.StopTracker`). The wait usually takes under a second and is bounded at 20 s. Meanwhile the windows stay responsive and the status line says "Cancelling N queries in BigQuery…". A second ⌘Q during the wait quits at once and logs the jobs that may still run.
- The window title is the query's name, and the subtitle (`NSWindow.subtitle`) names the query's workbook. The Window menu lists each window by both, as "query (workbook)", which tells apart the Untitled-1 of two workbooks. The close button shows the edited dot until the query's autosave writes it. New windows cascade from the current one.
- The main menu acts on the main window (`NSApp mainWindow`), so Run, Format and Export keep working while Settings or a sheet is key.
- At the cap, ⇧⌘N leaves the window set alone and the status line says: "bqui keeps at most 8 windows open. Close one to open another."

### A library per window

A library is a folder of workbooks. Today one library is chosen at launch (`--library <name>`, a folder under `~/Documents/bqui/libraries`). With several windows, each window works in one library, and different windows can work in different libraries.

- **File ▸ Open Library…** picks a folder and opens it in a new window. Any folder can be a library, such as a git checkout; the folders under `~/Documents/bqui/libraries` stay the default place. **File ▸ Open Recent Library** lists the last 10.
- **⇧⌘N** opens the new window in the current window's library. The library's name will join the workbook in the subtitle and the Window menu entry, so the Window menu and Mission Control tell two libraries apart.
- The Workbooks sidebar shows the window's library only. Moving a query into another library is Finder's job; bqui does not drag between windows.
- Each window's bqpls takes the library folder as its root, so a `.bqlang/config.toml` in the library sets that library's defaults (default dataset, schema folders, lint rules). The billing project stays one for the app (decision 7): a library's config can still name a default project for unqualified tables, which is what it does today for a folder.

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
| Library (`store.Library`) | window choice, shared per folder | `App` keeps one library per open folder, counted by the windows that use it; a change reloads the trees of those windows only |
| Query owners | app | Keyed by the query's absolute path, so they work across libraries |
| Local database, `app.State` | app | `app.State` holds a layout per window |
| BigQuery REST and Storage Read clients | app | Already safe for concurrent use |
| Grid chunk and row cache budgets | app | Already process-wide: 128 MiB of chunks and 32 MiB of rendered rows (`internal/results/grid.go`) |
| Spill files | app | A new total quota over all windows. See [Bounds](#bounds) |
| Settings window, stall watchdog, logs | app | |

The billing project is app-wide. A per-window billing project would also need a per-window bqpls default project and project picker state, and the roadmap has no request for one.

## Code structure

### Releasing resources (prerequisite)

A closed window must free its object graph: grids, spill files, the bqpls goroutines and the closures that capture the `Shell`. Today nothing is ever released, because the app never closes its window. The Go-side registries keyed by Objective-C IDs keep every closure alive: `targets` and `commands` (`internal/objc`, `internal/appkit/command_darwin.go`), `outlines`, `outlineViews`, `tables`, `tableByView`, `rowSeparators`, `canvases`, `toolbars`, and the `webkit` scheme and message owners. A closure kept alive by one of them keeps the `Shell` reachable. A reachable grid never leaves the shared cache budget, whose shard accounts drop only when the grid is collected.

Three mechanisms release a window:

1. **Registry entries die with their object** (built in step 1). `objc.Tie(owner, fn)` attaches a sentinel object to `owner` with `objc_setAssociatedObject` (retain policy), and the sentinel's `dealloc` runs `fn`. The sentinel class is registered once, so no `purego` callback slot is spent per object. `Registry.Bind` puts an entry and ties it to its key, so the entry is deleted when AppKit frees the view, controller or target; `Registry.Released` counts those deletions. `objc.Own(owner, obj)` hands the creator's reference over to `owner`, for the objects AppKit references weakly: a control's or menu item's target (`objc.TargetFor`), a view's data source and delegate, a toolbar's delegate and items, and a notification observer. A target therefore lives exactly as long as its control, and the menu builder releases its own references to menus and items, so replacing the main menu frees the old one. While a target's action runs, the target and its sender stay alive until the autorelease pool drains, because the action may rebuild the menu that holds them. Two kinds of objects stay for the life of the app: the draw targets of redrawn icon images, which AppKit may copy, and the system appearance observer, which moves to `App` in step 2.
2. **Views belong to their view tree** (built in step 4). The view and controller constructors (`appkit.NewView`, `NewOutline`, `NewTable`, `NewCanvas`, `NewSegmented`, `NewSearchField`, `NewBanner`, `MagnifyingScroll`, the split and root view controllers, and the pop-up buttons and scroll views built in `internal/ui`) autorelease what they return, and the outline and table views go to their scroll views. A view therefore lives as long as its parent, and the window's views go when the window does. A caller adds the view to a parent before the autorelease pool drains; every constructor's caller does this while it builds the window. A test that uses a pane outside a window across main-thread calls retains its view. Because the views are now freed, work queued for a window must not reach them afterwards. Every window-scoped dispatch in `internal/ui` goes through `Shell.main`, or through the post function that a pane takes from it, and those drop the work once the window has closed. A host test fails on any other `objc.Main` call in the package that is not marked app-wide. The deferred work in `appkit` outlines and tables (selection, blur, row heights, column fits) runs only while the registry still maps the view to its wrapper. Icon button images are drawn by a target that lives as long as the app (AppKit may copy the image), so each icon's image is built once and shared by every window.
3. **`Shell.Close` releases what does not depend on the collector** (step 4, where closing a window calls it; quitting does not call it, and stops running BigQuery jobs through `App.PrepareQuit` instead): it cancels runs and exports, calls `Grid.Release` on every grid it shows, deletes its runs' spill files, closes the `Bridge` (which stops bqpls), calls `Explorer.Close`, removes its `NSNotificationCenter` observers, removes the script message handler from the `WKUserContentController`, flushes its `Workspace` and view states, and removes itself from `App`.

A smoke check opens and closes a window 20 times. It then requires that the registry sizes, `runtime.NumGoroutine`, the budget totals and the spill directory return to their values before the first open, with a small tolerance for the goroutines. A negative control runs the same loop with `Tie` turned off and must fail.

### `ui.App` and `ui.Shell`

`Shell` today holds both the window and the app (`internal/ui/shell_darwin.go`, about 1,100 lines, plus about 20 files of methods). The split keeps the name `Shell` for one window, because the smoke harness reaches about 110 fields and methods through `*ui.Shell`, and adds `ui.App` for the shared parts:

- `ui.App` owns `Options`, the settings, themes, project list, Settings window, main menu, `app.State`, library notifications, query owners, the spill quota and the list of windows. It builds the main menu once; each item resolves `App.Main()` (the `Shell` of `NSApp mainWindow`) when it runs and when it validates.
- `Shell` keeps its panes and per-window fields, and gains a pointer to its `App`. The methods that change settings (`SetBillingProject`, `UnpinProject`, `ApplyTheme`, `ApplyUserSettings`, `LoadProjects`, `RefreshAllMetadata`) move to `App`, which calls a per-window method on each `Shell`.
- `cmd/bqui/main_darwin.go` creates the `App`. The app delegate's quit path (`PrepareQuit`) flushes every window's editor, with one shared timeout, asks before stopping running work, and waits for the cancels of stopped jobs (`app.ProcessStops`).
- The smoke harness takes `App.Main()` wherever it takes a `Shell` today. A smoke check for several windows uses `App.Windows()`.

### bqpls: one server per window

Each window runs its own `lsp.Server`, as the single window does today. All servers share the `bqconfig.Loader`, and their catalog stores share the SQLite disk cache, which bqlang opens in WAL mode with a 5 s busy timeout (`catalog/diskcache.go`).

One multiplexed server was considered and rejected. bqui would have to remap request IDs for each page, answer every page's `initialize` from one result, route server-to-client requests and refreshes, and keep `didOpen`/`didClose` consistent when two pages name one URI. A bug in that relay would break every window at once.

The cost of separate servers is memory. Each server builds its own in-memory catalog stores, keyed by `storeCacheKey` (default project, dataset, schema folders, API switch, cache folder and TTLs). Injecting one `ServerOptions.Store` does not help after a billing change, because the new key makes each server build a server-owned store. Two follow-ups:

- **Refresh fans out.** `App.RefreshTable` and `App.RefreshAllMetadata` send `bqpls.refreshTable` and `bqpls.refreshCatalog` to every window's bridge, so no window keeps a stale schema in memory.
- **One shared store for the windows (built in step 4).** `editor.SharedStores` makes the default catalog store and passes it to every window's server as `ServerOptions.Store`, so the windows share one in-memory catalog. Each store is counted by the bridges using it. A window opened after the default options change (a billing change) gets a new store, and the replaced store closes with its last window; [Memory](#memory-measured-2026-11-29) shows why. A server still makes its own store for a document whose configuration selects another catalog, and the pruner covers those. A `ServerOptions.Stores` provider in bqlang, handing out reference-counted stores by key, would share those too; it goes into bqlang's `docs/TODO.md`.

`ConfigureLSP` (billing project, default dataset, cost warning) is sent to every bridge. Each server's root folder (`rootUri` in `initialize`) is its window's library, so configuration discovery starts there.

### Explorer

Each window keeps its own `app.Explorer` and outline. Expansion, filter, starred-only mode and selection are view state, and two windows should be able to browse different projects. To keep a second window from repeating the first window's listings, the explorer's backend goes through a shared listing cache:

- It is keyed by container (project, or project and dataset), holds at most 256 listings for at most 5 minutes, and merges concurrent requests for the same container into one fetch.
- Refresh on a container bypasses the cache and replaces the entry. The other windows learn the new listing the next time they expand that container.
- Object details (the inspector's `tables.get`) are not cached here, so the inspector always shows fresh metadata.

### Library and query owners

`App` keeps one `store.Library` per open folder, keyed by its cleaned absolute path, with the windows that use it; the last window to leave a library closes it. `store.OpenLibraryAt(root)` opens a folder anywhere, beside today's `OpenLibrary(librariesDir, name)`. Each window's `app.Workspace` already takes its library in `WorkspaceOptions.Library`.

`App` also keeps, for each open query path, its owner window and its followers. Every library change (create, rename, move, delete, a new workbook) goes through `App`, which:

- reloads the Workbooks tree of every window on that library, debounced to one reload per main-loop turn;
- relinks every window that shows a renamed or moved query (`Workspace.Relink`);
- applies the existing rule for deleting the open query to every window that shows the deleted query.

### Runs and spill files

Each window has its own `app.Runner`, so run IDs, editor run marks and the `recorded` and `runFiles` maps stay per window. The runners share the BigQuery clients, the spill directory and a new `results.SpillQuota`, which counts the bytes of all live spill files. The per-run cap (`defaultMaxSpillBytes`, 8 GiB, or `spill_limit` in `[ui.results]`) still applies to each run. A run whose next batch would cross the total quota stops fetching and says so, as the per-run cap does today, naming the total limit. Closing a window or replacing its results returns their bytes to the quota.

A run has owners (`internal/app/owners.go`). It starts with one, the pane that started it. A results window takes a second one with `Run.Share`, and a run has at most one share: a second "Open in New Window" brings the existing window to the front. The results pane (`ResultsPane`) gives up its ownership when it shows another run, is reset or closes, instead of calling `Run.Close`. When the editor opens another query, the query panes park the shown run with the pane's ownership; evicting it, replacing it or closing the window releases that ownership, and showing it again hands it back to the pane. The last owner to give up closes the run on a goroutine of its own, which deletes the spill file and returns the grid's cache share. Each share has its own update watcher, posted through its window's dispatch, so a results window keeps following the run after the editor window that started it has moved on or closed. Only a run that finished successfully can be shared (`app.CanOpenResultsWindow`), so no shared run is still running: Stop in the editor window has nothing to cancel for a copy, and a copy only loads more rows of a finished job's results. Until `results.SpillQuota` exists, the per-run cap and the results-window cap bound the spill files that results windows keep.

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

- Each window entry also records `"library"`: the library's folder, absolute.
- `windows` is in front-to-back order at quit, at most 8 entries. `ui` is today's `store.UIState`, unchanged. `tab` names the window's row in `tabs`.
- The window frame and split positions move from AppKit autosave into this row. With autosave, each window would need its own autosave names, and their keys would pile up in the user defaults as windows open and close. Keeping them in `ui_state` puts the whole layout in one place, which Reset Layout already clears.
- `view_states` gains the window ID in its key, so two windows on one query keep their own cursor and scroll. A query opened in a window that has no view state for it takes the newest one any window saved, which is what switching queries restores today. The table keeps its cap of 500 rows.

### Migration

A version 1 row (today's `UIState` object) becomes one window. Its frame and splits are read once from the old AppKit keys (`BQUIMainWindow`, `BQUIMainSplit`, `BQUIEditorResults`, with the autosave suffix), and those keys are then removed. The `main` tab row becomes that window's tab, and existing `view_states` rows become that window's.

### Launch

- **Restore all:** reopen every saved window in order and make the saved key window key. Only the key window reopens its last results at launch. Every other window reopens them the first time it becomes main, so a launch reads at most one window of rows.
- **Restore safe** (a launch that did not finish): reopen every window with its query text and layout, without the parts `launchState` already drops (results, explorer expansion, inspected object, view states).
- **Restore none** (Shift at launch, `--reset-state`, Reset Layout): open one window with the default layout, showing the saved key window's query. The other windows' `tabs` rows are deleted. Their queries stay in the library.
- **A missing library:** a window whose library folder is gone (deleted, an unmounted volume) reopens in the default library, and its status line says which folder it could not open. The saved entry keeps the old folder until that window is closed or saved again.
- Closing a window (not the last) removes it from the saved layout and deletes its `tabs` row. Quitting, or closing the last window, saves every open window.

## Bounds

| Resource | Bound | At the bound |
|---|---|---|
| Open windows | 8 (`ui.MaxWindows`) | ⇧⌘N does nothing, and the status line says why |
| Results windows | 8 (`ui.MaxResultsWindows`), apart from the editor windows | "Open in New Window" opens nothing, and the status line says why |
| Owners per run | 2: the pane that started it and one results window | `Run.Share` returns `ErrAlreadyShared`; the menu brings the existing results window to the front instead |
| Windows restored at launch | 8 | Extra saved entries are dropped, with a warning in the log |
| Results reopened at launch | 1 (the key window) | The other windows reopen theirs when first made main |
| Spill bytes of all runs | `total_spill_limit` in `[ui.results]`, default 16 GiB | The run stops fetching and names the limit |
| Shared listing cache | 256 listings, 5 min | Least recently used listing is evicted; expired entries refetch |
| Edit batches to followers | one per 100 ms per query | Later edits join the pending batch; a version mismatch sends the full text once |
| Registries after a close | baseline | Entries are removed on `dealloc` (`objc.Tie`) |
| Grid caches | 128 MiB chunks, 32 MiB rows, all windows | Unchanged LRU eviction across windows |
| Library reloads | one per main-loop turn | Further changes in the same turn join that reload |
| Open libraries | one per window, so at most 8 | The last window to leave a library closes it |
| Recent libraries | 10 | The oldest drops off the menu |
| Library folder walks | `fsbound.Walk` limits, per library | The Workbooks tree notes the cut, as today |
| Catalog metadata in each bqpls | the cache TTL (one day by default) | `internal/editor` prunes every store each 10 min; the entry count within the TTL is unbounded until bqlang caps it |

## Memory (measured 2026-11-29)

The numbers come from `make vm-profile` in the QEMU macOS VM (x86_64, no GPU). Footprint is what Activity Monitor shows, read with `footprint(1)`. The profile's window phases open a probe window (`ui.ProbeWindow`): a second editor with its own bqpls and WebKit process, which types into the same 3,000-line document as the editor phase.

| Measurement | bqui | WebKit, main editor | WebKit, second editor |
|---|---|---|---|
| Idle after launch (smoke run) | 139 MB | 128 MB | none |
| After the smoke checks | 155 MB | 137 MB | none |
| One window after the profile's editor phases | 525 MB | 201 MB | none |
| Second window open, after the same typing | 671 MB | 185 MB | 165 MB |
| Second window closed | 548 MB | 185 MB | process exited |

The WebKit GPU process (13–14 MB) and Networking process (3 MB) serve every web view of the app, so a window does not add them.

The Go heap in use after GC, split by owner with `go tool pprof`:

| Phase | Parser (WASM) | bqlang | Result grids | Total |
|---|---|---|---|---|
| Idle | 44.2 MB | 1.1 MB | 0 | 49.4 MB |
| One window, after editing | 87.7 MB | 3.2 MB | 123.4 MB | 222.9 MB |
| Two windows | 87.7 MB | 36.9 MB | 123.4 MB | 256.6 MB |
| Second window closed, then 20 runs | 87.7 MB | 36.9 MB | 1 MB | 133.7 MB |

The parser is one GoogleSQL engine per process: `go-googlesql` keeps a global module, and one mutex serializes every parse and analysis. Its WebAssembly memory is a Go byte slice that starts at 36.5 MB (45.6 MB reserved), doubles its backing array when it fills, keeps the old and new arrays alive during the copy, and never shrinks. `googlesqlwasm2go` v0.2.0 caps it at 4 GiB. The second window typing into the same document added nothing to it, because the high-water mark was already set; each window waits for the other while parsing. A larger document in any window raises the mark for the rest of the process.

Three findings shape steps 4 and 8:

- **A closed bqpls stays in memory.** After the probe window closed, its 32 MB of document analysis (`analysis.(*Engine).ChangeDocument`) was still in the heap after 20 runs and an idle phase. Something keeps the server reachable after `Bridge.Close`; step 4 finds the holder, and its open/close loop checks the bqlang heap.
- **Catalog metadata had no bound.** `catalog.Store` kept every table schema, dataset list and table list it fetched until `PruneExpired`, which neither bqlang nor bqui called. bqui now prunes every store it creates (through a `StoreOption`, held weakly) every 10 minutes, which bounds the metadata to the cache TTL. A count cap inside the TTL belongs in bqlang. With one bqpls per window, each window keeps its own copy, so step 4 shares one store between the windows.
- **A window costs about 150 MB of footprint**: one WebKit process (128 MB idle, 165 MB with the 3,000-line document) and its bqpls state (34 MB for that document). The grid caches and the parser are shared and do not grow with windows.

Running each window's bqpls in a child process (the bqui binary started in a bqpls role, as bqlang's own workers are) would return the parser memory when a window closes, parse windows in parallel and isolate a parser crash, for a few tens of MB more per window. It is not planned; the measurement of one child process decides it in step 8.

## Build steps

Each step lands on its own with the gate (`make lint test`, both darwin targets), and with `make vm-test`, `make vm-smoke` and `make vm-restore` in the VM.

1. **Release resources (prerequisite).** Add `objc.Tie`, `objc.Own` and `Registry.Bind`, bind every registry entry, and give every target to its control. Add a smoke probe that rebuilds the main menu 50 times, a release counter for each registry, and the negative control. This step changes no behavior, fixes the menu target leak, and lives mostly in `internal/objc`, `internal/appkit` and `internal/webkit`. `Shell.Close` moved to step 4, the first step in which a window can close.
2. **`ui.App` split, one window.** Move the shared state and the settings fan-out to `App`. Menus resolve the main window. The smoke harness goes through `App.Main()`. Behavior does not change. `vm-smoke` must pass unchanged. As built: each `Shell` embeds `*App`, so a window reads the shared fields as its own and the smoke harness is unchanged; the `NSApplication` field is now `NSApp`. `App` owns the options, settings, themes, keymap, project list, `app.State`, the Settings window and the window list, and fans out `SetBillingProject`, `UnpinProject`, `ApplyTheme`, `ApplyUserSettings` and the appearance observer to every window. The main menu is rebuilt for a window when it becomes main (`NSWindowDidBecomeMainNotification`), which step 1 made free of leaks. `LoadProjects` and `RefreshAllMetadata` still run per window; step 4 moves them.
3. **Layout format v2.** Add per-window frames and splits in `ui_state`, the window ID in `view_states`, the migration from v1, and the removal of the AppKit autosave keys. `vm-restore` gains a phase that starts from a v1 row. As built: `store.Layout` and `app.State.Window(id)`, which each `Shell` holds for its part of the state; the frame (`NSWindow`'s saved-frame string), the divider positions and the collapsed sidebar and inspector are recorded on window and divider notifications through the one-second debounce. A collapsed pane keeps the size it had before. The `view_states` table is rebuilt with a `(window_id, file_id)` key, and its rows become the first window's (`main`). The `migrate` restore phase seeds a version 1 row and the three AppKit keys, then checks the panes, the frame size, the split sizes, the collapsed inspector, that the keys are gone and that the row is written back as version 2.
4. **Several windows.** As built so far: File ▸ New Window opens a window on a new query in the current query's workbook, cascaded from the current window, up to `ui.MaxWindows`. Each window has its own `tabs` row and layout entry, and closing a window drops both. `Shell.Close` runs from `windowWillClose:` for every window but the last one. It stops the run and the export, frees their results and spill files, saves the query, stops bqpls and the explorer loads, takes the web view out of its window and frees the window. A busy window asks before it closes, and the close waits for the editor's last reports. Closing the last window quits, and quitting waits for and flushes every window. The `windows-cycles` smoke check opens and closes a window 20 times. Goroutines, web handlers, targets and every registry return to their counts, and the bqui footprint grows by 19 MB over the 20 closes, against 184 MB before the views were released. `make vm-smoke VM_SMOKE_ENV=NSZombieEnabled=YES` runs the smoke checks with zombie objects, which stop on any message to a freed object. Changes now reach every window. A library change in one window relinks or replaces the open query of each other window on that library, and each of those windows rebuilds its Workbooks tree once per main-loop turn. Preferences, the billing project and metadata refreshes reach every window's bqls. The windows share one catalog store through `editor.SharedStores`. A closed window's content view, view controllers and toolbar are detached before the window is released: AppKit can keep a closed window object alive for a long time, but then it is empty. The smoke checks cover renames, billing, preferences, refresh and the shared store, and `windows-cycles` waits for closed windows to be freed before it counts. The libraries per window remain. The plan: Add `Shell.Close` and the release of the window's view tree, New Window, ⌘W with the running-query prompt, the cap, the library fan-out, refresh and `ConfigureLSP` fan-out, cascading, and the libraries per window (File ▸ Open Library…, the recent list, the subtitle and the bqpls root). Smoke checks: two windows run different queries at the same time; a rename in one window updates the other's tree and title; a billing change retargets both bqpls servers; a theme change reaches both editors; two windows on two libraries show their own Workbooks trees, and a rename in one does not reload the other; the open/close loop from step 1 runs with real windows.
5. **One query in two windows.** Add query owners, handover, the follower note, edit batches with versions, and the cost switch. Smoke checks: text typed in the owner reaches the follower within 200 ms; the follower's cursor stays on its line after an insert above it; handover makes the follower editable and the old owner read-only; a forced version mismatch ends with identical text; only the owner writes the file.
6. **Restore of several windows.** Save and reopen several windows, open results lazily in background windows, and handle the safe and none modes. `vm-restore` saves 3 windows (two of them on one query) with different frames, splits and bottom tabs, then checks all of them, then runs the safe phase.
7. **Shared listing cache and spill quota.** These are independent of each other and could go before step 4. Each gets a host test that crosses its bound, with a control just under it.
8. **Measure.** Record footprint, the heap by owner and goroutine counts for 1, 4 and 8 windows in the VM, idle and after one run each, extending the window phases of `make vm-profile`. Measure one bqpls in a child process the same way, and decide whether windows move their bqpls into child processes.

## Interaction with other roadmap items

- **Status bar:** one per window. Its billing project field reads from `App`.
- **Keyboard shortcuts:** The keymap assigns New Window and New Query. See [Keyboard shortcuts](keybindings.md).
- **Run Again:** a library match opens in the current window, which takes ownership if another window shows it.
- **Destination and Referenced Tables:** per window, because they follow the window's query.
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
10. Each window works in a library of its choice; windows on the same library share one copy of it.
