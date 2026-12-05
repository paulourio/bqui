# bqui — native macOS BigQuery client in pure Go (no cgo)

## Context

`~/dev/bqlang` already provides a pure-Go GoogleSQL toolchain: formatter, `bqls` LSP 3.17 server (semantic tokens, completion, hover, diagnostics, dry-run cost), and a BigQuery metadata catalog with an SQLite (modernc) cache. All of it is pure Go and builds with `CGO_ENABLED=0`, but it lives under `internal/`.

`bqui` (empty repo, `origin = git@git.home.arpa:tea/bqui.git`) will be a **native AppKit app for macOS 26 Tahoe on Apple silicon (M4)**, written in pure Go with no cgo. It is a desktop alternative to the BigQuery console, with:
- a dataset/table browser and metadata views
- a modern SQL editor powered by bqls
- query runs with a console-style results grid that handles deep nesting, plus a JSON view with memory limits
- job history, query plan details and an execution graph
- export through the BigQuery Storage Read API
- local saved queries and sessions (BigQuery Studio sync was built in M11 and later removed)
- saveable themes

### Decisions made with the user
| Topic | Decision |
|---|---|
| UI stack | Real **AppKit through `github.com/ebitengine/purego` + `purego/objc`** (no cgo). The only web content is the SQL editor |
| Editor | **Monaco** in a `WKWebView` (assets embedded, served via a custom `bqui://` scheme). Go only relays LSP frames between Monaco and the in-process bqls |
| bqlang reuse | **Promote public packages in bqlang** (`lsp`, `catalog`, `bqconfig`). bqui runs bqls **in-process** over `io.Pipe`, so there is a single binary |
| Auth | ADC first, with gcloud fallback (bqlang's existing chain), requesting the `cloud-platform` scope |
| Dev and test | Develop on Gentoo (i9-13900K) and cross-compile. **QEMU macOS Tahoe x86_64 VM** for interactive UI work (no GPU acceleration, so no perf or visual-polish judgments there). **Private GitHub mirror + GitHub Actions arm64 macOS runner** for the arm64 ABI and smoke screenshots |
| Results grid | **BigQuery console style only.** Leaf-path columns `a.b.c`, REPEATED fields shown as stacked sub-rows, at any depth. **Never JSON inside a cell**, including arrays of structs |
| Persistence | Local: SQLite (history, sessions) + `.sql` files (saved queries) + TOML (themes). BigQuery Studio saved queries (Dataform) were a second library until their removal on 2026-11-27 |
| MVP | Browse + edit + run + grid + job history |

---

## Architecture

```
bqui/
  cmd/bqui/            main (darwin): LockOSThread, NSApplication run loop
  cmd/bquictl/         headless CLI (linux+darwin) that drives the same core: query, export, plan dump, layout dump
  internal/
    objc/              purego objc helpers: typed msgSend, selector cache, class builder, blocks, autorelease pools, main-thread dispatch
    foundation/ appkit/ coregraphics/ coretext/ quartzcore/   thin hand-written bindings (only what we use), darwin-only
    ui/                AppKit views/controllers (darwin build tag): window, sidebar, editor, grid, plan graph, inspectors
    app/               UI-agnostic view-models + command bus (testable on Linux)
    bq/                BigQuery client facade: projects, datasets, tables, routines, models, jobs, query execution
    bqstorage/         Storage Read API sessions + Arrow decoding (arrow-go, pure Go)
    results/           result store (Arrow IPC spill), schema flattener, sub-row layout engine, value formatter, JSON renderer
    plan/              query plan model, DAG layout (Sugiyama), timeline model
    export/            CSV / NDJSON / Parquet writers, parallel streams, progress
    webkit/            WKWebView, URL scheme handler, script message handler, JS evaluation (darwin)
    editor/            Monaco host: embedded assets (web/), JS↔Go bridge, LSP relay to in-process bqls (UI-agnostic core)
    store/             SQLite schema/migrations (history, sessions, tabs, links), saved-query folder, settings
    theme/             theme model, TOML load/save, VS Code theme import, appearance resolution
    smoke/             --smoke-test harness: scripted UI walk, offscreen PNG capture, AX tree dump
  tools/bundle/        Go program: builds bqui.app (Info.plist, .icns, ad-hoc signing via rcodesign), zips artifact
  tools/fetchassets/   Go program: downloads the pinned monaco-editor npm tarball, checks sha512, extracts min/vs
  .github/workflows/macos.yml
  Makefile             build-darwin-arm64, build-darwin-amd64 (QEMU), bundle, vm-deploy, test
```

**Layering rule.** `ui` → `app` → (`bq`, `results`, `plan`, `store`, …). `app` and below never import `objc`/`appkit`, so roughly 80% of the code is unit-tested on Linux. Darwin-only packages carry a `//go:build darwin` tag.

**Threading model.** The main goroutine calls `runtime.LockOSThread()` in `init`, and AppKit runs there. Everything else runs on worker goroutines. UI updates go through a single `objc.Main(func())`, which is a Go-side queue drained by **one** purego callback trampoline registered with `dispatch_async_f`. This matters because `purego.NewCallback` slots are finite (about 2000) and never freed. Method implementations for our own ObjC subclasses (delegates, data sources, NSView subclasses) are registered once per class through `objc.RegisterClass`, never per instance.

**Key dependencies (all pure Go)**
- `github.com/ebitengine/purego` (+`/objc`)
- `cloud.google.com/go/bigquery` (REST surface: jobs, plans, metadata)
- `cloud.google.com/go/bigquery/storage/apiv1` (raw Storage Read, Arrow format)
- `github.com/apache/arrow-go/v18` (ipc, array)
- `github.com/parquet-go/parquet-go` or `arrow-go/parquet/pqarrow`
- `modernc.org/sqlite` (already used by bqlang)
- `monaco-editor@0.58.0` (MIT; static JS/CSS assets embedded with `go:embed`, not a Go dependency)
- `github.com/BurntSushi/toml`
- `github.com/paulourio/bqlang` v1.2.0 (public `lsp`, `catalog`, `bqconfig`)

The build always uses `CGO_ENABLED=0`, and CI enforces it.

---

## Roadmap

Each milestone lists deliverables, then tests, then the exit criteria (**Exit**).

### M0 — Foundations (bqlang API + repo + build/test loop)

**bqlang changes** (in `~/dev/bqlang`, on a separate branch/PR):
1. Promote `internal/lsp` to `lsp/`, exposing `NewServer(ServerOptions)` and `(*Server).Serve(ctx, r, w)`. These already exist in `internal/lsp/server.go:201,291`. Add `ServerOptions.Store *catalog.Store` (inject a shared store) and `ServerOptions.TokenProvider`.
2. Promote `internal/catalog` to `catalog/`: `TableRef`, `TableMeta`, `ColumnMeta`, `Store`, `RestClient`, `TokenProvider`, `DiscoverDatasets/Tables`.
3. Promote `internal/bqconfig` to `bqconfig/`.
4. Add a scope option to `defaultTokenCache` (`internal/catalog/bqrest.go:27-28,581`) so bqui can request `cloud-platform`.
5. Add custom LSP request `bqls/statements`, which returns statement ranges and kinds (from the existing parser) for "run statement at cursor" and script splitting. Reuse the `textDocument/documentSymbol` machinery.
6. Keep `analysis`, `syntax` and `funcdocs` internal. bqui consumes them only through LSP.
7. Add e2e tests for in-process Serve over `io.Pipe`, following `e2e/harness_test.go`.

**bqui scaffold**
- Module `github.com/paulourio/bqui`, Go 1.26, requires `github.com/paulourio/bqlang v1.2.0` (published; use a local `go.work` only when co-developing).
- `.golangci.yml` copied from bqlang. Makefile targets as above.
- `tools/bundle` builds `bqui.app/Contents/{MacOS/bqui, Info.plist, Resources/AppIcon.icns}`. It sets `LSMinimumSystemVersion=26.0`, `NSHighResolutionCapable` and a bundle ID, then ad-hoc signs with `rcodesign` from Linux.

**Infrastructure**
- Gitea push mirror to a private GitHub repo.
- `macos.yml` runs on `macos-26` (fallback `macos-15`), arm64: `go test ./...`, bundle, `bqui --smoke-test`, then uploads PNG/AX/log artifacts. It triggers on pushes to `master`, on tags, and manually, to save minutes.
- QEMU Tahoe VM: SSH key, a shared folder or `scp` deploy (`make vm-deploy` builds darwin/amd64 and runs `open bqui.app`). Pin P-cores 0–15.

**Exit:** bqui imports `bqlang/lsp`. `CGO_ENABLED=0 GOOS=darwin GOARCH={arm64,amd64} go build` succeeds. CI is green on a hello-world.

### M1 — AppKit binding layer + app shell

**Status: done.** The editor pane is a plain `NSTextView` placeholder until M4 replaces it with Monaco.

**`internal/objc`**
- `Send[T]` typed msgSend wrappers.
- Struct returns: NSRect/CGRect use `objc_msgSend_stret` on **amd64 only**, so the code needs per-arch build files.
- `Sel` cache, `NSString` ↔ Go string, `NSArray`, `NSDictionary`, `NSNumber`.
- Autorelease pool scope, retain/release helpers, ObjC blocks (purego objc block support, or a minimal block ABI).
- Class builder with ivar → Go handle map.

**`foundation`, `appkit`, `coregraphics`, `coretext`:** only the selectors needed. Hand-written with tiny generic helpers. No SDK-wide generator.

**App shell**
- `NSApplication` with a main menu: App, File, Edit, View, Query, Window, Help, with standard key equivalents.
- `NSWindow` with full-size content and a unified `NSToolbar`. It contains run, stop, format and a search field. The billing project pull-down and the cost estimate sit in the status bar; the pull-down shows a warning sign while no billing project is set.
- `NSSplitViewController` holding:
  - a **sidebar item** (Explorer / Saved / History source list), which picks up Liquid Glass automatically on Tahoe;
  - a **content** area with tabs (`NSTabView` or a custom tab bar) holding editor/results split views;
  - an **inspector item** for metadata and value inspector.
- Window state restoration (frame, splits) saved to `store`.

**Smoke harness (`internal/smoke`)**
- Run with `bqui --smoke-test=script.toml`.
- Opens views, renders each with `bitmapImageRepForCachingDisplayInRect:` + `cacheDisplayInRect:toBitmapImageRep:`, writes PNG files (no TCC permission needed), dumps the AX tree to JSON, and exits non-zero on error.

**Tests**
- ABI tests on both arches: `NSMakeRect` round trip, `frame` struct return, block invocation, callback count budget.
- A fake-backend mode (`BQUI_FAKE=1`) loads fixtures so screenshots are deterministic.

**Exit:** the shell renders in the QEMU VM and on the CI arm64 runner. Screenshots are uploaded. The app has no leaks over 10k open/close cycles (checked with `leaks` from the CLT).

### M2 — BigQuery core + `bquictl`

**`internal/bq`**
- Uses `cloud.google.com/go/bigquery` with an `oauth2.TokenSource` adapter over bqlang's `catalog.TokenProvider` chain.
- Projects: Resource Manager `projects.list` + pinned/starred projects.
- Datasets, tables, views, materialized views, external tables, snapshots, clones, routines, models.
- Datasets and tables are listed through bqlang `catalog.Store` (shared with the LSP, so there is one cache).
- Queries run through `jobs.query` with `jobCreationMode=JOB_CREATION_OPTIONAL`, falling back to `jobs.insert`. Options: params, labels, maximum bytes billed, dry run, priority, location, legacy SQL off, session mode (`create_session`/`session_id`).
- Multi-statement scripts: list child jobs (`parentJobId`) for results per statement.
- Polling with backoff, cancel (`jobs.cancel`), streaming progress into `app` events.

**`internal/bqstorage`:** CreateReadSession (Arrow, `max_stream_count`, selected fields, row restriction), ReadRows on N goroutines, backpressure, and splitting.

**`cmd/bquictl`:** `ls`, `show`, `query`, `jobs`, `plan`, `export`, `layout`. It serves as a dev oracle, and every core feature is exercised on Linux before UI work.

**Tests:** `httptest` fakes for REST, an in-process gRPC fake for Storage Read, and golden JSON fixtures recorded from real responses (sanitized) under `testdata/`.

**Exit:** `bquictl query` and `bquictl export` work against a real sandbox project from Linux.

### M3 — Explorer (dataset/table browser + metadata)

**Status: done.** What shipped, and where it differs from the plan below:
- **Explorer** (`app.Explorer`, UI-agnostic and tested on Linux): pinned projects → datasets → tables, views, materialized views, external tables, snapshots, routines and models, loaded lazily through the `app.Backend` interface (`*bq.Client`, or `app.FakeBackend`). Date-sharded tables are grouped like the console (`ga_sessions_(366)`). Includes a client-side filter, error placeholders with retry, Refresh, and per-kind context menus (Query, Insert Reference, Copy ID, Copy SQL Reference, Open in BigQuery Console, Use as Billing Project, Unpin). Selecting or double-clicking an object never edits the buffer. The inspector header offers Query and Insert Reference instead, as icon buttons at the trailing end of the name's row, after a button that copies the ID.
- **Metadata goes in the inspector pane, not in table tabs.** The inspector has Schema and Details tabs; per-object tabs arrive with tabs and sessions (M10).
  - Schema: a nested tree (name, type, Attr, description). Parameterized types are shown. A model's schema lists its input features, labels and transform outputs under one open heading each.
  - Each column is as wide as its header and the cells on show need on one line, nesting included, and refits when a record expands or collapses. Description takes the rest, or Field name when Description is hidden. In a narrow pane, Description shrinks first, then Field name and Type.
  - Type, Attr and Description are hidden when no field has a value for them. Dragged columns keep their order across launches.
  - The Attr column holds compact codes joined by `+`, in a fixed order: `R` (REQUIRED) or `A` (REPEATED), `PK`, `FK`, `P` (partitioning), `C1`…`C4` (clustering order), `T` (policy tag). For example, `R+P+C1`. NULLABLE has no code.
  - Hovering a code spells it out, including a composite key's position and a foreign key's referenced table and column. Keys come from `tableConstraints` and are shown in the accent color.
  - The column is exactly as wide as its widest code or its header, and never shrinks.
  - Details: the console's sections for tables, views, materialized views, external tables, snapshots and clones, plus datasets, routines and models. View SQL is shown as written, with syntax colors, and Format SQL formats it on request (see "Inspector round 2 (2026-12-01)"). A view whose SQL is hidden from the account says so instead of showing an empty value.
- **Not done:** Preview moves to M5, where it uses the results grid. Partitions (`INFORMATION_SCHEMA.PARTITIONS`) and Delete were not built: Partitions is deferred, and Delete is a destructive action that needs its own confirmation design.
- **Projects:** the toolbar picker lists pinned projects and then every accessible project. The selection is the billing project and also bqls's default project (pushed live through `workspace/didChangeConfiguration`), and it persists in `~/Library/Application Support/bqui/settings.json`.
- **Fake mode:** `--fake` / `BQUI_FAKE=1` (the smoke test turns it on) serves fixtures recorded from `bigquery-public-data`, plus a synthetic `bqui-demo` project with a 2,000-table dataset.
- **Binding-layer finding:** purego callbacks cannot return floating-point values, so delegate methods that return `CGFloat` (such as `heightOfRowByItem:`) cannot be implemented in Go. Use `usesAutomaticRowHeights` and Auto Layout instead.
- **To check on real hardware:**
  - In the QEMU VM, the unselected segment of the inspector's segmented control is invisible on screen, though a CPU render of the same control draws it correctly. This is most likely vibrancy compositing without a GPU.
- **Exit:** the VM smoke test drives the real UI path (expand through the outline delegate, select to update the inspector, filter). Reloading the 2,000-table dataset takes 71 ms on the main thread in the GPU-less VM.

**Sidebar `NSOutlineView`**
- Hierarchy: Project → Dataset → (Tables | Views | Routines | Models), with lazy children through `DiscoverTables`.
- Type icons from SF Symbols (`NSImage imageWithSystemSymbolName:`), filter field, starred items, refresh, and a context menu: Query, Preview, Copy ID, Copy as `project.dataset.table`, Open in console, Delete (with confirmation).

**Table tab** with sub-tabs, as in the console:
- **Schema:** nested `NSOutlineView` showing name, type, mode, description, policy tags, default value, collation. Partition and cluster columns are badged, reusing `TableMeta.IsPartitionColumn` / `ClusterRank`.
- **Details:** IDs, created/modified, expiration, labels, partitioning and clustering spec, `require_partition_filter`, encryption, row count, logical/physical/long-term bytes, time travel window, and a view or materialized view definition (as written, with syntax colors; Format SQL on request).
- **Preview:** free via Storage Read with a row limit (or `tabledata.list` for views that can't be read). It is shown in the M5 grid.
- **Partitions:** `INFORMATION_SCHEMA.PARTITIONS` (on demand, with a cost warning).
- **Lineage:** later, optional.

The Dataset tab shows location, default expiration, labels, access and table count. The Routine tab shows the DDL and arguments. The Model tab shows the type, features and training runs.

**Exit:** you can browse a real project with about 1k tables, and the tree stays responsive with no blocking on the main thread.

### M4 — SQL editor: Monaco in WKWebView, powered by bqls

**Status: done.**
- **LSP client:** Monaco 0.57 ships its own `monaco.lsp.MonacoLspClient`. The page hands it a Worker-shaped transport (`createTransportToWorker`), so the planned ~600-line hand-written adapter was not needed. `bqui-editor.js` is ~300 lines: transport, themes, key bindings, run requests and a smoke self-test.
- **Go side:** Go relays LSP frames, intercepts `bqls/queryCost`, and issues its own `bqls/statements` requests in a private ID space.
- **Size:** assets are 2.0 MiB gzipped (the TypeScript, CSS and HTML workers are excluded).
- **Smoke (VM):** Monaco is ready in under 1 s with no GPU; completion, diagnostics, semantic colors and run-at-cursor are verified end to end.
- **Risk:** Monaco's AMD build is deprecated upstream. If a future release drops it, bundle the ESM build with esbuild's Go API inside `tools/fetchassets` (still no Node).

The editor is **Monaco** (MIT, the VS Code editor component) hosted in a `WKWebView`. Monaco gives us multi-cursor, folding, minimap, bracket colorization, find/replace, the command palette, and the completion/hover/signature UI for free. Everything else in the window stays native AppKit. The WebView is still driven from Go through purego, so there is still no cgo.

**Assets**
- Monaco (and the Fira Code editor font) are **vendored**: the gzip-compressed files and their licenses are committed under `internal/editor/web/`. Builds and CI make no network calls except Go module downloads through GOPROXY. `make update-assets` (`tools/fetchassets`, a maintainer-only tool) downloads a pinned release from npm or GitHub, verifies its digest, and rewrites the vendored files for review. A test fails if the committed files drift from the pins. No Node.js is needed.
- Assets are embedded with `go:embed` and served to the WebView by a Go `WKURLSchemeHandler` on `bqui://editor/...`. Nothing is extracted to disk, and nothing loads from the network: the CSP is `default-src bqui:`.
- Monaco's web workers are created from same-origin `bqui://` URLs via `MonacoEnvironment.getWorkerUrl`. The editor falls back to main-thread mode if workers are unavailable.
- Only the languages we need are kept (SQL tokenizer as a fallback, plus JSON), to keep the binary small.

**WebKit bindings (`internal/webkit`, darwin)**
- `WKWebView` and `WKWebViewConfiguration`, plus the URL scheme handler (a Go class implementing `webView:startURLSchemeTask:` / `stopURLSchemeTask:`).
- `WKScriptMessageHandler` (a Go class) for JS → Go messages, and `evaluateJavaScript:completionHandler:` (a purego ObjC block) for Go → JS.
- Navigation is locked down: no external URLs, links open in the default browser, Web Inspector is enabled only in debug builds (`isInspectable`).

**Bridge (`internal/editor`, UI-agnostic, tested on Linux)**
- Go is only a **transport**. The page's JS adapter speaks LSP JSON-RPC, and Go forwards those frames unchanged to the in-process bqls (`bqlang/lsp` over `io.Pipe`) and back. No LSP types are re-modelled in Go.
- App-level messages share the same channel with their own method namespace (`bqui/run`, `bqui/runStatement`, `bqui/cancel`, `bqui/cursor`, `bqui/dirty`, `bqui/setTheme`, `bqui/setText`, `bqui/focus`).
- Go → JS messages are batched per run-loop turn, so a burst of diagnostics or semantic tokens becomes one `evaluateJavaScript` call.

**JS adapter (`internal/editor/web/bqui-editor.js`, ~600 lines, no bundler)**
- Maps LSP ↔ Monaco:
  - `didOpen` and incremental `didChange` from Monaco content-change events (UTF-16 offsets map directly)
  - `publishDiagnostics` → `setModelMarkers`
  - `completion` → `CompletionItemProvider`, `hover` → `HoverProvider` (Markdown rendered natively by Monaco), `signatureHelp` → `SignatureHelpProvider`
  - `definition` → `DefinitionProvider`; table references are intercepted and open the table tab in the native UI
  - `documentSymbol` → outline
  - `formatting` → `DocumentFormattingEditProvider` (bqfmt)
  - `codeLens` → `CodeLensProvider` (cost per statement)
  - `semanticTokens/full/delta` → `DocumentSemanticTokensProvider`, with the bqls legend including the `partitioned`, `clustered` and `pseudo` modifiers
  - `bqls/queryCost` → a `bqui/cost` message to the estimate under the editor
- Monaco `addCommand` bindings:
  - ⌘↩ runs the selection or the whole script
  - ⇧⌘↩ runs the statement at the cursor (`bqls/statements`)
  - ⌘. cancels
  - ⇧⌘F formats

  Native menu items with the same shortcuts call the same bridge, so menus and keys stay consistent.
- Editor options come from settings and theme: font, ligatures, minimap, word wrap, rulers. Vim mode (`monaco-vim`) is deferred to M13.

**Tabs:** one Monaco instance per window with **one model per query tab**. Switching tabs swaps the model and keeps view state, so it's cheap and preserves undo history.

**Tests**
- Linux: bridge routing and batching tests, plus an end-to-end LSP round trip through the bridge against the in-process bqls (`initialize` → `didOpen` → `completion`).
- macOS smoke: the harness loads the editor, waits for `bqui/ready`, types via `evaluateJavaScript`, asserts that diagnostics and completion items come back, and screenshots the editor.

**Exit:** a 5k-line script edits without visible lag in the VM. Completion, hover, diagnostics, semantic colors, formatting and cost lenses work, both offline (with `schema_dirs`) and online. The binary grows by ≤ 8 MB.

### M5 — Query results: store + console-style grid

**Status: done.** What shipped, and where it differs from the plan below:
- **`internal/results` (Linux-tested):**
  - Flattening to leaf columns and the console sub-row layout at any depth. A randomized check compares the renderer with the line counter.
  - Console value formatting and JSON row encoding.
  - Arrow → value conversion that matches the REST decoder for every type. A live parity test (`-tags live`) proves REST and the Storage Read API produce identical rows, including INTERVAL, RANGE, DATETIME and TIME edge cases probed against BigQuery.
- **Grid:** indexes visual lines per chunk and keeps only per-chunk metadata for the whole result, behind LRU caches of decoded chunks and rendered rows.
- **Storage path:** instead of re-encoding Arrow IPC, the spill file stores the raw LZ4 batches BigQuery sent and decodes them on demand.
- **`app.Runner`:**
  - Picks inline (first page of 5,000 rows), REST paging (script results without a destination; capped at 1M rows) or Storage Read API streaming (spilled, capped at 8 GiB).
  - Reports progress, cancels the BigQuery job on Stop, and throttles UI updates.
  - Table Preview reads 1,000 rows through the Storage Read API, at no query cost.
- **UI:**
  - The grid is a view-based `NSTableView` with one row per visual line, rather than the custom `NSView` planned, which gives native selection, resizing, reordering and accessibility for free.
  - It has a row-number gutter, 1pt logical-row separators, right-aligned numbers, italic `null`, ⌘C copy as TSV, and Copy Rows (TSV), Copy Row as JSON (one line), Copy Row as Indented JSON, Copy Rows as NDJSON or Copy Cell Value.
  - A status line shows running, loading, done/failed/cancelled, plus bytes, slot time and elapsed time.
- **Deferred:**
  - Cell-level selection and find-in-results.
  - The 50M-row memory benchmark, which needs real hardware.
- **AppKit findings:** `NSView.tag` is read-only; it can only be set on controls. A separator-style `NSBox` forces a 4pt frame and centers its line, so use a custom box with `separatorColor`.
- **Exit:** the VM smoke test (38 checks) covers a nested 5,000-row result shown as 11,250 lines, gutter and separator geometry, NULL styling, JSON copy, syntax errors, cancel, preview, and run-at-cursor executing only the statement under the cursor.

**Result store (`internal/results`)**
- **Small results** (inline from `jobs.query`): kept in memory as Arrow record batches.
- **Large results** (destination temp table): Storage Read API with parallel streams into **Arrow IPC spill files** at `~/Library/Caches/bqui/results/<jobId>/`. An in-memory **LRU page cache** of record batches has a configurable budget (default 256 MiB). Files are evicted on tab close or by age or size quota.
- Rows are fetched lazily. The grid asks for row windows, and only visible pages plus prefetch are decoded.

**Flattener and layout engine** (pure Go, the heart of the grid)
- The schema becomes leaf columns: `path`, type, and `repeatedDepth` (the chain of REPEATED ancestors). STRUCTs expand recursively, and so do arrays of structs at any depth. **Nothing is shown as JSON in a cell.**
- Line count for a logical row:
  - `lines(scalar) = 1`
  - `lines(struct) = max(lines(fields))`
  - `lines(array) = max(1, Σ lines(elem))`
  - An empty array or NULL counts as 1 blank line.
- For each leaf and line there is either a value, or a "continuation" (blank) entry, so cells merge visually like the console. Sibling arrays of different lengths leave blanks on the shorter ones.
- Row index: block-level prefix sums (1024 rows per block, int64) of line counts, filled in the background during ingest. Mapping a visual line to (row, sub-line) is O(log blocks).
- Arrays with 10k+ elements: cap the expansion at a configurable N lines per row, with a "… 9,876 more" affordance that opens the value inspector.

**Value formatting:** formatted the way the console does, with golden tests per type:
- TIMESTAMP as `YYYY-MM-DD HH:MM:SS.ffffff UTC`; DATETIME, DATE, TIME
- NUMERIC/BIGNUMERIC exact (decimal string)
- FLOAT64 with shortest round-trip, plus `NaN` and `Infinity`
- BYTES as base64
- GEOGRAPHY as WKT, JSON compact, INTERVAL canonical, RANGE `[a, b)`
- NULL in grey italic

**Grid view (`ui/grid`)**
- A custom `NSView` subclass inside `NSScrollView` with a fixed line height, so there are O(1) rows per frame and millions of lines stay virtualized.
- Draws only the dirty rect with CoreText/`NSString drawInRect`.
- Column virtualization for very wide tables (1000+ leaf columns).
- Header: leaf path, type tooltip, resizable and reorderable columns, column auto-width sampled from loaded pages.
- Row-number gutter spans the sub-lines. A full border separates logical rows, and faint dividers separate sub-lines inside repeated columns.
- Selection: cell, range, row, column. Copy as TSV, CSV, JSON or Markdown, bounded by size with a confirmation above the cap.
- Find in loaded results. Double-click a cell to open the value inspector.
- Accessibility: `NSAccessibilityTable` role with rows and cells for VoiceOver and the smoke AX dump.

**Results panel tabs** (as in the console):
- **Results (grid)**, **JSON** (M7), **Execution details** and **Execution graph** (M8), **Job information**
- The status line shows rows, bytes processed and billed, slot time, duration and cache hit.

**Tests**
- Layout engine golden tests: nested, repeated and mixed schemas (array of struct of array), sibling arrays, NULL and empty, giant arrays.
- Fuzz the layout against a reference recursive renderer.
- Memory test: a 50M-row synthetic result scrolled end to end must stay at or below the budget plus a fixed overhead (`bquictl layout --bench`).

**Exit:** the grid renders the console layout for a real nested public dataset (for example `bigquery-public-data.google_analytics_sample`, the GA4 sample). The 50M-row memory test passes on arm64 CI.

### M6 — Job history + job details → **MVP release v0.1**

**Status: done.** What shipped, and where it differs from the plan below:
- **Bottom-pane tabs:** Results, Job information and History. The Execution details and Execution graph tabs join in M8.
- **History:**
  - A My jobs / Project jobs scope over `jobs.list` (projection=full), newest first, loading more pages as you scroll.
  - Columns: state, created, duration, processed ("cached"), statement, user, query and job ID.
  - Double-click opens the SQL in the editor. The context menu offers Run Again, Show Results, Show Details (in the inspector), Cancel Job (while running), Copy Job ID and Open in BigQuery Console.
- **Show Results** (`Runner.OpenJob`) reads the job's destination table through the Storage Read API, falling back to `getQueryResults` paging. Expired temporary tables get a clear message.
- **Job information:** job, user, location, state and timings, parent/child jobs, session, reservation, priority, labels, the byte cap, statistics, destination and referenced tables, errors, and the SQL as written (highlighted; Format SQL on request).
- **Not done:**
  - Filters by state, type, time or label beyond the scope switch.
- **Release:** no tagged release or signed zip yet; that happens with M13 packaging.

**Jobs list**
- Personal (`jobs.list` with `allUsers=false`) and project-wide (`allUsers=true`), filtered by state, type, time range, label and text.
- Infinite list with columns: status, job ID, user, created, duration, bytes, slot-ms, statement type.

**Job detail tab**
- Configuration (SQL as written, highlighted; Format SQL on request), statistics, errors with line/column linking back into the editor, destination table, referenced tables, reservation, and child jobs.
- Actions: open query in editor, re-run, cancel, view results (if the destination table still exists).

**Local run history:** every run is recorded in SQLite (`store`) with SQL, project, job ID, stats and tab, and is searchable.

**Exit:** MVP tagged. A signed `.app` zip comes out of CI. A manual checklist is completed in the VM and on a rented M4 or the CI screenshots.

### M7 — JSON results view + value inspector

**Status: done.** What shipped, and where it differs from the plan below:
- **JSON tab:** one compact JSON object per row, in the console's encoding, in a virtualized table. Each row is encoded on demand from the grid's chunk cache, so the result is never materialized as one string. Lines are truncated at 4,096 characters for display.
- **Value inspector:** selecting a JSON row, or double-clicking a grid cell, shows the row in the inspector as a typed tree (name, value, type), expanded to the clicked element path. For example, the second visual line of `items.tags` maps to `items[0].tags[1]`. Values are shown in full up to 64 KiB, and the menu offers Copy Value (the whole value, up to 32 MiB since the copy and export round), Copy Path and Insert Path in Editor.
- **Copy All as NDJSON:** stops at the copy cap and points to Export (M9), which streams to files. The cap was 16 MiB; it is 32 MiB or 100,000 rows since the copy and export round (2026-11-30).
- **Not done:**
  - Folding inside the JSON tab; the inspector tree serves that role.
  - Syntax colors in the JSON tab; they arrive with themes (M12).
  - Formatted/raw/JSON modes in the inspector; they're covered by its copy actions.

**JSON view**
- A virtualized `NSTextView`-free custom view. Each logical row is rendered lazily as pretty JSON, and only visible rows plus a margin are materialized.
- Code folding per object or array, and syntax colors from the theme.
- Encoding matches the console's JSON output: INT64 as string, NUMERIC as string, BYTES as base64.

**Memory and size limits**
- Per-value truncation at 64 KiB for display, with "Show full value" in the inspector.
- Per-row cap for very large rows.
- The total "Copy all as JSON" or "Open as JSON" is streamed to a temp file (never to a whole in-memory string) when above 16 MiB, with a size estimate and confirmation.

**Value inspector** (inspector pane): a typed tree of the selected cell, row or struct, with formatted, raw and JSON modes, plus copy path and copy value.

**Exit:** a 1M-row nested result in the JSON view stays at or below the memory budget. Copying a 2 GiB result goes to a file, not RAM.

### M8 — Query plan: execution details + execution graph

**Status: done.** What shipped, and where it differs from the plan below:
- **`internal/plan`** (Linux-tested against a real 13-stage plan recorded from public data, scrubbed):
  - A stage model: timings (avg/max), records, shuffle, spill, slot time, steps and the timeline.
  - Flags: BigQuery's performance insights, compute or read skew (max ≥ 3× avg), spill, and dominant slot share.
  - A layered DAG layout: longest-path layers, then barycenter sweeps that keep the fewest crossings. The real plan has 0 crossings, and 200 synthetic stages lay out in under 50 ms.
- **Execution details tab:** a stage outline with status, duration, wait/read/compute/write avg/max, records in and out, shuffle, slot time and flags, with expandable steps.
- **Execution graph tab:** a Go-drawn `NSView` with nodes heat-colored by slot time, curved edges and flags, zoomable by pinch or ⌘-scroll. Clicking a stage shows its full details in the inspector. A minimap in the bottom-right corner appears when the graph overflows the pane; clicking or dragging in it moves the view (`50b4236`..`3c33ceb`).
- **Live updates:** both tabs update from each job snapshot while the query runs. The fake backend replays the recorded plan stage by stage.
- **Not done:**
  - Brandes–Köpf coordinate assignment; layers are simply centered.
  - Selectable heat metrics; slot time is the only one.
  - Edge weights by shuffle bytes.
  - The timeline chart; its samples are parsed but not drawn yet.
- **Known issue:**
  - AppKit logs "reentrant operation in its NSTableView delegate" a few times per smoke run, after asynchronous loads land through `objc.Main` (explorer children, run completion, history).
  - A Go-side guard (`appkit/reentrancy_darwin.go`) confirms no table is mutated from inside our own delegate callbacks.
  - Finding the native trigger needs `lldb` with a symbolic breakpoint, so it waits for the Command Line Tools in the VM or a real Mac.
  - `make vm-smoke` reports the count instead of failing.

**Plan model (`internal/plan`)**
- Built from `statistics.query.queryPlan[]` (`ExplainQueryStage`: id, name, status, inputStages, steps (kind + substeps), wait/read/compute/write avg/max ratios and ms, records read/written, shuffle output bytes and spilled, slotMs, parallel inputs), `timeline[]`, `performanceInsights`, plus BI Engine and search statistics.
- Live updates: poll `jobs.get` while RUNNING, then diff the stages.

**Execution details view:** the console's per-stage table with stacked wait/read/compute/write bars (avg vs max), expandable steps showing READ/WRITE/COMPUTE/FILTER/SORT/AGGREGATE/JOIN/LIMIT/ANALYTIC_FUNCTION substeps, and a timeline chart (completed/active/pending units over time).

**Execution graph**
- Layered DAG layout in pure Go: Sugiyama (cycle removal is not needed, so layering, then crossing minimization by barycenter, then Brandes–Köpf coordinates). Golden tests on layouts run on Linux.
- Rendered in a custom `NSView` with CoreGraphics: pan, zoom and fit.
- Nodes are colored by slot-ms, duration or bytes (selectable heat metric), and edges are weighted by records or bytes shuffled. A minimap is included.
- Clicking a node shows stage details in the inspector, and slow or skewed stages get flags (max/avg ratio, spill, performanceInsights).

**Exit:** 200-stage plans lay out in under 50 ms and render smoothly. A live view of a running job updates.

### M9 — Export via the Storage Read API

**Status: done.** What shipped, and where it differs from the plan below:
- **`internal/export`:**
  - CSV, flattened into console-style lines by default, or with JSON cells as an option. NULLs and blank continuation cells are empty.
  - NDJSON in the console's JSON encoding.
  - Parquet (zstd, nested types preserved), written straight from Storage Read API Arrow records.
  - Arrow IPC export shipped at first and was removed on 2026-11-27 at the user's request.
- **`Runner.Export`:**
  - Tables and query results (the destination table) stream through the Storage Read API; in-memory results (the fake backend, or no destination) export CSV/NDJSON from the grid.
  - It writes to `<file>.partial` and renames on success; failures and cancellations leave nothing behind.
  - It checks free disk space against the scan estimate and shows a Storage Read API cost hint.
  - Progress shows rows, bytes, elapsed time and estimated rows, and Stop cancels.
- **Live test** (`-tags live`): `bigquery-public-data.samples.shakespeare` (164,656 rows) exports to Parquet (1.0 MB) and CSV (4.6 MB).
- **UI:** Export Results submenus in the Query menu and the results context menu, and Export Table in the explorer, each with a save panel.
- **Not done:**
  - XLSX entries in the Export menus; the writer is done (see "Feature round (2026-11-29)"), and Open in Excel uses it (see "Open in Excel (2026-12-01)").
  - Resume.
  - A large-export confirmation dialog; the cost appears in the status line instead.
  - EXPORT DATA / extract jobs to GCS.
  - Dock badge progress.
  - The 10 GiB memory benchmark, which needs real hardware.

**Sources:** the full table, a table with selected columns plus a row restriction or snapshot time, or query results (the destination temp table).

**Formats**
- CSV (with RFC 4180 options and a flattening choice: console-style sub-lines or JSON-in-cell, allowed **only in CSV export**)
- NDJSON (BigQuery JSON encoding)
- Parquet (nested types preserved)
- ~~Arrow IPC/Feather~~ (removed)
- *(Optional)* XLSX via `excelize` (pure Go) with a row cap

**Engine**
- N parallel streams, each with an ordered or unordered writer, and backpressure.
- Progress (rows, bytes, ETA) in a toolbar popover and Dock tile badge.
- Cancel, plus resume through stream offsets for huge exports.
- Disk space pre-check via `statfs`. Large-export cost hint: Storage Read API pricing per TiB, with a confirm above a threshold.

**Alternative for very large tables:** `EXPORT DATA` or an extract job to GCS, then optionally download.

**Exit:** a 10 GiB export finishes with bounded memory (≤ 512 MiB RSS), on arm64 CI or a rental.

### M10 — Local saved queries + sessions

**Status: done (single tab).** What shipped, and where it differs from the plan below:
- **`store.DB`:**
  - SQLite (modernc, WAL) with versioned migrations.
  - Stores tabs (text, cursor, linked file, session mode and ID, last job), small metadata, and local run history with FTS5 search. User input is always quoted, so it is never parsed as FTS syntax.
- **Saved queries:**
  - `.sql` files in `~/Documents/bqui/queries` with a `/* bqui … */` TOML header (title, project, default dataset, labels). Headers written before M11's removal may still carry a `link_id`, which is ignored.
  - Atomic writes and a stable header order, so the files diff cleanly in git.
- **`app.Workspace`:**
  - Autosave with a debounce, and no explicit flush, so a killed app restores its text and cursor.
  - Dirty tracking against the linked file. If the file is deleted, the text is kept and the link dropped.
  - Open/Save/Save As/New.
  - BigQuery session mode: the first run creates a session, later runs join it, and End Session calls `BQ.ABORT_SESSION`.
  - Every run is recorded locally.
- **UI:**
  - File ▸ New, Open, Save, Save As, with save-changes prompts.
  - The window subtitle and the edited dot show the file state.
  - A sidebar Explorer | Saved switcher. The Saved list has a filter and actions: Open, Run, Show in Finder, Copy Path.
  - Query ▸ BigQuery Session Mode (a checkmark) and End Session.
  - History ▸ This Mac (local runs, full-text search), plus a search field for job lists.
- **Not done:**
  - Multiple editor tabs and named workspaces. The schema is ready, but the UI has one tab.
  - Scroll position and split sizes. Both are done since 2026-11-27; see "GUI state restore" under Follow-ups.
  - Watching the folder with FSEvents; the list rereads on show and save.
  - Query parameters in the header.

**Saved queries:** a user-chosen folder (default `~/Documents/bqui/queries`) of `.sql` files with a TOML front-matter comment block (title, project, default dataset, params, labels, link ID). It is watched with FSEvents (via purego, or polling) and shown in the sidebar as **Local**.

**Sessions:** the workspace state lives in SQLite: open tabs, editor text (including unsaved), cursor, scroll, selected project, result references (job IDs), split sizes. It is restored on launch and supports named sessions ("Workspaces"), with crash-safe autosave every few seconds.

**BigQuery session mode:** a per-tab toggle (`create_session` → `session_id`) so temp tables and variables persist across runs, with a session indicator and an end-session action.

**Query history** gets full-text search (SQLite FTS5 in modernc) over SQL and job IDs.

**Exit:** if you kill the app mid-edit and relaunch, everything is restored. The saved folder is git-friendly, with stable formatting.

### M11 — BigQuery Studio saved queries (Dataform)

**Status: removed (2026-11-27).** The user asked to drop the feature. The `internal/dataform` package, the Studio sync in `app` and `ui`, the Studio region setting, the File menu items and the smoke checks were deleted. The `tabs.remote*` SQLite columns stay, unused, so the migration sequence is unchanged. The notes below record what had shipped.

What had shipped, and where it differed from the plan below:
- **Spike:** findings are in `internal/dataform/README.md`.
  - Each saved query is a repository labeled `single-file-asset-type=sql`, holding one file, `content.sql`. Each save is a commit, and there are no workspaces.
  - The "US" multi-region lives in `us-central1`.
  - A stale `requiredHeadCommitSha` is rejected with 400 "does not match actual HEAD commit SHA", so it can't overwrite.
- **`internal/dataform`:** list, read (text plus head), save (commit against a base head, giving `ErrConflict`), create (private), rename, delete, and a shared check.
  - Errors carry actionable messages: API disabled, wrong region, missing roles.
  - The commit author is the account email from tokeninfo.
  - Offline tests use a fake modeled on the recorded responses. A live test creates, edits, conflicts, renames and deletes its own temporary query.
- **`app` (Workspace and FakeStudio):**
  - Tabs link to a saved query and store the synced head and text; this needed a schema migration.
  - A save commits against the synced head.
  - A linked `.sql` file (`link_id` in its header) opened without a known head is accepted only if the remote text still equals the file's synced text. Otherwise it is a conflict.
- **UI:**
  - The Saved sidebar has two sections, "On this Mac" (a link icon for linked files) and "BigQuery Studio", for the billing project and Studio region.
  - Studio queries can be opened, renamed and deleted.
  - ⌘S saves to the file and/or Studio.
  - File menu ▸ Save to BigQuery Studio… creates a private query and links the open file. Reload from BigQuery Studio takes BigQuery's version.
  - Conflict alert: Overwrite, Cancel, or Open BigQuery Version.
  - A Studio region setting; "US" maps to us-central1.
- **Not done:**
  - A side-by-side diff on conflict (the alert offers a choice instead).
  - Sharing controls; new queries are private.
  - Team folders.
  - Background polling for remote changes; conflicts surface on save.

1. **Spike first.** Create saved queries in the console, then inspect them through `dataform.googleapis.com/v1` (repositories, labels, workspaces, files, commits) and document the actual representation in `internal/dataform/README.md`.
2. Add a **BigQuery** library per project and region in the sidebar: list, open, save (commit), create, rename and delete.
3. **Link a local query to a remote one:** saving pushes to both. On conflict (the remote changed since the last pull, tracked by commit SHA or etag in SQLite), show a side-by-side diff with a choice.
4. Permissions and scope errors produce actionable messages: enable the Dataform API, or the required roles.

**Exit:** a query edited in the console round-trips with bqui with no data loss.

### M12 — Themes

**Status: done.** What shipped, and where it differs from the plan below:
- **`internal/theme`:**
  - TOML themes with light and dark palettes. A palette covers editor colors, one style per bqls token type (and modifiers such as `property.partitioned`), grid null and number colors, JSON key, string, number and literal colors, and the plan heat color. Font sizes and ligatures are included.
  - Partial themes inherit from Default, and colors are validated.
  - Built-ins: Default, Paper, Midnight (dark only), High Contrast.
- **Monaco compile:** semantic rules, plus Monarch `sql` aliases so colors are correct before semantic tokens arrive, plus workbench colors.
- **VS Code import:**
  - Reads JSONC and maps `colors`, `tokenColors` and `semanticTokenColors`.
  - `tokenColors` match TextMate prefixes, preferring the most specific scope.
  - `*.modifier` applies to every token type that carries the modifier.
  - The imported appearance is filled in; the other appearance keeps Default.
- **UI (View ▸ Theme):**
  - Pick a theme (shown with a check), Import VS Code Theme, Duplicate Current Theme, Reload Themes, Show Themes Folder.
  - Changes apply live to app appearance, the editor (colors and font size), the grid (font size, null and number colors), JSON syntax colors, and the execution graph heat color.
  - Colors re-resolve when macOS switches between light and dark.
  - The chosen theme persists in settings.
- **Interface font size** (2026-11-29): `[ui.appearance] font_size` in the user file (Settings ▸ Appearance, 9–24 pt, default 13) scales every text size by `font_size / 13`: sidebar, trees, tabs, tables, labels, the status bar, the editor and the grids. A theme's `editor_size` or `grid_size` keeps its own size (both are now optional, and a duplicated theme no longer pins them), and each pane's zoom stays an offset on top. A change applies live (`appkit.RescaleWindows`). Menus, the window title, the toolbar and the execution graph keep their sizes. See [`settings.md`](settings.md).
- **Not done:**
  - A preferences window with live preview and in-app color editing; you edit the TOML and use Reload Themes instead.
  - Vibrancy and accent options.

**Theme model**
- App appearance: system, light or dark; accent; vibrancy on or off.
- Editor: background, foreground, selection, caret, gutter, and a color for each semantic token type plus modifier. The theme compiles to a Monaco theme (`monaco.editor.defineTheme`, applied through `bqui/setTheme`), so editor colors switch live together with the native UI.
- Grid: header, borders, sub-line dividers, null style, selection, number alignment.
- JSON view colors and plan heat palette.
- Fonts: editor, grid, UI size.
- Every color has light and dark variants.

**Storage:** TOML at `~/Library/Application Support/bqui/themes/*.toml`. A preferences window offers live preview, duplicate, save as, import and export.

**Import** VS Code `.json` themes. Monaco uses the same token-rule model, so `tokenColors` and `semanticTokenColors` map almost directly; `colors` map to the native UI's palette. Ship 3–4 built-ins.

**Exit:** switching themes restyles the editor, grid, JSON and graph live without a restart.

### M13 — Hardening and release

**Status: done for what can be verified without Apple hardware.**
- **Settings window (⌘,):**
  - Default location and default dataset.
  - Maximum bytes billed: BigQuery enforces it, and the smoke test checks that a run over the limit fails.
  - bqls cost warning in USD.
  - Result spill limit.
  - Values are validated with field-specific errors.
  - Changes apply live to runs, to bqls (`didChangeConfiguration` always sends every field bqui owns, because bqls replaces client settings), and to the runner.
- **Logs and crashes:**
  - `~/Library/Logs/bqui/bqui.log`, rotated at 5 MiB and keeping 3 files.
  - Go crash output goes to `crash.log` through `debug.SetCrashOutput`.
  - When launched from Finder, stderr is redirected into the log.
  - The logs close on terminate.
  - Reworked 2026-12-03 (README "Logs and crash reports"): the file takes Debug and up with source lines and stacks as blocks, and it rotates during the run. The terminal shows Warn and up (everything with `--verbose`) through a queue that drops records instead of blocking. A Finder launch's fd 2 (`/dev/null`; the old check took it for a terminal, so nothing was redirected) now points at the log, which catches uncaught Objective-C exceptions. Crash reports are archived and announced at the next launch, and the bqpls panic recovery logs its stack. The first record and the top of `crash.log` name the build (linker version, or the module version of a `go install` build, plus the stamped commit).
- **Packaging:**
  - `make release-arm64` writes `dist/bqui-<version>-darwin-arm64.zip`. Executable modes are kept, and Go's linker ad-hoc signs the darwin/arm64 binary.
  - `CFBundleVersion` is numeric: a tag, or `0.0.0` for development builds, with the full `git describe` in `BQUIBuild`.
  - CI uploads the zip and now fails when smoke checks fail (`open -W` always exits 0).
- **README:** install (quarantine), file locations, and the build and test loop.
- **Not done, because it needs real Apple silicon or an account:**
  - Performance passes (scroll FPS, launch time, memory) and the 10 GiB export and 50M-row memory benchmarks.
  - VoiceOver and keyboard audit.
  - Notarization.
- **Not done (scope):**
  - Keybinding editor.
  - Multiple editor tabs.
  - Update checks.
  - Lineage (being built, see Deferred features) and Vim mode.
- **Open known issues:**
  - Binary size (about 190 MB, mostly bqlang's wasm2go parser).

- Performance passes on real M4 hardware (rental): scroll FPS, launch time, memory profiles.
- Accessibility audit: VoiceOver and full keyboard navigation.
- Preferences: projects, default location, maximum bytes billed guard, cache sizes, LSP options (mapped to `bqconfig.LSPOptions`), keybindings.
- Crash and log collection to `~/Library/Logs/bqui`.
- Packaging: ad-hoc signed zip by default. *(Optional)* Developer ID signing and notarization through `rcodesign notary-submit` if you get an Apple Developer account. *(Optional)* update checks against Gitea releases.
- Optional extras, not committed: a charts tab, a lineage view, Vim keybindings (`monaco-vim`), Monaco upgrade cadence (bump the pin in `tools/fetchassets` per release, after a smoke run).

---

## Next milestones (planned 2026-11-27)

### M14 — Go to definition from the editor

**Status: done.** What shipped:
- **Resolving the reference:** `app.ObjectRefAt` finds the name under the cursor, a Go function tested on Linux.
  - It accepts a backticked name, or `project.dataset.table`, anywhere.
  - It accepts `dataset.table`, resolved in the billing project, only after FROM, JOIN and similar keywords. A bare name needs the same keywords and resolves through the default dataset setting.
  - CTEs and `alias.column` are not treated as tables.
- **Monaco wiring:**
  - An extra definition provider asks Go, and an editor opener intercepts `bqui-object:` URIs. So F12, ⌘-click and the context menu's Go to Definition all work, and bqls keeps its CTE and variable jumps.
  - Query ▸ Go to Definition is also in the menu.
- **Revealing the object:**
  - It switches to the Explorer, turns off the starred-only filter if it would hide the target, and adds an unpinned project for the current launch.
  - It loads the project and dataset in steps, selects and scrolls to the node, and shows the Schema tab. A missing object gets a clear message.
- **Fix:** editor actions now go through the ordered app message queue. Before, `Eval` overtook a preceding `setText`, so actions ran against stale text and Monaco cancelled them.

- **Trigger:** right-click a table reference in the editor and choose **Go to Definition** (Monaco's action, also F12 / ⌘-click).
  - bqls already resolves `textDocument/definition` for tables. bqui intercepts results that point at BigQuery objects instead of opening a document.
- **Result:**
  1. The inspector shows that object's **Schema** tab.
  2. The explorer reveals it: it expands the project and dataset (loading lazily), selects the node and scrolls to it.
  3. A project that isn't pinned is pinned temporarily, or the user is told how to pin it.
- **Same treatment:** views, routines (Details tab) and models.
- **Tests:**
  - Bridge test: a definition result maps to a `TableRef`.
  - Smoke: go to definition on `bigquery-public-data.samples.shakespeare` selects the node and shows the schema.

### M15 — Workbooks: a Library › Workbook › Query tree (replaces the Saved sidebar)

**Status: done.** What shipped, and where it differs from the plan below:
- **`store.Library`:**
  - Workbooks are folders and queries are `.sql` files, listed in natural order (Untitled-2 before Untitled-10).
  - Naming: workbook-YYYY-MM-DD and Untitled-N, with collision suffixes. Names are validated.
  - Operations: rename and move, duplicate, the first-launch starter, and a one-time import of `~/Documents/bqui/queries` into `default/imported`.
  - Each file gets a stable `id` in its header. Headers no longer freeze the file-name title.
- **`app.Workspace`:**
  - Every editor tab is a library query. Restored text that isn't in a file yet becomes Untitled-N, so nothing is lost.
  - Autosave writes the file itself, and switching queries saves the current one, so there are no save prompts for library files.
  - The title is "workbook / query". Renames and moves keep following the open file.
- **Runs per query:**
  - `runs.file_id` holds the ID of the file the run *started* from.
  - A **Runs** tab in the bottom pane shows the count, e.g. "Runs (2)". Double-click shows results, and the menu offers insert SQL, run again, details, copy job ID, and console.
  - The query's tree tooltip shows its last run.
- **UI:**
  - The sidebar switcher is **Explorer | Workbooks**, with New Workbook and New Query buttons.
  - A single click opens a query.
  - Context menus: rename, duplicate, move to another workbook, Show in Finder, Move to Trash. Workbooks can also be renamed and trashed.
  - The BigQuery Studio section moved into this tree, until M11's removal. ⌘N and ⇧⌘N create a query and a workbook.
- **`bqui --library <name>`:** selects `~/Documents/bqui/libraries/<name>`. Fake runs use a separate cache library.
- **Not done:**
  - Drag and drop between workbooks (use the Move to menu).
  - Inline rename in the tree (a prompt is used instead).

**Goal:** an IDE-like tree. A **library** holds **workbooks**, which are folders, and each workbook holds **queries**, which are `.sql` files.

**Naming:** the words avoid BigQuery and GCP terms (project, session, workspace, repository, folder, notebook).

- **Model:**
  - **Libraries** are top-level namespaces at `~/Documents/bqui/libraries/<name>/`.
    - `bqui` with no flag uses `default`, and `bqui --library work` selects another.
    - A library holds files only. Settings stay global.
  - **Workbooks** are folders inside the library. Folders and files on disk are the source of truth, so the tree is git-friendly and editable in Finder.
    - On first launch bqui creates `workbook-YYYY-MM-DD`.
    - **New Workbook** (sidebar button, ⇧⌘N) creates another, adding `-2`, `-3`… on collisions.
    - Workbooks can be renamed (this renames the folder) and deleted (to the Trash).
  - **Queries:** **New Query** (⌘N) creates `Untitled-1.sql`, `Untitled-2.sql`… in the selected workbook. Queries can be renamed, dragged between workbooks, duplicated and deleted (to the Trash).
- **Display:**
  - The tree shows names without `.sql`, and lists only `.sql` files.
  - Renaming edits the bare name; bqui adds the extension and rejects `/`.
- **Editor binding:**
  - The file selected in the tree is the file shown in the editor. Selecting another file autosaves the current one first, replacing the M10 save prompts.
  - The window subtitle shows `workbook / query`.
  - Restore on launch: the last selected file, cursor and BigQuery session mode, reusing the M10 workspace tables, keyed by file path.
- **BigQuery session mode:** stays a per-query toggle (decided 2026-11-27).
- **Migration:**
  - The existing `~/Documents/bqui/queries/*.sql` move into the workbook `default/imported`.
  - BigQuery Studio saved queries (M11) become a read-only-ish top-level node, "BigQuery Studio", opened and saved as today.
  - The local `link_id` header keeps working.
- **Replaces:** the Saved tab. The sidebar switcher becomes Explorer | Workbooks.
- **Tests:** workbook and query naming and collisions, rename and move on disk, migration from `queries/`, `--library`, and restoring the selection (Linux). Smoke: create a workbook, create a query, rename both, switch queries with autosave.
- **Runs per file:** every run from a file is tracked, so a file's job history is one click away.
  - **Storage:**
    - The local `runs` table gains a `file_id` column. Each file gets a stable ID in its header comment (`id = "…"`), so the link survives renames and moves, including ones made in Finder.
    - Each recorded run keeps the job ID, location, SQL as run (the selection or statement, which may differ from the whole file), state, duration, bytes and row count.
  - **Panel:**
    - A **Runs** tab in the bottom pane lists the current file's runs, newest first. It switches with the selected file, and its count shows in the tab title, for example "Runs (12)".
    - Each row shows state, started, duration, bytes and the first line of the SQL that ran.
    - **Double-click** reopens that job's results and plan (`Runner.OpenJob`). The context menu offers Copy Job ID, Open in Console, Restore this SQL into the editor, and Compare with current text.
  - **Tree hint:** the query's tooltip in the Workbooks tree shows its last run (state and time).
  - **Tests:** a file ID survives rename and move, runs are attributed to the right file, and rows come back newest first (Linux). Smoke: run twice from one file and once from another; the Runs tab shows 2, then 1 after switching files.

### M16 — Job browser

**Status: done, and the tree node is replaced (2026-11-29).** The Job History node left the Workbooks tree for the Destination Tables and Referenced Tables groups (see the polish backlog). Past jobs are in History's My jobs scope, whose menu now has Open SQL (the read-only job document), Save to Workbook and Copy SQL. `app.JobTooltip` went with the node. What shipped:
- **Job History in the Workbooks tree:** your own jobs in the billing project, newest first, one page at a time, with a "Load older jobs…" row. Rows show a state icon, and the tree filter applies.
  - The list refreshes when the billing project changes and after each run while the Workbooks tab is showing.
- **Hover:** `app.JobTooltip` shows the first 10 lines of SQL, then state, created time, duration, bytes processed or "cached", statement type, project, location and job ID, plus the error if there is one.
- **Double-click opens a read-only job document:**
  - `Workspace.OpenJobDoc` saves the current query first. The document is never autosaved or persisted, so relaunching restores the last real query.
  - The title is "Job History / <id>". Monaco is read-only and says so if you try to type.
  - The job's details open in the inspector and the Job information tab.
- **Turning it into a query:** File ▸ Save Job SQL to Workbook, or the job's context menu, copies the SQL (with a `-- From job …` header) into `Untitled-N` in the selected workbook and opens it for editing.
- **Context menu:** Show Results, Show Details, Copy Job ID, Copy SQL, Open in BigQuery Console, Refresh.

- **Where:** a special top-level node, **Job History**, in the Workbooks tree, listing the user's own BigQuery jobs in the current billing project (decided 2026-11-27) (`jobs.list`, `allUsers=false`, newest first).
- **Rows:** one per job, named by **job ID**, with a state icon and the creation time as secondary text.
- **Lazy listing:**
  - It shows a recent window (for example the last 50, or the last 7 days) and loads the next page when scrolled to the end.
  - It is never listed in full.
  - A filter field searches the loaded jobs. The local run history (FTS) can back the search.
- **Hover:** a tooltip with the first ~10 lines of the SQL, state, duration, bytes processed, statement type and project/location.
- **Double-click:** opens the job's SQL in the editor as a **read-only job document**, a virtual file `Job History/<job id>`. Its job details and results are reachable from the bottom tabs, through the existing Job information and results reopening.
  - Editing turns it into a normal file: **Save to Workbook…** copies the SQL into `Untitled-N.sql` in the chosen workbook.
- **Overlap:** the History bottom tab (M6) stays for project-wide and filtered browsing. This folder is the quick, personal path.
- **Tests:** tooltip text formatting and pagination (Linux, fake jobs). Smoke: hover text, then double-click opens the read-only job SQL.

### M17 — Compose: inline AI edits through Kiro CLI and Antigravity CLI

**Status: designed 2026-11-28; built 2026-11-29. The ACP client passes live runs against both CLIs, and the box passes the VM smoke against the fake agent; compose.md lists what is not built yet.** The spec is [compose.md](compose.md).
- **Trigger:** ⇧⌘I (⌘I is Insert Reference) or **Compose…** in the editor's context menu opens an instruction box inside the editor.
- **Agents:** bqui talks ACP to a warm `kiro-cli acp` or `agy acp` process, refuses every tool request, and runs it in its own folder without the user's skills or steering: `agy` with an empty `--gemini-dir`, Kiro with its own `HOME`, which cut a prompt from 0.115 to 0.008 credits.
- **Prompt:** a curated GoogleSQL brief (at most 4,000 tokens), the metadata of the tables the query reads and writes (`bqpls/documentTables`, in bqlang since v1.5.1), and the query with cursor, selection and statement markers.
- **Reply:** one scope tag picks the edit — insert at cursor, replace selection, statement or document, or a text answer — with an optional one-line summary; template tags are kept verbatim.
- **Failures:** a missing, logged-out or broken CLI shows inside the box with the fixing action, never as a dialog; the CLI starts when the box opens, so problems show while the user types. Run is held while a change is under review.
- **Review:** the change is applied in place with highlights and merged with edits made while waiting, then accepted or discarded. A result that breaks parsing gets one automatic retry with a wider scope; the formatter then formats the answer, silently leaving text that does not parse as written. The status bar's estimate shows the new cost as after any edit (see "Cost-change warning" below).
- **Privacy:** a one-time per-backend notice states that the query and its schemas go to the provider; `send_schemas = false` drops the schemas.
- **Steps:**
  1. **Done:** bqlang ships `bqpls/documentTables` since v1.5.1. A bqpls without it answers "method not found", and the prompt goes without the table block, as with `send_schemas = false`.
  2. **Done:** `internal/acp` and `cmd/fakeacp`, with host tests that cross every bound and `live` tests against both CLIs.
  3. **Done:** `internal/compose`: profiles and launch folders, brief, prompt and table block, tag parser, parse check and formatting, three-way merge, the service and the controller behind the box.
  4. **Done:** the editor box, review and settings, with 10 VM smoke checks against the fake agent (the bqui binary run with `--fake-acp`).
  5. **Done:** the status bar lines for a query not shown, retry on return with backoff, the model picker in the status bar, multi-line instructions, and smoke checks for a broken CLI and for no CLI at all. Open Terminal was dropped: Copy command covers it. The cost check left Compose for the editor-wide "Cost-change warning".
  6. **Planned:** agent tools and the dry-run check ([compose.md](compose.md), "Agent tools"). bqui serves `describe_table` and `search_tables` over MCP through `session/new`, allows only its own tools, and dry-runs the edited statement itself, before and after, with a **Fix** button for a new rejection. A probe on 2026-12-01 confirmed that agy and Kiro both call a client-supplied MCP tool and use its result.
  7. **Done (2026-12-03):** questions from the agent ([compose.md](compose.md), "When the agent asks"). A `<questions>` reply opens a native Compose window with radio buttons, check boxes and comment fields per question; Submit sends the answers as a follow-up turn, further rounds stack below, and the first edit closes the window and opens the usual review in the editor. The window has no web view, exists only while the agent asks, and has its own model picker. Checked against the fake agent (4 smoke checks `compose-ask-*`; full smoke 537 checks, 0 failed); not yet tried with a live Kiro or agy model.
- **Later:**
  - An evaluation set of 15–20 SQL tasks with automatic checks, run by hand against both CLIs before the brief or default model changes (shared with M18).
  - A `bquictl compose check` diagnostic that exercises detection, login, one prompt and one completion (shared with M18).
  - Keyword-selected topic chapters: pipe syntax, DML, BigQuery ML, graph queries, AI functions, differential privacy.
  - Find/replace edit tags for long statements, after measuring their hit rate and latency against `<replace_statement>`.

### M18 — Ghost text: inline completions from bqpls and an AI service

**Status: designed 2026-11-28; `internal/kiroapi` built and passing against the live service, editor side not started.** The spec is [ghost-text.md](ghost-text.md).
- **Keys:** Tab accepts, ⌘→ accepts a word, ⌘↓ a line, Esc rejects, ⌥\ asks now. Monaco's own rules keep Tab's indent, suggestion-list and snippet jobs.
- **Layer 1, bqpls (automatic):** structural suggestions through LSP `textDocument/inlineCompletion`. bqlang serves them since v1.5.1; bqui shows them and lets them win over the AI.
- **Layer 2, AI (on request by default):** Kiro's private `GenerateCompletions` call with the token read from Kiro's own store; never refreshed by bqui. The first AI completion in a launch shows the same one-time privacy notice as Compose.
- **Steps:**
  1. **Done:** `internal/kiroapi` — token reading from Kiro's store and the HTTP client, with host tests and a `live` test.
  2. **Done:** bqlang serves `textDocument/inlineCompletion` since v1.5.1.
  3. Editor provider, keys and modes, with the VM smoke test against a fake HTTP backend.
- **Open:** how Kiro refreshes an expired token, and whether completions spend chat credits. Google's own route (Antigravity's hidden `--hub` server, `v1internal` APIs) was investigated and rejected; the public Gemini API is a later option.

## Follow-ups (open after M0–M13)

These are pending items, collected from the milestone notes above.

### Open work on branches (updated 2026-12-03)

Work that exists only on local branches. The plans, reviews and decisions behind the 2026-11 rounds are on the local branch `archive/session-notes-2026-11` (see its README).

- **Cleanup (2026-12-03):** the worktrees whose work is in master and the merged or superseded branches were removed (59 worktrees, 82 branches). Kept: every `backup/*` branch, `archive/session-notes-2026-11`, the one stash, and the locked worktrees of other sessions.
- **Second cleanup (2026-12-03):** 42 more worktrees and 38 merged branches removed, after the merge below. The four dirty snapshots (`carry-c521e48`, `integrate-c`, `feat+inspector`, `feat+ui-font-size`) matched their `backup/*` branches file for file. The row JSON probes are committed on `chore/inspector-probe` (`1a089c6`). The review worktree's commits are on `backup/results-window-review-wt`. Status, diffs and scratch files of everything removed are archived in `~/.cache/bqui-wt/cleanup-2026-12-03b.f9XJ`, with the tips of the deleted branches.
- **Merged 2026-12-03** (integration branch `integrate/2026-12-03b`, from master `7e47df2`): the 2026-12-03 fixes (`integrate/2026-12-03`), the polish round (`integrate/polish-2026-12-03`), bqlang v1.15.0 and its requests (`feat/bqlang-1.15`), the usage popover spacing, previews of partition-filtered views, focus and run status after Run, the job table buttons, the Temp Tables group, the date and time formats, the grid KVO recursion fix, chart axis titles and renames, and the logging rework. Three branches carried the same bqlang v1.15.0 and currency commits; git merged them once. Reconciled at the merge:
  - The View menu is the polish round's: "Hide Editor and Results" / "Show Editor and Results" (⌃⌘E). The results-window sort checks look for that title.
  - The usage popover scales with `font_size` and fits its height to its content: its width constraint follows the interface size, and its height is the content's fitting height.
  - The running status uses the finished status's wording, "3.2 slot‑s · <$0.01" (`Pricing.JobUsage`).
  - `sqlorder.ParseScript` (Temp Tables) parses under bqlang's shared WASM lock (`bqlang.ParseScriptLocked`), as `Analyze` and `Plan` now do.
  - Chart axis titles use the scaled interface font and legend rows; a failed column rename is reported through `fail`.
  - The launch log keeps the objc bridge mode warning after the new log setup.
  - `statusbar-layout` bounds the run segment by the next visible segment, since the estimate hides without one.
  - `TestSwapsInOneTurnLogNoConsoleError` waits for a key window and skips without one, because the editor now focuses Monaco only after Go confirms the key window's first responder. Test binaries started over ssh get no key window, so on the test Macs it skips; the smoke check `workspace-swap-console` covers the swaps.
  - The branch `backup/launch-network-pre-review` holds the launch network branch before its review fixes and can be deleted.
- **Merged 2026-12-04, second round** (integration branch `integrate/2026-12-04c`, from master `f129504`): the lineage polish (`worktree-polish-lineage`: top to bottom by default, the graph's top kept in view, and the bottom pane opening on Lineage while Results is empty), the Compose refine fixes (`worktree-composer-refine`: Back from Refine… keeps the change under review, Run stays held while refining, and the result box scrolls into view) and the Compose status segment moved beside the billing project (`worktree-move-compose`). They shared only `docs/compose.md`, which merged without conflicts.
- **Merged 2026-12-04** (integration branch `integrate/2026-12-04b`, from master `85e2120`, bqlang v1.17.0): the static lineage tab (`integrate/2026-12-04-lineage-b`, which holds the builder, the layout and the tab), query sidecar files (`worktree-sidecar`) and zoomed column titles (`worktree-zoom-header`). The three touched no common file and merged without conflicts; only the sidecar branch changes the database schema.
  - **Query sidecar files:** a query's column formats and chart picks live in `<name>.bqui.json` next to its `.sql`, so they travel with the file. Rename, Move to another workbook, Duplicate and Trash carry the sidecar; Reset Interface no longer clears them. Rows from the database migrate when the query is first opened. Owed: time a file open against a stat on the corporate Mac, whose file scanners make opens costly, before deciding on a persistent cache.
  - **Zoomed column titles:** a zoomed grid draws its column titles at the zoomed size and grows its header row to fit; an unzoomed grid is unchanged. Owed: a look at a 32 pt zoom on the Mini, for the titles' centring in the taller header.
- **Merged 2026-12-03, second round** (integration branch `integrate/2026-12-03c`, from master `75640e3`): the format menu by type (`worktree-format`), the Compose questions window (`worktree-kiro-chat`) and the cost-change warning fixes (`worktree-cost-warn`). The three merged without conflicts; `docs/compose.md`'s Cost section takes the cost-warn wording.
- **Also requested (2026-11-29), not yet recorded elsewhere:** a right-click "Format SQL" in the view and job inspectors (**done**, see "Inspector round 2 (2026-12-01)"); a status-bar item for usage per day with slot-time cost and the `[ui]` price setting, and a service health item (**done**, `4df0dea`: `[ui.usage] price_per_slot_hour`).

### Verification still owed
- **Real Apple silicon** (a Mac Mini M4 is the `make vm-*` target since 2026-12-01; these measurements are still owed):
  - Scroll FPS, launch time and memory profiles.
  - The M5 50M-row memory test and the M9 10 GiB export (≤ 512 MiB RSS).
  - The M7 1M-row JSON view.
  - VoiceOver and keyboard audit.
  - The inspector's JSON tier bounds (64 KiB colored, 1 MiB plain): `TestRowJSONTierProbe` with `BQUI_ROWJSON_PROBE=1`. A first reading on the M4, provisional until a clean rerun, is in "Inspector round 2 (2026-12-01)": the colored tier grows with the square of the size. **Replaced** (2026-12-02): the inspector is on TextKit 1 and the tiers are 100,000 colored values and 8 MiB shown, measured on the Mini; see "Inspector JSON on TextKit 1 (2026-12-02)". The app-path timing at the new bounds is still owed there.
  - The inspector's row JSON at the 2026-12-02 limits (100,000 colored keys and values, 8 MiB shown, lines cut at 4,096 characters), on a quiet Mini: time click to shown with `TestRowJSONCostProbe` (on `chore/inspector-probe`, `1a089c6`) at and just under each limit, and rerun `TestSpansCostProbe` for the `indented`, `numbers` and `longline` shapes. The first runs shared the Mini with a macOS guest using up to 170% of a core.
    - First run (2026-12-03, quiet Mini, master `7e47df2`, `TestRowJSONLimitProbe` through `go test -overlay`): from a cleared view, colored at the limit sets in 84 ms and draws in 8.6 ms; plain at 8 MiB takes 19–45 ms; over 8 MiB shows only the note; the off-main `ShownRowJSON` takes 13–184 ms. `TestSpansCostProbe` `numbers` costs about 0.7 µs per run (1 MiB in 245 ms); `indented` and `longline` ran under other sessions' load and stay provisional. Replacing a filled view is now fixed (`881ec97`; see Known issues).
- **bqlang's requests to bqui** (bqlang `docs/TODO.md`, "Blocked on `bqui`"). Done on `feat/bqlang-1.15` (2026-12-03, merged on `integrate/2026-12-03b`): bqlang v1.15.0 with `[ui.usage] currency_symbol` forwarded to bqpls, `compose.QueryRefs` removed, `internal/sqlorder` on `bqlang.ParseScriptLocked`.
  - **The v1.14.0 bounds hold** (Mac Mini M4, `make vm-profile`; allocation and memory counts, which background load does not change):
    - Keystroke allocations, `editor` phase (300 inserts into the 3,000-line document), two alternating runs per side on `890ee59^` (v1.13.2) and `890ee59` (v1.14.0), whose only change is the bqlang version: 6,255 MB and 36.0 M objects before, 2,508 MB and 7.80 M after (−60% bytes, −78% objects). Heap after GC 130 → 91 MB. The insert-to-change-report time is the same on both (p50 310 ms). The branch tip (v1.15.0) allocates the same as v1.14.0.
    - Retained heap, `doc-switch` phase (60 switches among four 240 KiB workbook queries): live heap 67, 86, 91, 86 and 88 MB at switches 0, 15, 30, 45 and 60, all 60 switches answered with diagnostics.
    - WASM memory, `wasm-stress` phase (three windows on a 695 KiB document, 50 inserts each): the reserve reads 44,848 KiB and growth 0 at the start, with three windows open and after two close. Live heap 49 MB before, 246 MB with three windows, 115 MB after two close (the main window keeps the document).
  - **Against a delta protocol** for `publishDiagnostics` and `bqpls/queryCost`: a full republish costs bqui a few milliseconds, almost none of it on the page's thread.
    - Page (`make vm-profile PROFILE_ONLY=editor-corpus PROFILE_CORPUS=<bqlang>/e2e/testdata/bqlint_corpus`, two runs on the Mini with about half a core busy in background services): 20 inserts into the 1.4 MB corpus document, each republishing a 369 KB diagnostics frame. Per frame, the stand-in `JSON.parse` takes about 0.5 ms, arrival to Monaco's marker change about 0.2 ms and `recv` about 0.1 ms. The longest stall of the page's thread was 27–29 ms, against 23–24 ms in the `editor` phase, whose frames are about 560 bytes. WebKit's clock ticks in whole milliseconds, so these are sums over 20 frames divided by 20.
    - Go: 2.7 ms to route a 226 KiB diagnostics frame and 4.5–7 ms to decode a 765 KiB cost report, both off the main thread (`TestPublishCostProbe`, on the Linux host, not checked for idle cores).
- **Mac Mini gates on master** (inspector round 2 was merged without them): **done** on `56966af`, which contains it: `make vm-test` 33/33, `make vm-restore`, and the full `make vm-smoke` 445/446, the one failure being `editor-console` (see Known issues).
- **First CI run** with the new `jq` smoke gate and release-zip upload.
- **Statement summaries on a real project:** a CTAS, `CREATE OR REPLACE`, `IF NOT EXISTS`, a `MERGE` and a jobless `INSERT`, to confirm the `ddlOperationPerformed` values (see "Statement summaries (2026-12-02)").
- **On screen in the VM** (2026-11-29 rounds, checked so far only by smoke checks): the menu symbols, the History state symbols, the Destination and Referenced Tables groups, the app icon in the Dock and Finder, and the editor in Fira Code 6.2, italic tokens included. The target `make vm-screen` stops any running bqui, so it waits for a free VM.
- **Screen captures over ssh** (2026-12-03): `screencapture` and `make vm-screen` need the Screen & System Audio Recording permission for `/usr/libexec/sshd-session`, which macOS checks for every ssh login. The Mini has it, granted that day; allowing `sshd-keygen-wrapper`, the program launchd starts for ssh, was not enough. The guest `bqui-vm1` has none, and since it runs without a display, granting it needs a Screen Sharing session.
- **The inspector's row JSON on TextKit 1** (2026-12-02, checked so far by tests and smoke checks only): selection, Copy and Select All, the font zoom, dark mode, the secondary color of a cut line's note, and scrolling a 1 MiB row to its end and back, on the Mini.

### Known issues
- The darwin/amd64 binary was about 200 MB with `-s -w` (2026-11-28): 90.9 MB of text and 86.2 MB of pclntab. By package, 58% of the text is bqlang's parser (`googlesqlwasm2go`), 15% `go-googlesql`, 8.6 MB arrow-go and 1.1 MB bqui itself. Since the pure-Go build of the parser (`4804bf9`, `make puregomod`), the arm64 build is 162 MB (2026-12-01); `go install` still builds the assembly version, about 195 MB.
  - About 6.5 MB of the arrow-go text (compute kernels, parquet, flight) comes in only through Parquet export (`internal/export/export.go`).
  - The embedded editor assets took 5.4 MB. They now take 1.6 MB (2026-11-29): Fira Code 6.2 as WOFF2 instead of the Nerd Fonts build (3.3 MB to 0.2 MB), and without the Monaco files a full smoke run never requests (other languages' syntax modes, the JSON service, the ESM worker, translations). The `editor-assets` smoke check fails if the editor requests a file that was left out.
  - No other safe cut was found on the bqui side (measured 2026-11-28).
- Network defects found while looking into the corporate-Mac launch hang (2026-11-30). The hang itself no longer waits for a log from that Mac (closed 2026-12-03). The fault-injection harness (faultproxy and the VM scripts) is in the archive branch (`hang-harness`).
  - bqlang's token cache gives ADC 5 s, then skips it for 5 minutes in favour of gcloud. Open; it lives in bqlang.
- Two slowdowns reported on a corporate macOS 26 Mac with v1.1.0 (2026-12-05) do not reproduce on the test Macs. In Preview, a click on one row after ⌘A selected them all hangs for a few seconds; in Results, the `select-scroll` profile phase (`make vm-profile PROFILE_ONLY=query,select-scroll`) times ⌘A and a real click on 450,000 rows at 2–3 ms and 22 ms on the macOS 26 guest. Scrolling down through a JSON result was slower than scrolling up there; the same phase pages through the JSON view at about 4 ms a step on macOS 26, the same both ways. The fake Preview fails in profile mode, so Preview is not measured yet. Owed: the reporter's native samples of both (`bqui --verbose` writes `stall-*.txt` for the hang; a `sample bqui 8` taken while scrolling), cut to a digest with the stdlib Python filter used for bug 02. The reported slow scroll of a view's query matches bug 02 (fixed below): with v1.1.0's text field, showing a view with a 64 KiB query stalled the macOS 26 guest for 10 s.
- `bqlang` allocates about 4.8 MB per keystroke in a 3,000-line document and about 26 MB in a 695 KiB one (profiled 2026-12-04 on `v1.18.0`): it rebuilds whole-document token and statement arrays on every edit, and the collector took 47% of CPU in the `doc-switch` phase. Reopening a 240 KiB document took 540 ms, and once 25 s. Recorded with fixes and exit criteria in `bqlang` `docs/TODO.md`, section "Requested by `bqui` (Allocation per Edit)"; it closes when a `bqlang` release meets them and `bqui` bumps it.
- Quick-mode smoke runs (`make vm-smoke-quick`) fail every `chart-more` check, even at `2547d5a`, the lineage plan's base, while full runs pass them (2026-12-04). The chart flows likely depend on state that a slow flow, left out of quick mode, sets up. The lineage work did not cause it; not yet investigated.

### Fixed known issues

Kept as a record of causes and checks; none of these is open.

- **Switching back to a query re-analyzed it from scratch** (profiled 2026-12-04). The editor page disposed a query's Monaco model 3 s after hiding it, so `bqls` closed the document and analyzed it again on the way back: switching back to a 240 KiB query after 3.5 s took 540 ms median and up to 25 s on the Mini. **Fixed** (`50c06a7`): the page keeps the four most recently shown models, 4 Mi characters at most, and the same switches take 15–20 ms, 54 ms at worst, with no reopen and no change in retained heap (`doc-switch` profile phase, which now also switches at a reading pace).
- **The macOS 26 test slot failed three smoke checks on master** (2026-12-04). The `bqui-vm26` guest (macOS 26.6.2, `tools/vmguest.sh`) showed: the sidebar toggle drawn 34×28 against a rule written for square toggles; a 900 pt window held at 905 pt, because the sidebar's minimum follows its switch (177 pt on macOS 26), with the compact bottom tabs 405 pt wide in a 400 pt strip; and one or two more past main menus kept by AppKit than the window-cycle check allowed. **Fixed** (`d88d37d`, `dd296b9`, `aa8b618`, `08d76ee`): toggles may be 1.5 times wider than tall, the inspector's minimum is 290 pt and the compact tabs' padding 16 pt, and the check counts one main menu (measured from the live menu) per kept window plus one. Eighty cycles keep the same single past menu as 20, so it is a bounded cache. The full smoke passes on the guest, which is in `VM_SLOTS`.

- **The stall watchdog logged a context menu left open for over a second as a main-thread stall** (found 2026-12-03 while chasing bug 02, which it did not cause). The function `objc.Main` posted to the GCD main queue, which does not run while AppKit tracks a menu, so the watchdog's ping and the inspector's job update waited for the menu to close: 1.449 s for a menu open 1.5 s in the `history-sql` profile phase. **Fixed** by `91d7c85`, which moved `objc.Main` to a run loop source in the common modes: the same ping now waits 0 s (Mini, 2026-12-04). The smoke check `menu-open-main-runs` opens a History context menu for 1.5 s and fails if a closure waits 250 ms or more or the watchdog counts a stall; built with the old dispatch code, the ping waited 1.449 s again.

- **Showing a job with long SQL froze the UI for seconds on macOS 26** (bug 02, reported 2026-12-03 from a corporate M1; the Mini on macOS 27 never reproduced it). Clicks on other rows went unanswered until the inspector finished. A native sample from the reporter's Mac put the time in the height of the Details SQL row: `NSTextField`'s `cellSizeForBounds:` typesets the whole colored SQL as one CoreText line (`CTLineCreateWithAttributedString`), and AppKit asks for that height from the window's constraint update, from automatic row heights and again when drawing. On macOS 26 that line costs time per color run, and each run costs more as the runs grow. **Fixed** (2026-12-04): SQL rows in Details and in the Job tab show their text in a read-only TextKit 1 view, and the outline sets its height once per text and column width (`CellText.Body`, `internal/appkit/outline_body_darwin.go`). AppKit no longer measures the text. On a macOS 26.6.2 guest on the Mini (`bqui-vm26`), the `job-details` profile phase showed 64 KiB jobs in 7.2 to 10 s and scrolled a 2,000-column query into view in 13.7 s before the fix; after it, every case stays under 160 ms. The 2026-12-03 mitigations stay: the 2,000-line cut (`app.MaxShownSQLLines`), History and Runs query cells of at most 4 KiB (`app.SQLTip`), and the `inspector show was slow` log record, which holds each step's time and the SQL row's shape but never its text. The trial switch `BQUI_INSPECTOR_ONE_PASS=1` made no difference on either Mac.
- At a large `[ui.appearance] font_size` the sidebar's Explorer and Workbooks switch clips its titles: its segments have fixed widths, so it needs a wider sidebar (documented in settings.md). **Fixed** (2026-12-02): the sidebar's minimum width follows the switch's width at launch and on every size change; the smoke check `ui-font-size-sidebar-switch` covers it.
- Views look like empty tables in Preview (reported 2026-11-29). `bigquery-public-data.crypto_bitcoin.transactions` is a `VIEW` (checked with `bq show`: `numRows` 0 and no readable view SQL), so Preview shows the prompt "Previewing a view runs its query (up to 1,024 rows, billed to …)" with a Load Preview button (`preparePreview`, `internal/ui/inspector_darwin.go`), but the user saw no clear button to start it. The button may be drawn badly like the other bezeled controls in the inspector (see the next issue), or lost below the text. Fixes to consider: a prominent, clearly labelled button ("Run Preview Query"); saying in the inspector's header and Details that the object is a view and why its row count is 0; and an estimate of the bytes the preview would bill, since `LIMIT` does not reduce a view's scan. **Done** (see "Inspector round 2 (2026-12-01)"). The prompt had been drawn over the results pane's empty text. **Done** (see "Inspector round 2 (2026-12-01)", "Views in Preview").
- Text in the inspector's Preview grid still overlaps (reported 2026-11-29), for example in `bigquery-public-data.crypto_bitcoin.transactions`. That table has repeated records (`inputs`, `outputs`) with long hash strings, so the overlap may come from nested or multi-line cells drawn at a fixed row height, or from column widths fitted before those values arrived; reproduce it in the VM and screenshot it before choosing a fix. **Done** (see "Inspector round 2 (2026-12-01)"). The grid does not overlap; the view's prompt and the empty text did.
- In the macOS 26 inspector pane, bezeled controls (segmented controls, push buttons) draw only their selected or accent parts, at least in the VM. The inspector now uses `appkit.TabBar`, a segmented control it draws itself: a rounded track, a raised pill for the selected tab, and borderless buttons that each fill a whole segment, so a click anywhere in a segment selects it. Check on real hardware whether other bezeled controls there need the same treatment. **Done** (see "Inspector round 2 (2026-12-01)"). On the Mac Mini they draw fully; offscreen captures caused the look.
- A REST grid now reads from its run's spill file, so it returns `ErrClosed` after `Run.Close`, as Storage grids already did. An export from a REST grid that is still running when the next query replaces the run failed with that error instead of finishing. **Fixed** (`bf20eab`): the export holds the run until it ends (see "Results copy and export (2026-11-30)").
- **`editor-console` fails in most full smoke runs** (2026-12-01): bqpls can apply a `didChange` that arrives after a request before it answers it, so a semantic tokens reply for an empty new query already holds the text inserted next; Monaco shifts it a second time and logs "Invalid Semantic Tokens Data … end character > model.getLineLength". Reproduced with bqlang v1.10.0 and v1.13.0 (`TestSemanticTokensBeforeEdit` on `fix/editor-console`). **Fixed** in bqlang v1.13.1 (`a810c8a`): bqpls answers each request against the text it held when the request arrived. On master `90ab6af` (bqlang v1.13.2), two full `make vm-smoke` runs (2026-12-02, on bqui-vm1 and on the Mini) passed `editor-console` with 0 console errors. `TestSemanticTokensBeforeEdit` (`internal/editor/ordering_test.go`, `16f8d8a`) guards the ordering.
- **"Unexpected error during occurrence request"** (2026-12-01): Monaco's word highlighter logged it after the open query was renamed. The cause was not a stale position: two model swaps (`setModel`) delivered in one JavaScript evaluation while Monaco had text focus. The first swap leaves a highlighter run waiting on a promise; the second, to an empty query or one starting with `--`, clears Monaco's shared static `WordHighlighter.query`; the waiting run then reads it and throws. The bridge delivered every message queued before a flush in one `evaluateJavaScript` call, so a rename and a new query or workbook in one main-thread turn hit it. "While the editor has no focus" describes the window, not Monaco: ⌘N and New Workbook give the editor text focus before the swaps reach the page. **Fixed** (`6a58081`): `Bridge.SendAppYield` ends the page batch after a swap, so each swap runs in its own evaluation, which ends with a microtask checkpoint before the next; `EditorPane.SetPath` and `SetDocument` with a path use it. The darwin test `TestSwapsInOneTurnLogNoConsoleError` (`d31ec44`) failed 20 of 20 cycles without the fix and passes with it; the smoke check `workspace-swap-console` (`d72df9d`) runs the rename and the new workbook in one turn with the editor focused.
- One reply from bqls larger than the bridge's 64 MiB frame limit (`maxFrame`, `internal/editor/bridge.go`) stopped the bridge's read loop, so completion, diagnostics and formatting stopped for the session. **Fixed** (`c065f5c`): the bridge reads the first 4 KiB of an oversized frame, logs a warning, skips the rest without holding it, and fails only the message it carried: a reply becomes a RequestFailed error naming the limit for the request it answers (the bridge's own or Monaco's), and a request from bqls gets that error as its reply. A `Content-Length` above 1 GiB is treated as a corrupt stream and stops the loop with an error naming that limit, and a stream that ends inside a body is logged as an unexpected EOF. The tests in `internal/editor/frame_test.go` drive the read and write loops over pipes, with controls at each limit and overlay negative controls.
- Network defects found while looking into the corporate-Mac launch hang (2026-11-30). The hang itself no longer waits for a log from that Mac (closed 2026-12-03). The fault-injection harness (faultproxy and the VM scripts) is in the archive branch (`hang-harness`).
  - No retry after the launch project list failed (10 s at the TLS stage, 30 s at the proxy CONNECT stage). **Fixed** (`1ee80f7`, `e93f109`): the list is tried up to 4 times, waiting 5, 15 and 45 s, with 30 s per try. Only network faults and 429 or 5xx answers are retried; TLS certificate and alert failures, 403s, a proxy 407 and missing credentials show at once. The billing pull-down and the health item read one load state ("trying again (2 of 4)", then "gave up after 4 tries"), and the results pane explains the failure once, when the tries end. Picking a billing project by hand stops further tries and lets the running one finish; quitting or closing the last window stops them.
  - A dial stuck on a proxy CONNECT was never closed: Go's transport keeps a dial running after its request ends, with only a fixed one-minute bound on the CONNECT. **Fixed** (`4a6763a`, `bf27776`, `75df33a`): `internal/netbound`, installed on the default transport at launch, closes a connection whose proxy has not answered CONNECT within 15 s (the error names the proxy, the target and the limit), and closes a BigQuery request's dial when the request ends. The 15 s limit applies to every HTTP call bqui makes through Go (decided 2026-12-03). Not covered: an `https://` proxy, whose CONNECT runs inside TLS, and the Storage Read API's gRPC dialer.
- **"document not open" in the editor console** (seen 2026-12-03): bqpls answered some code action requests from Monaco with "document not open", which the page logged as a console error (`provideCodeActions` in the editor bundle). In `MonacoLspClient.setServerCapabilities`, `textDocument/codeAction` registers 16 steps ahead of `textDocument/didChange`, so when WebKit's idle callback instantiates `CodeActionController` before `InitializeResult` arrives (as happens under main-thread test load), `CodeActionModel` fires `provideCodeActions` synchronously before `textDocument/didOpen` is sent. **Fixed** (`5269450`, `7800264`): the page's LSP port tracks open document URIs and holds unopened-URI requests across the synchronous turn until `textDocument/didOpen` goes out (flushing in a microtask when none follows), lowercases request document URIs so uppercase percent-escapes (`%3F`) match `didOpen`, and keys `showModel`'s 3 s disposal timer by URI. The darwin test `TestStartupCodeActionLogsNoConsoleError` fails at round 0 without the fix and passes with it; `TestSwapsInOneTurnLogNoConsoleError` fails on any console error again, and the full darwin `internal/ui` suite went from 88 `"document not open"` errors to 0.
- **A click in the results grid crashed** (reported 2026-12-03 from a corporate M1 Mac): the main thread's stack overflowed in the grid table's `mouseDown:`. The overrides called purego's `SendSuper`, which looks up the superclass of the receiver's dynamic class; once something on that Mac observed the view with KVO, which swizzles its class, the lookup found `BQUIGridTableView` itself and recursed. The observer on that Mac is unknown. **Fixed** (`b66e670`, `df68307`): the overrides call `SendSuperOf` with `NSTableView`, `objc.SendSuper` is gone, and the host test `TestNoDynamicSuperCalls` fails on any dynamic super call. The darwin test observes a grid table with KVO, then clicks and scrolls it; with the old file swapped in, it crashes the same way.
- **Replacing a large colored row JSON in the inspector takes 4.4 s** (measured 2026-12-03 on the Mini, master `7e47df2`): clicking from one large row to the next, recoloring a shown row, or refitting the inspector's width replaces colored text in place (`TextView.SetSpans` and `ReplaceSpans` on a filled text storage). The cost is in Foundation's `-[NSConcreteMutableAttributedString setAttributedString:]`, which is bilinear in the old and new attribute-run counts (4.19 s at 100,000 colored values even on a standalone `NSMutableAttributedString` with no layout manager). **Fixed** (`881ec97`): `TextView` deletes any existing characters from its `NSTextStorage` (`deleteCharactersInRange:`, about 0.44 ms) before building and setting the new attributed string, and `ReplaceSpans` lays out up to `y + clipH` within `replaceEnsureMaxY` so non-contiguous layout keeps small scroll offsets exact after the clear. On a quiet M4 Mac Mini (98.8% idle), replacing a 100,000-value colored row in `InspectorPane` drops from 4.33 s to 35.2 ms (`SetSpans`) and from 4.34 s to 35.6 ms (`ReplaceSpans`); in `TestSpansCostProbe` (`indented`), `tk1nc replace` and `tk1nc relayout` drop from 2.97 s to 28.9 ms at 1 MiB and stay linear through 8 MiB (194 ms). The darwin tests `TestTextViewReplaceSpans` and `TestTextViewReplaceColoredSpansFast` cover scroll preservation and replacement time, and `TestTextViewReplaceColoredSpansFast` fails with 1.61 s per call when master's `textview_darwin.go` is swapped in through `-overlay`.
- The inspector toggle in the toolbar drew its "Hide Inspector" text over the button (reported 2026-11-29). **Fixed** (see "Cosmetics round (2026-11-29)").
- **Reopened (2026-11-29):** while the inspector shows a table's info, the same toggle now draws the text "Button" over its icon. "Button" is NSButton's default title, so the fix that keeps a toolbar item's title during validation (see the Cosmetics round) probably restores a title that was never set, or another path still sets one when the inspector's content changes. The toggle should draw no text in any state and show "Hide Inspector" / "Show Inspector" only as its tooltip. Extend the VM test to check the button's drawn title after showing a table, not only after launch. **Fixed (2026-12-01)** (see "Inspector round 2 (2026-12-01)").
- **Fixed, with gates (2026-11-28):**
  - The AppKit "reentrant operation in its NSTableView delegate" warnings had already stopped after `df17f0a`. AppKit writes them to the unified log, not to stderr, so the old smoke grep could never see them. The `make vm-smoke` and `make vm-restore` targets now read the unified log and fail on any such warning or any Go-side detector report.
  - The toolbar overflow at 1280 pt went away when the project picker and the cost estimate left the toolbar. A unit test proves the overflow probe can fail, and the smoke checks the toolbar at a forced 1280 pt width.
  - `open -W` always exits 0, so failed smoke and restore checks used to pass `make`. Both targets now decide from the fetched reports.

### Performance backlog (profiling, 2026-11-27)

A profiling pass on HEAD `5c97752` found the items below; the user agreed all of them, to be scheduled later. The data came from a scripted `--profile` workload in the macOS VM (fake backend, 200k nested rows, a 2,000-table dataset, a 3,000-statement editor buffer) plus host benchmarks of `internal/results` and `internal/bq`. The host was busy during the runs. Allocation counts, heap sizes and profile shares are reliable; every wall-clock figure is indicative only. Wall-clock gains stay pending until a before/after run on an idle host.

**Status (2026-11-27).** The bqui items merged into master in `44598e5`, and the bqlang items wait on branch `perf/bqls`. Each item went through a plan, an implementation and an independent review, with tests that fail without the fix. The figures below are deterministic counts from the same harness, before and after.
- **Done in bqui:**
  - **Item 1.** Heap after GC in the churn workload fell from 384.7 MB to 58.0 MB.
  - **Item 4.** Enumerating 2,000 tables took 2,007 allocations and now takes 5. The explorer phase allocates 12 MB instead of 288 MB.
  - **Items 5, 6 and 10.**
    - Ingesting a 10k-row storage batch took 328,305 allocations and now takes 241.
    - The retained cache for wide rows fell from 405 MiB to 167 MiB. The budget is 128 MiB of decoded chunks per grid.
    - Locating a line no longer loads rows, and `Grid.LineCells` reads a whole line in one call.
  - **Items 7 and 8.**
    - Grid cells use frame layout. Scrolling has no `intrinsicContentSize` or constraint updates left.
    - Auto-fit resizes the columns in place, and now keeps column order and horizontal scroll.
    - Mallocs per auto-fit fell from 132,811 to 5,288.
  - **Item 9.**
    - `Cls` went from 5 allocations to 0, `String` from 14 to 2, `WithPool` from 20 to 1.
    - Mallocs per scroll step fell from 9,772 to 1,332, and per JSON-pane op from 31,632 to 4,086.
- **Done in bqlang (branch `perf/bqls`, shipped in v1.3.0):**
  - **Item 3.** Disk-cache misses are memoized for 5 s, reads run without a cancellable context, and each pass probes every unresolved table once.
  - **Item 2.** The statement cache covers every live statement, and queued `didChange` bursts are coalesced into one analysis.
  - One edit in a 3,000-statement buffer used to parse and analyze all 3,000 statements, run 5,800 SQLite queries and start 11,600 goroutines. It now parses and analyzes one statement, with no queries and no goroutines.
  - In the bqui editor phase, heap after GC fell from 1,546 MB to 228 MB, and RSS from 4.7 GB to 663 MB.
  - A fix for cached `DECLARE` and temp-table definition spans comes with this work; the larger cache made those spans go stale.
- **Deferred:**
  - Item 2's trimmed-line cache key. It would change about 70 offset computations and conflicts with the linter's use of indentation. The benchmark's whitespace case measures what it would still save, one parse per edit.
  - Item 2's WASM memory bound. Settled in bqlang v1.3.0: the growth came from bqlang's own shared parser options, not from go-googlesql (`6fa11bf`). Confirmed in bqui on the Mac Mini M4 (2026-12-01, `make vm-profile`, one run): RSS levels off at about 504 MB and the heap returns to 92 MB after the editor phases (300 inserts into a 3,000-line document).

**Round 2 (2026-11-28).** The follow-ups below were done on the integration branch `worktree-feat+perf-fixes`. As in round 1, each change went through a plan, an implementation and an independent review, tests that fail without the fix, and deterministic before/after counts from one harness. A final peer review covered the interactions between the changes. The host was busy, so every wall-clock gain is still pending.
- **Results lifetime:**
  - `ResultsPane.Reset` kept the run snapshot, the cell memo kept the last drawn grid after `Show` or `Reset`, and an end-session run from a file stayed in `runFiles`. All three are fixed, and each has a weak-pointer test.
  - The raw first page of a run is no longer kept for the run's lifetime.
- **One cache budget per process.** All grids share 128 MiB of decoded chunks and 32 MiB of rows, with global LRU eviction and per-grid floors. Closing a run (`Run.Close`) releases a grid's share at once.
  - With two open grids the caches hold 156.8 MiB instead of 313.7 MiB; with four, 156.8 MiB instead of 627.4 MiB.
  - Regressing regime: a grid read again after other grids filled the budget reloads its chunks (10 loads instead of 0 in the benchmark).
  - The per-grid count cap rose from 32 to 1024 chunks, so the byte budget is what binds.
- **REST results:**
  - Result pages are fetched as raw JSON (`bq.Client.ResultPageRaw`) and decoded by a streaming decoder that matches `DecodeRows` exactly. One 10k-row page took 1,414,433 allocations and 70.4 MB, and now takes 246,009 and 8.75 MB.
  - Pages are spilled to disk as raw JSON chunks of 1024 rows and decoded on demand through the grid cache. Retained heap for 1M rows fell from 561.5 B/row (535 MiB) to 127.8 MiB after a full read.
  - Warm random scrolling of 200k and 300k rows costs the same as before (237 allocations per viewport). At 500k and 1M rows it costs 13,341 and 19,343, because the budget no longer holds every decoded row.
- **Storage results.** Batches over 16,384 rows are split into chunks. A cache miss on a 100k-row batch allocates 0.37M objects instead of 2.56M. Regressing regime: Select All followed by Copy of such a batch allocates 148% more bytes.
- **objc bridge.** Messages with value arguments go through one allocation-free primitive. It reuses purego's own `syscallX` trampoline with a pooled frame, so no assembly was added.
  - `Msg` and `Send[uint64]` take 0 allocations instead of 1, `Send[float64]` 0 instead of 5, `Send[Size]` 0 instead of 6, and an `NSRange` argument 1 instead of 6. A grid cell takes 5.5 allocations instead of 9.8 while scrolling.
  - VM mallocs per op: scroll-random 1,297 → 616, autofit 5,295 → 2,236, json 4,087 → 2,353, explorer 2,535 → 1,318, copy 139.7k → 119.7k. No phase rose.
  - Only argument and result shapes that the amd64 and arm64 ABIs assign alike take the fast path. A safety valve sends every new path back through purego. It is off by default on both architectures since the polish round (2026-12-03), after `make vm-test` passed on the Mac Mini M4 both ways; `BQUI_OBJC_SAFE=1` turns it on (for an app started from Finder, `launchctl setenv BQUI_OBJC_SAFE 1` and relaunch), and any other value except `0` is ignored with a warning. The `make vm-test` target runs the objc and appkit tests both ways.
  - The new `make test-build` target links every darwin test binary for arm64 and amd64.
- **Grid scrolling.**
  - NSTableView rebuilt a key-view loop for every prepared row, although grid labels can never take focus. Grid rows now use a row-view subclass that overrides the private `_setDefaultKeyViewLoop` with a no-op, so key-view loops per scroll step fell from about 916 to 0.
  - Text-field layouts per cell stay at 1.0, because the row layout moves to the window pass. In the scroll sample, key-view work plus window layout fell from 32.2% to 27.5% of busy main-thread time (indicative).
  - A test fails if AppKit renames the method. The smoke screenshots match the old ones pixel for pixel.
- **Profile harness:**
  - profile.json has deterministic counts per phase, and `make vm-profile` fails when a phase assertion fails.
  - The explorer phase now scrolls all 2,004 rows; it used to end with 2.
  - The editor phase waits for diagnostics of the new document version instead of burning a 15 s timeout.
  - New phases: `editor-typical` (40 statements, about 320 lines), `editor-burst`, and grid phases on Storage results served by an in-process fake Storage Read server (`query-storage`, `scroll-random-storage` and the rest). The fake is wired only in `--profile` runs.
  - The bridge counts relayed frames, bytes and methods, and the page reports its own counters.
- **Editor lag finding (indicative).**
  - The round-1 reading of 586 ms used a bqlang build whose custom methods had been renamed to `bqpls/…`, while bqui still listened for `bqls/…`. A three-way A/B separated the rename from the perf work, with 3 trials per build: module v1.2.0; the rename only; the rename plus `perf/bqls`.
  - With bqui's `f8f8ae9` rename applied, the perf build's worst main-thread lag was 41–49 ms.
  - The relay used at most 0.31% of editor-phase CPU, and at most 4.8 KB was relayed per insert.
  - Today's v1.2.0 build also stalled once for 698 ms, so single maxima on this host are noise.

1. **Every run stays in memory for the whole session.** The field `Shell.recorded` (`map[*app.Run]bool`, `internal/ui/shell_darwin.go`, written in `recordFinished`) is never pruned. It keeps each old run reachable, along with its grid, decoded rows, raw first page and storage chunk cache.
   - An A/B run that changed only the map key, to `snap.ID`, measured heap after GC at 384.7 MB before and 57.9 MB after. RSS went from 814 MB to 461 MB. The workload was one 200k-row query followed by 20 small queries.
   - Fix: key the map by run ID. The smoke suite needs a probe that fails without the fix.
2. **The editor's language server does whole-document work on every change.** With a 3,000-statement buffer, 300 one-character inserts allocated 23 GB. Insert-to-change-report latency was 300–400 ms, at the driver's 100 ms poll resolution. The main thread stayed responsive (lag p99 0.2 ms).
   - The GoogleSQL WASM memory (`googlesqlwasm2go/base.MemoryGrow`) grew to 1.4 GB and can never shrink, which brought RSS to 4.7 GB. bqlang should recycle the module instance once its memory passes a limit.
   - bqlang already caches ASTs and resolved statements by SHA-256 of the exact statement text (`internal/analysis/engine.go`). The user chose to key both caches by a hash of the statement with each line trimmed at both ends, so that indentation and trailing-space edits skip re-analysis.
   - Accepted false cache hits: leading or trailing spaces inside multiline strings and JavaScript UDF bodies.
   - Risk to handle: cached results carry columns (parse errors, semantic tokens, diagnostics). A cache hit after an indentation change must shift those columns by each line's indent delta, or the editor draws them in the wrong place.
   - Debounce analysis of rapid `didChange` bursts.
3. **Catalog misses are retried against SQLite on every pass** (bqlang). On each cache hit, `anyUnresolvedNowCached` calls `catalog.Store.GetTable` for every unresolved table, so each miss falls through to `tryLoadDiskCache`. That means one SQLite query per unresolved table per keystroke, and `modernc.org/sqlite.interruptOnDone` spawns a goroutine per query.
   - In the editor phase, about 55% of CPU went to waking threads for those goroutines (`pthread_cond_signal`).
   - Fix: cache negative lookups in memory, invalidated when the catalog generation changes, and avoid cancellable contexts on hot lookups. This item, not re-analysis, dominated the measured editor cost.
4. **Explorer child lookup is quadratic.** The delegate method `outlineView:child:ofItem:` (`internal/appkit/outline_darwin.go`) calls `Explorer.Children` for every index. Each call copies the parent's whole child list (`Tree.Children`) and filters it.
   - Expanding and filtering the 2,000-table dataset allocated 276 MB in 1.3 s, 93% of the phase. Filter keystrokes took 80 ms at p95.
   - Fix: cache the visible children per parent and rebuild them when the tree or the filter changes. Index `Explorer.Find`, which scans every node.
5. **Storage batches are decoded twice.** The method `SpillStore.Append` (`internal/results/spill.go`) decodes each batch into `[][]any` only to count lines, then discards the rows. Every chunk-cache miss decodes the batch again on the main thread.
   - A 10k-row batch costs 12.9 ms and 328k allocations, of which the IPC read and LZ4 take 0.53 ms. `decimal128.Num.ToString` (through `big.Int`) accounts for 23%.
   - Fix: count lines from Arrow list offsets without materializing rows. Format NUMERIC only for visible cells. Preallocate repeated-field slices (`out := []any{}` in `fieldGetter`, `internal/results/arrow.go`).
6. **The grid chunk cache is bounded by count, not bytes.** The constant `defaultChunkCache = 32` (`internal/results/grid.go`). A decoded 10k-row chunk of the 5-column fixture holds 5.3 MiB, against 383 KiB on the wire. Thirty-two such chunks hold about 170 MiB, and wide tables scale with row width.
   - REST results (`MemoryStore`) hold 565 B and 20 heap objects per row, so the 1M-row REST cap reaches about 540 MB and makes every GC scan slower.
   - Fix: a byte budget for the cache. Consider spilling REST pages the same way Storage batches are spilled.
7. **AutoFit rebuilds every column.** The method `ResultsPane.AutoFit` (`internal/ui/results_darwin.go`) calls `SetColumns` and `Reload`, which recreates every column and cell view. One call costs 91 ms on the main thread, and text measurement is only 9% of that.
   - Fix: reuse `applyColumnWidths`, and sample the grid row by row instead of column by column.
8. **Scrolling triggers AppKit layout work.** In a native `sample` of the main thread during scrolling, `_setDefaultKeyViewLoop` took about 29% of busy time; it runs for every new row view. The constraint engine took about 600 of 2,300 busy samples, because `newGridCell` (`internal/appkit/table_darwin.go`) places each cell's text field with three constraints.
   - Fix: frame-based cell layout. Find why AppKit recalculates the key-view loop, since bqui never enables it.
9. **The objc bridge is 4–7× slower than a raw call** (VM figures; `internal/objc/objc_darwin.go`).

   | Call | ns/op | allocs/op |
   | :--- | ---: | ---: |
   | `purego.SyscallN` (floor) | 59 | 1 |
   | `objc.Msg` | 263 | 5 |
   | `objc.Send[T]` | 410 | 8 |
   | `objc.Send[T]`, function registered once | 200 | 4 |
   | `objc.Cls` | 258 | 5 |
   | `objc.String` | 780 | 14 |
   | `objc.GoString` | 420 | 9 |
   | `objc.WithPool` | 1,100 | 20 |

   - `Send[T]` pays for `purego.RegisterFunc` (reflection) on every call, and `Cls` calls `objc_getClass` with a fresh C string every time.
   - A grid cell costs about 3–4 µs of bridge overhead. That includes the column identifier, converted to a Go string for every cell.
   - Fix: cache classes, constant NSStrings and one registered function per signature. Map column identifiers to indexes once.
   - In the JSON pane, `attributed` costs 13% of the phase, because it builds an NSString, an NSAttributedString and an autorelease pool for every span.
10. **Grid model hot paths.**
    - Copying 20,001 lines spends 43% in `Grid.Cell`, which takes the lock, runs two binary searches and touches the LRU for every column. A row-level cell API would do that once per line.
    - On random scrolling, 35% goes to `Lines`, because `chunkLocked` rebuilds the line prefixes after each eviction although `AppendRows` already counted them. The prefixes should be stored with the chunk.
    - REST decoding (`bq.DecodeRows`) spends 21% in map lookups over the API client's `map[string]any` cells. A streaming decoder of the raw JSON would avoid them.

**Still owed**
- **Releasing bqlang: done.** bqlang v1.3.0 is tagged, and bqui requires it (`0312920`, 2026-11-28). The gate, the darwin tests in the VM, `make vm-smoke` (110 checks) and `make vm-restore` pass on it. What v1.3.0 adds for bqui is listed under "bqlang v1.3.0 integration" below.
- **Editor main-thread lag.** Round 2 did not reproduce the 586 ms reading (see above), but the matrix ran on a busy host. Repeat it on an idle one.
- **Wall-clock A/B on an idle host** for every item of both rounds, with warmed trials: `make vm-profile PROFILE_ONLY=<phases>` before and after. Include `query` in the list, because the other grid phases read its rows, and `query-storage` for the `-storage` phases.
- **Real Apple silicon** (see "Verification still owed"):
  - Run `go test ./internal/objc ./internal/appkit` and `BQUI_OBJC_SAFE=0 go test ./internal/appkit` once. **Done** (2026-12-03): `make vm-test` passed on the Mac Mini M4 with the fast paths and with the valve on, and arm64 builds now take the fast paths by default (`safeMode`, `internal/objc/call_darwin.go`). The gain on arm64 is not measured yet; see "Polish round (2026-12-03)".
  - cell geometry at 2x, where half-point rounding and the prototype text height are unverified;
  - moving a window between 1x and 2x displays.
- **Live BigQuery check** of the raw REST fetch. Partly done: the 2026-11-28 live probes (`TestLiveBigRowPaths`, `TestLiveJobless`, `TestLiveSmallPaths`, `TestLivePreview`) read real results through the Runner's REST and Storage paths. Still owed: `go test -tags 'e2e live' ./internal/e2e -run Tier4`.
- **Measurement gaps (bqlang):**
  - disk-cache misses with a real clock, where each missing table is queried again every 5 s;
  - more than 4,096 distinct missing tables. v1.3.0 no longer clears the miss memo mid-pass (`b4c88e3`); new misses past the limit wait for older ones to expire, with a warning.
- **Pre-existing failure: fixed** in bqlang v1.3.0, which pins the test's clock (`3a89803`).

**Deferred follow-ups**
- **Results: done in the 2026-11-29 round** (branch `rv/results-perf`).
  - Sources. Host figures come from one `benchstat` run over 6 counts (base `7801b06` against `c384934`, which drops fully read records; benchmarks in the chain's `ab/app/zz_ab_test.go`, results in `ab/out4`). VM figures come from one `make vm-profile` run at `c87718a`, before the record drop and the body cap. Bytes are in MiB throughout; no timing is claimed.
  - Storage chunks stay Arrow records in the grid cache, and the grid builds rows in blocks of at most 64 when they are read. Once every block is built, the chunk drops its record and holds only its rows.
    - A cold 48-line viewport on a 10k-row batch costs 3,024 allocations and 1.9 MiB instead of 256,471 and 7.3 MiB.
    - A random miss in a 100k-row batch costs 1,903 allocations instead of 365,727.
    - Batches are no longer split, so a full scan of a 100k-row batch decodes the record once instead of 7 times and allocates 72.8 MiB instead of 179.4 MiB.
    - With 20 fully read batches, random viewports cost what they cost on the base: 554 allocations, 110 MiB of cache, no loads. With 48 batches, which pass the cache budget, they cost 1,821 allocations instead of 154,179.
    - In the VM, `scroll-random-storage` decodes 49 batches instead of 207 and holds all 50 in 67.5 MiB instead of 23 in 126.5 MiB. The `json-storage` phase decodes none instead of 173.
  - REST ingest counts lines from the JSON (`RowDecoder.LineCounts`): one 10k-row page costs 274 allocations and 4.5 MiB instead of 246,640 and 10.3 MiB.
  - The fake backend serves raw pages: 22 allocations and 4.6 MiB per 10k-row page instead of 834,136 and 77.5 MiB. The VM `query` phase allocates 0.30 million objects and 151 MiB instead of 21.9 million and 1,727 MiB.
  - The `jobs.query` first page stays raw, and only an inline result decodes it: 26,360 allocations and 2.0 MiB for 1,000 nested rows instead of 151,370 and 8.1 MiB.
  - The fakes format NUMERIC alike, and the parity test compares every line. The decode counter covers record decodes, and profiles report `chunk_loads`.
  - Every BigQuery REST response body is capped at 128 MiB (`bq.MaxResponseBytes`), through the transport the generated service and the raw requests share: result and tabledata pages, `jobs.query` answers, polls and the metadata calls. A larger body fails with an error that names the limit and points to Export or the Storage Read API; nothing is cut. A `jobs.query` answer that names a job leaves its rows to the destination table instead when Storage is on. Error bodies are cut at 1 MiB.
  - Regimes that still cost more:
    - The first read of a block costs about 25 allocations per row. That cost moved from the first decode of the batch to the first time the block is shown. Random viewports over blocks not yet built cost 2,539 allocations and 63.7 KiB instead of 553 and 20.1 KiB, though the base paid for those rows in its warm-up decode.
    - The big-row probe (at `c384934`) caches the base's bytes plus 48 bytes of block table for every shape. Its peak heap rises 4% for the Storage `wide_sparse` timeline (254 to 265 MiB) and falls for the other nine. Peak heap depends on GC timing, so one run does not settle it.
    - A Storage run no longer fails on an unused first page that does not fit the schema.
  - Pending: wall-clock time. CPU pressure (`some avg10`) was between 5 and 15 during the A/B. Measure on an idle host, base `7801b06` against the tip: `make vm-profile PROFILE_ONLY=query,query-storage,scroll-seq-storage,scroll-random-storage,autofit-storage,copy-storage,json-storage`, then the same for `query,scroll-seq,scroll-random,autofit,copy,json`.
  - Still open: decoding off the UI thread (revisit if `scroll-random-storage` op p95 stays above 16 ms) and raw polls in `waitForResults`.
- **objc:**
  - Fast paths for float arguments: no hot call site was measured.
  - Own callback trampolines. Callbacks still cost 1 to 3 allocations each through reflection, and the work needs arm64 assembly that cannot run here.
  - A typed `Send` for ID arguments, boxing-free `Table.SelectedRows`, and cached outline `textCell` fonts.
- **Grid:** `NSTextField` layout and drawing still take about 18% of busy main-thread time while scrolling. A cell-based control was tried and rejected: no pixel or accessibility parity.
- **VM targets:** none has a timeout, so a hung app holds the shared VM lock until someone kills it (see "Polish round (2026-12-03)" for a WindowServer check that would catch a wedged guest). Since 2026-12-03, `make vm-test` holds the lock of the Mini and of every `VM_SLOTS` guest on it, so another worktree's smoke or tests no longer share the pasteboard and the CPU with it.
- **Editor:** every change report sends the full document text to Go, about 240 KB per insert at 3,000 statements. **Done** (2026-12-03, polish round): the page reports deltas checked by a checksum, with a full-text resync on a mismatch. The profile A/B is still owed.
- **Editor focus after a switch:** `EditorPane.Focus` makes the web view first responder at once and asks the page to focus Monaco through the bridge. After a document switch the page handled that request late and took the focus back from a view focused in between. **Done** (2026-12-03, polish round): the page keeps a focus moved during the switch, and the `editor-focus-switch` smoke check covers ⌘1 to ⌘9, New Query and Edit ▸ Find. File ▸ Open and Go to Definition have no check yet.
- **Workbook listing bound:** `store.Library.Queries` read a whole workbook folder with `os.ReadDir`, without a limit, on the main thread. **Done** (2026-12-03, polish round): 5,000 entries per folder and 20,000 in the tree, with a note at the cap, and a listing cache that menu validation reads instead of the folder.
- **bqlang** (v1.3.0 ships three of these; none is re-measured in bqui yet):
  - Cache DocumentSymbols per statement; it is 54% of editor CPU after the fixes. v1.3.0 computes the outline only for changed statements.
  - Compute document cost once per snapshot.
  - Remove the double scan per change. v1.3.0 splits statements with the document's own tokens when there is no Jinja and no comment.
  - Stop `catalogGen` from invalidating every statement. v1.3.0 re-analyzes only the statements that read the updated table.
  - Make `SuggestTableName` cheaper.
  - Update semantic tokens and diagnostics incrementally.
  - Publish only changed cost and diagnostics; both are O(statements) per keystroke.

### User feedback (polish backlog, 2026-11-27)

These come from a user's hands-on testing. Each item must be discussed and agreed before any implementation starts, including the defects: the scope, the approach and whether to do it at all are still open. The causes noted below are guesses to check, not decisions.

**Defects**
- **Editor, completion duplicates the typed prefix:** the user types part of a word and accepts a suggestion with Tab or Enter. The full word is then inserted after the typed text instead of replacing it, so `SEL` becomes `SELSELECT`.
  - It is intermittent: sometimes the completion replaces the prefix correctly.
  - The likely cause is the replace range: either bqls sends a `textEdit` range that doesn't cover the prefix, or Monaco's word range doesn't match it. A stale document version on the bqls side would also explain the intermittency.
  - A smoke check should type a prefix, accept the suggestion and compare the line text.
  - **Fixed** with bqlang v1.3.0, which gives every completion item a `textEdit` covering the typed word (`bc7d02b`); Monaco 0.57's client applies it. The smoke check `editor-completion-replaces-prefix` types `SEL`, accepts `SELECT` and compares the line (`d5c4fdf`).
- **JSON view, long lines don't expand:** a very long line is cut off instead of widening the view or wrapping. **Fixed** (`a6428a6`, `9cb42be`, `9af2824`): the column widens to the lines it shows and scrolls sideways, and a line over 4,096 characters ends in "… N more characters" (see "JSON view round (2026-11-30)").
- **Editor, stale schema in hover:** after a table's schema changes, the bqls hover still shows the old schema. The app needs a way to refresh the cached metadata, per table and for the whole catalog. bqlang v1.3.0 provides the commands, `bqpls.refreshTable` and `bqpls.refreshCatalog`; bqui still needs the UI (see "bqlang v1.3.0 integration"). **Done** (`6a047a4`): the explorer's Refresh Metadata on a table, and View ▸ Refresh All Table Metadata.

**Requests**
- **Inspector, copy the table name:** done. A copy button, grouped with the actions at the trailing end of the name's row, copies the object's full ID (a job's ID for jobs). The header also gained Query and Insert Reference actions, replacing the editor insert that double-clicking a table used to do. They are icon buttons at the trailing end of the name's row and are named in their tooltips: a magnifying glass for Query, and for Insert Reference a mirrored `text.insert` symbol, whose arrow points left, toward the editor. All three icons highlight on hover (a soft rounded fill and the accent color) to show they are clickable.
- **Results, copy or export the output:** add a button to copy or export the results. **Done** (see "Results copy and export (2026-11-30)").
- **Editor, expose Monaco configuration:** give access to editor settings, keymaps and snippets, in the style of VS Code. **Done:** editor settings through `[ui.editor]`, keymaps through `keybindings.json` (`c8aa044`, see `docs/keybindings.md`) and snippets (below).
  - User-defined snippets matter most: users write their own in VS Code's snippet format (prefix, body with `$1`/`${2:default}` placeholders, description), and they appear in completion. **Done** (`8378d36`): see "bqlang v1.3.0 integration".
- **Editor, lint severity:** let the user choose the diagnostic level, for example off, basic or restricted. Done: `[lint.severity]` in `.bqlang/config.toml`.

**Working well**
- Session restore: after a macOS restart, the app reopened in the last session.
- VS Code-style multi-cursor shortcuts.

### User feedback (polish backlog, 2026-11-28)

A second round of hands-on testing in the QEMU VM, on master `02bf76e`. As with the 2026-11-27 list, each item needs to be discussed and agreed before work starts. Notes in parentheses are guesses or facts checked while writing them down, not decisions.

**Status (2026-11-28, end of day):** most of this round is done and merged in master `f4aaeea`. It was built by three plan, implement and review chains, and every commit passed the gate. At each branch tip, `make vm-test`, `make vm-smoke` (157 checks at the end) and `make vm-restore` passed in the VM.

- **Done:**
  - **Run errors:** titled by BigQuery's reason ("Syntax error", "Permission denied", "Not found" and others), with the server's message (`2fd4272`, `bd2cc86`). Error bodies are read up to 1 MiB (`4a15c85`).
  - **Error placement:** the error is mapped from the SQL that ran to the file, underlined, listed in the note under the editor, and follows edits (`c3415d5`, `2b54467`). Permission-denied and not-found errors also underline the object they name.
  - **Undo:** Edit ▸ Undo and Redo reach Monaco when the editor has focus in the key window, while Settings fields and prompts keep native undo (`76c445f`). Reopening the open query keeps its undo history (`a02b8d0`, `0820675`). Keyboard ⌘Z already worked in the VM, so the earlier report probably came from the menu, the reopen or the VM's key forwarding.
  - **Tables without columns:** Preview shows a neutral note, the Schema tab opens and says the table has no columns, and Export says there is nothing to export (`b13b591`, `4bddbb8`).
  - **Column widths:** Results, Preview, History, Runs and the schema fit their columns automatically, with bounded measuring, and Preview refits as rows stream in (`d9977ad`, `805b71d`, `13be3f5`). A column resized by hand keeps its width until the next query or Reset Layout (`ea780aa`, `2217500`).
  - **Statement highlight** for Run Statement at Cursor (`28ca180`).
  - **Disabled commands:** Run and Run Statement at Cursor are off while a query runs, Stop while none runs, and Format on a syntax error or a job document. A run request during a run says so in the status line (`9b30631`). The job tabs are off without a job (`4c6d1ac`).
  - **Inspector icon buttons** are neutral, with a fill on hover (`17bb88f`).
  - **Workbooks tree:** the open query keeps the tree's normal selection and gets it back when focus leaves the tree; a row the user picks stays selected while the tree has focus (`25803f7`).
  - **Copy Contents** in the query menu (`17ea0df`).
  - **History:** This Mac is gone and ⌘Y is View ▸ History (`90930c1`). Job ID is the second column and User the last (`0d8522b`). Job SQL in the inspector is highlighted, capped at 64 KiB and prepared off the main thread (`acd4dbd`, `f4aaeea`).
- **Open from this round:**
  - The inspector's other lists (Details, the value inspector, Job information, Execution details) still have fixed widths. **Done** (inspector round, 2026-11-29): see "Inspector round" below.
  - Detecting a column resized with a real mouse drag is untested; check it on hardware.
  - The results box's "Line L, column C in the editor" hint gives the position at the run's start, not after later edits. **Done** (cosmetics round).
  - The permission-denied and not-found message formats were written from memory, not checked against live BigQuery; an unknown format is shown without an underline.
  - ~~The generated API client still reads error bodies of `getQueryResults`, `jobs.get` and metadata calls without a limit.~~ Fixed: `bq.boundedTransport` bounds every BigQuery REST response, the generated client's included, and cuts error bodies at 1 MiB (`internal/bq/bound.go`).
  - ~~Each main-menu rebuild leaks its command targets, as the older menu targets already did.~~ Fixed by step 1 of [multiple-windows.md](multiple-windows.md): menu items own their targets, and the smoke check `menu-release` rebuilds the main menu 50 times.
  - Edit ▸ Undo and Redo are always enabled, and undo does not survive switching queries.

**Step 4 (2026-11-29):** done and merged in master `e7451a1` by three more chains, each planned, built and reviewed, with every commit gated. At each branch tip, `make vm-test`, `make vm-smoke` (194 checks at the end) and `make vm-restore` passed in the VM.

- **Done:**
  - **Runs in History:** Runs is History's first scope, followed by My jobs and Project jobs. It keeps the old tab's columns and menu, follows the open query, and shows its count as "Runs (N)", or "Runs (200+)" when the list is cut. Its search runs in the database, debounced and cancelled per keystroke. A layout saved on the old Runs tab reopens there (`746cc74`, `0b6c865`).
  - **Run Again:** a button in the job's inspector header.
    - It runs the open query when its text matches the job's SQL after trimming whitespace at both ends. Otherwise it opens the first matching library query, or creates a "New run of <job id>" workbook, and attributes the run to that query (`6bc01a5`, `716580d`).
    - The library search is bounded: 20,000 entries, 128 MiB read in all, 10 s, and 16 MiB per file.
    - Opening another query while it searches stops it. It respects the running-query guard, which the Runs menu's Run Again had skipped (`e0d7d15`).
  - **Status bar:** it spans the window's full width, as the user chose (`7dabcc1`, `e1f0b3d`, `3016c2e`).
    - It holds app messages, which expire after 10 s for information and 30 s for warnings, and the cost estimate, so the editor gets back the strip it used. It also shows the billing project and location; clicking the project opens the project menu, capped at 200 projects (`fe48005`).
    - App errors keep the results banner, as the user chose, with a short marker in the bar.
  - **Keyboard shortcuts:** one keymap serves menus, tooltips and the editor. The main window gets each key before WebKit (`87dc48d`, `af97358`).
    - ⌘T and ⌘N create a query, ⌘S flushes and saves, ⌘I inserts the selected object's reference, and ⌘C on an explorer item copies its SQL reference (`0bb180e`, `933e82a`).
    - In the editor, ⌘. now stops a run rather than opening Quick Fix; it still cancels editing in a text field.
    - The defaults and the command list are in `docs/keybindings.md`.
  - **`keybindings.json`:** read from next to the user's `bqlang/config.toml` on activation, in VS Code's format (`c8aa044`, `d4e01e8`, `9475b66`).
    - It supports `-command` removals and a small `when` subset (`&&` and `!` over six focus keys).
    - Bounds: 1 MiB per file and 1,000 entries, with warnings in the status bar.
- **Open from step 4:**
  - Decision for the user: a binding to an editor command, such as getting Monaco's ⌘I completion back, removes bqui's default on that key everywhere, as documented. The alternative keeps the default outside the editor.
  - Run Again in the Runs menu runs the SQL in the open query, while the inspector button looks for the job's query.
  - Run Again and the billing pick have no menu item, so they have no shortcut.
  - The History scope is not saved across relaunches.
  - Writing a new query's 16 MiB of SQL for Run Again still happens on the main thread.
  - Status bar messages are not announced to VoiceOver, there is no message history, and long messages were cut at the end rather than in the middle (**done** in the cosmetics round).
  - Not yet checked:
    - key ordering and Shift with punctuation on real hardware, which the VM's Dvorak layout cannot cover;
    - non-Latin keyboard layouts;
    - full-screen layout.

**Feature round (2026-11-29):** four items that did not wait on other branches, built by four chains, each planned, built and reviewed, with every commit gated. On the merged tip, `make vm-test`, `make vm-smoke` (203 checks) and `make vm-restore` passed in the VM. The user has not yet confirmed the choices listed below; each one changes in one place.

- **Done:**
  - **Snapshots of a query:** a Snapshots submenu in the query menu lists earlier versions, labelled like `Today 14:05 · Run · SELECT … (12 lines)`. Choosing one replaces the editor text as one undoable edit (`3a306e3`..`ae95d0f`).
    - Taken after a successful editor run (Run, Run Statement at Cursor, a selection, Run Again) from the text the run started with, and after an explicit File ▸ Save, never after autosave. Identical text is skipped by a SHA-256 check.
    - `[ui.snapshots] keep`, 0–100, default 20; 0 stops new snapshots. Lowering it hides the extra snapshots at once and deletes them at that query's next snapshot. The `[ui]` keys are now listed in `docs/settings.md` (`ef39ce7`).
    - Bounds: 1 MiB per snapshot, 16 MiB per query, and 128 MiB or 10,000 rows in all, evicting the oldest. The menu reads metadata only, at most 100 rows, within 250 ms.
    - Rename, move and Move to Trash keep a query's snapshots; Duplicate starts with none.
    - The query menu no longer leaks its submenu targets on every right-click (`84ddb10`).
  - **JSON view, the row in the inspector:** selecting a JSON-view row shows it in the inspector as JSON indented by 2 spaces, in the JSON view's colours, in a read-only wrapping text view (`521bbf2`..`85a390d`).
    - The row follows the bottom tab both ways, so Results shows the table and JSON shows the JSON, unless a newer result replaced the row's.
    - Text is capped at 64 KiB with a note naming the row's size, and built off the main thread: one build at a time, the newest selection wins.
  - **XLSX export writer:** a new `internal/export` format with no new dependency, streamed through `archive/zip` with inline strings, and wired into `Runner.Export` (`eab3278`..`7cbbbe3`). The menu entries are not added yet.
    - Nested data is flattened as in CSV. Values Excel cannot hold exactly become text one by one: integers past 15 digits, dates before 1900-03-01. Times keep whole milliseconds, and TIMESTAMP is UTC, shown with " UTC" in the number format.
    - At 1,048,576 rows or 4 GiB of sheet data, the sheet ends at a whole row, the file stays valid, and `ExportProgress.Truncated` reports it. More than 16,384 columns fails before writing. Cells over 32,767 characters are cut with "…", and characters XML forbids become U+FFFD.
    - Checked by parsing every part in tests and, with `BQUI_LIBREOFFICE=1`, by a LibreOffice round trip.
  - **Number formats and chart math:** two pure packages with no GUI yet (`c50d0f3`..`e550398`).
    - `internal/numfmt` formats numbers, percent, currency, bytes (IEC or SI), SI prefixes and durations with exact decimal rounding, half away from zero. INT64 never goes through float64. A short text form, such as `bytes iec decimals=1`, parses and prints. The grid hookup points, `results.CheckFormat` and `results.FormatNumber`, are ready.
    - `internal/chart` has linear, elapsed-time, calendar and time-of-day axes, with nice 1-2-5 ticks, daylight-saving-safe steps and 24-hour labels. It also downsamples lines by keeping each pixel column's first, last, lowest and highest point, capped at 1,048,576 points, and thins category labels.
- **Open from this round:**
  - Choices for the user to confirm. XLSX: text for values Excel can't hold exactly, millisecond times, the " UTC" marker, text for dates before 1900-03-01, empty cells for NULL, keeping a cut file, U+FFFD. Snapshots: the triggers above and the lowering rule. JSON row: the 64 KiB cap, following the tab both ways, the text view, the note's place, the fixed 11 pt font. Charts: 1-2-5 ticks, rounding half away from zero, unsigned zero, no LTTB, Sunday weeks, DATE, DATETIME and TIME in UTC.
  - XLSX menu entries (Export Results, Export Table). Opening the files in Excel and Numbers on hardware. Open in Excel and showing `Truncated` are done: see "Open in Excel (2026-12-01)".
  - The plan timeline, and moving the remaining byte and count formatters (`app.Bytes`, `store.FormatBytes`, compose's `humanBytes`) onto `numfmt`. Column formats in the grid and the Chart tab are done.
  - Snapshots: a long write holding the single SQLite connection can push the menu read past 250 ms (writes measured at 2–37 ms). The fix is a read-only pool in `store.DB`. A run keeps up to 16 MiB of its start text until it ends.
  - JSON row: clicking the already-selected row again does nothing, which needs `table_darwin.go` (unblocked: zoom is merged). **Done** (`1ae032e`, `bba3169`, see "JSON view round (2026-11-30)"). The main-thread cost of colouring 64 KiB is unmeasured. Copy Row as JSON now stops at the 32 MiB copy cap (see "Results copy and export (2026-11-30)").

**Zoom merge (2026-11-29):** the zoom branch (`worktree-feat+zoom`, 12 commits on `716580d`) is merged on top of the feature round (`b341905`). On the merged tip, `make vm-test`, `make vm-smoke` (219 checks) and `make vm-restore` (36 checks) passed in the VM.

- **Done:**
  - **Zoom the focused pane:** View ▸ Zoom In, Zoom Out and Actual Size, and ⌘-scroll, change the font size of the focused pane only. The editor, the results (grid and JSON view together) and the table preview keep separate levels, 8–32 pt. History, the explorer and the other tables stay at the theme size, so each table now has its own font (`4d2d5ab`..`673b45b`).
    - The levels are part of the saved layout, survive a relaunch, and return to Actual Size on a layout reset.
    - Trackpad pinch stays with the execution graph.
  - **Execution graph minimap:** the graph still opens at 100%; see the graph tab above.
  - **Zoom in the keymap:** the zoom items are the commands `bqui.zoomIn`, `bqui.zoomOut` and `bqui.actualSize`, with the defaults ⌘+, ⌘= and ⇧⌘+ (the way ⌘+ arrives on US and Dvorak layouts), ⌘- and ⌘0, so `keybindings.json` can rebind them (`966f5a5`).
- **Open:**
  - A check on a real trackpad: the editor's ⌘-scroll does not filter inertia, since the page sees no scroll phase.

**Cosmetics round (2026-11-29):** small fixes the user picked from the open items, on `worktree-feat+cosmetics` (one commit each, every commit gated).

- **Done:**
  - **Inspector toggle text:** the toolbar's inspector toggle drew "Hide Inspector" over its icon. The status bar's `RootViewController` forwarded toolbar validation to the split view controller, which titles validated items as it does menu items, and a toolbar item draws its title inside the button. The forward now keeps a toolbar item's title; a VM test compares the titles with the ones AppKit gives without the root controller.
  - **Job info:** the bottom tab is now "Job info". The labels live in one list, and the narrow-pane fit counts the tab bar's border and dividers, which it used to leave out.
  - **Row column:** the results grid and the JSON view fit their Row column to the wider of its title and the widest row number (rows read, or the known total), at the pane's font size.
  - **Collapse All** ends every explorer context menu and saves the folded tree.
  - **Reset Interface to Defaults…** moved from View to the bqui menu (command ID `bqui.resetLayout` unchanged). It resets the window size, panes, zoom levels, column widths and tree expansion, and keeps the open query's view state, the results shown and the inspector's object and tab (`State.ResetInterface`). The launch-time recovery still resets everything.
  - **Run error hint:** the results banner's "Line L, column C in the editor" follows the underline when edits move it.
  - **Preview timeout:** titled "The view's query took more than 10 seconds", with the number taken from `PreviewQueryTimeout`.
  - **Status bar:** long messages are cut in the middle.
  - Smoke checks `reset-keeps-inspector`, `reset-keeps-results` and `explorer-collapse-all`.
- **Open:**
  - Whether View should keep a Reset entry next to the bqui menu's.
  - Reset for each window once multiple windows merge.

**Icons (2026-11-29):** menus, job states and the app itself had placeholder icons or none. Built on master `72e9aaa` in `worktree-feat+icons`, where `make vm-test`, `make vm-smoke` (221 checks) and `make vm-restore` (36 checks) passed in the VM, then rebased onto `61f494f` with the document tables round, whose gates cover both.

- **Done:**
  - **Menu symbols:** every command in the main menu and the context menus shows an SF Symbol, the same one wherever an action recurs (`27d5cb1`, `83cc1d5`). Lists of names (themes, projects, export formats, snapshots, move targets) stay plain.
    - The test `TestSymbolsResolve` checks every symbol name in `internal/ui` against macOS, so a typo fails `make vm-test`. The `menu-symbols` smoke check fails on any main-menu item without an image (`5bdf36f`).
  - **Job states:** History's scopes show the Job History tree's symbols instead of the glyphs ✓ ✕ … ◷, with the error or the state as a tooltip. A run that is reading its results gets its own symbol (`c26c160`, `e728bf5`).
  - **App icon:** `bqui.app` ships `AppIcon.icns` (`267f944`). The artwork is the "Run" concept: SQL over a results grid with a teal run button, chosen from three rounds of concepts. A simplified version fills the 16 and 32 pt slots.
    - Only the three Retina slots ship (32, 64 and 1024 px, 104 KiB). macOS scales the closest image for other sizes, including on a 1x external display.
    - The SVG sources live in `tools/bundle/appicon`. The target `make app-icon` renders them with `rsvg-convert` and recompresses them losslessly with `zopflipng`, and the bundle tests fail when an SVG changes without a re-render.
- **Open:**
  - A look at the menus on screen. The checks prove every item has an image, not how the images read.
  - The tinted and clear icon styles of macOS 26 need an Icon Composer file compiled by Xcode. macOS derives them from the `.icns`; check how that looks on hardware.

**Document tables (2026-11-29):** the Workbooks tree lists the tables of the query in the editor, from `bqpls/documentTables` (since bqlang v1.7.0, always with `omitColumns`). Built on the icon round, on master `61f494f` with bqlang v1.8.0. On the tip, `make vm-test`, `make vm-smoke` (233 checks) and `make vm-restore` (38 checks) passed in the VM.

- **Decided (2026-11-29):**
  - A table that is both read and written (an UPDATE, DELETE or MERGE target) is listed in both groups, and each tooltip names the other role.
  - The groups update live: 250 ms after bqpls publishes diagnostics for the shown document, one request in flight, cancelled when another query opens.
  - Open SQL, Save to Workbook and Copy SQL moved into History's job menu before the node was removed.
  - Destination Tables lists only tables the SQL writes, never the last run's temporary result table.
- **Done:**
  - `editor.Bridge.DocumentTables`, and `app.DocTablesLoader`: the URI comes from the diagnostics, so bqui never guesses how the page spelled it. Debounce, single flight with one follow-up, cancel on switch, and a 32-entry URI memory.
  - `app.DocTablesOf` and `app.DocTableGroups`: per-role merge, kinds from the cached metadata, then the explorer's listing, then table; stable keys; names without a project under "Unresolved"; templated names counted in a note; the filter; and a note at bqpls' 256-entry cap.
  - The rows use the explorer's menu (`Shell.objectMenu`) plus Show in Explorer; selection inspects; ⌘C copies the SQL reference. A group reloads only when its rows changed, so typing keeps selection, scroll and folds. Folded groups are saved (`collapsedTableGroups`); folded projects and datasets are kept in memory, at most 256.
  - Smoke checks `tables-*` (roles with the CTE as control, inspector, menu parity, live edit, switch, unfolding a group whose rows changed while folded, syntax error, filter, the 256/257 cut, Reset Layout) and `jobs-history-menu`; restore checks `restore-tables-collapsed` and `restore-tables-groups`.
- **Open:**
  - Models and routines are not listed: `bqpls/documentTables` returns tables only.
  - The selection returns to the open query when the tree loses focus (the existing rule); the inspector keeps the table.
  - If bqpls stopped pushing diagnostics, the groups would stay at "Analyzing…" until Refresh.
  - Review notes left as they are (2026-11-29), each small:
    - ~~Nothing calls `DocTablesLoader.Close` yet.~~ Fixed: closing the window's Workbooks table groups closes its loader (`internal/ui/doctables_darwin.go`).
    - A switch cancels the request on the client only; no `$/cancelRequest` reaches bqpls. Each request reads the cache only, so the cost is small.
    - A debounce timer that has fired but not yet run on the main thread can clear the stop handle of the timer that replaced it: one extra fetch, no wrong result. A per-trigger sequence number fixes it.
    - The note on templated names counts distinct names per role, so two different templates that bqpls names alike count once.
    - Refresh on a group header does nothing while the loader waits for the first diagnostics, without saying so.
    - A table's kind (table, view) comes from the explorer's listing at each reload, so its icon stays Table until the next diagnostics when the listing arrives later.
    - The package `internal/app` imports `internal/editor` for `SamePath`, `URIPath`, `ErrNotOpen` and `ErrClosed`, so the core depends on the I/O package. Move those helpers into `app`, or pass in an `isNotOpen(error) bool`.
    - No test covers temp tables (`CREATE TEMP TABLE tmp AS SELECT 1; SELECT * FROM tmp` must list no `tmp`), and `tables-syntax` checks recovery by reopening another query rather than fixing the same one.
    - Show in Explorer on a shard row narrower than the explorer's group (`events_2024*` against `events_`) ends in a "not found" status.

**Defects**
- **Errors from a run:** the local parser shows its diagnostic in a note below the editor, but a failed run shows only a red box saying "Something went wrong". **Done** (see the status above).
  - A syntax error from BigQuery should say "Syntax error" and keep the server's message. The other error kinds need better titles too.
  - In the user's tests, the note box below the editor never appeared for a failed run. Reproduce it and find out why.
  - For permission denied, find the object the error names and underline its reference in the editor in red.
- **Undo did not work reliably.** It may be the VM's keyboard forwarding; reproduce it there first, then on real hardware. **Done** (see the status above).
- **Preview of an empty table without a schema:** `bigquery-public-data.america_health_rankings.america_health_rankings` shows 0 rows in Details, its Schema tab can't be clicked, and Preview shows "Something went wrong: table has no schema". **Done** (see the status above).
  - (Checked 2026-11-28: the API returns `type: TABLE`, `numRows: 0`, `numBytes: 0` and no `schema` field, so the table really has no columns.)
  - Preview should not treat this as an error. Show a neutral note, not red, saying that the table is empty and has no schema.
- **Preview column widths** are not fitted to the content the way the query results grid's columns are. **Done** (see the status above).

**Requests**
- **Inspector buttons:** in the current theme, the table panel's buttons are blue. Make them look like the other buttons, with a small effect that shows they can be clicked. **Done** (see the status above).
- **Disabled toolbar actions:** disable Stop when no query is running, and Format when the query has a syntax error, in the same way that Run is disabled while a query runs. **Done** (see the status above).
- **No Run for templated SQL:** bqui does not render Jinja, so a query with `{{ }}`, `{% %}` or `{# #}` reaches BigQuery unrendered and fails with a syntax error. While the open query contains a template, disable Run and Run Statement at Cursor, and explain why in the button's tooltip and in a note below the editor.
  - (The formatter, linter and bqpls already handle templates through placeholder projections; only running needs a render step, which is out of scope for now.)
  - Still to decide: whether template detection comes from bqpls (its scanner already finds the constructs) or from a local check, and whether Run Statement at Cursor stays enabled for a statement with no template in a templated file.
- **Zoom the editor and the grids** (requested 2026-11-29): View › Zoom In, Zoom Out and Actual Size (⌘+, ⌘−, ⌘0), plus ⌘-scroll over the editor or a grid.
  - Editor: send a new `fontSize` to Monaco, the same path the theme's `Fonts.EditorSize` uses today. Monaco's `mouseWheelZoom` option gives ⌘-scroll; WKWebView page zoom stays off, since it scales the whole view and breaks Monaco's measurements.
  - Grids (results, preview, JSON): call `appkit.SetGridFontSize` with the theme size times the zoom factor; `checkFontSize` and the column-fit cache already follow live changes. ⌘-scroll needs a `scrollWheel:` override that checks the Command modifier and passes plain scrolling through.
  - ⌘+, ⌘− and ⌘0 act on the focused pane only; the editor and the grids keep separate zoom levels (decided 2026-11-29).
  - Clamp the size to a range (proposed 8–32 pt).
  - Save and restore the sizes: each zoom level is part of the GUI state, so it survives a relaunch, and a layout reset returns them to Actual Size (decided 2026-11-29). Cover it in the `make vm-restore` end-to-end test.
  - Auto-fit columns again after a zoom, but keep the widths of columns the user sized by hand, scaled by the same factor.
  - Still to decide: whether a trackpad pinch zooms too.
  - The rest of the interface (sidebar, trees, History, inspector, labels) uses fixed font sizes in `internal/appkit` and stays out of scope; zooming it needs one scale factor shared by every font constructor and a way to update views that already exist.
- **Format result columns** (requested 2026-11-29; done 2026-11-30 on branch `rv/columns`): right-clicking a column title in the results grid or the table preview opens a menu with Format ›, Align › and Reset Column.
  - Format › starts with Default (the raw value) and lists one fixed form per format. Examples are en-US; the Mac's region settings change the separators and the currency layout:
    - **Data Size:** a byte count in binary units with at most two decimals, trailing zeros dropped, `1572864` → `1.5 MiB`, `512` → `512 B`.
    - **Currency:** two decimals and the symbol of `[ui.usage] currency_symbol` (default `$`), which the menu item names, `Currency ($)`: `1234.5` → `$1,234.50`; with `R$`, `R$1,234.50` (`R$ 1.234,50` on a Brazilian Mac). Until 2026-12-02 the symbol was a fixed `R$`.
    - **Quantity:** rounded to an integer with separators, `1234.56` → `1,235`.
    - **Percentage:** times 100 with at most two decimals, `0.125` → `12.5%`.
    - **Compact (SI):** three significant digits and an SI prefix, `1234567` → `1.23M`.
    - **Number:** two decimals with separators, `1234.5678` → `1,234.57`.
    - **Ratio (2), Ratio (3), Ratio (4):** that many decimals without separators, `0.123456` → `0.12`, `0.123`, `0.1235` (FLOAT64, NUMERIC and BIGNUMERIC). Ratio (3) was "Round Ratio" until 2026-12-02 and keeps its saved name, `ratio`.
    - **Ratio (Full):** every digit without separators: a FLOAT64's shortest round-trip form and a decimal's exact digits, without trailing zeros, `0.1234567` → `0.1234567`.
    - **Yes/No:** BOOL, and INT64 0 and 1.
    - **Local Time:** a TIMESTAMP in the Mac's time zone with the zone's abbreviation, `2024-01-02 00:04:05 UTC` → `2024-01-01 21:04:05 -03`; the fraction shows only when it is not zero. Replaced on 2026-12-03 by Format › Time Zone › Local (Mac); see "Date and time formats (2026-12-03)".
    - **Duration (from ms):** milliseconds as units, `3723000` → `1h 02m 03s`.
  - Each fixed form is one entry of the format table in `internal/colstyle/style.go`. Formats that do not suit the column's type are disabled. A value a format cannot show (NULL, NaN, a 2 in a Yes/No column, a number past `numfmt`'s bounds) shows its raw text.
  - Separators and the currency layout come from `NSLocale` and `NSNumberFormatter` (`appkit.NumberLocale`) and follow changes to the region settings while bqui runs. The package `numfmt` takes them as a `Locale`, and its `Format` keeps en-US for the charts.
  - Local Time used the Mac's time zone and followed changes to it while bqui ran; Time Zone › Local (Mac) does the same.
  - Known gaps against the Mac's own formatting: Arabic locales get Latin digits with Arabic separators; locales that group only from five digits (es_ES, pl, pt_PT) still write `1.234`; and the percent sign is never spaced (`12,5%`, where fr_FR writes `12,5 %`).
  - Align › offers Automatic (numbers right, the rest left), Left, Center and Right, for the cells and the title together.
  - Reset Column clears the column's format and alignment, and later its background.
  - Formats are for display only. Copies, exports and the inspector keep the raw value (decided 2026-11-29).
  - Styles are remembered per query file and column name, and per table for previews, across runs and relaunches (`column_styles`, migrations 22–23, after the charts' 19–21). Results opened from History keep them only while shown, until History jobs know their query file. Reset Interface to Defaults clears them.
  - Bounds: 256 styled columns per query (setting another drops the oldest), 16 KiB per saved record, 2,000 records (least recently used evicted), records unused for 180 days deleted at launch, and 16 pending writes (past that the status bar says the style was not saved; it still applies). Locale separators are capped at 8 bytes and patterns at 64.
  - The user accepted these fixed forms, saving preview styles per table and Reset Interface clearing styles (plan D1, D4, D5; 2026-11-30). Each per-format option (decimals, units, currency) becomes an optional field of the saved spec, so adding a submenu needs no migration.
  - Maybe later: Copy Formatted and Export Formatted, which would copy or export the text the grid shows.
  - Timing: allocations per formatted cell are 13–39 for the numeric formats (`go test -bench FormatterText ./internal/colstyle`). In the test VM a 48-line, 12-column viewport with every column formatted drew in 1.12× the raw time. Wall-clock numbers on Apple silicon are still owed: `go test -run x -bench Formatter -count 10 ./internal/colstyle` on a pinned idle P-core.
- **Background colour scales for result columns** (requested 2026-11-29; done 2026-11-30 on branch `rv/columns`): the column-title menu gains Background ›, with None and two scales for numeric columns, array leaves included. Both colour cells on the theme's green–yellow–red stops:
- **Rename "Reference Tables" to "Referenced Tables"** (requested 2026-11-29): **Done** (2026-12-02). The Workbooks panel's group of tables the open query reads. The label is in `internal/app/doctables.go:275`; the tests and smoke checks that match it (`internal/app/doctables_test.go`, `internal/ui/doctables_darwin_test.go`, `internal/smoke/doctables_darwin.go`) and the roadmap's own mentions change with it.
- **More space between settings** (requested 2026-11-29): **Done** (2026-12-02), 16 pt between rows. The Settings window's rows sit too close together. The gap between rows is the list's 8 pt `setIntercellSpacing:` (`internal/appkit/settings_darwin.go:116`); a row's own parts (title, description, control) are 4 pt apart (`LeadingStack(4, …)` in `newRow`, `internal/ui/settings_darwin.go`). Try about 16 pt between rows, keeping the inner spacing, and check it in a VM screenshot.
- **Zoom the inspector** (requested 2026-11-29): the inspector's row view zooms like the grids, both as a table (the row's values) and as JSON, with ⌘+, ⌘−, ⌘0 and ⌘-scroll while it has focus. It is the first part of the inspector to leave the fixed font sizes noted above.
  - It follows the focused-pane rule: the inspector keeps its own zoom level, saved and restored with the GUI state and reset by Reset Layout.
  - Still to decide: whether the inspector's schema and details lists zoom with it, and whether the JSON text's 64 KiB cap (or the tiered caps planned below) is measured in bytes, so zooming never changes what is shown.
- **Format result columns** (requested 2026-11-29): right-clicking a column title in the results grid opens Format ›, with:
  - **Data Size (MiB):** a byte count shown in binary units, for example `1.5 MiB`.
  - **Currency (R$):** two decimals with the currency symbol, for example `R$ 1.234,56`.
  - **Quantity:** an integer with thousands separators.
  - **Percentage:** a ratio times 100 with a `%` sign, for example `0.125` → `12.5%`.
  - **Compact Number (SI):** SI prefixes, for example `1.2k`, `3.4M`.
  - **Number:** a fixed number of decimals with separators.
  - **Round Ratio:** a ratio rounded to a few decimals.
  - **Affirmative:** a boolean or 0/1 shown as Yes/No.
  - **Local Time:** a timestamp converted to the Mac's time zone.
  - **Duration (from ms):** milliseconds shown as `1h 2m 3s`.
  - A format is for the GUI only: it changes how cells are shown, and exported data always keeps the raw values (decided 2026-11-29). Copying and the inspector keep the raw value too (to confirm). Formatted numbers align right.
  - Only the formats that suit the column's type are enabled, and a cell whose value can't be formatted shows the raw value.
  - Still to decide: whether the format is remembered per query and column name, the decimals and units for each format (a submenu, or a setting), whether Currency and the separators follow the Mac's locale, and whether the preview grid and JSON view get the same menu.
- **Background colour scales for result columns** (requested 2026-11-29): the same column-title menu gains Background ›, with two choices for numeric columns. Both colour cells on a green–yellow–red gradient:
  - **Gradient Percentiles (10-50-90):** green at the 10th percentile, yellow at the median, red at the 90th; values beyond the ends keep the end colours.
  - **Gradient Min-Avg-Max:** green at the minimum, yellow at the mean, red at the maximum.
  - Like formats, a background is for the GUI only and never reaches copies or exported data. NULLs and values that are not finite stay uncoloured.
  - The stops come from the theme (`[light.scale]` and `[dark.scale]`, Tableau 10 by default, with dark variants that keep label text at 4.5:1). They follow appearance and theme changes. Cells are drawn in 64 steps (32 per half of the gradient), so a grid needs at most 64 colours.
  - The anchors come from `internal/colorscale`, shared with the charts branch, over one `ScanRows` pass of the rows the grid holds, off the main thread. While rows arrive the scan runs again when they grew by 10%, no sooner than max(1 s, 4 × the last scan), and once when loading ends. The status line says "colours from N of M rows" while rows are missing, and "colours from the first 1,048,576 values" when a column has more than a scale reads.
  - A selected row hides its fills, so the native selection highlight shows whole, focused or not.
  - At most 16 columns of a grid are coloured; the menu says so past that. The background is saved with the column's format and alignment.
  - Later: a checkable "Reverse Colours" item (red for low values), an optional field of the saved background.
- **Sortable result columns** (requested 2026-11-29; phase 3 merged in `c3fab8e`, phase 4, where a sort edits the query, in `5b7fb72`): clicking a column title in the results grid sorts by that column, ▲ then ▼, with the arrow in the title; a third click returns to the server's order. The title menu has Sort Ascending, Sort Descending and Server Order.
  - The sort changes the grid only. Copies follow the sorted lines; export, the JSON and Job info tabs and the restored state keep the server's order. A sort is not saved, and a new run drops it.
  - Values sort by their BigQuery type, not by their shown text, with BigQuery's default NULL order: NULLs first ascending, last descending (decided 2026-11-30, replacing "NULLs go last"), so the local and server sorts agree.
  - Three tiers by the result's size (`app.SortTier`):
    - **On this Mac**, up to 500,000 rows (`results.DefaultSortLimits`; 10,000 on 2026-11-29, 50,000 on 2026-11-30, 500,000 from the measurements below): sorted off the main thread from the rows the grid holds. A result of at most 500,000 rows that is still paged loads its remaining rows first; it never starts a billed job. The row numbers keep each row's place in the server's order.
    - **On the server**, up to 10,000,000 rows (`app.MaxServerSortRows`, 1,000,000 until the measurements below): once the query finishes, one `tables.get` reads the table's size; a click dry-runs `SELECT * FROM <result table> ORDER BY <column>` in the billing project with the query's byte limit and labels, asks first when the estimate reaches 1 GiB ("About 1.3 GB will be billed…"), and runs it. The table's size refuses nothing: the byte limit of the preferences or the bqlang config does. The sort job's grid replaces the query's on screen and pages like any other; its row numbers count the sorted rows. Runs and History list the job as "Re-sort of <job> by total ▼", under the query's file. At most one sort job per pane: another sort, Server Order, a new run or closing the window closes it.
    - **Not offered:** columns inside arrays (titles ignore clicks, no note), GEOGRAPHY, JSON and STRUCT columns, and results beyond the tiers. The disabled menu items carry a line naming the limit, the expired table (after about 24 hours), or the missing result table (scripts, previews over 500,000 rows). A "resources exceeded" failure gets a plain message.
  - Status line: "sorting by total ▼…", or "sorting by total ▼ on the server… 1.2 s", then "sorted by total ▼" with "on the server" for a sort job.
  - Tests: the local tier has the quick smoke flow `results-sort`. The smoke runs' fake backend keeps no result tables, so the server tier is checked by vm-tests instead (`TestResultsSortServer*`, `TestShellSortServer`).
  - Measurements behind the limits (2026-12-01):
    - On this Mac (Mac Mini M4, `results.SortView` alone, median of 5): 500,000 rows sort in 0.30 s (INT64, FLOAT64) to 0.44 s (100-byte STRING), 1,000,000 rows in 0.70 to 0.95 s. A 100-byte STRING column fills the 64 MiB key cap at about 671,000 rows, so 1,000,000 would refuse such sorts. Downloading the rows comes on top and was not measured. The benchmark is `TestSortCap`, kept outside the repository.
    - On the server (BigQuery on-demand, one run each): result tables of 1, 5 and 10 million rows (134 MiB to 1.3 GiB) sorted by a 100-byte STRING and by a FLOAT64 in 8 to 16 s, with no "resources exceeded"; the dry run's estimate equalled the bytes billed. Larger tables were not tried.
  - Restore and switching queries: a sort is not saved, so a restored or re-opened query shows its own run in the server's order. A sort job is never the query's run: switching queries closes it and parks the query's run; the "Last run … — Show Results" offer, the tab's last job and the Workbooks tooltip skip re-sort jobs. A sort job opened from Runs or History on purpose (and so restored at the next launch) says "Re-sort of <job> by total ▼" in its status line. Restoring a sort would have to reopen its job, never re-run it, since a launch must not bill.
- **Sort edits the query, and initial arrows** (phase 4; designed 2026-11-30, amended 2026-12-01; merged into master 2026-12-01 as `ab4dd22`; fixes from agy's review on `fix/sort-edits-review`): the plan is `results-view-chains/columns/PLAN.md` on the archive branch, steps D1 to D7. Its `ASC NULLS LAST` rows predate the NULL decision above and are superseded. The golden cases are `internal/sqlorder/plan_test.go`.
  - Built as planned, with these differences: set operations and a parenthesized top query are edited, not refused; an ORDER BY key with an expression is kept byte for byte, and a key by position refuses the edit. Instead of resolving the edited SQL against a test catalog, `sqlorder.Plan` re-parses its own result, checks that it returns the clicked column's order, and checks the column against the output names of the SELECT, `|> SELECT` or `|> AGGREGATE` that produced it.
  - After agy's review (2026-12-01): an unnamed column (BigQuery's `f0_`) and a name that `*` over a join would supply are refused; `ORDER BY o.total` reads as `total` when `o` is a range variable; `GROUP AND ORDER BY` is read past comments; a key with COLLATE or the opposite NULLS order shows no arrow, a turned-around key keeps its COLLATE, and the AGGREGATE rule keeps its keys' NULLS and refuses an unnamed ordered item; a waiting sort belongs to its run, and Server Order drops it; an added line keeps the query's indentation; and an edit checks the run's text rather than the editor's version, so a sort after an undo edits again.
  - A local sort edits the query when it is asked for; a server sort once its job starts, so a declined or refused one edits nothing. Sorts asked for while an edit is pending wait for it.
  - A ▲ or ▼ also edits the query in the editor, so future runs come back in that order; the result on screen is sorted by the tiers above either way. The edit happens at sort time as one undo step, and is skipped with a status message when the run's text in the editor is none bqui knows (the SQL sent, or what its last edits left). Server Order changes the grid only. The setting `[ui.results] sort_edits_query` is `always` (the default), `sort-jobs` (only when a sort job runs) or `never`.
  - The edit applies only when the last statement surely produced the result: a SELECT (also the outer query of a WITH, and `SELECT *` or `SELECT * EXCEPT` from one table without a join or `REPLACE`), or a pipe query starting with FROM, including as the last query of a script without control flow. Templated SQL, control flow (IF, loops, `BEGIN … END`, CALL, `EXECUTE IMMEDIATE`), a last statement that is not a query, an unnamed column and `*` over a join are refused with "Query not changed: <reason>".
  - The edit writes plain BigQuery order, `ORDER BY total` or `ORDER BY total DESC`, with no NULLS clause, so the next run matches the grid.
  - Rules, on the last statement:
    1. A pipe query whose last step is `|> ORDER BY`: rewrite that step. The clicked column becomes the first key with the new direction; the other keys keep their order and directions after it.
    2. A pipe query whose last step is anything else: append `|> ORDER BY <column> <direction>`.
    3. A SELECT without LIMIT: with an ORDER BY, move the clicked column to the first key (or insert it there) with the new direction, keeping the other keys; without one, add `ORDER BY <column> <direction>`.
    4. A SELECT with LIMIT: append `|> ORDER BY <column> <direction>`, which keeps the rows the LIMIT selects; rule 1 applies to later sorts (confirmed 2026-12-01).
    5. A last `|> AGGREGATE` that orders (`GROUP AND ORDER BY`, or ASC/DESC on group keys or aggregates): drop the ordering from the AGGREGATE and append `|> ORDER BY <clicked> <direction>, <its former keys as written>` (decided 2026-12-01, replacing "leave the AGGREGATE untouched"). This rule is the only edit that removes text; every other edit inserts or rewrites an ORDER BY.
  - Initial arrows: the same analysis shows ▲/▼ on the columns the query already orders by, the first key primary. Clicks continue from that state, and Server Order shows those arrows again. A query bqui cannot be sure of shows none, and previews get none.
- **Disabled bottom tabs:** when there is no job to show, disable Execution details, Execution graph and Job information (decided 2026-11-28). **Done** (see the status above).
- **Rename the Job information tab to "Job info"** (requested 2026-11-29): a shorter label for the bottom tab. **Done** (cosmetics round). The label appears in `internal/ui/shell_darwin.go` (the tab list at lines 773 and 835), the section title in `internal/app/jobs.go:175`, and the tests that list the tabs (`internal/ui/layout_darwin_test.go`, `internal/e2e/helpers_test.go`).
- **Collapse All in the explorer** (requested 2026-11-29): the explorer's context menu gains "Collapse All", which folds every expanded project and dataset back to the top level. The GUI state restore then saves the folded tree. **Done** (cosmetics round).
- **Reset the GUI from the app menu** (requested 2026-11-29): **Done** (cosmetics round). View ▸ Reset Layout and Saved State… already resets panes, tabs, split sizes, text sizes, tree expansion, editor scroll and the last results (`internal/ui/reset_darwin.go`), but the user looked for it in the app menu (bqui ▸). Add it there too, or move it, with a name that says it returns the GUI to its defaults (for example "Reset Interface to Defaults…"). Still to decide: whether to keep the View entry.
  - What it resets (decided 2026-11-29): the GUI defaults of every window. That covers window sizes, pane proportions, collapsed panes, zoom levels and font sizes, tree expansion, and hand-sized column widths.
  - What it keeps (decided 2026-11-29): the selected query, its results if there are any, and the inspector (the right panel) with the object it shows and its tab. Today's reset drops the inspected object and the results reference from the saved state, sends the inspector to its Schema tab, and forgets the open query's cursor and scroll; all of that has to change.
  - Multiple windows (`worktree-feat+multiple-windows`, merged in `7b575ba`) must reset each window.
- **Workbooks tree selection:** query rows should use the explorer's selection style (a background fill). The query shown in the editor should always be selected in the tree when it is visible. **Done** (see the status above).
- **Query context menu:** add "Copy Contents", which copies the query's SQL. **Done** (see the status above).
- **Snapshots of a query:** right-clicking a query opens a short list of earlier versions to restore. **Done** (see the feature round above).
  - A snapshot is taken after a successful run, and after a save, whenever the text differs from the newest snapshot (decided 2026-11-28).
  - The last 20 per query are kept, a number the user can change in the settings (decided 2026-11-28).
- **Keyboard shortcuts for the whole app:** a shortcut works the same whether the Monaco editor or a native view has focus. Proposed: **Done** (see the status above).
  - ⌘T: a new query in the current workbook.
  - ⌘S: save.
  - ⌘N: a new window, with a new query in the same workbook. Today ⌘N creates a query and ⇧⌘N a workbook; ⌘T takes over creating a query (decided 2026-11-28).
  - ⌘I: insert a reference to the selected object, unless the standard macOS menus already use ⌘I for something else.
  - ⌘C on a table in the explorer or the tree: copy its reference.
- **Multiple windows** (decided 2026-11-28): the app has one window today, and ⌘N needs more. Each window has its own editor, results and inspector. **Planned** (2026-11-29) in [multiple-windows.md](multiple-windows.md): what the windows share, how a closed window is released, the saved layout for several windows, bounds and build steps. The user agreed to its decisions the same day, including one query open in several windows with one window editing it. Releasing resources in the current code comes first (step 1); the other steps start after the rest of this backlog has merged, because they touch the shell, the restore code, the explorer, the editor bridge and the run path.
- **Results in a new window** (decided 2026-12-01): "Open in New Window" in the Results and JSON context menus opens a copy of a finished run's results in a window of its own, so runs A and B can be compared side by side while the editor runs C. **Done (2026-12-01),** merged through `integrate/results-window`; open items are under "User feedback (2026-12-01, round 5)".
  - The item appears once the run has finished successfully (`app.CanOpenResultsWindow`, decided 2026-12-01): not while it runs, nor after it failed or was cancelled. Finished previews and reopened past jobs qualify, and so does a finished run whose later load of more rows failed.
  - The window has the Results, JSON, Chart, Execution details, Execution graph and Job info tabs, a header with the job ID and a Copy button, and a row drawer of its own (⌃⌘I or the divider closes it). Its title names the query and the run's start time.
  - The copy shares the run (`app.Run.Share`, see [multiple-windows.md](multiple-windows.md#runs-and-spill-files)): it opens with no network call and keeps loading rows on demand. Later runs, tabs, scrolling, chart picks, column widths and zoom in either window leave the other alone. Column style and chart edits in a copy are not saved.
  - One copy per run: opening the same run again brings its window to the front. At most 8 results windows are open; they are not restored at launch, and closing the last editor window closes them.
  - While a results window is key, editor commands (Run, Save, Format and the rest) are disabled, zoom acts on the copy, and app commands (Settings, New Window) work as usual.
- **Replace Job History in the Workbooks tree:** swap the M16 node for two groups, **Destination Tables** and **Referenced Tables**. **Done** (see "Document tables" above).
  - Each is a project › dataset › table tree, with the same actions as the explorer.
  - Both groups list only the tables of the query shown in the editor, and change when another query is opened (decided 2026-11-28).
  - Past jobs stay reachable only through the History tab in the bottom pane (decided 2026-11-28).

- **JSON view, the row in the inspector:** clicking a row in the results grid shows its values as a table in the inspector. In the JSON view, clicking a row should instead show that row as JSON indented by 2 spaces. For now the indenting is done with Go's `json.Indent`. **Done** (see the feature round above).
- **License texts out of the binary** (decided 2026-11-29): `//go:embed all:web` (`internal/editor/assets.go`) also embeds the license files that `tools/fetchassets` writes next to the assets (`web/monaco/LICENSE.gz`, `web/monaco/ThirdPartyNotices.txt.gz`, `web/fonts/LICENSE.gz`, about 20 KB) though nothing reads them. Move them to a folder outside `web/` (for example `internal/editor/licenses/`), have `tools/fetchassets` write them there, update the paths in `THIRD_PARTY_NOTICES.md`, and check that the served-assets test still passes. They stay vendored in the repository; a personal `go install` build owes no notice, and the installer below ships them.
- **Highlight SQL in the inspector's Details** (requested 2026-11-29): every SQL body shown in the right panel gets syntax highlighting, as a job's SQL already does (`Detail.SQL` set from `HighlightSQL`, `internal/app/jobs.go:168`). Today a view's query, a materialized view's query (`internal/app/details.go:338`, `:348`) and a routine's body (`:448`) are plain monospaced text. Set `Detail.SQL` for those rows too, within the same 64 KiB highlighting cap (`MaxHighlightBytes`). Routines in JavaScript or Python bodies stay plain; anything else that shows SQL later (scheduled queries, Dataform) uses the same field. **Done** (see "Inspector round 2 (2026-12-01)").
- **Copy icon in the inspector** (requested 2026-11-29): a small copy icon in the inspector copies what it shows (the row's values, or its JSON) in one click. **Done** (see "Inspector round" below).
- **Tiered JSON in the inspector** (requested 2026-11-29), replacing today's single 64 KiB cut. **Done** with provisional bounds (see "Inspector round" below):
  - Up to X: shown with syntax highlighting.
  - From X to Y: shown as plain text, without highlighting.
  - Above Y: not shown. A note gives the JSON's size and its number of lines, and the inspector's copy icon still copies the whole value, indented.
  - X and Y are still to be chosen by measuring how long highlighting and plain text views take on real hardware.
- **Copy Row as Indented JSON** (requested 2026-11-29): the results context menu gains this next to Copy Row as JSON, with the same layout as the inspector. **Done** (see "Inspector round" below).
  - Both copies are built off the main thread and stop at a cap that the note names; past it, point to export. The cap is 32 MiB or 100,000 lines since the copy and export round, and `copyAllCap` is gone.
- **Show which statement runs:** Run Statement at Cursor marks the statement it runs with a decoration (decided 2026-11-28). **Done** (see the status above).
  - While the job runs, the statement's lines get a faint tint and a gutter bar. At the end, the bar turns briefly green or red and fades. Editing those lines clears it.
  - Not a selection, because a selection is what Run executes, and not a bar that always follows the cursor.
  - The range comes from bqpls (`StatementInfo.Range`). Its start line also lets error positions, which are relative to the statement that ran, be mapped to the file.
- **A status bar:** a strip along the bottom of the window. It starts small and gains more information over time. **Done** (see the status above).
  - (Today there is no window-wide bar. App messages such as "Nothing to run." or configuration warnings go to the results pane's notice line through `Shell.status`, and the bqpls cost estimate sits in its own strip under the editor, `Shell.costBar`.)
  - First contents (decided 2026-11-28): app messages, moved out of the results notice line; the cost estimate, moved out of its strip under the editor, which gives that height back to the editor; and the billing project and location the next run will use.
  - Later candidates: the cursor's line and column, the settings file that governs the open query, and a running job's state.
  - **Service health item** (idea, 2026-11-29; nothing decided): one status bar item sums up the services bqui depends on, for example a dot that is green when all are fine and turns yellow or red when one is not. Hovering over it or clicking it opens a box above the bar that lists each service with its state and a short reason when it is not fine:
    - BigQuery (credentials, reachability), the language server (bqpls running, restarting or crashed), Compose (CLI found, logged in, quota), Autocomplete (ghost text backend), and more as they appear.
    - The status bar may hold several such items over time; each opens its own box.
  - **Usage per day** (requested 2026-11-29): bqui adds up the cost of the queries it runs, measured in total slot milliseconds (`statistics.totalSlotMs` of each finished job), for the session and per calendar day.
    - The daily totals are stored locally (the state database), so they survive relaunches. Each day keeps its slot-ms, its job count and, cheaply, its bytes billed. Days older than a bound (proposed 400) are deleted.
    - The status bar shows the running total; clicking it opens a box above the bar with a bar chart of the past 30 days, one bar per day, days without jobs shown as zero. The chart reuses `internal/chart`.
    - Only jobs bqui itself started count, including re-sorts and previews (to confirm), each once, even if the app sees it finish again after a restart.
    - Days are UTC days, and failed and cancelled jobs count too (decided 2026-11-29).
    - Still to decide: whether the total is per billing project, and how it sits next to the cost estimate already in the status bar.
  - **Actual cost from slot time** (requested 2026-11-29): the cost estimate before a run stays a dry-run estimate in bytes, but the cost of a finished job, and the usage totals above, are priced from slot time: `totalSlotMs / 3,600,000` slot-hours times a price per slot-hour.
    - The default price is BigQuery Enterprise edition pay-as-you-go, 0.06 USD per slot-hour, and a setting changes it (for another edition, region or a commitment). The setting lives in the user file's `[ui]` section, so folder configs cannot change it (decided 2026-11-29); document the key in `docs/settings.md`.
    - Wherever a cost is shown, the label says which kind it is: estimated bytes before the run, slot time after it.
- **Fit column widths in every table:** every table in the app fits its columns to their content automatically, always, with no manual action (decided 2026-11-28). That covers History, Runs, the explorer's lists, the results and preview grids, and the schema. **Done** (see the status above).
  - **Still not satisfying** (user feedback, 2026-11-29): column widths are still wrong across most of the GUI. For example, the results grid's Row column was too wide: its gutter was a fixed 56 pt scaled by the font size (now fitted to the widest row number, cosmetics round). Review every table and list for widths that are too wide or too narrow, decide the rules together (padding, minimum and maximum widths, which column takes the spare space), and apply them in one place.
  - **Fit to the unfolded rows** (requested 2026-11-29): in nested tables (outlines such as the schema, History's job tree and the explorer's lists), auto-fit measures every row that is unfolded, scrolled into view or not, and never rows hidden inside a collapsed parent. Expanding or collapsing a row fits the columns again, with the same rules as today: bounded measuring, and columns the user sized by hand keep their width.
  - A column the user resizes by hand keeps that width until the next query or a layout reset; auto-fit no longer touches it (decided 2026-11-28).
- **History tab:** **Done** (see the status above).
  - **Scopes:** Runs, My jobs and Project jobs. "This Mac" is dropped, to keep the header uncluttered (decided 2026-11-28).
  - **Runs moves into History:** the Runs bottom tab becomes History's first scope, named Runs. It still shows the open query's runs, with the same columns and menu as today, and the separate tab goes away (decided 2026-11-28).
  - **Columns:** Job ID becomes the second column, after the state icon, and User the last.
  - **SQL in the inspector:** a selected job's SQL is shown with syntax highlighting.
- **Run a job again:** a button next to the copy button in the job's inspector header. **Done** (see the status above).
  - If the job's SQL matches the editor's text, it runs the open query.
  - Otherwise it looks for a query in the library's workbooks whose text matches. If it finds one, it opens that query and runs it as if the user had pressed Run.
  - If nothing matches, it creates a workbook named "New run of <job id>" holding a query with the job's SQL, runs it there, and attributes the run to that query.

### Inspector round (2026-11-29)

The open items about the right-hand panel, done together on branch `worktree-feat+inspector` and merged on top of the go-jsonfmt layout (`[ui.results] json_width`, see [`settings.md`](settings.md)). Wherever this round says indented JSON, the row is laid out by go-jsonfmt at that width, two spaces per level.

- **Copy icon:** the copy button in the inspector's header copies what the inspector shows.
  - Tables, views, routines, models and jobs: the ID, as before (tooltip "Copy ID").
  - A result row as a value tree: one `path<TAB>value` line per leaf, values whole (tooltip "Copy Row").
  - A result row as JSON: the row laid out as the inspector shows it, whole (tooltip "Copy Row as Indented JSON", the menu item that copies the same text).
  - Row copies are built off the main thread. One copy holds at most 16 MiB (`app.MaxCopyBytes`, the cap of Copy All as NDJSON; 32 MiB since the copy and export round). Past it nothing is copied, and the status bar names the cap and points to Export. When copies overlap, only the newest one reaches the pasteboard.
  - The tree's Copy Value copies the whole value, under the same cap. It used to copy the 64 KiB shown, though the cut marker said to copy the value for all of it.
- **Tiered JSON:** a JSON-view row in the inspector is shown in one of three tiers, by the size of its laid-out JSON.
  - Up to 64 KiB (`app.RowJSONColorBytes`): with syntax colors, as before.
  - Up to 1 MiB (`app.RowJSONPlainBytes`): as plain text, after a note saying why it has no colors.
  - Larger: only a note, giving the size and line count. The note says whether the copy button can still copy the row (up to 16 MiB, now 32 MiB) or that Export is needed.
  - The whole row is laid out off the main thread, so the size and line count are those of the text the copy button copies. A row over 8 MiB of compact JSON stays compact (`results.MaxLayoutBytes`), so its note gives one line. The prefix indenter that cut rows at 64 KiB (`IndentRowJSONLimit`) is gone.
  - The JSON view scrolls sideways instead of wrapping, so the inspector breaks a note into lines of at most 56 columns (`noteColumns`).
  - Both bounds are provisional: they keep today's 64 KiB for colors and pick 1 MiB for plain text. The probe `TestRowJSONTierProbe` times both tiers at 13 KiB to 3.5 MiB: `BQUI_ROWJSON_PROBE=1 ./ui.test -test.run RowJSONTierProbe -test.v`. Results on Apple silicon are still owed. Replaced on 2026-12-02 (see "Inspector JSON on TextKit 1 (2026-12-02)").
  - First reading, in the test VM only, taken on `json.Indent` text before the go-jsonfmt merge (text of the same size costs the same; no GPU, CPUs not pinned, 5 warmed trials, median of setting the text plus one layout and display pass): plain text takes 12.6–13.6 ms up to 866 KiB and 19.9 ms at 3.5 MiB. Colored text takes 13.0–14.1 ms up to 215 KiB, 19.2 ms at 866 KiB and 36.2 ms at 3.5 MiB. About 13 ms is a floor at every size, and colors add under 2 ms up to 215 KiB. The VM numbers suggest both bounds could rise, but they are not a basis for changing them.
- **Copy Row as JSON and Copy Row as Indented JSON:** the results grid's menu, the inspector's preview grid and the JSON view's menu offer both. Copy Row as JSON now copies one line, as NDJSON does; it used to copy the indented form. Both are built off the main thread under the 16 MiB cap (now 32 MiB).
- **Fitted lists:** one module (`columnFit`, `internal/ui/colfit_darwin.go`) now fits the schema, Details, the value tree, Job info and Execution details.
  - Each column wants its content on one line; a fill column takes the width left over (Description or Field name, Value, Value, Flags) and gives width up first. Columns sized by hand keep their width until Reset Interface to Defaults.
  - The lists refit when their pane changes width and when rows expand or collapse.
  - Execution details keeps every column at its content width and scrolls sideways instead of wrapping. Its Status column asks for at most 120 pt, because an expanded step lists its substeps there.
  - The rules for the rest of the app's tables are still to be decided together (see "Fit column widths in every table").
- **Tests:** unit tests for the tiers and copy forms, crossing each bound by one byte with a control at it; darwin tests for the copy button, the newest-copy rule, the plain tier and the fitted lists. Smoke checks: `inspector-copy-row-json`, `inspector-copy-row-values` and `results-copy-row-indented-json`, which runs the menu item through its off-main-thread path. The check `results-copy-row-json` now expects one line.

### JSON view round (2026-11-30)

Two items from the JSON view, done on branch `rv/json-view`: long lines and clicking the selected row again.

- **The cut:** a JSON view row shows at most 4,096 characters of its compact JSON (`jsonLineRunes`). A longer row ends in a note in the secondary label color, such as "… 5,944 more characters". Characters are Unicode code points as shown, so `<`, which the encoder writes as the escape `\u003c`, counts as 6. JSON coloring stops at the cut. The inspector still shows the whole row on click.
  - `results.RowJSONLine` keeps the first 4,096 runes of `AppendRowJSON`'s output, byte for byte, and only counts the rest. A row with a 64 MiB STRING, BYTES or JSON value allocates under 1 MiB per draw; before, each draw encoded the whole row and cut it at 131,072 runes with no count. A JSON value is checked with `json.Valid` on a read-only view of the string and compacted as it streams; `json.Compact` took 307 MB for a 64 MiB array (found in review).
- **The width:** the JSON column is as wide as the widest line the table has shown since the result arrived, measured at the current font.
  - Only the rows a display pass draws are measured, so loading a result does no width work. Those rows widen the column on the next turn of the main loop, with one apply at most.
  - During a run the width only grows; a new result resets it to 600 pt.
  - A zoom step or a UI font size change measures the stored widest line again at the new size, so zooming out narrows the column.
  - Each drawn line is first checked against an arithmetic bound (`appkit.MonoWidth`: exact for ASCII, an upper bound otherwise). CoreText measures only a non-ASCII line that may be wider than the column, and never the stored line again.
- **Main-thread work:**

  | Event | Before | After |
  |---|---|---|
  | First page of a run | 2,000 whole-row encodes, up to 202 CoreText measures of up to 131,072 runes | none |
  | A row comes into view | whole-row encode; CoreText on most lines over 24 bytes; one posted apply per widening | one pass over the row keeping up to 16 KiB; CoreText only for a non-ASCII line that may be wider; at most one apply posted |
  | Zoom step or UI font change | 2,000 encodes and up to 202 measures | two measures for the font, one for the stored line |
  | Click on the selected row | nothing | two AppKit calls; the inspector rebuilds only when it shows something else |

  The VM tests count the encodes and measures: a million-row grid makes none at load, where the old code made 2,000 encodes and 201 measures. No wall-clock gain is claimed. In the VM, a cell request on a new 4,096-character CJK line at 32 pt takes about 0.6 ms (one CoreText measure) and about 0.14 ms once it is the stored line.
- **Re-click:** clicking the row that is already the only selected one shows it in the inspector again when the inspector shows something else, such as a table from the explorer. When the inspector still shows that row, nothing is rebuilt and it keeps its scroll position.
  - `appkit.TableOptions.OnReclick` reports a plain single click on the sole selected row, from a `mouseDown:` method on the grid table class. Clicks with ⌘, ⇧, ⌥ or ⌃ and the second click of a double-click are not re-clicks; the first click of a double-click on the selected row is.
  - The results grid needed no change: it inspects on double-click, which AppKit sends whether or not the selection changes.
- **Tests:** an oracle test checks `RowJSONLine` against `AppendRowJSON` at every cap on escapes, invalid UTF-8, multibyte runes, BYTES, JSON values and nested repeated records, and on random nested rows (the reviewer's generator), with a fuzz target for each. The bound test crosses 1 MiB with 64 MiB STRING, BYTES and JSON values. VM tests cover the cut and its note, the width rules, the counts above and the re-click rule.
  - The VM test process cannot become the active app, and AppKit then leaves the selection alone on a click. The re-click tests set the selection themselves; the smoke checks click through AppKit's own selection.
  - Smoke checks: `json-long-line-cut`; `json-long-line-scroll` and `json-long-line-zoom`, which scroll to the end of a 4,119-character line at Actual Size and at 32 pt and sample the composited window there (`appkit.WindowInk`); the null control `json-long-line-null-ink`; `json-reclick-inspects` with its control `json-reclick-control`; and `results-redoubleclick-inspects`.
  - With the width and re-click wiring removed from the JSON view (a `GOFLAGS=-overlay` smoke run), the scroll, zoom and re-click checks fail, and so does the older `table-rendered-cells-nested`, which needs the width. Both null controls pass.
- **Drawing check:** at 32 pt the line is about 79,000 pt wide. The VM, at 1x and without a GPU, draws it to its end, so the fallback that draws long lines in pieces (C-3b) was not needed. On an M4 at 2x the view is twice as many pixels wide; that check is owed on hardware.
- **`windows-cycles`:** the check failed in 3 of the round's 6 smoke runs, and the same way on chain B's branch without these commits.
  - The cause: each empty closed window AppKit still keeps holds one replaced main menu, about 40 targets and 19 commands, while the slack allowed for one menu (50 targets, 20 commands). Runs that ended with one kept window grew by about 41 targets and passed; runs with two grew by about 80 and failed.
  - The fix, `test(smoke): scale window slack by kept windows`, allows one menu per kept window, at least one; `maxLingeringShells` still bounds those windows at two. A leak of three targets per window cycle, added through an overlay, still fails the check.
  - The JSON smoke flows also restore the focus they found. That turned out not to be the cause, but it keeps the flows from changing the state later flows start from.
- **Follow-ups:**
  - History and Runs show a job on selection only, so clicking the selected job again after the inspector showed something else does nothing. Each needs one `OnReclick` line, which would fetch the job from BigQuery again. **Done** (see "Inspector round 2 (2026-12-01)").
  - Folding in the inspector's indented JSON, with big arrays and objects folded at first (F1), and folding in the JSON view (F2). The user also asked whether that view will need line numbers or virtual rows for very large JSON; decide that with F2.
  - On an M4 at 2x: run the app with `--smoke-test` and read `json-long-line-scroll` and `json-long-line-zoom` (or scroll a 4,096-character row to its end at 32 pt and look), and time a cell request on a 4,096-character CJK line at 32 pt with `./ui.test -test.run JSONWidthCJKCellCost -test.v`.

### Results copy and export (2026-11-30)

Chain B of the results-view round, on branch `rv/copy-export` (`adb4813`..`8c9fa9b`), merged on 2026-12-01 after a rebase (`5dc7324`). The user's decisions: one Export as button using the last pick (B1), every copy capped with a hint that names the limit and points to Export (B2), a row over the cap copies nothing and gives its size (B3), compact Copy Row as JSON next to Copy Row as Indented JSON (B4, done in the inspector round), an export of a replaced run that finishes (B5), and a visible note when a copy or export holds only the loaded rows.

- **Caps:** every copy stops at 32 MiB of text (`app.MaxCopyBytes`, was 16 MiB) or 100,000 lines (`app.MaxCopyLines`), whichever comes first (`f5c5433`).
  - The line cap counts the units of a multi-row copy: grid lines for TSV, rows for NDJSON and Copy All. A single row or value has only the byte cap (decision N2a).
  - A multi-row copy stops before the line or row that would cross a cap and says which cap: "Copied the first 81,234 rows: a copy holds at most 32 MiB. Use Export for all of them."
  - A single unit over the byte cap copies nothing, leaves the pasteboard alone and gives its size. That covers a row in any form and a cell, whose string or BYTES size is checked before the value is formatted.
  - An indented row too large to lay out (over `results.MaxLayoutBytes`) is copied compact, and the status says so instead of only the log.
  - The inspector's copy button, its Copy Value and the tier note follow the same constant.
- **Off the main thread:**
  - `results.CopyLines` builds TSV and NDJSON copies (`7873bd9`). Every copy goes through `app.BuildCopy`.
  - The UI runs each copy as a cancellable job (`startCopy`, `8530f99`): the newest copy wins, a copy still running after 250 ms shows "Copying…", and a copy holds the run it reads.
  - `Table.Selection` copies the selected index set in one message, so the main-thread cost depends on the selected ranges, not rows. A goroutine then pages through the rows (`9e629b5`). Before, a right-click or ⌘C after Select All on 10M lines took 1.3 to 1.8 s in the test VM.
  - The pasteboard data is an NSData built off the main thread (`66cb6cd`). The main thread only hands it over: about 4 to 7 ms for 32 MiB in the test VM, against 70 to 130 ms before. NUL bytes now survive a copy, and invalid UTF-8 is repaired instead of copying nothing. Timing on Apple silicon is still owed.
  - The results grid (`1828205`) and the JSON tab (`8ac1407`) use this path for ⌘C, Copy Rows, Copy Rows as NDJSON, Copy All as NDJSON, the row forms and Copy Cell Value. The context menu no longer lists the selection or formats the clicked cell.
  - The JSON tab's Copy All used to check its cap after appending a row and could overshoot by one; it now stops before the row.
- **Copy All in the results menu** (decision N3a, `427aaff`): Copy All (TSV) and Copy All as NDJSON, after Copy Rows as NDJSON.
- **Run holds** (`adb4813`, `3e23e5e`): `Run.Hold` keeps a run's grid, spill file and cache shards readable until the holder releases them, even across `Close`.
  - Exports and copies take a hold, so an export of a run that the next query replaces finishes with every row.
  - At most 8 holds per run (`ErrTooManyHolds`). After `Close` begins, a hold fails with `ErrResultsClosed`, and the status says to run the query again.
  - Disk: a replaced run's spill file stays until its last holder ends. One window can therefore use up to twice the spill cap (`MaxSpillBytes`, 8 GiB by default) while an export of the old run overlaps the new one.
- **Sample note** (`9bdd739`): Copy All and an export of the grid hold the rows loaded so far. When rows remain, a note with an info symbol says so: under the results status line, and for the JSON tab in a strip over its rows (decision N4a). An example: "Sample: Copy All copied the first 10,000 of 200,000 rows."
  - The finished export's status gets the same suffix, naming the file.
  - A later Copy All or results export that covers every row clears the note, as do a new run and Reset.
- **Last export format** (decision N1a, `8c9fa9b`): the format picked last from either Export Results menu is saved app-wide in the layout (`store.Layout.ExportFormat`). View ▸ Reset Layout and Saved State… brings it back to CSV; safe mode keeps it. One list, `app.ExportChoices`, feeds both Export Results menus.
- **Export as button: done** (`6fe0aee`, merged 2026-12-01). The "Export as <format>…" button at the end of the results status line (B1) uses the saved pick, shows CSV for a Parquet pick while the result has no Storage table, and shows only for a finished run with a grid.
  - Narrow layout, option (b) of the open question, taken at the merge: when the status and the title do not fit on one line, the button shows an icon with its title as the tooltip, and a status still too wide is cut with "…", its whole text in its tooltip. The status wraps as before while the button is hidden. `TestStatusLineFits` covers the three forms; `narrow-window-900x600` passes.
  - `restore-export-button` checks the pick through the button's title after a relaunch. The seeded job it reopens has no rows, so the button stays hidden, as it should.
- **Checks:** Linux tests cross every cap by one with a control at it. Darwin tests time the main-thread parts (⌘C over 200k rows under 50 ms, the menu over 10M selected lines under 20 ms, a 64 MiB cell's menu under 5 ms). Smoke checks: `export-replaced-run`, `results-copy-tsv`, `results-copy-cap`, `results-copy-row-cap`, `results-copy-cell`, `results-copy-all`, `json-copy-all`, `json-copy-all-cap`, `json-copy-row-forms`, `results-sample-note` and `json-sample-note`. The target `make vm-restore` checks the saved pick after a relaunch and in safe mode.
- **Follow-ups:**
  - Done at the merge (2026-12-01): the quick smoke mode is on master (`9253bf8`), and this chain's flows are steps, `json-copy` quick and `sample-note` slow (it loads 200,000 rows).
  - Smoke flakes seen on this branch: `windows-cycles` is fixed on `rv/json-view` (`7bedfe0`); `settings-toml-release` and `compose-segment-icon` fail intermittently.
  - Whole-result copies still read rows with `Grid.Row`, which decodes a chunk that misses the cache under the grid lock. The scan `Grid.ScanRows` (chain D, merged) decodes outside the lock; copies and grid exports can move onto it.
  - "Copy Formatted" and "Export Formatted" for rows and whole results, if wanted later; copies and exports keep raw values (chain A decision). A single cell has Copy Formatted Value (2026-12-02), and Open in Excel › Formatted writes an Excel table.

### Open in Excel (2026-12-01)
- **Request:** right-click on the results table offers Open in Excel and Open in Excel (Formatted).
- **Decision (user):** the plain entry writes the XLSX export as it is: typed cells, a bold frozen header and widths from the schema. The formatted entry makes the sheet an Excel Table (`export.Options.Table`): a styled header with filter buttons, banded rows (`TableStyleMedium2`), numbers with thousands separators, and columns sized to the header and the first rows.
- **Taken without asking:**
  - Both entries read the same source as Export Results: the whole result through the Storage Read API when it has a table to read, else the loaded rows.
  - Workbooks go to `os.UserCacheDir()/bqui/excel`, named after the job (`<job>.xlsx`, `<job> formatted.xlsx`). A taken name gets a number, because Excel cannot open two workbooks with the same file name.
  - The folder keeps the newest 20 workbooks (`app.ExcelKeep`): opening another deletes the oldest. Unfinished workbooks older than a day are deleted too.
  - The workbook opens in Microsoft Excel (`com.microsoft.Excel`). Without Excel it opens in the default app for XLSX files, and the status says so. When no app opens XLSX files, the status gives the path and Finder shows the file.
- **Table details:**
  - Header names are made unique, ignoring case (`id`, `ID2`), as Excel requires. A table always has its header, and a sheet with no columns gets no table.
  - The table covers every written line, and at least one data row: Excel rejects a table that holds only a header.
  - A number gets as many decimals as its shortest form has, up to 15. A number that needs more stays General, so no digit is hidden.
  - Nested sub-rows are sheet lines like any other, so sorting the table splits a row's lines apart.
- **Status:** a finished export that a format limit cut now says so in the status line for every export, for example "stopped at Excel's limit of 1,048,576 rows".
- **Save panels show the extension** (user report, same day): the save panel hid a known extension in the suggested name whenever Finder hides extensions, so "job.csv" read "job". The panel now takes its file type from the name's extension and shows it; `TestSavePanelShowsExtension` checks it on the Mini, whose Finder hides extensions.
- **Checks:**
  - Linux tests cover the table part, unique names, ranges (empty, cut at the row cap, no columns), grouped number formats with General controls, and the width sample (bound and control).
  - The folder bound has a control just under it.
  - `BQUI_LIBREOFFICE=1` opens a table export in LibreOffice: the cells show "1,234,567", and the filter survives a save as XLSX. A plain export, saved the same way, has no filter.
  - Smoke checks `open-in-excel` and `open-in-excel-formatted` (in the `export` flow) stub the opener and read both workbooks.
- **Open:** opening the files in real Excel and Numbers. Neither is installed on the test Mini, so the launch through `NSWorkspace` and Excel's reading of the table part are unverified.

### Copy as Image on the results grid (2026-12-01)
- **Request:** a right-click item that copies the grid as an image, with the column titles and the rows in view, cut to the grid's content instead of the whole results area.
- **Built:** Copy as Image, after Copy All as NDJSON in the grid's context menu (and so in a results window too). `appkit.Table.VisibleImage` draws the header view and the visible rows with `cacheDisplayInRect:`, so cell styles, fills, nulls and zoom look as on screen. The image goes through the chart's path (`copyImage`): PNG and TIFF on the pasteboard, at the window's backing scale, within the 16-megapixel cap.
- **Taken without asking:**
  - The image ends at the last column's right edge and the last row's bottom. A row cut off at the top or bottom of the view is left out; a column cut off at a side keeps its part in view.
  - The selection highlight is left out: the row views show unselected while the image is drawn, and the selection itself does not change.
  - The copy runs on the next turn of the main loop, after the menu and its highlight of the clicked row are gone.
- **Checks:** `TestTableVisibleImageArea`, `TestTableVisibleImageSelection` (with a control that draws the selected rows as shown) and `TestTableVisibleImageEmpty` on the Mini; smoke flow `results-image` (checks `results-copy-image`, `-trim`, `-selection`) saves the copy as `copied-table.png`.

### Chart axis titles and column renames (2026-12-03)
- **Request:** axis titles on the chart, from the field names but renameable, saved and reused like the result formats; renaming a Results column renames it in the chart too; the copied image includes the titles, with padding around them.
- **Built:**
  - A column's new name is part of its style (`colstyle.Style.Title`), so it is saved with its format, alignment and background: per query file, per previewed table, kept for unsaved buffers while shown, copied to a results window. The saved record gains `"title"`, which older builds ignore. `colstyle.CleanTitle` makes the name one line without outer spaces, treats an empty name or the column's own name as no rename, and refuses names over 256 bytes (`MaxTitleBytes`); a saved title over the limit is dropped with a note, the rest of that column's style kept.
  - Results: Rename… in the column-title menu, above Format. The header shows the new name, the tooltip keeps "name · type", and Reset Column clears the name with the rest. Copies, exports, Open in Excel and the inspector keep the column names.
  - Chart: an X title centred below the X labels and a Y title turned up at the left edge, in an 11 pt medium font. The Y title lists the Y columns' names; a heatmap's Y title is its breakdown, none without one. The legend, the hover and a heatmap's row labels use the new names (`chartdata.Chart.Titles`). A title is left out when the plot would keep less than 120 pt of height (X) or width (Y) with it. The chart's context menu has Rename Column › with the X, Y and breakdown columns; it renames the grid column, so both views change.
  - Copy Image draws the chart inside a 16 pt margin of the chart's background (`ChartPane.ImageSize`).
- **Taken without asking:** one name per column for the grid and the chart, not a separate chart-only axis title; the Y title of several Y columns is their names joined with commas; the X, Y and breakdown pickers keep listing the column names.
- **Checks:** Linux tests `TestCleanTitle*`, `TestStylesTitle`, `TestWithTitleMaxBytes`, `TestTitleRoundTrip`, `TestDecodeTitles` (limits crossed with a control at the limit) and `chartdata.TestTitles`. On the Mini: `TestResultsColumnRename`, `TestChartAxisTitlesFollowRenames`, `TestChartAxisTitlesFit`, `TestChartImageSize`. Smoke flow `chart-more` gains `chart-axis-titles`, and `chart-copy-image` (and the results window's copy) expects the padded size. `make vm-smoke-quick FLOWS=chart` passed 381/381 on bqui-vm1 (its first run caught `chart-running`: a new run's style reset dropped the chart's layout, so the chart shown could not be hovered until redrawn; the chart now lays out again at once).
The full `make vm-smoke` passed 480/480 on the Mini at the branch tip.

### Statement summaries (2026-12-02)
- **Report (user, 2026-12-01):** `CREATE TABLE … AS SELECT` showed an empty grid of the new table's columns. The runner built a grid whenever BigQuery sent a schema, and a CTAS sends the created table's schema with no rows. Reopening such a job from History could read the created table as its results.
- **Decision (user):** decide from the statement type, and show a summary from the job statistics instead of the grid. Preview opens the table on the inspector's Preview tab, so the summary stays in Results.
- **Built:**
  - `app.NoResultSet` names the statement types that never return a result set: `CREATE_*`, `DROP_*`, `ALTER_*`, `UNDROP_SCHEMA`, DML and `TRUNCATE_TABLE`, `GRANT_*` and `REVOKE_*`, transaction control, `EXPORT_DATA`, `EXPORT_MODEL`, `EXPORT_METADATA`, `LOAD_DATA` and `ASSERT`. A run of one of these keeps no result table and builds no grid, both when it runs and when its job is reopened. `SELECT`, `SCRIPT`, `CALL` and unknown types keep the grid path.
  - `app.SummarizeStatement` builds the summary from the final job statistics, which the client already reads: "Created table p.d.t", "Replaced table …", "Table already existed: nothing changed" (`IF NOT EXISTS`), "Dropped table …", "Renamed table to …", and for DML "1,204 rows inserted · 3 updated · 0 deleted". A jobless DML answer keeps its `dmlStats` (`bq.QueryResult.DML`).
  - The Results pane shows the summary where the grid would be, with Preview and Show in Explorer buttons. The status line reads "✓ CREATE TABLE · …" or "✓ 1,204 rows inserted · …" instead of the raw API type, and the JSON tab says the statement returns no rows. Show in Explorer drops the object's cached metadata and reloads the listing that should hold it, so a new or replaced table appears with its current schema: the dataset's listing, or the project's when the dataset itself is new. A listing still loading when the button is clicked reloads once it lands. A new date shard is revealed under its group. Preview opens the Preview tab for that table only; the tab the inspector keeps for other objects does not change.
  - Job info lists "DDL operation", "DDL target", "Renamed to", and the rows inserted, updated and deleted.
  - The fake answers DDL and DML as BigQuery does, a CTAS with the created table's schema and no rows. It lists the tables it created until they are dropped, keeping the newest 64.
- **Taken without asking (confirmed by the user):** temporary tables are named without buttons; datasets, models, indexes, policies and connections get no buttons; DROP gets none and does not refresh the explorer. Preview appears only for native tables and snapshots, Show in Explorer also for views and routines.
- **Not changed:** a script whose last statement is a CTAS still shows the empty grid (fixing it means reading the child jobs), and the past-run link and the Runs list still say "0 rows" for a DDL run, since `store.Run` records no statement type.
- **Review (one high-effort agent):** no blockers. Fixed from it: stale metadata after Show in Explorer, a dataset created since the project listed, a listing still loading, a date shard under its collapsed group, a second Preview after `CREATE OR REPLACE` keeping the old preview, and Preview making its tab sticky.
- **Checks:** Linux tests for the classifier, every summary case, Job info rows, the runner (`TestRunnerStatementShowsNoGrid` and `TestRunnerOpenJobStatementShowsNoGrid`, which fail with the empty grid when `statementSummary` is stubbed through `go test -overlay`), and the fake's created-table cap with a control at the cap. On the Mini: `TestResultsSummary*` (including a date shard's reveal and the kept inspector tab) and the slow smoke flow `statement-summary` (CTAS, tabs, Job info, parked, reopened, reveal, preview and a second preview after a replace, DML, drop, and SELECT and unknown-type controls).
- **Open:** one run on a real project (CTAS, `CREATE OR REPLACE`, `IF NOT EXISTS`, `MERGE`, a jobless `INSERT`): the `ddlOperationPerformed` values and whether a CTAS job carries a destination table could not be checked offline. The code depends on neither.

### Inspector round 2 (2026-12-01)

Every open item about the right-hand panel that no other session was editing, done in four chains and merged on integration branch `integrate/inspector-2026-12-01c`: `feat/inspector-schema-jobs`, `fix/inspector-toggle`, `fix/inspector-preview` and `feat/inspector-sql`. A fifth chain measured the JSON tier bounds on the Mac Mini. Folding the inspector's JSON, JSON width following the panel, zooming the inspector, wider panels and ⌘-click on the Query button were left out: other sessions were editing that code.

- **Copy Schema as JSON** (User feedback round 2, "Copy schema as API JSON"): the explorer's and Workbooks' menus on tables, views, materialized views, external tables, snapshots and sharded tables, and the inspector's Schema tab, copy the schema in the BigQuery API format, as `bq show --schema --format=prettyjson` prints it. On a field, the Schema tab also offers Copy Field as JSON: that field and its subfields, as one object. The user chose the labels "Copy Schema as JSON" and "Copy Field as JSON"; each is one constant in `internal/ui/schemacopy_darwin.go`.
  - The text keeps every field the client library knows (policyTags, maxLength, precision, scale, defaultValueExpression, collation, roundingMode, rangeElementType, timestampPrecision and the rest), with sorted keys and two-space indents, as bq formats it. Non-ASCII text stays UTF-8 where bq writes `\u` escapes; the JSON value is the same. A field newer than the vendored `google.golang.org/api`, and zero ints (`"scale": "0"`), are left out, where bq prints them.
  - The Schema tab's items show only while the inspector shows a table-like object. Models and routines have no item: their columns are not `TableFieldSchema`. A table without columns copies nothing and says so.
  - An object the inspector has not loaded is fetched with one `tables.get` in the copy's goroutine. The result goes into the inspector's metadata cache, and the inspector does not change.
  - The copy runs off the main thread through the copy pipeline: one copy at a time, "Copying…" after 250 ms. A schema over 32 MiB (`app.MaxCopyBytes`) copies nothing, and the status bar names the cap. The text is encoded whole, then checked: memory follows the schema (about 27 times the text, 73 MB for 10,000 columns), and BigQuery bounds the `tables.get` reply.
- **Metadata cache bound:** the inspector's metadata cache was never evicted. It is now `app.MetadataCache`: at most 64 entries for 5 minutes each, expired entries dropped on each store, then the oldest. Refresh Metadata drops the object from every window's cache and Refresh All Metadata clears them, so a copy after a refresh is not stale.
- **Re-click in History and Runs** (the JSON view round's follow-up): clicking the selected job again shows it in the inspector when the inspector shows something else, with one `jobs.get`. While the inspector still shows that job, loaded or loading, the click does nothing (the user's choice); after a failed load it fetches the job again. A newer job in the inspector cancels the previous job's request, so at most one is in flight; before, holding ↓ in History left one request per row running until its timeout.
- **Toolbar toggles** (Known issues, "Reopened (2026-11-29)"): the inspector toggle drew "Button" over its icon after a toolbar validation reached the window's `BQUIRootViewController`. That happens when the window itself is first responder (after an export, a run or an inspector content swap) or when a view outside the split has focus. The toggles' `title` getter returns their button's default title, "Button", and the Cosmetics round's fix wrote that value back, which gave the item an explicit title: the button grew from 36 to 65 pt.
  - The root controller now answers `validateToolbarItem:` and sends every toolbar item to the child's `validateToolbarItem:`, including one that arrives through `validateUserInterfaceItem:` (`internal/appkit/split_darwin.go`). AppKit then validates the toggles as it does without the root controller: no title, and a Show/Hide tooltip that follows the pane. The sidebar toggle had the same defect when a view outside the split had focus, and its tooltip read "Show Sidebar" while the sidebar was open. bqui sets neither titles nor tooltips on the toggles.
  - The Menu cleanup round's question is answered: `NSSplitViewController` retitles the View menu's toggles to Hide Sidebar / Hide Inspector and Show Inspector after validation, in both focus paths.
  - Crash fixed in passing: `Shell.EditorFocused` sent `isDescendantOf:` to the window when it was first responder. Opening the Edit menu, or pressing ⌘F, ⌥⌘F, ⌘G, ⇧⌘G, ⇧⌘P, ⌘Z or ⇧⌘Z, in that state aborted the app. It now checks for an `NSView` first, as `keyContext` and `ZoomPane` do.
- **Views in Preview** (Known issues, "Views look like empty tables" and "Text in the inspector's Preview grid still overlaps"): a view's Preview tab printed its prompt over the results pane's empty text, centered on the same point, so the prompt was unreadable and its grey button did not read as the way forward. That overlap is what was reported as overlapping grid text for `crypto_bitcoin.transactions`, which is a view. Rows shaped like it (repeated records with nested repeated addresses, 1,114-digit hex strings, a 2 KiB JSON value with a line break) do not overlap in the grid: long values are cut with "…" in their cells.
  - While the prompt shows, the empty text is blank. The prompt says what the object is ("This is a view", or a materialized view), why its preview runs a query, with that query's limits, and a dry-run estimate of the scan ("Scans about 1.21 TiB (dry run). LIMIT does not reduce what a view's query reads."), above an accent "Run Preview Query" button.
  - The dry run is the exact SQL the preview runs, started off the main thread when the prompt shows. Only the latest answer is shown, and only while the inspector still offers that view. Bounds: 10 s per dry run (`PreviewEstimateTimeout`), one in flight per inspector, at most 64 (billing project, view) estimates kept for 10 minutes each with the least recently used evicted; failures are shown and not kept.
- **View previews obey the byte limit:** a view preview ran with no maximum bytes billed and no job labels, so a large view's preview billed its whole scan. It now sends the lower of Settings' maximum bytes billed and the `max_bytes_billed` of the configuration bqui reads with no query open (the user file, plus a `.bqlang/config.toml` found from the folder bqui started in), and that configuration's `[labels]`, in the view's location. When the estimate is over the limit, the prompt adds "Your limit of <size> would stop this query." The 10 s query timeout stays.
- **Preview job labels:** the jobs a preview runs (a view's query, and a table's `SELECT * … LIMIT` when the Storage Read API is unavailable) carry the user's `[labels]` plus `bqui-op` = `preview` and `bqui-object` = the previewed table. bqui's two keys override user labels with the same key. The table value is the table ID lowercased, a dot as `-`, any other character outside letters, digits, `_` and `-` as `_`, at most 63 characters, keeping the end when it must cut. At BigQuery's 64-label limit bqui adds only what fits, `bqui-op` first, and never drops a user label. Previews stay on `jobs.query` with optional job creation and no custom job ID (the user chose labels only).
- **One preview size:** table previews loaded 1,000 rows and view previews ran `LIMIT 1024`. The setting `[ui.preview] rows` (default 128, 1 to 10,000; in the Settings window and [`settings.md`](settings.md)) now sets both, in the inspector's Preview tab and the explorer's Preview. The cap is in the grid (`Grid.SetMaxRows`): the Storage Read API, `tabledata.list`, the LIMIT query and a view's query all end complete at that count. A table preview still loads its first window (up to 1,000 rows or 32 MiB) and more on scroll, up to the count; the 32 MiB preview byte window still pauses wide rows sooner.
- **Copy Rows keeps whole values** (User feedback round 4, "Copy row from preview truncates values"): Copy Rows, ⌘C and Copy All copied the grid's display form, cut at 500 characters with "…" and with ⏎ and ⇥ for line breaks and tabs, in the preview and the results grid alike. They now copy each value whole. A value with a tab or a line break, or one that starts with a double quote, is quoted the way spreadsheets read pasted TSV (inner quotes doubled), and a JSON object is copied verbatim. The copy caps (32 MiB, 100,000 lines) still bound the text.
- **Bezeled controls in the inspector** (Known issues): on the Mac Mini (macOS 27, dark) the inspector's push button and tab bar draw fully in the window. The "only selected parts" look came from offscreen pane captures (`appkit.WritePNG`), which also drop the bold title and use light-mode text colors. Smoke checks of inspector drawing now sample the window capture (`appkit.WindowInk`, `appkit.WindowMeanColor`). Closed without a drawing fix.
- **SQL in Details, as written and highlighted** (requested 2026-11-29; the way to show it was decided with the user on 2026-12-01): job, view, materialized view and SQL routine rows show the SQL exactly as BigQuery stores it, so a job's SQL matches what ran, with syntax colors. Before, they were formatted with bqfmt and fell back to the raw text without a word when bqfmt failed, and a view's query was parsed by bqfmt on the main thread with no size cap. Routines with an unset language (SQL procedures and table functions) are SQL; JavaScript, Python, Java and Scala bodies stay plain monospaced text.
  - Over 64 KiB (`MaxShownSQLBytes`) a row shows the first 64 KiB, cut on a rune boundary, and a closing comment `-- … N more not shown (Copy SQL or Open in Editor gives all of it)`. Highlighting keeps its 64 KiB cap (`MaxHighlightBytes`).
- **SQL row menu** (requested 2026-11-29: a right-click Format SQL in the view and job inspectors): an SQL row, in Details and in the Job information tab, offers:
  - **Copy SQL:** the whole SQL in the form shown, never the 64 KiB cut. It replaces Copy Value and Copy Property and Value on those rows.
  - **Format SQL** / **Show as Written:** formats the row in place with bqfmt and the editor's formatter options, in a goroutine, one format at a time per outline with one pending (a newer request replaces it). While it runs the item reads "Formatting…", disabled. The choice is per row and is forgotten when Details reload. A scalar or aggregate function body is an expression, formatted as `SELECT <body>` with the 7 SELECT columns stripped back off; only when every continuation line carries them and no string literal or comment spans lines, since bqfmt keeps such text verbatim. Otherwise the menu says it can't format.
  - Over 64 KiB (`MaxFormatSQLBytes`) the item reads "Format SQL (over 64 KiB)", disabled, and nothing is parsed: bqfmt took 1.7 s for 240 KiB in the test VM, and parse trees from about 128 KiB grow the parser's WASM memory for good. When bqfmt cannot parse the SQL, the status bar shows `✕ Format SQL: <first line of the error>` and the item reads "Can't Format: <reason>", with the whole reason in its tooltip. Context-menu items now show their tooltips.
  - **Open in Editor:** see the next item. Other rows keep Copy Value and Copy Property and Value; Open in Editor no longer appears on Source URIs or JavaScript bodies. The menu's items do nothing when Details reloaded after the menu was built (a finishing run refreshes the Job tab), so a query is never named after one job and filled with another's SQL.
- **Open in Editor and History double-click open a new query** (the user, 2026-12-01: "it must open in a new query rather then replacing the current query"): the whole SQL, in the form shown, goes into a new query `Query of <id>` (the job ID, or the object's full ID) in the workbook ⌘N would use, or a new workbook when there is none. The open query is saved first and left alone, and the sidebar stays as it is (`openSQLShowsWorkbooks`). Characters a file name cannot hold become `-`, the ID is cut at 200 bytes on a rune boundary, and a taken name gets `-2`, `-3`, … (`store.Library.CreateNamedQuery`, `Workspace.NewNamedQuery`). Past `store.MaxNewQueryTextBytes` (16 MiB less the 56 bytes of the new file's ID header and closing newline) it says `✕ Open in Editor: the SQL is over the 16 MiB query limit` and creates nothing. History's Insert SQL into Editor still inserts into the open query, and a double-click in Runs still opens the run's results.
- **JSON tier bounds on Apple silicon** (Verification still owed; User feedback round 3, "JSON syntax highlight limit"). **Provisional:** these numbers come from a first run on the M4 Mac Mini (1920x1080 at 1x, 100 Hz) while another session's test binary was busy; a clean rerun will replace them, and the constants are unchanged.
  - The colored tier is quadratic. The call `TextView.SetSpans` with the theme's colors takes 35 ms at 51 KiB, 0.3 s at 211 KiB, 3.4 s at 857 KiB and 51 s at 3.4 MiB. Plain text takes 3.5 ms plus 0.058 ms per KiB (50 ms at 857 KiB, 205 ms at 3.4 MiB). Colored text also adds 11–13 ms to every Core Animation commit. The old probe `TestRowJSONTierProbe` missed this: its pane has no shell, so its colored text had no colors. The new probe `TestRowJSONCostProbe` times the app's path step by step, and `TestSpansCostProbe` splits `SetSpans` to find the quadratic step.
  - With a 100 ms budget from click to shown, colored text meets it up to about 96 KiB and plain text up to about 1.3 MiB. Both bounds stay, 64 KiB colored (about 62 ms) and 1 MiB plain (about 65–75 ms), with a margin for denser rows, Retina displays and Intel Macs. Memory at the bounds is small: about 6 KiB of malloc heap and 4.6 KiB of Go spans per KiB colored, about 2 KiB per KiB plain.
- **Checks:**
  - Schema JSON: a golden test against bq's own formatter on a schema with every API field, nested records and escapes; bound tests across the 32 MiB copy cap with controls at it; a 10,000-column, 15-level schema round-trips. Cache tests cross the 64-entry cap and the TTL with an injected clock, under `-race`. VM tests count `tables.get` and `jobs.get` calls: one per uncached copy and none on the main thread, one per re-click, none for clicks on the shown job, one retry after a failed load. Smoke checks `schema-json-*` (with `schema-json-cap-control`) and `history-reclick-*` and `runs-reclick-*` (inspects, shown-noop, control).
  - Toggles: `TestToolbarTogglesDrawNoTitle` covers each first-responder place with the inspector open and collapsed, counting `setTitle:` calls and requiring icon-sized buttons; master's `split_darwin.go` fails it with a 65 pt toggle. The removed `TestToolbarTogglesKeepTheirTitle` passed with the defect present. Smoke flow `toolbar-toggles` (after `inspect`): `toolbar-toggles-no-title`, `toolbar-toggles-tooltip`, `view-menu-toggle-titles` and `edit-menu-window-focus`, which aborts the app with master's `EditorFocused`.
  - Preview: VM tests for the prompt (no text over it, texts and estimate, late estimate dropped, estimate kept when reshown, button inside); `TestPreviewEstimate*` (eviction at 65 with a control at 64, expiry at 10 minutes with a control at 9 min 59 s, timeout, cancel); byte-limit tests with a control without a limit; `TestGridMaxRows` and `TestPreviewStopsAtThePreviewSize`; label tests at 62, 63 and 64 user labels and at 63 and 64 characters; TSV copy tests across the cap and with a leading quote. Smoke: `inspect-view-prompt-clear`, `inspect-view-prompt`, `inspect-view-button-accent`, `inspect-view-limit`, `preview-size`, `preview-copy-whole`, `results-copy-whole`, and the flow `preview-rows` (`preview-rows-cells` at inspector widths 440 and 300).
  - SQL: Linux tests for highlighting, the shown-SQL cut (control at exactly 64 KiB), `FormatBody` (expression refusal with controls) and its bound, query names and the new-query bound (at the bound the file is exactly 16 MiB and opens). VM tests for the row menu, format and show as written, the stale-result and stale-menu guards with controls, the format queue, the error status, Copy SQL, and History's double-click (Insert SQL into Editor as the control). Smoke flow `sql-details` (after `job-doc`): `sql-details-as-written`, `sql-details-format`, `sql-details-format-error`, `sql-details-routine`, `sql-details-copy`, `sql-details-job-tab`, `sql-open-in-editor` and `sql-history-open`.
  - Each new regression test was shown to fail without its fix, by swapping files in with `-overlay`.
- **Harness:** `make vm-test` now passes `-test.timeout` to every test binary (`VMTEST_TIMEOUT`, 10 minutes). A ui.test that stalled in its first main-queue dispatch had run for 62 minutes and skewed every timing on the Mini.
- **Open:**
  - Make the colored JSON path linear (`beginEditing`/`endEditing` around the attribute loop, or rendering attributes), then measure again on a quiet Mini; the colored bound could then rise toward the plain one. **Done** (see "Inspector JSON on TextKit 1 (2026-12-02)"): TextKit 2 was the cost, not the attribute loop.
  - The Mini's general pasteboard is shared: `make vm-test` takes no lock, and its copy tests clobber smoke runs' copy checks and each other (`results-copy-whole`, `json-copy-row-forms`, `TestResultsCopyAll`, the Copy SQL tests). Either tests and smoke copy checks use a private pasteboard (`NSPasteboard pasteboardWithUniqueName`), or `vm-test` takes the VM lock. **Done** (2026-12-03): `vm-test` holds the test Mac locks.
  - Run Again (`CheckRunSQL`, `NewRunQuery`) still checks SQL against the whole 16 MiB, so its new query can be up to 56 bytes too large to open. Open in Editor uses `store.MaxNewQueryTextBytes`; Run Again should too. Both write and read back up to 16 MiB on the main thread.
  - Format SQL over 64 KiB, and `FormatBody`'s time on the Mini: `go test -modfile=dist/puregomod/go.mod -run '^$' -bench FormatBody -count 5 ./internal/app` on idle P-cores, or the darwin test binary on the Mini with `-test.run '^$' -test.bench FormatBody -test.count 5`. Time `BenchmarkSchemaJSON10k` the same way. No timing is claimed.
  - A preview that BigQuery answers without creating a job may leave its labels unrecorded. The prompt's "up to N rows" is fixed when the prompt opens. The over-limit warning compares bytes processed with the limit, so a limit under on-demand billing's 10 MB minimum gets no warning. The prompt wraps a hyphenated billing project at its hyphen at 300 pt and below. Copy Rows writes NULL as `null`, the same text as the string "null".
  - A job fetch in flight runs to its 30 s timeout after its window closes, and a fetch superseded by a non-job object runs to its end (cancelling it means editing `setActions`, which the ⌘-click work rewrote).
  - Whether the corporate Mac shows the same; only the Mini was checked.
- **Merge with column sorting:** column sorting, merged first, also gave the fake backend dry runs, at 100 bytes per row of the LIMIT or the re-sorted table. The fake keeps that estimate and answers `FakeDryRunBytes` (1.21 TiB) only for a preview query (`SELECT * FROM <table> LIMIT n`), which only views and materialized views dry-run and which `inspect-view-prompt`, `inspect-view-limit` and the view prompt's VM tests expect; `DryRunBytes` still overrides both (`TestFakeDryRunPreview`, with LIMIT-query and re-sort controls).
- **Merge with ⌘-click:** the ⌘-click work, merged first, also creates queries with text (Query in New Query). One helper, `Shell.createQuery`, now makes every new query: Untitled-N or a given name (`-2`, `-3`, … when taken, through `Workspace.NewNamedQuery`, which removes a file it cannot open), holding text, in the selected workbook or a new one. Query in New Query and Open in Editor (History's double-click included) leave the sidebar as it is; ⌘N still switches to Workbooks. The VM test `TestNewQuerySidebar` pins the three; with the three swapped (an `-overlay` build), it fails, and so do `TestCommandClickExplorerTable`, `TestDetailsOpenInEditorNewQuery` and `TestHistoryDoubleClickOpensNewQuery`. The explorer menu tests list both Query in New Query and Copy Schema as JSON.

### Inspector JSON on TextKit 1 (2026-12-02)

The open item from inspector round 2, "make the colored JSON path linear", with higher tier bounds (requested 2026-12-02: "we should fix this if possible and increase limits"). Branch `worktree-fix+inspector-linearity`.

- **Cause:** NSTextView's TextKit 2, not the attribute loop. The probe `TestSpansCostProbe` (`internal/appkit`, `BQUI_ROWJSON_PROBE=1`) split the work on the M4 Mac mini. On indented JSON, TextKit 2 took about 1.3 ms per KiB with colors (1.28 s at 1 MiB) and 0.9 ms per KiB without (0.94 s at 1 MiB). Building the attributed string took 55 ms at 1 MiB, and `beginEditing`/`endEditing` changed nothing, on the attributed string or on the text storage. The earlier reading of a quadratic curve came from wide rows; on indented rows the cost was linear but heavy.
- **Fix:** `appkit.NewTextView` builds its NSTextView with `initUsingTextLayoutManager:NO` (TextKit 1) and non-contiguous layout. The view is used only by the inspector's row JSON. Indented JSON, set and drawn, median of 3 warm runs:

  | Size | TextKit 2, colored | TextKit 1, colored | TextKit 1, colored, to the end | TextKit 2, plain | TextKit 1, plain | TextKit 1, plain, to the end |
  |---|---|---|---|---|---|---|
  | 64 KiB | 77 ms | 7.2 ms | 14 ms | 45 ms | 2.0 ms | 6.7 ms |
  | 1 MiB | 1.28 s | 63 ms | 75 ms | 942 ms | 4.8 ms | 13 ms |
  | 8 MiB | — | 487 ms | 525 ms | — | 24 ms | 49 ms |

  Contiguous layout, TextKit 1's default, took 645 ms to scroll to the end of 1 MiB colored, so the view allows non-contiguous layout.
- **What still costs:**
  - **Colored values:** each costs about 0.7–0.8 µs, however long. A row of one-digit numbers has 340,787 at 1 MiB and takes 276 ms colored, against 63 ms for 1 MiB of objects (81,516). The call `setAttributes:range:` with a dictionary per color cost the same as `addAttribute:value:range:`.
  - **Long lines:** a drawn line is laid out whole, about 0.35 ms per KiB with or without colors and in either layout mode: 23 ms at 64 KiB, 90 ms at 256 KiB, 370 ms at 1 MiB and 850 ms at 8 MiB. A pane shows dozens of lines at once.
- **New tiers** (`app.ShownRowJSON`):
  - **Shown** up to 8 MiB of indented JSON (`RowJSONPlainBytes`, was 1 MiB), the most `results.IndentRowJSON` lays out. Past it, the note gives the size and line count as before.
  - **Colored** while the shown text holds at most 100,000 keys and values (`RowJSONColorRuns`, about 80 ms), instead of up to 64 KiB. About 1.2 MiB of objects, or 300 KiB of small numbers, stays colored. Past it the text is plain, after the note "Shown without colors: the row has N keys and values, more than 100,000." The function `results.CountJSONValues` counts them without keeping spans.
  - **Long lines are cut** at 4,096 characters, followed by "… N more characters" in the secondary color, as in the JSON view (`app.JSONLineRunes`, which the JSON view now reads too). Each part between cuts is tokenized alone, so a string cut short ends at its note and the next line's colors are unchanged. The copy button and Copy Row as Indented JSON still copy the whole row: they lay it out again from the row.
- **Measurements:** taken while the macOS guest `bqui-vm1` on the same Mini used 30–170% of one core (another session's smoke). Each run was a single process on the main thread, one invocation per hold of the VM lock. The raw logs were not kept; rerun the probe with `BQUI_SPANS_SHAPE` set to `indented`, `numbers` or `longline` to reproduce them.
- **Checks:** Linux tests at each bound with a control: 100,000 values colored and 100,001 plain; 8 MiB shown and one byte over only a note; a line of exactly 4,096 characters whole and one over cut, in two-byte runes, with the spans checked. Further Linux tests cover `cutLongLines` (newlines, a last line without one, several cuts, runes) and `CountJSONValues` against `JSONSpans`. The darwin test `TestInspectorRowJSONLineCut` checks the note's color, colored and plain, with a row without long lines as the control; `TestInspectorRowJSONPlainTier` crosses the run bound. The darwin test `TestTextViewTextKit1` pins TextKit 1 and non-contiguous layout, with NSTextView's default as the control. With master's files swapped in through `-overlay`, `TestTextViewTextKit1` and `TestInspectorRowJSONLineCut` fail. The full `make vm-smoke` passed every check except `config-folder-format`, which fails on this branch's base `d7cc0a5` too; master fixed that check since (`4f190df`).
- **Open:** time the app's whole path at the new bounds with `TestRowJSONCostProbe` (branch `chore/inspector-probe`, `1a089c6`) on a quiet Mini; the first run is under "Verification still owed". Look at TextKit 1 on screen: selection, Copy, the font zoom and dark mode.

### Polish round (2026-12-03)

A GUI review listed 18 defects. Eight chains fixed them, each planned, implemented and reviewed on its own branch from master `7e47df2`, then merged on `integrate/polish-2026-12-03`.

- **perf-bridge** (items 1, 3a): arm64 builds take the objc fast paths by default; `BQUI_OBJC_SAFE=1` still turns the valve on, and an unknown value logs a warning. Profiles and every smoke phase record the objc mode. The target `make vm-profile` passes `VM_PROFILE_ENV`, and `make vm-test` holds the test Mac locks.
- **workbook-bound** (item 2): a workbook folder lists at most 5,000 entries and the Workbooks tree at most 20,000 folder entries, each with a note at the cut. Listings are cached by folder modification time and invalidated by the app's own writes and on activation. Menu validation and ⌘1 to ⌘9 read the cache, not the folder.
- **graph-fonts** (items 4, 9): text on a hot stage of the execution graph picks a colour with 4.5:1 contrast against the node's actual fill (`colorscale.Readable`), in both appearances and with custom themes. The graph, the pop-up menus, the chart and the usage popover follow `[ui.appearance] font_size`. A Linux test rejects literal point sizes in `internal/ui` and `internal/appkit`.
- **results-pane** (items 7, 11, 15): the run status reads "3.2 slot-s · <$0.01"; Export as… is a native titled button. The grid menu puts Copy Cell Value, Copy Formatted Value and Copy Rows first, with the other copies in a Copy ▸ submenu; smoke checks find submenu items by path (`appkit.FindMenuItem`). A test pins that a null inside a repeated record shows as italic *null*.
- **menus-keys** (items 12, 13, 14, 16): Help shows the bundled docs in an in-app window that never leaves its pages. There are View commands for the bottom tabs (⌃⌘1 to ⌃⌘7), the inspector tabs (⌃⌥⌘1 to ⌃⌥⌘3) and Show Explorer (⌥⌘0), and F12 goes to the definition. Fix All Lint Problems, Go to Definition and End Session are enabled only when they apply. Pane commands read Show or Hide by state, and the table menu offers Query in Current Query and Query in New Query. Closing the last window or quitting asks about unsaved Settings edits.
- **window-status** (items 5, 6, 17): a window's title is its query and its subtitle the workbook, with the edited dot. The status bar hides an empty cost segment and names service issues beside ⚠. Errors go through `Shell.fail`, which replaces the "✕ " prefix. A window whose query cannot be saved stays open with the error.
- **empty-sidebar** (items 8, 10, 18): History says when it is loading, empty or without a match, and the inspector's Details says when there is nothing to show. A new layout's sidebar is 240 pt, scaled by `font_size`, and the Explorer and Workbooks switch is inset like the filter. Clearing the explorer filter restores the expansion from before the filter.
- **editor-sync** (item 3b): the page reports edits as deltas checked by a checksum, and Go asks for the whole text again on a mismatch; a quick switch sends the whole text. The page keeps a focus that moved during a switch.
- **At the merge:** closing the last window saves its query first, keeping the window when the save fails, and then asks about Settings. Text typed just before that close reaches the file through the quit path (`TestLastWindowKeepsLateTyping`). The first full smoke showed that the editor sometimes took the focus back after a ⌘1 to ⌘9 slot key, because the page trusted `document.hasFocus()`, which WebKit updates late. The page now asks Go (`wantFocus`), and Go answers only while the web view is still the key window's first responder (`TestEditorFocusRequestKeepsOtherView`).

**Decisions to confirm**
- Status wording "3.2 slot-s · <$0.01", and Export as a toolbar-style glyph and title rather than a recessed bezel.
- Copy submenu names: "All", "All as NDJSON", "Visible Rows as Image".
- ⌥⌘0 for Show Explorer next to ⌥⌘1 for Workbooks, ⌃⌘1–7 and ⌃⌥⌘1–3 for the tabs, and "Query in Current Query" / "Query in New Query".
- Help as an in-app WebKit window rendered with goldmark, with `docs/help.md` as its index.
- The graph scales as a whole with `font_size`; in dark mode the hottest nodes' flag turns almost white to keep 4.5:1.
- Caps of 5,000 entries per folder, 20,000 in the tree and 16 cached listings; the slots refresh on activation rather than with a file watcher; a cap note's menu still offers Rename… and Move to Trash….
- Title is the query and subtitle the workbook; library queries show only the edited dot; the cost segment hides without an estimate.
- A 240 pt default sidebar, and the switch at the leading inset rather than full width.
- The editor's focus request waits for Go to confirm that the web view is still the first responder, lapses after 1.5 s, and is skipped when the user selected text outside Monaco.

**Measurements owed** (none is claimed; each needs a quiet Mini)
- perf-bridge AB1, safe mode on against off: `GATE_WAIT=1200 ab.sh ab1 idle,query,scroll-seq,scroll-random,autofit,copy,json,query-storage,scroll-random-storage,explorer,explorer-filter,editor,editor-typical,editor-burst 5 safe1:bqui-ab1:BQUI_OBJC_SAFE=1 safe0:bqui-ab1:BQUI_OBJC_SAFE=0`. The scripts (`ab.sh`, `gate.py`) are in the coordinator's scratch folder `perf-bridge/`. The first try stopped after 25 minutes because one P-core stayed busy.
- perf-bridge AB2, results perf at `7801b06` against the tip, and the step-6 decision on decoding off the UI thread, which waits for the `scroll-random-storage` op p95 (one warm-up read 2.45 ms, against the 16 ms threshold; not a measurement).
- editor-sync, base against tip: `make vm-profile PROFILE_ONLY=editor,editor-typical,editor-burst`, for `js_sum_sum`, `js_sums`, `js_recv` and RSS.
- graph-fonts: `BenchmarkNodeInks` with the bench overlay, pinned to an idle P-core.
- workbook-bound: the cost of rereading the Workbooks tree on the main thread at each activation.

**Known issues and follow-ups**
- **bqui-vm1's WindowServer wedged** (2026-12-03, about 1 in 100 guest launches): every app blocks in its first window call, and a smoke run hangs until someone kills it. Proposed harness fix in `~/.cache/bqui-wt/polish-resultswindow-hang.md`: a 20 s WindowServer check before `vm-smoke` and `vm-restore`, and a watchdog that turns a long main-thread stall into a failed report. Until then, run on the Mini with `VM_SLOTS=owl@mac.home.arpa` and restart the guest after a wedge.
- Opening a results window logs 128 broken layout constraints.
- An open health popover does not follow a live `font_size` change.
- Compose still calls `focus()` on its own input from Go, outside the editor's focus request.
- Image copy, a refused copy and a failed column-style load still report through `Notify` as information, not as errors (window-status m5).
- File ▸ Open and Go to Definition have no focus check in the smoke.
- The Workbooks tree rereads on every activation; its cost is unmeasured (see above).
- The darwin test `TestEditorFocusRequestKeepsOtherView` has no negative control, and it skips in `make vm-test`: test binaries started over ssh never get a key window (checked 2026-12-03), and `make vm-test` runs without `-v`, so the skip does not show. The test `TestSwapsInOneTurnLogNoConsoleError` skips there for the same reason.
- The negative control of `TestLastWindowKeepsLateTyping` is owed: run `~/.cache/bqui-wt/polish-integrate-scratch.DJWEfh/ui-arm64-negctl.test -test.run TestLastWindowKeepsLateTyping` on the Mini under the VM lock. It must fail.

### Temp Tables group (2026-12-03)

Requested 2026-12-03: a Workbooks group for the tables the open query creates, with a `<Result>` row when it ends with a query. Branch `worktree-temp-tables`.

- **Rows:** the temp tables in the order they are first created, then `<Result>` when the last statement is a query (`SELECT`, or a pipe query without a sink). A name created by several statements is one row. Names are case-sensitive, as BigQuery's are: `Stage` and `stage` are two tables.
- **Finding them:** bqpls leaves temp tables out of `bqpls/documentTables`, and changing that needs a bqlang release. Instead, the tables loader also asks for `bqpls/statements`, and `internal/temptables` parses each DDL or script statement that mentions TEMP with the GoogleSQL parser bqui already links (`sqlorder.ParseScript`). `CREATE TEMP TABLE` statements nested in `BEGIN…END`, `IF`, `CASE`, `LOOP`, `WHILE`, `REPEAT`, `FOR…IN` and exception handlers count; queries are not searched. The finder `app.TempFinder` keeps only the current statements' answers, so an edit reparses only the statements it changed. A statement that does not parse is counted in a note.
- **Click:** a row moves the editor to its `CREATE` (the last statement for `<Result>`) and focuses it. Its menu has Preview, Go to Statement and Copy Name. ⌘-click opens no query.
- **Preview** (`app.FindTempTable`) reads the open query's last run (not a re-sort). A script runs each statement as a child job, listed newest first. For a temp table, the newest child job that created or dropped a table of that exact name in the script's `_script…` dataset decides. The name and table come from the job's `ddlTargetTable`; only a job without one has its statement text parsed. A permanent table with the same name, such as `CREATE TABLE ds.t AS SELECT * FROM t`, does not count. In a loop, that is the last iteration. A newer `DROP` means "dropped in the last run". For `<Result>`, the newest `SELECT` statement's destination is used. A run that is not a script uses its own destination. Child jobs that evaluate expressions are skipped. One lookup reads at most 1,000 child jobs (`MaxTempChildJobs`) and names the cut when it reaches it.
- **Fake backend:** SQL with several statements, split at a semicolon that ends a line, records child jobs (`internal/app/fake_script.go`), listed only under their parent's ID.
- **Checks:** Linux tests cover the finder (every block kind, offsets in UTF-16, the 1 MiB bound with a control under it), the group's rows and notes, and the lookup: a loop's newest iteration, a later DROP, IF NOT EXISTS skips, expression child jobs, names that differ only in case, a permanent table with a temp table's name, a job without a DDL target, and the 1,000-job cap with a match at the last job read as the control. The darwin test `TestTempTablesRows` covers rows, menus, Copy, the click and the saved fold. The smoke flow `temp-tables` covers the click, Preview before and after a run, and a query with only a result. The full `make vm-smoke` passed (485 checks, none failed), and so did `make vm-test`.
- **Checked on BigQuery** (2026-12-03, `TestLiveTempTables`, build tag `live`): every temp-table child job fills `ddlTargetTable` with the declared name in a `_script…` dataset, for `CREATE`, `CREATE` with a column list, `REPLACE` and `DROP`; the destination table names the same table. The test runs a script with `Stage` and `stage`, a `FOR` loop, a later `DROP`, a `CREATE` inside `IF` and a final `SELECT`, then reads the rows of each table found: `looped` holds the last iteration's value, and `<Result>` is the anonymous table in another hidden dataset. The first run found that names are case-sensitive (`stage` does not resolve to `Stage`); the lookup had matched them case-insensitively. Not run on BigQuery: a permanent table with a temp table's name, which needs a dataset to write to.

### Date and time formats (2026-12-03)

Requested 2026-12-03 ("format options for date and timestamp columns"); the formats below were chosen with the user the same day. Branch `worktree-format-dates`.

- **Menu:** Format › gains two submenus for date and time columns. A submenu lists only the formats that change the column's text, so a DATE column has no Date, Seconds or ISO 8601, and a STRING column has neither submenu (decided 2026-12-03: "we should not even show timestamp options for date columns"). The numeric formats stay listed and disabled on other types, as before.
  - **Changed later on 2026-12-03** ("We should only show options for the data type … Format > {either timestamp or numeric options}"): Format › lists only the formats that suit the column's type, with no disabled items. A numeric or BOOL column shows Default and its number formats. A date or time column shows Default, then the Date & Time sections below directly in Format › (the Date & Time › submenu is gone), then Time Zone › on TIMESTAMP. Format is disabled on a column no format suits (STRING, BYTES, JSON, GEOGRAPHY, ARRAY, STRUCT, …). `colstyle.Sections` gives the sections per type.
- **Date & Time** formats, in four sections. Examples are for `2024-03-05 14:07:09.25`:

  | Format | DATE | DATETIME | TIMESTAMP (UTC) | TIME |
  |---|---|---|---|---|
  | Date | — | `2024-03-05` | `2024-03-05` | — |
  | Seconds | — | `2024-03-05 14:07:09` | `2024-03-05 14:07:09 UTC` | `14:07:09` |
  | Month | `2024-03` | `2024-03` | `2024-03` | — |
  | Month (Name) | `Mar, 2024` | `Mar, 2024` | `Mar, 2024` | — |
  | ISO 8601 | — | `2024-03-05T14:07:09.25` | `2024-03-05T14:07:09.25Z` | `14:07:09.25` |
  | Mac Style | `Mar 5, 2024` | `Mar 5, 2024 at 2:07:09 PM` | `Mar 5, 2024 at 2:07:09 PM UTC` | `2:07:09 PM` |
  | Mac Style (Date) | — | `Mar 5, 2024` | `Mar 5, 2024` | — |
  | Brazilian | `05/03/2024` | `05/03/2024 14:07:09` | `05/03/2024 14:07:09 UTC` | — |
  | Brazilian (Date) | — | `05/03/2024` | `05/03/2024` | — |
  | Brazilian (Extended) | `5 de março de 2024` | `5 de março de 2024, 14:07` | `5 de março de 2024, 14:07 UTC` | — |
  | Brazilian (Extended, Date) | — | `5 de março de 2024` | `5 de março de 2024` | — |
  | Brazilian Month | `mar/2024` | `mar/2024` | `mar/2024` | — |
  | Relative | `2 days ago`, `today` | — | `3 h ago`, `in 12 min` | — |

  The table in `internal/colstyle/style.go` (`kinds`) and the test `TestDateFormats` hold these forms.
- **Fixed forms:** Seconds truncates the fraction, so `23:59:59.9` never shows the next day. Month (Name) is English and the Brazilian forms are pt-BR on any Mac (decided 2026-12-03). Mac Style follows the region: on a Brazilian Mac it writes `5 de mar. de 2024 14:07:09`.
- **Relative** is English and rounds down: under a minute `just now`, then minutes, hours, days up to 29, 30-day months up to 11 and 365-day years. A DATE counts calendar days from today in the Mac's zone. DATETIME has no Relative, since it has no zone. One app-wide timer redraws, once a minute, the grids that show a Relative column.
- **Time Zone ›**, on TIMESTAMP columns only, offers UTC (the default), America/Sao_Paulo and Local (Mac) (decided 2026-12-03). The zone applies to Default too, which shows the raw text in that zone: `2024-03-05 11:07:09.250000 -03`. Picking a format keeps the zone, and picking a zone keeps the format. America/Sao_Paulo is saved by name and shows the same on any Mac; Local follows the Mac's zone as it changes.
- **The zone is always visible.** The raw text says `UTC`, so every TIMESTAMP form with a time of day ends with its zone (`UTC`, `-03`, `EST`), and ISO 8601 ends with `Z` or `-03:00`. A date-only form cannot, so the column title's tooltip names the format and zone: "created_at · TIMESTAMP · Brazilian (Date), in America/Sao_Paulo". The title is italic whenever the text differs from the raw text, a zone other than UTC included.
- **Local Time is retired.** Its saved records (`{"kind":"localtime"}`) load as Default in Local (Mac) and look the same. The saved form adds an optional `zone`; an unknown zone drops that part of the column with a log note.
- **Code:**
  - `internal/datefmt` (pure Go) compiles Unicode date patterns once and writes them with a language's names. It also writes Relative.
  - `appkit.DateStyle` reads the Mac's medium date and time patterns and the month and weekday names from `NSDateFormatter` once, and again on region changes, so cell drawing makes no Objective-C calls.
  - `results.ParseCivil` reads DATE, DATETIME and TIME text for the formats and the charts, which used their own copy.
- **Bounds:** a pattern is at most 128 bytes, a name 64 bytes, and DATE, DATETIME and TIME text 32 bytes (`results.MaxCivilBytes`, as the charts had). A Mac pattern with a letter `datefmt` does not know, or a missing name, falls back to the en-US style with a warning in the log. Tests cross each bound with a control just under it.
- **Checks:**
  - Linux: every format on every type in UTC, São Paulo and a New York local zone, with the midnight cases where the zone changes the day or month. Also the raw fallbacks (unparsable text, type mismatches, the zero Formatter without São Paulo), the menu sections per type, `localtime` decoding and Relative's units.
  - Mac Mini: `TestDateStyleMatchesAppKit` writes the medium styles of en_US, en_GB, pt_BR, de_DE, fr_FR, es_ES, ja_JP, zh_CN and ko_KR exactly as `NSDateFormatter` does, at 14:07 and 00:05. The test `TestResultsColumnStyles` drives the two submenus, the cells, the italic title and the tooltip.
  - Smoke: `results-format-dates` (column-styles flow) checks created_at in Brazilian (Extended) and São Paulo, Copy Formatted Value, Mac Style, Relative and Reset Column. The check `restore-column-styles` saves Brazilian in America/Sao_Paulo and checks it after the relaunch.
- **Open:**
  - Show an example from the column's first value next to each Date & Time item.
  - ~~Hide the numeric formats on date columns too, for the same reason as the dates.~~ Done 2026-12-03; see Menu above.
- **Smoke runs (2026-12-03, on the Mini):** the full `make vm-smoke` passed 480 of 480 checks on `7c86ea3`, and `make vm-restore` passed 52 of 52.

### Job table buttons (2026-12-03)

- A job's Tables rows (Destination, DDL target, Renamed to, Referenced) carry the table's reference and show Copy ID and Preview icon buttons, pinned to the cell's trailing edge, in the inspector and in the Results' Job tab; the row's menu offers the same. Preview takes the kind the explorer lists for the table (a table when unlisted).
- A click on a table in the explorer or in a query's tables, Go to Definition and Show in Explorer open a collapsed inspector (`Shell.Inspect`) for the objects it describes. Projects and datasets, which a click unfolds, leave it as it is.
- Outline text cells take trailing icon buttons (`CellText.Buttons`); a cell with buttons is never reused for another row.

### Previews of partition-filtered views (2026-12-03)

- A view over a table with `require_partition_filter` cannot be previewed with a bare `LIMIT`. Its preview keeps the view's most recent data, filtered on the view's partition column, and says so in the estimate and the title.
- The first filter comes from bqlang v1.15.0's `Store.LatestPartition`, which works through the view, so authorized views preview too. The view's other filtered tables, and the first when that search fails, use the table's `INFORMATION_SCHEMA.PARTITIONS`. A plan keeps at most 4 filters. Each dry run and lookup is bounded by 10 s and the search by 15 s.
- A table preview of wide rows falls back to `tabledata.list` when the Storage Read API refuses a read session for the partition filter, as narrow rows already did.

### GUI state restore (2026-11-27)

The user asked for the GUI state to be saved and restored efficiently, with a way out of a bad state. Everything below is checked by `make vm-restore`, which runs four app processes on one state folder: `save` builds a layout and quits, `check` relaunches and verifies it, `safe` relaunches after a simulated crash at launch, and `migrate` starts from a layout saved before version 2 (below).

- **Two defects fixed:**
  - The cursor of a library query was reset to line 1 on every launch, because `Workspace.adopt` reopened the file with `Open`, which zeroes the cursor.
  - The inspector width and the editor/results divider were reset on every launch, because `NewShell` always applied the first-launch positions. AppKit also restores a nested split before the toolbar exists, which left the editor 52 pt too tall. The new `appkit.RestoreSplit` reapplies the saved positions once the window is set up.
- **Saved layout (`store.Layout`, one JSON row in `meta`):** one entry per window (at most 8), each with the window frame, the divider positions and collapsed panes, and its `store.UIState`: the sidebar section, the bottom tab, the inspected object, inspector tab and schema column order, expanded explorer containers (at most 64), folded workbooks and table groups (Job History until 2026-11-29), and the results shown at quit. Results come back through `Runner.Reopen`, which reads only the first window of rows. Layout version 2 (2026-11-29, step 3 of [multiple-windows.md](multiple-windows.md)) moved the frame and split sizes here from AppKit's autosave; a version 1 row becomes the first window, its frame and splits are read once from the old AppKit keys, and those keys are removed.
- **Per-query view state (`view_states`, keyed by window and file ID, newest 500 kept):** Monaco's cursor, selections, scroll and folds. It is restored on relaunch and when switching between queries. A window without a state for a query takes the newest state any window saved.
- **Cheaper writes:**
  - The editor page sends the text only when the model version changed, so cursor moves send the position alone and update one row with `DB.SaveCursor`.
  - `app.State` debounces writes for one second and skips a write when the encoded layout is unchanged.
- **No lost keystrokes:**
  - Every report from the page carries the key of its document, so a report that arrives after a switch is never applied to the next query.
  - The page flushes its pending reports before replacing a document, and a late edit is saved to the query it came from.
  - Quitting waits up to 1.5 s for the page's last reports, through `applicationShouldTerminate:`.
- **Recovery:**
  - Holding Shift at launch, or `bqui --reset-state`, starts with the default layout. The flag also forgets the window frame and split sizes.
  - bqui ▸ Reset Interface to Defaults… does the same while the app runs, but keeps the open query's view state, the results and the inspector.
  - A launch that does not survive 10 s or reach a clean quit leaves a `starting` marker. The next launch then skips the last results, explorer expansion, the inspected object and view states, and says so in the status bar.
  - Query files, run history and settings are never touched by any of these.
- **Not verified:** the Shift key check (`appkit.ShiftHeld`) could not be exercised over SSH in the VM.

### Settings file: `.bqlang/config.toml` (2026-11-28)

bqui and the bqlang tools share one configuration file, specified in bqlang's `docs/config.md`. A query follows the nearest `.bqlang/config.toml` above it, which decides `[format]`, `[lint]` and `[cost]`; the user file (`~/Library/Application Support/bqlang/config.toml`) fills in when no folder file exists and always supplies `[labels]`, the byte limit and `[ui]`. The design choices came from a planning session with the user: one file, sections named for users, no project, dataset or location, labels where the specific level wins, and the walk stopping below the home folder. A later session renamed the folder file from `bqlang.toml` to `.bqlang/config.toml` before any release: the `.bqlang` folder leaves room for snippets (`.bqlang/snippets/`), `.bq.toml` read as a file of Google's `bq` CLI, and folder and user files now share the `bqlang/config.toml` layout.

- **Done (merged into master on 2026-11-28, with bqlang `81a4305`):**
  - Each query's Monaco model is named after its file (`Workspace.DocPath`), and follows the file when the query or its workbook is renamed. Before this, the fixed URI `file:///bqui/tab-1.sql` hid every folder configuration from bqpls.
  - Model URIs are lowercased, because Monaco 0.57's LSP client lowercases them in `didOpen` but not in requests.
  - One `bqconfig.Loader` serves runs and the in-process bqpls. Runs carry the job labels and the strictest `max_bytes_billed`.
  - `[ui.editor]` (minimap, word wrap, rulers, tab size, line numbers, whitespace, sticky scroll, cursor style, bracket colors) applies at launch and whenever bqui becomes active.
  - The byte limit, cost warning and spill limit moved from `settings.json` to the user file, once; Settings keeps location and default dataset and opens the user file ("Open bqlang Settings File").
  - Coming to the front also sends `bqpls/reloadConfig`, so the in-process bqpls re-reads `[format]`, `[lint]` and `[cost]` for the open query after an edit in another editor. Before, its diagnostics kept the old configuration until the query was saved.
  - bqlang renamed `bqls` to `bqpls`, including the custom methods and the settings wrapper; bqui follows.
  - Smoke checks `config-folder-format`, `config-editor-options` and `config-bytes-limit`. They pass against the `.bqlang/` layout in the VM (2026-11-28).
- **Release:** done. bqui requires bqlang v1.3.0.
- **Open:**
  - Keybindings and snippets are done (see the 2026-11-29 status and "bqlang v1.3.0 integration").
  - "SQL Settings…" on libraries and workbooks, and a status-bar note naming the file that governs the open query. The Settings window plan covers the first part: see below.
  - **Settings window** (planned 2026-11-29): a VS Code-style window with User, Library and Workbook tabs, a searchable list of settings, a Monaco TOML view and markers naming the file that decides each value. Plan and decisions: [`settings-window.md`](settings-window.md).
    - **Built** (2026-11-29). bqui requires bqlang v1.8.0. The pieces are `internal/settings` (schema, rows, markers, search, write path), `internal/tomledit`, the page `settings.html` with `bqui-settings.js`, `internal/ui/settings_darwin.go`, and `WebView.Close`.
    - **Verified in the VM:** 17 smoke checks `settings-*` cover search and the sidebar, the check box, pop-up, text-field, Reset and label controls writing the files, an invalid value, the source markers, a file changed by another program, the Workbook menu, read-only and unresolved files, the TOML view (page state, a refused save, a good save, Save, Discard or Cancel on unsaved edits, Reload after a change on disk), the WebContent release on close, and six screenshots, light mode included. Smoke: 237 checks, 0 failed; `vm-test` and `vm-restore` pass.
    - **Measured** (`make vm-profile PROFILE_ONLY=settings-open,settings-closed`, one run in the VM): opening the window and each first tab visit take 118 ms at the median and 443 ms at the 95th percentile (the first open), with a longest main-thread wait of 436 ms; the TOML view is ready after 0.92 s. With the TOML view open, the WebContent processes hold 342 MB; after closing, 189 MB, and their count is back from 3 to 2.
    - **Rows are a table:** a stack view of all about 70 rows stalled the main thread for over a second in AppKit's layout pass; `appkit.ViewList` lays out only the visible rows. Not measured on a Mac yet.
  - Showing `[ui]` and configuration warnings in the app; they only reach the log and the status bar.
  - The `[ui]` theme and font size: themes still own fonts and the theme menu still owns the choice.
  - Open Folder for libraries outside `~/Documents/bqui/libraries`.
  - Application state (billing project, pinned and starred) still lives in `settings.json`.
  - In bqlang: removing `schema_dirs` and seeding its tests into the catalog cache; parsing `file://` URIs whose paths contain `#` or `%`; moving `[lint]` cache keys to flags.
  - A smoke check that an external edit of `.bqlang/config.toml` changes the open query's diagnostics on activation (bqlang covers the server side in `lsp/config_reload_test.go`).

### Big results and previews (2026-11-28)

Live probes against BigQuery (`internal/app/*_live_test.go`, build tag `live`) measured how results and previews load, from single rows of 10 MB with nested fields down to a few small rows. The fixes below are in master (`68f4905..02bf76e`). Each A/B ran on the same project and pinned CPUs, before and after.

- **Done:**
  - Tokens: every request gets the auth provider's current token. Before, a cached token went stale and runs failed with 401 after one hour.
  - `jobs.query` is read as a stream. When BigQuery creates a job and a Storage session is available, the inline rows are skipped and the rows come from the Storage Read API. Big single rows went from 36.5–42.7 s to 3.4–8.3 s, and 100 wide rows from 14.4 s to 4.5–5.2 s. Small results did not change beyond noise.
  - The fetch window is bounded in bytes as well as rows: 256 MiB for results, 32 MiB for previews.
  - The grid is told about the last rows of a burst (a trailing notify), keeps rendered rows sparse, and keeps at least 2 rows in its row cache. The inspector builds heavy value trees off the main thread.
  - Previews of tables with small rows (1 KiB or less on average) read a 100-row first page through `tabledata.list`; other tables use one Storage stream. A preview reuses the inspector's metadata and opens the session during the table lookup. First rows in the inspector went from 0.97–1.20 s to 0.33–0.43 s, and from the explorer from 1.11–1.44 s to 0.63–0.74 s.
  - A view's preview times out on its query only, so view previews of big rows now load (16 of 16, against 0 of 16 before).
- **Regressing regime:** reading a full 1,000-row preview window over REST takes up to 0.4 s longer, because it takes two requests.
- **Open:**
  - The first-page cap A/B: `TestLiveSmallPaths` with `BQUI_BIGROW_LIVE_MODES=optional_2k,optional_3k`. Today's 1,000-row cap costs 0.7–0.9 s for results of 1,500–2,000 rows.
  - An offline A/B of the grid changes (timeline, operations and benchmarks) against `2eee875`.
  - The inspector said "Could not load the preview in under 10 seconds", although the timeout now covers only a view's query. **Done** (cosmetics round).

### Menu cleanup (2026-11-29)

Branch `fix/menu-cleanup` removes menu items that make no sense where they appear: no Start Dictation, Emoji & Symbols or window-tab items, Copy and Select All only on read-only text, Find and Command Palette only while the editor has focus, and consistent names for the job SQL items.

- **Open, needs a Mac:**
  - Selectable labels (the error banner, outline cells) still show AppKit's full text menu while a selection is being edited, because the shared field editor is an `NSTextView`. Give it the read-only menu (`readOnlyTextDelegate`, `internal/appkit/textview_darwin.go`) through the window's field editor.
  - Check whether AppKit adds a second "Enter Full Screen" to View or Window next to ours.
  - Check whether `NSSplitViewController` already retitles "Toggle Sidebar" and "Toggle Inspector" to Show/Hide on validation; if not, set the titles from the pane state. **Answered (2026-12-01):** it does, in both focus paths; the smoke check `view-menu-toggle-titles` keeps it so (see "Inspector round 2 (2026-12-01)").

### bqlang v1.3.0 integration (2026-11-28)

bqui requires bqlang v1.3.0. The in-process bqpls already runs it, but bqui uses only part of what it offers. Monaco 0.57's built-in LSP client requests code actions, resolves them and sends `workspace/executeCommand`, so some of the features below may already appear in the editor. None has been checked in bqui yet.

- **Fixes:**
  - **Done:** per-diagnostic quick fixes and "Disable CODE for this line". Monaco's client echoes diagnostics without their code and data, so bqpls matched none; the bridge now restores them from the last published diagnostics (`3d5ebc1`). Smoke check `editor-quick-fix`.
  - **Done:** Query ▸ Fix All Lint Problems and the editor's context menu apply `source.fixAll.bqpls` through Monaco's generic code action command, because Monaco's own Fix All never enables with this client (`5343c2e`). Smoke check `editor-fix-all`.
  - Fix on save, an option off by default, like the bundled VS Code client's `bqpls.lint.fixOnSave`.
  - "Explain Rule" (`bqpls.explainRule`) from a diagnostic's hover, and diagnostic links to the rule docs (`codeDescription`).
  - Lint levels: v1.3.0's rule sets (`@default`, `@all`, `@ast-only`, `@semantic`, `@fixable`, `@safe-fix`) work in `select` and `ignore`. bqui could offer the off, basic and restricted levels users asked for on top of them instead of listing rule codes.
- **Snippets: done** (`187076d`, `8378d36`, smoke check `editor-user-snippet`).
  - bqui reads `*.code-snippets` and `sql.json` in VS Code's format, with comments and trailing commas allowed. It reads them from the `.bqlang/snippets/` folder of the query's folder and of each folder above it, stopping below the home folder as the configuration walk does, and from `snippets/` next to the user's `bqlang/config.toml`.
  - A snippet in a nearer folder hides one of the same name further out. Entries scoped to other languages are skipped.
  - The snippets reload on a worker goroutine when the open query moves to another folder and whenever bqui becomes active.
  - Bounds: 1 MiB per file, 64 files and 1,024 entries per folder, 2,000 snippets in all, each with a warning in the log and the status line.
  - Open: a bqpls-side feature if the bqlang command-line tools should share snippets.
- **Metadata refresh: done** (`da4cd70`, `6a047a4`, smoke checks `refresh-table-metadata` and `refresh-all-metadata`). The explorer's context menu on a table, view or other table-like object has Refresh Metadata, and View ▸ Refresh All Table Metadata covers every cached table. The request runs off the main thread with a 10 s bound, and the status line reports what bqpls did or why it refused. Open: the same action in the inspector's header.
- **Completion: done.** The `SELSELECT` defect is gone (smoke check `editor-completion-replaces-prefix`).
- **Measurements:** rerun `make vm-profile` to see the editor and memory gains of v1.3.0 in bqui (outline per changed statement, fewer re-analyses, parser memory). Do it on an idle host, with the A/B against `f991274`.

### Charts tab (planned 2026-11-29, merged in `3e25a0c`)

A Chart bottom tab after JSON draws a query's results natively with `appkit.NewCanvas` and the helpers in `internal/appkit/draw_darwin.go`, as the execution graph does. It reuses the merged pure packages `internal/chart` (axes, ticks, downsampling) and `internal/numfmt` (labels), and needs no new dependency. The decisions below were made with the user on 2026-11-29.

**Status: done on branch `worktree-feat+charts` (2026-11-30), merged in master `3e25a0c`.** Five work chains, each planned, implemented and reviewed, then a polish round. The branch tip passes the per-commit gate, and its tree matches the commit that passed `make vm-test` (28 of 28 packages), `make vm-smoke` (313 checks) and `make vm-restore` (45 checks) in the VM.

- **What shipped:**
  - `internal/chartdata` reads the cached rows with `results.Grid.ScanRows` and builds what the view draws. One budget of 128 MiB (`chartdata.MaxChartBytes`) bounds the memory of every chart in every window. A chart cut by that budget catches up when memory frees, through a reservation that two windows cannot both claim.
  - `internal/colorscale` holds the statistics, the gradient and the three series palettes. Only the standard library is imported, so the result-grid Background feature can reuse it.
  - The log10 axis is in `internal/chart`.
  - Saved picks and their launch cleanup are in `internal/store` and `internal/app`.
  - The Chart tab and its drawing are in `internal/ui` and `internal/appkit`.
- **Measured** (pinned to an idle P-core thread, 5 runs each; records only, with no earlier version to compare against):

  | Case | Time per build |
  |---|---|
  | Line, 1,000 rows | 0.27 ms |
  | Bar, 100,000 rows, 50 categories, 3 Y | 13.6–13.8 ms |
  | Line, 1M rows, 2 Y, 20-value breakdown | 153–159 ms |
  | Bar, 1M rows, 10,000 categories and 10,000 breakdown values | 132–137 ms |
  | Heatmap at its 500 × 100 cap, 1M rows | 117–127 ms |
  | 32 NUMERIC Y over the 450,560 rows the budget holds | 2.56–2.62 s |
  | Scanning 1M rows spilled to disk | 380–391 ms |
  | Hover lookup on a 1M-point series | 0.51 µs |

- **Open:**
  - NUMERIC parsing makes about 120 allocations per row, the one slow regime above. A faster parse needs its own A/B.
  - Checks on a Mac: the line casing on a Retina display, and the "⋯" menu, which offscreen smoke runs cannot capture.
  - The `windows-cycles` smoke check varies by up to 84 targets on the base branch too; neither it nor `settings-toml-release` (fixed in `03ec6a6`) comes from the charts work.

- **Chart types:** line, vertical bar (grouped when there are several series), stacked bar and heatmap. The Y scale is linear, log10 or 100%. Log10 skips zero and negative values and counts them in the note; stacked bars and heatmaps do not offer it.
  - **100%** (requested 2026-12-02) is offered for bars and stacked bars. Each bar shows how its X value's total is split: every value is drawn as its share of the sum of the absolute values of the drawn series, so a stacked bar always spans 100% and the shares of a bar add up to 100%. A negative value still goes below zero, but its share is its size. The note "Shares use the size of negative values in 3 groups" says when this happens. The Y axis is in percent, and the setting is stored with the picks as `"scale": "percent"`. Builds without this option read that value as linear. Lines and heatmaps do not offer it.
- **Picks:** the user chooses one X column, one or more Y columns (at most 32) and an optional breakdown column.
  - With several Y columns and no breakdown, each Y column is a series. With one Y column and a breakdown, each breakdown value is a series. With both, the series are named like `revenue · BR`.
  - When several rows share an X value and a series, an aggregation picker decides: Sum (the default), Avg, Min, Max or Count. Count works on any column type.
  - Sorting by X, ascending or descending, works on every chart. Sorting by Y uses each X value's total across series and is offered only when X is a category (STRING, BOOL); a time or number axis has fixed positions. Series are ordered by the total of their absolute values, largest first, so the series cap keeps the largest ones whatever their sign; with Count, by the count.
  - **Series colours:** the chart's context menu has Palette ›, with Tableau 10 (the default), Okabe–Ito and Tol Muted; the last two are safe for colour-blind readers. The choice applies to every chart and is remembered. Each palette has 12 colours per theme: its own published colours first, then extra colours up to 12. A colour under 3:1 against the plot gets an edge of the same hue (a 1 px border on bars, a 1.0 pt line inside a 2.0 pt casing). The colour-blind guarantee covers the first 8 series for Okabe–Ito and 9 for Tol Muted, and a chart that draws more says so.
  - Until the user changes a picker, the chart uses an automatic choice: X is the first DATE, DATETIME, TIMESTAMP or STRING column and Y is every numeric column except INT64 columns named `id` or ending in `_id` (all numeric columns when only those remain). The automatic choice is recomputed on every run and never stored.
- **Heatmap:** X values are the columns, series are the rows, and each cell's colour is its aggregated value. The colour modes are the two gradients planned for result-grid backgrounds, Min-Avg-Max and Percentiles (10-50-90), green to yellow to red. The three colours come from the theme (`[light.scale]` and `[dark.scale]`), by default Tableau 10's green, yellow and red, darkened on the dark theme so text on them stays readable. One pure Go implementation of the statistics and the gradient serves both features. The legend names the anchors, for example `p10 = 12 · p50 = 48 · p90 = 310`, or `avg ≈ 541.7` for a rounded mean.
- **Hover:**
  - Line: a dashed grey vertical line snaps to the nearest X value, a dot marks each line at the crossing, and a box lists every series at that X in legend order, with "—" for a series that has no value there. The values come from the aggregated data, not from the downsampled points.
  - Bar: a light grey band marks the hovered X group, and the box lists each series.
  - Stacked bar: the box lists the segments top to bottom, in stack order, with a Total row; the hovered segment's row is bold.
  - At 100%, each row shows its value and then its share, for example `1,234   42.1%`. Shares carry no sign; the value keeps its own. The Total row shows the sum and 100%. Grouped bars at 100% get a Total row too.
  - Heatmap: the hovered cell is outlined, and the box shows its X value, row and value.
  - Values use the column's number format, and the box moves to the other side of the cursor near the chart's edges.
- **Picks against a new result:** a run never changes the picks; only the user does. Each result resolves the picks against its columns by name.
  - A missing Y column is left out, with the note "Not in this result: orders". A missing breakdown draws without one, with a note.
  - With no Y column left, or X missing, there is no chart: a message names the missing columns and offers **Use automatic choice**.
  - A Y column that is no longer numeric counts as missing, unless the aggregation is Count. An X column whose type changed is drawn on its new type's axis. A Y sort on an X that became a time or number falls back to X ascending, with a note.
  - Missing columns stay in the pickers, greyed and marked "(missing)", and return when a later result has them. Removing one, or choosing Use automatic choice, drops it for good.
- **Toolbar:** one row at every width; pickers that don't fit move into a trailing "⋯" menu, so the plot keeps its height.
- **During a run:** the current chart stays fully interactive, and only a small "Running…" in the chart's toolbar shows the run. The chart switches when the new result's first rows arrive. A failed run clears the chart, as it clears the grid, and keeps the picks. While rows still download, the chart redraws at most twice a second and only while its tab is visible, with the note "rows still loading". A result opened from History uses the picks of its query when the query is in the library, and the automatic choice otherwise.
- **Saved picks:** each query's picks are stored in the local SQLite database under the query's file ID, the key snapshots use, so renaming and moving keep them and Duplicate copies them.
  - Each record keeps the time it last drew a chart. A cleanup at launch, off the main thread and in batches, deletes picks unused for 180 days and picks whose query left the library more than 30 days ago; those 30 days let a query come back from the Trash with its picks.
  - Bounds: 2,000 queries' picks, evicting the least recently used; 16 KiB per record. Picks over the size cap are refused with a note, and the previous ones are kept.
  - Resetting the interface clears all saved picks.
- **Bounds:** each one shows a note naming it when it applies.

  | What | Cap | At the cap |
  |---|---|---|
  | Rows read | The rows already downloaded, at most 1,048,576 (`chart.MaxInputPoints`); the chart never fetches more | "Charted 1,048,576 of 4.2M rows" |
  | Line points | One point per pixel column (`chart.Downsample`) | "downsampled" |
  | Distinct X categories | 10,000 | The rest are dropped and counted |
  | Distinct breakdown values | 10,000 tracked, the largest 12 drawn | "+N more series not shown" |
  | Bars | 1,000, each at least 2 px wide | Note |
  | Heatmap cells | 500 columns by 100 rows | Note |
  | Category label | 1 KiB stored, 256 runes measured (`chart.MaxLabelRunes`) | Clipped with "…" |

  The chart is built from the results cache off the main thread, within the shared cache budget. One build runs at a time, and the newest request wins.
- **Not in the first version:** horizontal bars, area and scatter charts, and exporting a chart as an image.
- **Work plan:** chains A (building the chart from the rows), B (the log10 axis and the shared gradient) and C (saved picks in the store) run in parallel, since they touch separate packages. Chain D (the tab, line and bar charts, hover and the run lifecycle) follows them, and chain E (stacked bars and the heatmap) follows D, because both edit the same view files.

### User feedback (2026-11-30)
- **Heatmap axis sorting:** the sort pick orders the columns (X groups) only. Rows (series) keep their legend order, so X can be sorted while Y is not. Give the row and column orders separate control. **Done** (2026-12-02, merged in `7e5a9b6`): on a heatmap the Sort picker is labelled "Columns", and a Rows picker beside it offers Total Descending (the default and the old order), Total Ascending, Name Ascending and Name Descending. Name order compares runs of digits as numbers, so `r9` comes before `r10`. The 100-row cap still keeps the largest series whatever the order. The order is saved with the picks under a new `rows` key, left out at its default, so picks saved earlier read the same.
- **Heatmap cell numbers:** draw each cell's value inside the cell. **Built** (2026-12-02): each value is centred in its cell, as the hover box formats it, in black or white, whichever has more contrast on the cell's colour. Values show only when the widest of them fits every cell (with 3 pt on each side and a full text line of height); otherwise none show, so no cell looks empty because it is narrow. They are drawn into the heatmap's cached image, so a hover still redraws one image. The chart's right-click menu has Show Values, on by default and saved with the picks (`hide_values`); turning it off redraws the cells without a build.
- **Heatmap formatting:** the chart's context menu should offer number formatting for the cell values. **Built** (2026-12-02): the right-click menu has Number Format › on every chart type. It lists Automatic and the grid's numeric formats (Data Size, Currency, Quantity, Percentage, Compact, Number, the four Ratios and Duration). A picked format applies to every drawn value, counts included: axis ticks, hover, cell values and the heatmap legend. It is saved with the picks under `format`. Automatic uses each Y column's format in the results grid, and the chart rebuilds when that format changes there. Before this change the chart always used plain numbers.

### User feedback (2026-11-30, round 2)
- **Copy schema as API JSON:** a right-click item in the explorer and in the schema table that copies the schema in the BigQuery API JSON format. **Done** (see "Inspector round 2 (2026-12-01)").
- **Preview column auto width still broken:** widths seem to be computed from the total row count rather than the sample. Example: the `row` column. Compute them from the sampled rows. **Done** (`e5db2fb`: a preview's Row column fits its rows).
- **Copy rows `*` copies only one row:** some or all rows copy as a single row. Fix so the copy includes every selected row. **Not reproduced** (2026-12-02): on the Mac Mini, rows selected with real clicks (a click, a shift-click and a ⌘-click over nested rows) copy every selected line through Copy Rows from a right-click inside the selection and through ⌘C; a right-click outside the selection copies only the clicked line, as in Finder. The smoke check `results-copy-clicked-rows` pins this. The copy round (`1828205`, `9849ff3`) may have fixed what the user saw; waiting for a retry on master, with where the rows were pasted.
- **Copy cell:** a new item that copies only the cell's contents, as formatted in the grid. **Done** (2026-12-02): Copy Cell Value copies the raw value, following the decision that copies keep raw values. Copy Formatted Value, under it, copies the text the column's format shows (Currency, Data Size, the Date & Time formats and the others), whole. It is listed only when the column has a format that suits its type, since otherwise it would copy the raw value; a value the format does not suit (NaN, a 2 in a Yes/No column) copies raw, as the grid shows it. Smoke check `results-copy-formatted`.
- **Results cost display:** remove "billed" (it applies only to on-demand pricing). Show the actual cost in $ only when it is greater than 0. **Done** (2026-12-02): the results status line no longer shows bytes billed; the slot cost already appeared only when slot time and the price are above 0. Job info keeps its "Bytes billed" statistic, and the usage box its daily total.
- **Money sign setting:** parameterize the currency symbol in Settings. Default `$`; a user can set `R$`, for example. **Done** (2026-12-02): `[ui.usage] currency_symbol` (Settings › Usage › Currency Symbol) is written with every slot-time cost (results status line, Job info, inspector, usage button, popover and chart) and by the Format › Currency column format, whose menu item names it. It is a label only: Price per Slot-Hour is read in that currency (its title dropped "(USD)"), and nothing is converted (decided 2026-12-02). Columns already formatted as Currency switch to the new symbol at once. A letter code such as `EUR` gets a space (`EUR 0.42`).
- **Focus after Run:** keep focus where the user is if it is in results, JSON or chart. Otherwise move focus to results. **Done** (2026-12-03, merged on `integrate/2026-12-03b`): every run the user starts (editor, toolbar, menu, Run Again, the Workbooks tree's Run) goes through `startRun`, which notes the focused view before the run is shown. Clarified with the user: the editor keeps the focus too. The Results, JSON and Chart tabs stay shown; any other tab (History, Job info, Plan, Graph) gives way to Results. Focus in the editor, or inside the shown Results, JSON or Chart tab, is given back after the run is shown: a new run hides the Results and JSON grids until rows arrive, and AppKit moves the focus out of a hidden view. Focus anywhere else (sidebar, inspector, History) goes to the Results grid, on the Results tab. The grid accepts the focus while it has no columns, which NSTableView refuses, so a run can focus it before its rows arrive. Previews from the explorer are not runs and leave the focus alone. `TestFocusAfterRun` pins it, with negative controls.
- **Run status in the status bar** (asked 2026-12-03, with focus after Run: the editor keeps the focus, so the user needs feedback that a query runs, for how long, and its slots). **Done** (2026-12-03, merged on `integrate/2026-12-03b`): while the open query's run is going, the status bar shows a spinner and the Results pane's status text ("Running… 12 s · 3/5 stages · 45 slot‑s · $0.02 · job", then "Loading results… 5,000 rows · 14 s"), and hides it when the run ends. The running text gained the job's slot time so far, with its cost, written as on the finished line; Results, JSON and the bar take the same text from the Results pane, so they cannot differ. A click shows the Results tab, and the editor and results when they are collapsed. The bar follows the open query's run only: a parked run of another query does not show. `TestRunStatusInStatusBar` pins it (with a negative control); the smoke check `statusbar-layout` lays it out beside a long message.
- **JSON view while running:** show the same running-query info that the results view shows. **Done** (2026-12-02, branch `worktree-feat+panel-width`): the user asked for the same in Results. While a run has no rows, both tabs show its status centered in place of the rows ("Running… 12 s · 3/5 stages · job"); with rows, Results shows it on its status line and JSON on a line over the rows until the run is done. The Results pane builds the text and hands it to the JSON view, so the two cannot differ. A run without rows (DDL, failed, cancelled) leaves its status in the JSON view's centre.
- **⌘1, ⌘2, ⌘3 … not working.** **Built** (merged 2026-12-01): ⌘1–⌘9 open the workbook's queries; the `query-slots-*` smoke checks pass on the Mac Mini.

### User feedback (2026-11-30, round 3)
- **JSON syntax highlight limit:** tune the maximum size for JSON syntax highlighting on an actual arm64 Mac. A provisional first reading on the M4 keeps 64 KiB and finds the colored path quadratic (see "Inspector round 2 (2026-12-01)"). **Done** (2026-12-02): see "Inspector JSON on TextKit 1 (2026-12-02)".
- **JSON formatted width:** the default width is too long. Reformat the JSON as the panel width changes, to roughly 20–50% or more of the width. **Done** (2026-12-02, branch `worktree-feat+panel-width`): the user meant about 105% of the characters that fit. The inspector (and a results window's drawer) lays a row out at 105% of the characters it shows across, at least 40 and at most `json_width`, and lays it out again off the main thread when its width or font changes, keeping its scroll position; changes during a drag refit once per turn of the main loop. Its copy button copies the row as laid out; Copy Row as Indented JSON keeps `json_width`.
- **Larger panels:** allow panels to be wider, even if the middle panel must be hidden to make room. **Done** (2026-12-02, branch `worktree-feat+panel-width`): the sidebar and the inspector have no maximum width (the inspector stopped at 720 pt, and AppKit's own default for an inspector is 270 pt). Dragging a divider past the editor and results' 420 pt minimum collapses them; **View ▸ Hide Editor and Results** (⌃⌘E; Show Editor and Results while collapsed) collapses them or shows them again. The window keeps the collapsed state across launches, Reset Interface to Defaults shows them, and hiding the inspector while they are collapsed shows them again, so the window never has only the sidebar. Owed on a Mac: dragging a divider past the minimum (no test drives a real drag). **Fixed** (2026-12-03, `6ac5462`): the menu item was not a registered command, so its ⌃⌘E shortcut was dropped and it stayed enabled while a results window was key, collapsing the editor window behind it. It is now the command `bqui.toggleContent`, bound to ⌃⌘E by default and disabled while a results window is key; `TestMenuBquiIDsGated` walks the real menu and fails on any `bqui.` item the results-window gate does not see.

### User feedback (2026-11-30, round 4)
- **Copy row from preview truncates values:** a row copied from the preview is a JSON or string value that comes out with "..." in place of the value. The copy must return the full value. **Done** (see "Inspector round 2 (2026-12-01)").
- **Word wrap:** consider enabling word wrap in the results grid.

### User feedback (2026-11-30, round 5)
- **Cmd+click opens a query for a table:** ⌘-click on a table, or on the query button in the table panel, creates a new query for that table. **Built** (2026-12-01): ⌘-click on a table, view or snapshot in the explorer or the Workbooks table groups, or on the inspector's Query button, creates Untitled-N in the open query's workbook holding the Query template; the sidebar stays as it is. The object menus gain **Query in New Query**.
- **Drag and drop inserts a reference:** dragging a table or object into the editor inserts its reference at the drop position. **Built** (2026-12-01): explorer and table-group rows drag what ⌘C copies (the SQL reference). The editor handles drops itself, because Monaco's drop handling left a literal `$0` after the text. Drops longer than the 16 MiB query limit are refused, and the page takes drops without text (a file) without changing anything.

### User feedback (2026-12-01)
- **Highlight query elements in the execution graph tab:** the user's wording, not yet specified.
- **Syntax highlight the query plan with that IR:** "that IR" is not yet identified; confirm which one before building.

### User feedback (2026-12-01, round 2)
- **Compose from a table's context menu:** a right-click on a table in the Explorer or in the referenced tables offers **Compose in Current Query…** and **Compose in New Query…**. Either one moves focus to the editor and enters Compose mode. If the table is not yet referenced in the editor, Compose includes its metadata and schema, as it does for tables already referenced.
  - **Built (2026-12-02):** both items sit in the object menu that the explorer and the referenced tables share. The box carries the picked tables as chips (at most 8; picking again while it waits for an instruction adds to it), and the prompt lists them first as `-- picked:` with their schemas, even when the query already reads them. Spec: [compose.md](compose.md), "From a table's menu".
- **Model picker in the Compose box:** choose the model inside the Compose box, not only in the status bar.
  - **Built (2026-12-02):** a pop-up in the box's status line while the user types. A switch applies to the open box's session at once and saves the model as the status bar's menu does. A model change no longer stops the running agent CLIs, from either picker.

### User feedback (2026-12-01, round 3)
- **Switching queries updates the panes:** when the user changes to a different query, the results and everything else tied to it update too, unless the query is a new one. The rule for a new query is not yet specified (clear the panes or keep them).
  - **Done (2026-12-01),** merged in master `0a19b6c`. Leaving a query parks its run (a running one keeps going) and its bottom tab; opening it again shows them with no request. A new query clears the panes and opens on Results. A query with a recorded run but nothing parked offers "Last run … · N rows — Show Results", loaded on click. Bounds: 8 parked finished runs, 8 running queries per window, 256 remembered tabs. Not covered: previews and History's Show Results still replace the current run; the editor's error note and the results scroll position are not restored.

### User feedback (2026-12-01, round 4)
- **Automatic job labels:** a new setting sets BigQuery labels on each job bqui runs, on by default. `run-by` = `bqui`; `bqui-workbook` = the workbook's name, sanitized to BigQuery's label rules (lowercase letters, digits, underscores and dashes, at most 63 characters).
  - **Done (2026-12-02),** merged in `7e5a9b6`. `[ui.labels] automatic` (Settings ▸ User ▸ Labels). Every job bqui runs gets the labels: editor runs, the Workbooks tree's Run (which uses the workbook of the query it runs, not the open one), reruns, server sorts, view previews (`run-by` only) and ending a session. A label the user sets with either key keeps its value. At 64 labels, bqui leaves out `bqui-workbook` first, then `run-by`. Smoke check `config-job-labels`.

### User feedback (2026-12-01, round 5)
- **Results windows, left open at the merge** (the user asked to merge and list the rest):
  - **Sorting in a copy.** Column sorting landed on master while the feature was in review, and the merge kept both. Sorts belong to the editor window's pane: a copy of a run the main window shows server-sorted opens on the query's own order, a copy has no server sort tier, and a sort in a copy never edits the query. Local sorts in a copy are expected to work on the copy alone. None of this has a smoke check yet: add checks for a local sort in a copy (the main window's order unchanged), a server re-sort in the main window while a copy of the old run is open (the copy keeps its rows), and the sort header in a copy. A draft rebase that started this work is on `backup/results-window-sort-rebase-wip` (its last commits are not gated). **Done** (2026-12-03, `59de675`..`194f553`): the quick smoke flow `results-window-sort` checks a local sort in a copy (the main window's order and the query unchanged), a server re-sort in the main window while a copy of the old run is open (the copy keeps its rows), the sort header in a copy, that a copy opens on the query's own order and offers no server sort, and that its sort limits are restored when it closes. The fake backend now serves server-sort jobs over REST in sorted order, so the server tier runs in the smoke. The darwin tests `TestResultsWindowSorts` and `TestResultsWindowOpensServerSorted` cover the same, and overlay mutants that leak a copy's sort, share the sort job or give a copy a server tier each fail the checks they target. No sort leaked between windows: a pane owns its sort state, and only the editor window's pane has a server sorter and query edits. The smoke's Copy items in a copy now include Copy as Image and Copy Formatted Value (`194f553`).
  - **Verification review.** The review findings (F1–F12) were fixed and gated, but no second review checked the fixes or the merge. **Done** (2026-12-03): a second review confirmed each fix on master. F1, F2, F3 and F10 are tested, and each test fails when its fix is reverted; F4 and F11 stay as decided; F5–F9 and F12 hold. The remerge diff of `03dd71f` keeps both sides. The review found one menu item the gate missed, now fixed (see "Larger panels" in "User feedback (2026-11-30, round 3)"). Not tested: the guard in `ParkCache` that keeps a shared run's cache; without it a copy would only reload its rows.
  - **`settings-toml-release`** failed once in the last full smoke run of the branch (one WebContent process fewer while the Settings page was open, 4 → 3) and passed in the other runs. Confirm on master whether it flakes there too. **Fixed** (`03ec6a6`): the check counted every WebContent process on the Mac, other test runs included; it now waits for the Settings page's own process to end.
- **Statements without rows show an empty grid** (reported 2026-12-01): `CREATE TABLE … AS SELECT` showed the new table's columns and no rows. **Done**: see "Statement summaries (2026-12-02)".

### User feedback (2026-12-02)
- **Export chart to Vega-Lite:** export a chart as a Vega-Lite spec. Not yet specified: which data goes into the spec, and whether it is a file or a copy to the clipboard.

### Cost-change warning (2026-12-01)

Built in `8db9102` (2026-12-01), with two fixes on 2026-12-03. Any edit can turn a pruned query into a full scan: a dropped partition filter, a function wrapped around the partition column, a join to a table that requires a filter. Designed for Compose's review first (2026-11-28), then moved here (2026-11-29).

- `app.CostWatcher` keeps a baseline per document and turns the status bar's estimate orange, as in "1.00 GiB → 340.00 GiB ⚠", when an estimate is more than ten times the baseline. Exactly ten times does not warn. It also warns on BQP001 diagnostics, or on BigQuery's dry-run error for a table that requires a partition filter. Compose reviews, hand edits and pastes all go through it, and it sends no BigQuery request beyond bqpls' dry run.
- The warning stays until the estimate comes back within ten times the baseline. Running the query makes the larger estimate the new baseline; a missing partition filter keeps warning until the SQL is fixed. Opening another document resets the baseline, and an estimate with SQL errors leaves it alone.
- Fix (2026-12-03): after each edit, bqpls publishes the offline upper bound (whole tables, no pruning) until the debounced dry run returns. The watcher compared that bound with the dry-run baseline, so every edit of a pruned query flashed a false jump. Now an estimate counts only against a baseline of the same kind, and a dry run replaces an offline baseline. With the BigQuery API off, offline bounds are compared with each other, which still catches a join to a much larger table. Unit tests `TestCostWatcherOfflineBoundWhileDryRunPending` and `TestCostWatcherOfflineOnly` fail on the old watcher; smoke check `statusbar-cost-warn` covers the pending bound.
- Fix (2026-12-03): a clean dry run of 0 B, as for a day with no data, counted as no estimate, so "0 B → 911.71 MiB" never warned. Now every clean report is a baseline, sizes under 10 MiB (BigQuery's minimum per table, `CostJumpFloorBytes`) count as 10 MiB, and a report with SQL errors, whose total covers only some statements, leaves the baseline alone. The floor also keeps "2 MiB → 30 MiB" quiet.
- Live check with dry runs only, no query job (`TestLiveCostWatch*` in `internal/app/costwatch_live_test.go`, tag `live`): real bqpls in process, its reports fed to the watcher in arrival order. On `google_trends.top_terms` the offline bound of 2.30 GiB did arrive during pending dry runs against baselines near 40 MiB and no longer warns, while "0 B → 911.71 MiB", "37.48 MiB → 911.71 MiB" (filter dropped) and "36.59 MiB → 1.14 GiB" (`FORMAT_DATE` around the column) warn and clear once the filter returns. On `wikipedia.pageviews_2024` dropping the required filter shows "Partition filter required ⚠" from BQP001 and from BigQuery's dry-run error.
- Open: during a pending dry run the estimate text itself still shows the offline bound ("Est. ≤ 2.30 GiB (…, offline)") for under a second, and is briefly empty after some edits. This flicker predates the warning.

### Deferred features
- **Decimal alignment in number columns** (proposed 2026-12-01, deferred 2026-12-02): line up the decimal points of a FLOAT64 or NUMERIC column, since the grid prints the shortest digits like the console and right-aligns them, so `12345.6` and `123.45` end at the same edge. Deferred because it is harder than it looks. The scale of a column is unknown until its rows arrive, and alignment would have to grow as pages load. It would also be a formatting rule outside the Format menu's column formats, so it needs a design that fits them. Floats print as before. Notes from the first design:
  - Pad only the drawing (copy, export and the inspector keep the exact text), and never with zeros, which suggest precision FLOAT64 does not have.
  - Pad with a measured digit width, not U+2007: SF Mono's figure space is narrower than its digits (7.225 against 7.418 points at 12 pt, measured on macOS 26 and 27).
  - It needs a cell font whose digits have one width. The system grid fonts have them at 8–32 pt, and the results font picker lists only such families.
- **Editor:**
  - Multiple editor tabs and named workspaces. The schema is ready, but the UI has one tab.
  - A keybinding editor and Vim mode.
- **Export:**
  - XLSX entries in Export Results and Export Table; the writer is done, and Open in Excel uses it.
  - Resume.
  - A large-export confirmation.
  - EXPORT DATA / extract jobs to GCS.
  - Dock badge progress.
- **Plan:**
  - Selectable heat metrics.
  - Edge weights by shuffle bytes.
  - The timeline chart.
- **Themes:**
  - A preferences pane with live preview and in-app color editing.
  - Vibrancy and accent options.
- **Saved queries:**
  - Watching the folder with FSEvents.
  - Query parameters in the header.
- **Release:**
  - Notarization (needs an Apple Developer account).
  - An installer (a `.dmg` or `.pkg`) for giving bqui to other people. It ships `THIRD_PARTY_NOTICES.md` and the full license texts (Monaco's LICENSE and ThirdPartyNotices, the Fira Code OFL, and the Go modules' licenses, collected at release time) next to the app, since the binary no longer carries them (decided 2026-11-29).
  - Update checks against Gitea releases.
- **Extras:**
  - A lineage view. The static part, a Lineage bottom tab drawn from the SQL alone, is built as planned in [lineage.md](lineage.md): the builder (`feat/lineage-core`), the layout (`feat/lineage-dag`), and the tab, the window and the `[ui.lineage]` switch (`feat/lineage-ui`) are merged into master (2026-12-04, integration branch `integrate/2026-12-04b`). Lineage from job history (`INFORMATION_SCHEMA.JOBS` or `jobs.list`, on request and over a short window) stays open.
  - A charts tab: **done**, merged in `3e25a0c` (see "Charts tab (planned 2026-11-29, merged in `3e25a0c`)" above). Alternatives considered: a JavaScript chart library vendored into the WKWebView, or `gonum/plot`, which renders static images with no hover and no theme support.

## Critical files

- **bqlang (M0):**
  - `internal/lsp/server.go` (`NewServer`, `Serve`, `ServerOptions`) moves to `lsp/`
  - `internal/catalog/{bqrest.go,store.go,model.go,discovery.go}` moves to `catalog/`
  - `internal/bqconfig/config.go` moves to `bqconfig/`
  - `cmd/bqls/main.go` and the tests get updated imports
- **bqui (new):** `internal/objc/*`, `internal/results/{flatten,layout,format}.go`, `internal/ui/grid/*`, `internal/plan/layout.go`, `internal/webkit/*`, `internal/editor/{bridge.go,web/bqui-editor.js}`, `internal/bqstorage/*`, `tools/bundle/main.go`, `tools/fetchassets/main.go`, `.github/workflows/macos.yml`, `Makefile`

## Code from bqlang to reuse

- `catalog.RestClient` + `defaultTokenCache` (ADC → gcloud) for auth and metadata
- `catalog.Store` (SQLite WAL cache, background fetch, negative backoff), shared with the LSP
- `catalog.TableMeta` helpers: `IsPartitionColumn`, `ClusterRank`, `FindField`, `ColumnMeta.SQLType`
- `formatter.Format` for view definitions and job SQL display
- `lsp.Server` for every editor intelligence feature, including dry-run cost (`bqls/queryCost`)
- The `e2e/harness_test.go` pattern for LSP round-trip tests

## Verification

- **Linux (every change):** `CGO_ENABLED=0 go test ./...` across `app`, `bq`, `bqstorage`, `results`, `plan`, `export`, `store`, `editor` (bridge + LSP relay), `theme`, plus `golangci-lint run`, and `GOOS=darwin GOARCH=arm64` and `amd64` builds to catch build-tag breakage. The `make test-build` target also links every darwin test binary for both architectures.
- **bquictl against a sandbox GCP project:** `bquictl query`, `export`, `plan --layout-json`, `layout --bench`.
- **QEMU Tahoe VM:** `make vm-deploy`, then hands-on UI checks per milestone. It also runs `bqui --smoke-test` and `leaks`.
- **GitHub Actions arm64 (macos-26):** objc ABI tests, the smoke test producing PNG and AX artifacts, and memory benchmarks.
- **Milestone exit criteria** above are the acceptance gates. The MVP (M6) also needs a manual checklist run on real Apple silicon (CI screenshots plus one rental day).
