# bqui — native macOS BigQuery client in pure Go (no cgo)

## Context

Completed `v0`–`v1.0` milestones (`M0`–`M16` and shipped `M17` steps), fixed known issues, and 2026-11-27 through 2026-12-04 merge, profiling, and polish logs live in [roadmap-v0.md](roadmap-v0.md).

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


---

## Active milestones

Completed `M0`–`M16` milestone specifications and shipped `M17` steps are archived in [roadmap-v0.md](roadmap-v0.md).

### M17 — Compose (remaining work)

**Status:** Core ACP client (`internal/acp`), service/controller (`internal/compose`), editor box, model picker, table-menu Compose, and interactive `<questions>` window are shipped ([roadmap-v0.md](roadmap-v0.md); full spec in [compose.md](compose.md)). Remaining open items:
- **Step 6 (Shipped, 2026-12-07):** agent tools (`describe_table`, `search_tables` over stdio MCP `bqui --compose-mcp` + authenticated Unix socket through `session/new`, `[ui.compose] tools`, allowing only bqui tools) and automated before/after BigQuery dry-run check with a **Fix** button for new rejections ([compose.md](compose.md)). Live Kiro/agy MCP and live BigQuery dry-run latency checks on macOS remain owed.
- **Later:**
  - An evaluation set of 15–20 SQL tasks with automatic checks, run by hand against both CLIs before changing the brief or default model (shared with M18).
  - A `bquictl compose check` diagnostic exercising detection, login, one prompt, and one completion (shared with M18).
  - Keyword-selected topic chapters: pipe syntax, DML, BigQuery ML, graph queries, AI functions, differential privacy.
  - Find/replace edit tags for long statements, after measuring hit rate and latency against `<replace_statement>`.

### M18 — Ghost text: inline completions from bqpls and an AI service

**Status: implemented and merged, with both AI sources; a live run of the agent source in the Mac editor is owed.** The editor shows local bqpls suggestions and AI completions from the Compose agent over ACP (the default source) or from Kiro's autocomplete API. AI ghost text is off by default, set in the Compose pull-down's Ghost Text submenu or Query ▸ Ghost Text. The spec is [ghost-text.md](ghost-text.md).
- **Keys:** Tab accepts, ⌘→ accepts a word, ⌘↓ a line, Esc rejects, ⌃\ asks now. Monaco's own rules keep Tab's indent, suggestion-list and snippet jobs.
- **Layer 1, bqpls (automatic):** structural suggestions through LSP `textDocument/inlineCompletion`. bqlang serves them since v1.5.1; bqui shows them and lets them win over the AI.
- **Layer 2, AI (off by default; on request or automatic):** each source shows its own one-time privacy notice per launch.
  - **Compose agent (`ai_source = "compose"`):** the Compose CLI in a session of its own, with the GoogleSQL guide shared with Compose's brief and a completion contract that allows several lines. Each request carries 32 KiB of the query, the tables and the temp tables. Live on 2026-12-09: 1.1–1.5 s warm, 4.6–6.0 s cold, with Kiro and Claude Haiku 4.5, the profile's fallback on an account without Haiku 5.5.
  - **Kiro autocomplete API (`ai_source = "kiro_api"`):** Kiro's private `GenerateCompletions` call with the token read from Kiro's own store; never refreshed by bqui.
- **Steps:**
  1. **Done:** `internal/kiroapi` — token reading from Kiro's store and the HTTP client, with host tests and a `live` test.
  2. **Done:** bqlang serves `textDocument/inlineCompletion` since v1.5.1.
  3. **Done:** the Monaco provider, completion settings, first-use notice and menus. Each step has its own [editor acceptance checks](ghost-text.md#editor-implementation-order).
  4. **Done (merged in `be2ef073`):** the agent source (`compose.Ghost`), with fake-agent tests, Mac editor tests and a `live` run against Kiro on Linux. A live run in the Mac editor is owed.
- **Open:** how Kiro refreshes an expired token, whether autocomplete API completions spend chat credits, and how many credits one agent completion spends. Google's own route (Antigravity's hidden `--hub` server, `v1internal` APIs) was investigated and rejected; the public Gemini API is a later option.

### M19 — Cross-project explorer search and background catalog indexing

**Status: merged to `master` (`fa725ed2`, 2026-12-05); a check on a real project is owed.** The `bqlang` side shipped on `master` (`ed7eba3`, 2026-12-05): the package `bqlang/catalog` provides a long-lived stale-while-revalidate SQLite index (`cache.db` schema v3, 30-day retention), cross-process `indexer_lease` coordination, usage- and volatility-weighted adaptive refresh, `ETag` / `304 Not Modified` `.list` revalidation, opt-in regional `INFORMATION_SCHEMA.TABLES` bulk loads, and VPC-SC fail-fast tombstones. Shipped `bqui` steps:
1. **Bump `bqlang` dependency: done** (2026-12-05, `ec16ad1e`): master requires bqlang v1.19.0, which contains `ed7eba3`. Full `make vm-smoke` 561/561, `make vm-restore` and `make vm-test-all` 44/44 passed on it.
2. **Coordinator `catalog.Store` lifecycle (`internal/ui/app_darwin.go`, `internal/editor/sharedstore.go`):** Enable `IndexConfig.Enabled = true` and call `StartBackgroundIndex()` on one designated app-level coordinator store (keeping per-window `lsp.Server` stores passive), forwarding `BillingProject`, `Preferences.Location`, `PinnedProjects` (`PriorityProjects`), `Starred` (`PriorityDatasets`), and catalog index settings. Re-apply `SetIndexConfig` inside `App.SetBillingProject` and whenever location, pins, stars, or index settings change. **Built:** the coordinator is the shared store for the latest editor options (`SharedStores` in `internal/editor/sharedstore.go`); the store it replaces turns passive, and `Prime` moves the index when the billing project or preferences change, without waiting for a new window. The method `applyCatalogIndex` runs at launch, on user-file changes and after every settings save. The index runs only in live sessions with a billing project, as bqls' BigQuery API calls do.
3. **Passive explorer seeding and prefetch (`internal/app/explorer.go`, `internal/ui/projectload_darwin.go`):** Seed the shared store with `PutProjects`, `PutDatasetList` (preserving `Location` and `FriendlyName`), and `PutTableList` whenever the explorer loads nodes. Record hits via `RecordDatasetHit` on inspect, preview, and query runs, and call `Prefetch(catalog.IndexScope{Project, Dataset})` when clicking a search hit under an unexpanded container. **Built:** live sessions seed the project list, dataset lists and table lists the explorer loads; a listing cut at the 50,000-object cap is left for the index to page. Inspecting or previewing an object and opening a dataset record a hit; query runs need no hook, since bqls records the datasets an edited query reads. Fake sessions neither seed nor search, because bqlang's `cache.db` is shared with real sessions.
4. **Explorer search integration (`internal/app/explorer.go`, `internal/ui/explorer_darwin.go`):** Merge in-tree matches with instant `Store.SearchCached` hits and debounced, cancellable `Store.Search` targeted live `.list` fills in `SetFilter`. Render matches from unexpanded or unpinned projects as temporary filter-overlay nodes that lazy-load on expand or select, seed `ObjectInfo.Shards = []string{hit.NewestShard}` for `SearchKindShardGroup` hits so `ObjectRef()` resolves cleanly, apply `StarredOnly` filtering when active, and refresh filter matches on `SubscribeIndexStatus` updates during cold background loads. **Built** with `Store.Search` (local results first, then targeted list calls), after a 200 ms typing pause, within 20 s, at most 50 results. Results the tree lacks are placed as nodes the search added; a container holding them opens without loading, and once it holds none it loads as usual. Picking a result prefetches its container. The starred-only filter applies to results like any node. Smoke check `catalog-search`.
5. **Status bar progress (`internal/ui/statusbar_darwin.go`):** Post transient search progress (`SearchPhaseRemote` -> `"Searching catalog…"`, `SearchPhaseDone` -> match count and indexed dataset coverage) on the leading status message, retracting it when the filter clears. **Built:** "Searching the catalog…", then "N catalog results (X of Y datasets indexed)", or a warning when the search stops on an error; the line is taken back when the filter clears.
6. **Service Health `Catalog` row and reset (`internal/ui/health_darwin.go`):** Subscribe to `SubscribeIndexStatus` and add a fifth `Catalog` row to `App.HealthSnapshot()` backed by `Store.CatalogIndexStatus()` (showing active source, indexed vs. known projects and datasets, `BlockedProjects` count for VPC-SC skips, and degraded state on rate limits or errors), plus a Reset / Re-index action invoking `ResetIndexState("")` and `Prefetch(catalog.IndexScope{Force: true})`. **Built:** the Catalog row reads coverage, blocked projects and whether the index runs, is rate limited, is left to another bqui, or is off; only an index error turns it yellow. The health popover has no row actions, so the re-index action is View > Re-index the Catalog.
7. **Settings (`internal/store/settings.go`, `internal/store/prefs.go`, Settings window):** Expose compact toggles for background catalog indexing (`Enabled`), opt-in `INFORMATION_SCHEMA.TABLES` bulk loads (`UseInformationSchema`, noting 10 MB minimum query billing or slot usage), project exclude globs (`ExcludeProjects`, such as `*-dev` or `*-sandbox`), and a Reset Catalog Index action. **Built** as `[ui.catalog]` in the user file and the Settings window's Catalog section: `index` (default true), `information_schema` (default false) and `exclude_projects` (globs, at most 256), documented in `docs/settings.md`. Reset: View > Re-index the Catalog.
- **Later (blocked on `bqlang` `docs/TODO.md`):** Adopt VS Code/Monaco `fuzzyScore` boundary-initials matching with `MatchIndices` highlighting in the explorer, plus persistent routine and ML model seeding (`PutRoutineList` / `PutModelList`).


### M20 — Open Job as a draft query

**Status: merged to `master` (`72080f30`, 2026-12-05); full `vm-smoke` (565/565) and `vm-restore` passed on the tip.** The spec is [job-copy.md](job-copy.md). One Open Job action (History's job menu, a History double-click, an inspector button) shows a job in the current window as a draft `Copy of <jobid>` in the active workbook, with the job's results and details. The first edit, ⌘S or Run turns the draft into a query; leaving it untouched drops it. The draft is italic in the Workbooks tree and in the window title. Open Job SQL, Save Job SQL to Workbook and the read-only job document go away.

### M21 — Alignment while typing

**Status: merged to `master` (`b974a276`, 2026-12-06); the full `make vm-smoke` passed on the Mini (582/582).** Lines go where `bqfmt` puts them while the user types: `SELECT abc⏎` leaves the cursor under `abc`, and `FROM` followed by a space on that line moves back to column 2, right-aligned to the river that `SELECT` ends. The columns come from bqlang's `formatter.LineLayout` (v1.20.0), which scans tokens without parsing and honors the query's format settings; bqui never copies bqfmt's rules.
- **Triggers** (`internal/editor/web/bqui-align.js`): Enter places each line it made; a line's first one or two words followed by a space, `)` or `;` move the line only when the word decides its column, so `xy` typed at a chosen column stays there. Backspace and Tab at the end of a line's indentation move it to the previous or next alignment stop, and Tab wraps to the first. Each move is its own undo step.
- **Path:** the page sends its change report, then asks Go (`lineLayout`). Go copies at most 1 MiB of its mirror before the line plus 4 KiB of the line (`TextMirror.LayoutWindow`) and lays it out off the main thread, at most four at once (`editor.Layout`). The page applies the answer only while the line's indentation and first characters are as they were, so a fast typist's next keys do not void it. bqpls is not on this path: it handles each edit's diagnostics before later requests.
- **Bound:** past 1 MiB before the line, layout starts at the last line in column 0 after a line ending in `;`; with none in that window the line keeps Monaco's indentation.
- **Setting:** `[ui.editor] align_on_type`, on by default.
- **Owed:**
  - Real Backspace and Tab keys on the Mini: the smoke flow calls the stop moves the way the keybinding does, not through key events.
  - The time from a key to the realigned line on the Mini, which nothing has measured yet.
  - In-file `-- bqlang: format.*` directives do not reach `LineLayout`; only the folder and user files do.
  - Tab characters in the indentation count as one column.
  - `menu-release` failed twice on `bqui-vm26` (targets 251 → 216 during 50 menu rebuilds) and passed on the Mini. It is unclear whether master fails there too.

### Telescope (⌘T)

**Status: merged to `master` (`5e2adf0a`, 2026-12-06), upgrading `bqlang` to v1.21.0.** The spec is [telescope.md](telescope.md). Pressing `⌘T` (`bqui.searchEverywhere`) opens Telescope, a native AppKit search panel (`internal/ui/picker_darwin.go`) backed by `picker.Session` (`internal/app/picker`). Each query searches catalog names and projected metadata (`bqlang/catalog` `PickerReader`), active library queries, BigQuery jobs, and saved snapshots across four modes (All, Find by Name, Grep SQL, and Grep Metadata), ranks hits in a bounded 100-entry heap, loads bounded previews on selection, and dispatches Return to the matching shell open action.

### Search grammar

**Status: merged on `master` (Explorer, History job lists, and Telescope catalog search as of `17ff4107`); unified prefix set and `bqlang/catalog` predicate API specified in [search-grammar.md](search-grammar.md).** `internal/search` parses whitespace-separated AND terms, `"phrases"`, `-negation`, and `field:value` qualifiers. Explorer and Telescope currently use `tb:`, `ds:`, `p:`; job lists use `job:`, `user:`, `state:`, `type:`, `error:`, and `sql:`. The Runs tab, Workbooks, Diagnostics, and Settings still use their previous filters.

Finalized target grammar and `bqlang/catalog` work (detailed in [search-grammar.md](search-grammar.md)):
- **Unified prefixes:** `p:` (replaces `pj:`), `ds:`, `tb:` (all dataset leaves: tables, views, MVs, external tables, snapshots, shard groups, models, and routines — replacing separate `vw:`/`model:`), `l:` / `label:` (`key=value`, `key`, or `=value`), `j:` / `job:` (replaces `id:`), `u:` / `user:`, `q:` (any SQL code; replaces `sql:`), `w:` (workbooks), `past:` and `between:` (for example `between:30d-15d`, **jobs only**, documented as such), plus `state:`, `type:`, and `error:`.
- **Telescope kind exclusions:** negated empty kind prefixes (`-p:`, `-ds:`, `-tb:`, `-j:`/`-job:`, `-w:`, `-q:`) drop that result category without flashing empty lists on positive prefixes.
- **`bqlang/catalog` `SearchPredicate` API:** add structured `TextFilter` / `LabelFilter` / `SearchPredicate` on `SearchRequest` plus `PickerReader.WalkMetadataFiltered` and `object_label_cache` so multi-term, negated, label, and subtree queries push down before `LIMIT` and replace Telescope's client-side fan-out in `internal/app/picker/catalog_search.go`.

---

## Open follow-ups

### Deep code review and empirical audit (2026-12-04)

We audit `bqui` at snapshot commit `9db028ad46f9e0525c5a2186f89595a233a9c99e` (`v1.0.0`, `47` Go packages, `565` production files / `145,632` LOC, `531` test files / `113,141` LOC, `258,773` total LOC) and set a conditional release gate: block unconditional release on **`3` Priority 1 defects** (`P1-01`..`P1-03`), and schedule **`28` Priority 2 fixes** (`P2-01`..`P2-28`) plus **`17` Priority 3 items** (`P3-01`..`P3-17`). Across `59` candidate items (`50` primary findings plus `9` cross-boundary peer findings), four-stage Carbon High review, peer review, and Layer 2 reconciliation confirm **`48` deduplicated findings** (`58` raw IDs), reject `1` primary finding (`REJ-01` / `A-16`) in full, refute `8` sub-claims plus `4` broken fix proposals (`REJ-02`..`REJ-09`), defend existing deep modules (`REJ-10`), and quarantine `14` draft provenance errors (`PROV-01`..`PROV-14`). External merge `4d9d392` (`v1.1.0`, lineage table-name detail) advanced `master` after Stage 1 without shifting cited lines or invalidating findings.

**Status (2026-12-05):** the fixes are merged in `54bd1c98` (`fix/deep-review-2026-12-04`, 69 commits). Every finding from `P1-01` to `P3-17` is cited by at least one fix commit, except `P2-25`, which was resolved by removing `internal/e2e`. The findings below stay as the record of what was found. On 2026-12-07 (`master` `85f79e6f`, `bqlang v1.21.0`), every non-live verification row below ran to completion, leaving only the live BigQuery and scale gates pending and surfacing a `P2-15` `AppendRowJSON` regression plus an `editor-sync-full-once` smoke failure (both tracked in Known issues). The priority-1 fixes: `P1-01` `2f380301`, `5fb5443d`, `b95ad951`, `ea2bb2df`; `P1-02` `5fb5443d`; `P1-03` `9a768b64`, `b12edf4a`.

**Measurement boundaries:**
- **Synthetic fixtures only:** Every Stage 1 smoke/restore job and Stage 2 `make vm-profile` phase ran against in-process `app.FakeBackend`, `app.FakeStorage` loopback gRPC Arrow IPC, and `--fake-acp` (`BQUI_FAKE=1`). Zero latency, allocation, or memory values measure live BigQuery endpoints.
- **Strict hardware separation:** Bare-metal `owl@mac.home.arpa` (`Apple M4`, `10` physical/logical cores, `16 GiB` = `17,179,869,184 B` RAM, macOS `27.2.1` `26B131`, `go1.27.4 darwin/arm64`) and Tart guest `bqui-vm1` (`Apple M4 (Virtual)`, `4` vCPUs, `6 GiB` = `6,442,450,944 B` RAM, macOS `27.2` `26B123`, `go` absent on `PATH`) are reported separately. Linux checks ran on `linux/amd64` (`go1.27.3-X:nodwarf5`). All `16` Stage 1 smoke/restore runs executed concurrently across both slots (`concurrent_other_slot: true`); `make vm-profile` (`97.77%` CPU idle, `0.92%` user, `1.29%` sys, Load `1.34`) and `make vm-test` held exclusive `--all` slot locks on `owl@mac.home.arpa`.

#### Empirical baseline

**Quality gates (`9db028a`):**

| Gate | Host | Result | Duration (`s`) | Notes |
| :--- | :--- | :---: | ---: | :--- |
| `puregomod` cache pre-check | Linux | **STALE** | `0.004` | Cached `dist/puregomod/go.mod` pinned `bqlang v1.15.1` against `go.mod` `v1.17.0` (`P2-27`) |
| `make puregomod` | Linux | **PASS** | `0.226` | Regenerated `dist/puregomod/` for `bqlang v1.17.0` |
| `CGO_ENABLED=0 go test $(PUREGO) ./...` | Linux | **PASS** | `123.136` | `39/39` testable packages passed (`7` no-test skipped), `2,356` events, `0` fail |
| `CGO_ENABLED=1 go test -race $(PUREGO) ./...` | Linux | **FAIL** | `1219.255` | **`0` `DATA RACE` reports**; failed `TestQueryBodyCap` (`600.120 s`, `P2-13`) and `TestTraceSilentServer` (`296ms < 300ms`, `P2-14`) |
| `go test -tags e2e -run 'TestTier[123]' ./internal/e2e` | Linux | **FAIL** | `5.153` | Excluded from `Makefile`/CI; fails `TestTier1F7InspectorMetadataAndSchema` (`P2-25`) |
| `go vet` (`linux`, `darwin/arm64`, `darwin/amd64`) | Linux | **PASS** | `0.310` / `2.041` / `5.221` | `0` issues (omits `$(PUREGO)` and `-tags e2e`) |
| `golangci-lint` (`linux`, `darwin/arm64`, `darwin/amd64`) | Linux | **PASS** | `22.989` / `9.041` / `25.655` | `0 issues.` (`125` `//nolint` directives, `2` `TODO`s) |
| `make test-build` | Linux | **PASS** | `133.503` | Linked Darwin `arm64` (`1.9 GiB`) + `amd64` (`2.3 GiB`) test binaries + `./cmd/...` |
| `make vm-test` (`--all` lock) | `owl@mac.home.arpa` | **PASS** | `—` | **`40/40`** binaries passed (`39` default + `internal/appkit` under `BQUI_OBJC_SAFE=1`; `2` SSH key-window skips in `internal/ui`) |
| `govulncheck ./...` | Linux | **UNAVAILABLE** | `n/a` | Binary not installed in `PATH` or `GOPATH/bin` |

**Stage 1 Mac smoke and restore queue (`16` contended runs, `BQUI_SMOKE_METRICS=1`, `0` table-reentrancy reports across all `16` runs):**
- **`full` (`owl@mac.home.arpa`, `337.732 s`):** `556` pass / `0` fail / `0` skip, peak RSS `770.20 MB`, post-GC heap `71.78 MB`, `15` final goroutines.
- **`restore` (`bqui-vm1`, `30.012 s`, 4 phases):** `55` pass / `0` fail / `0` skip.
- **`quick,compose` (`owl@mac.home.arpa`, `213.821 s`):** `444` pass / `0` fail / `12` skip (`chart-more` passed `9/9`), peak RSS `665.25 MB`, post-GC heap `69.67 MB`.
- **`quick` and `11` other `quick,<slow>` runs:** passed all non-`chart-more` checks (`404`–`421` pass, `12`–`13` skip) and failed the same `10` `chart-more-*` checks (`P1-01`).
- **`quick,chart` (`bqui-vm1`, `235.689 s`):** `405` pass / `29` fail / `12` skip (`19` `chart-*` + `10` `chart-more-*`, `P1-01`).
- **`quick,windows` (`bqui-vm1`, `237.741 s`):** `414` pass / `12` fail / `12` skip (`query-slots-empty`, `editor-focus-switch` from `P2-01`, plus `10` `chart-more-*` from `P1-01`).
- **Top per-flow hotspots (bare-metal `owl@mac.home.arpa`, `7` runs):** slowest median wall `chart-more` `20,704.96 ms` (drops to `745.4 ms` in `full` when `P1-01` does not hide `TabChart`), `keys-user` `20,579.20 ms`, `results-window` `20,322.67 ms`; highest mean alloc `sample-note` `764.32 MB` (`18,296,804` mallocs, `P2-15`), `windows` `396.90 MB`, `editor-sync` `344.56 MB` (`73.71` GCs); worst max lag `undo` `1,045.53 ms` (`P2-07`), `editor-sync` `533.00 ms`, `results-window` `438.30 ms` (`P2-09`); largest max RSS delta `sample-note` `+188.11 MB`, `results-window` `+160.98 MB`.
- **Top per-flow hotspots (Tart guest `bqui-vm1`, `8` smoke runs):** slowest median wall `windows` `21,668.01 ms`, `results-window` `20,981.17 ms`, `chart` `20,760.31 ms`, `chart-more` `20,759.54 ms`; highest mean alloc `windows` `396.24 MB`, `editor-sync` `332.99 MB`, `results-window` `266.50 MB`; worst max lag `results-window` `549.92 ms` (`298` `>50 ms`, `151` `>100 ms`), `editor-sync` `543.32 ms`, `windows` `395.74 ms`; largest max RSS delta `results-window` `+142.75 MB`, `editor-sync` `+44.50 MB`.

**Quiescent bare-metal `make vm-profile` (`owl@mac.home.arpa`, `33/33` phases, `0` failures, `LDFLAGS='-X main.version=prof'`, `objc_safe=false`):**
- **Storage vs. REST (`profile.json`):** `query-storage` ingests `500,000` Arrow IPC rows (`1,125,000` lines) in `726.203 ms` (`141.934 MB` alloc) against `query` `200,000` REST rows (`450,000` lines) in `4,107.497 ms`; `scroll-random-storage` runs in `946.474 ms` (`3.780 ms` max lag) against REST `1,296.791 ms` (`11.487 ms` max lag).
- **Main-thread lag outliers:** `history-sql` `1,763.403 ms` max lag (`ping_in_menu = 1,471.389 ms` while `NSMenu` runs in `NSEventTrackingRunLoopMode` plus `tipsize_1024k = 38.827 ms`, `P2-07`, `P3-04`); `job-details` `157.117 ms` max lag (`110` `>50 ms`, `11` `>100 ms`, `passes_per_show_64k = 4`, `cpu-job-details.pprof` `34.71%` in `Outline.InvalidateRowHeights`, `P2-06`); `settings-open` `111.390 ms` max lag.
- **CPU, heap, `vmmap`, and `leaks`:** `doc-switch` (`60` switches of `240 KiB` files) allocates `7,046.600 MB` across `17,010` WASM finalizer GC cycles (`p95 = 2,440.473 ms`), and `wasm-stress` holds WASM linear memory at `0 KB` growth above its single `44,848 KB` (`43.52 MiB`) reserve. `allocs-end.pprof` totals `19,147.29 MB` (`bqlang` `spliceRescanTokens` `2,385.17 MB` flat, `analyzeStatementsLocked` `6,400.66 MB` cum, `DocTablesLoader.run` `849.21 MB` cum). `vmmap` physical footprint measures `159.7M` (boot, peak `165.9M`), `182.3M` (query, peak `186.7M`), and `349.6M` (end, peak `553.5M`, `0K` swapped). `leaks-end.txt` reports `1 leak for 32 total leaked bytes` (`<xpc_date_t>`, exit `1`) and `0` `bqui`/AppKit/Arrow/WebKit leaks.

#### Priority 1: Blocking, memory-safety, and integrity fixes (`P1-01`..`P1-03`)

- **`P1-01` (`Critical`; `C-01`+`D-01`+`C-02`+`CD-NEW-04`) Chart tab eviction and cleared-pane lifecycle failure:**
  - *Locations:* `internal/ui/runerrors_darwin.go:150-162`, `internal/ui/chart_darwin.go:293-303,869-934`, `internal/app/chartrun.go:59-97,248-264`, `internal/smoke/uifont_darwin.go:158-161`.
  - *Root cause:* Two defects interact when running a query after `ChartPane.Clear()` while `firstResponder` is outside `{Editor, Results, JSON, Chart}` (resolving the open `chart-more` quick-mode mystery). `ChartPane.Clear()` leaves `p.life.want == true`, `p.life.epoch` unchanged, and `p.loads` unbumped, so selecting `TabChart` before `RunSQL` fires a phantom `ChartJob{Grid: nil}` (`shownGen` `1 -> 2` or `2 -> 3` in `quick,chart`) and accepts stale builds or `loadPicks()` reads. `Shell.focusAfterRun` then evaluates `kept == objc.Nil || (tab != TabResults && tab != TabJSON && tab != TabChart)` and switches back to `TabResults`, hiding `ChartPane` throughout `chartWait` (`20 s`).
  - *Fix:* In `Shell.focusAfterRun`, keep `TabResults`, `TabJSON`, and `TabChart` selected independently of `kept == objc.Nil`; focus `Results.Table.View` or `JSON.Table.View` when `kept == objc.Nil` on those tabs, and leave `firstResponder` alone on `TabChart` (`NewCanvas` does not override `acceptsFirstResponder`). Add `(*ChartRun).Clear()` to bump `r.epoch` and reset `ChartRun` fields, invoke `p.life.Clear()` and `p.loads++` inside `ChartPane.Clear()`, restore `s.Editor.Focus()` at the end of `uiFontFlow`, and add a smoke test running a chart while `Workbooks.Outline` holds focus.
- **`P1-02` (`Critical`; `A-01`) Objective-C use-after-free in `App.refreshAgentsStatus`:**
  - *Locations:* `internal/ui/compose_settings_darwin.go:80-95`, `internal/ui/settings_darwin.go:290-297,1419-1461`.
  - *Root cause:* Method `refreshAgentsStatus` captures raw `label := a.prefs.agentsStatus` (an autoreleased `NSTextField` owned solely by `p.agents`) across a `3 s` background goroutine; closing Settings (`Cmd+W`) releases `p.agents`, after which `objc.Main` sends `setStringValue:` to a freed object (`EXC_BAD_ACCESS`).
  - *Fix:* Remove the captured `label` pointer and re-check `if a.prefs != nil && a.prefs.agentsStatus != objc.Nil` inside the `objc.Main` closure.
- **`P1-03` (`Critical`; `A-03`) Concurrent `os.Setenv("PATH", ...)` C `environ` race and unbounded login-shell probe:**
  - *Locations:* `cmd/bqui/main_darwin.go:126-128,702-736`.
  - *Root cause:* Routine `fixGUIPath` calls `exec.CommandContext(ctx, sh, "-l", "-c", ...).Output()` asynchronously with no `cmd.WaitDelay` or stdout cap, then mutates C `environ` via `os.Setenv("PATH", ...)` (`purego` `_cgo_setenv` -> `setenv(3)`) while AppKit, WebKit, and `CFNetwork` threads call `getenv(3)`.
  - *Fix:* Publish the resolved `PATH` into a Go `atomic.Pointer[string]` injected into child `exec.Cmd.Env` slices (`gcloud`, `bqls`, ACP agents), bound the shell probe with `cmd.WaitDelay = 200 * time.Millisecond` and `io.LimitReader(stdout, 32<<10)`, and add unit tests in `cmd/bqui`.

#### Priority 2: Major code, performance, memory, and reliability fixes (`P2-01`..`P2-28`)

- **`P2-01` (`A-06`+`C-03`+`D-02`, `internal/ui/editor_darwin.go:622-646`, `internal/editor/web/bqui-editor.js:296-310`, `internal/smoke/queryslots_darwin.go:146-226`):** `onWantFocus` queues `focusNow` without cancelling when native focus moves to `Workbooks.Outline` (`FOCUS_INTENT_MS = 1,500 ms`), and `HasFirstResponder()` requires `isKeyWindow == true` (breaking `query-slots-empty` and `editor-focus-switch` in `quick,windows` on `bqui-vm1`). Emit synchronous `cancelFocus` on native responder exit, match `Shell.EditorFocused()` on `keyWindow == nil || kw == win`, and combine `sendKey` + `tree()` into one `onMain` turn in `focusSwitchRounds`.
- **`P2-02` (`A-02`, `internal/objc/call_darwin.go:97-101`, `internal/objc/msgsend_darwin.go:147-158`, `internal/appkit/paste_darwin.go:46-49`, `internal/appkit/pasteimage_darwin.go:134-154`):** `packInt` accepts `uintptr` (bypassing `send`'s non-pointer contract), `NewPasteText` passes unpinned `StringData`, and `PasteboardData` allocates external `[NSData length]` uncapped and unpinned. Replace `case uintptr:` with an explicit `objc.Word` integer type, pin buffers with `runtime.Pinner`, and cap or remove dead `PasteboardData`.
- **`P2-03` (`A-04`, `internal/settings/view.go:172-174`, `internal/settings/write.go:73-79`, `internal/ui/settings_darwin.go:1190-1215`):** Switching to `TOML` view lets `settings.SaveText` overwrite foreign-owned `.bqlang/config.toml` and seize UID ownership. Track `v.Unwritable`, re-check `ownedByMe` inside `SaveText`/`write`, and set `readOnly` on the TOML editor.
- **`P2-04` (`A-05`, `internal/ui/compose_status_darwin.go:20-28`, `internal/ui/statusbar_darwin.go:86-88`, `internal/appkit/textview_darwin.go:82-89`, `internal/appkit/controls_darwin.go:414-502`, `internal/ui/windows_darwin.go:200-259`, `internal/appkit/registry_darwin.go:17-32`):** Unowned `objc.NewTarget` closures capturing `*Shell` pin closed windows forever; several AppKit helpers miss `autorelease` or teardown cleanup (`Shell.Close`, `DetachContent`), and `RegistryStats` omits four maps. Switch to `objc.TargetFor`, add `autorelease`, clean retained objects on close, and complete `RegistryStats`.
- **`P2-05` (`A-07`, `internal/ui/app_darwin.go:50,88-90`, `internal/ui/keys_darwin.go:35-335`, `internal/ui/settings_darwin.go:349`, `internal/ui/shell_darwin.go:255-290`):** Secondary windows alias `a.menuShell` commands via shared `App.keys`, `applyKeymap` updates one window, `reloadKeybindings` and `prefsWindow.env` miss liveness checks, and `App.newWindow` appends before `NewEditorPane` succeeds. Bind handlers to live receiver `s` or `a.Main()`, fan out `applyKeymap`, and clean up `web` on failed editor construction.
- **`P2-06` (`A-08`, `internal/ui/inspector_darwin.go:888-921`, `internal/appkit/outline_darwin.go:649-654,1080-1118`, `internal/appkit/outline_columns_darwin.go:85-86`):** `job-details` stalls `157.117 ms` (`passes_per_show_64k = 4`, `34.71%` CPU in `InvalidateRowHeights`) from eager `Fit(true)` calls in `layoutLoaded`, deferred `onColumnDidResize` re-invalidation, `Fill`-column scans in `ContentWidths`, and redundant `SetString` before `setAttributedCellText`. Remove redundant `Fit` passes and gate `SetString` on `len(c.Spans) == 0` while keeping the `64 KiB` / `2,000`-line SQL bound intact.
- **`P2-07` (`A-09`+`C-11`, `internal/objc/dispatch_darwin.go:20-65`, `internal/ui/watchdog_darwin.go:33-67`, `internal/appkit/controls_darwin.go:462-531`):** `_dispatch_main_q` stalls while menus or modal alerts run (`history-sql` `1,763.403 ms`, `undo` `1,045.533 ms`), `pending []func()` is uncapped, and `WatchStalls` falsely samples open menus. Signal `CFRunLoopSource` on `kCFRunLoopCommonModes`, cap/slice `pending`, and avoid modal stalls.
- **`P2-08` (`A-10`, `internal/ui/editor_darwin.go:218-225`, `internal/ui/settings_darwin.go:1227-1233`, `internal/webkit/webkit_darwin.go:58-65`):** Privileged Editor (`"bqui"`) and Settings (`"bquiSettings"`) `WKWebView` instances omit `Ephemeral: true` and `Navigate` allowlists (`!n.Download && strings.HasPrefix(n.URL, "bqui://editor/")`), and `internal/webkit` has `0` tests. Lock down both views and add unit tests.
- **`P2-09` (`A-11`, `internal/ui/resultswindow_darwin.go:150-274`):** Mounting `ResultsWindow` at `0x0` with all `6` result panes unhidden breaks `128` Auto Layout constraints (`438.30 ms` M4 / `549.92 ms` VM lag). Pre-hide inactive panes, pre-size `w.split`, and hydrate inactive tabs lazily.
- **`P2-10` (`AB-NEW-01`, `internal/ui/export_darwin.go:158-197`, `internal/ui/windows_darwin.go:210-213`, `internal/app/export.go:190-205`):** Superseding an export shares `ex.path + ".partial"` and lets Export #1's cancellation callback clear Export #2's `s.exportCancel` and status. Track `exportSeq` in `Shell` and stage via `os.CreateTemp`.
- **`P2-11` (`AB-NEW-02`, `internal/appkit/controls_darwin.go:258-263`, `internal/appkit/{appkit,menu,form,banner,popupmenu}_darwin.go`):** `CopyToPasteboard` and unchecked `appkit` callers pass `objc.String(s)`, truncating at `\x00` and crashing (`SIGABRT`) on invalid UTF-8 `nil` returns. Route `CopyToPasteboard` through `SetPasteboardText(NewPasteText(s))` and sanitize invalid UTF-8 inside an `internal/appkit` helper while preserving `objc.String` semantics.
- **`P2-12` (`AB-NEW-03`, `internal/ui/results_background_darwin.go:94,154-165,221-235,355-359`):** Keying background color-scale anchors by non-unique leaf `c.Name` bleeds scales across duplicate column names and wedges `ScalesReady()`. Key by unique column ordinal `results.Column.Index`.
- **`P2-13` (`B-01`, `internal/bq/bound_test.go:15-42,129-146`):** `TestQueryBodyCap` decodes `268.4M` `1,` tokens byte-by-byte through `repeatReader`, timing out at `600.120 s` under `-race`. Stream `64 KiB` whitespace chunks before `1]}` so `-race` passes in `<1 s`.
- **`P2-14` (`B-02`, `internal/netlog/netlog.go:100-136,168-179`, `internal/netlog/netlog_test.go:184-186`):** `TestTraceSilentServer` flakes under `-race` (`296ms < 300ms`), `netlog.Read` clears `tunneling` on byte `1` of a `CONNECT` reply instead of `

`, and `Write`/`Close` race `c.waiting`. Guard timer arming after close, parse full `CONNECT` headers, and measure server-observed handshake time.
- **`P2-15` (`B-03`, `internal/results/json.go:16-101`, `internal/bq/rows.go:315-339`, `internal/results/copy.go:181-214`):** `AppendRowJSON` runs `json.Compact` and per-scalar `json.Marshal` before callers enforce `8 MiB`/`32 MiB` bounds (driving `18.30M` mallocs in `sample-note` and `1.03M` in `json-copy`), while `copier.ndjson` rescans `450k` sub-lines. Encode directly into `dst` with a hard byte limit (`AppendRowJSONLimit`) and skip contiguous visual sub-lines.
- **`P2-16` (`B-04`, `internal/results/format.go:28-58`, `internal/results/tree.go:24-53`, `internal/app/rowjson.go:246`, `internal/ui/inspector_rows_darwin.go:158`):** `FormatCell` converts multi-MiB strings to `[]rune(s)` before truncating to `500` runes, `results.Tree` lacks a `MaxTreeNodes` cap, and `ShowTree` lacks goroutine cancellation. Truncate in one streaming pass, enforce `MaxTreeNodes`, stream `CopyRowValues`, and cancel superseded `ShowTree` calls.
- **`P2-17` (`B-05`, `internal/export/export.go:123-133,186`, `internal/export/xlsx.go:252`, `internal/export/xlsxtable.go:124`, `internal/export/xlsxcell.go:400-433`):** CSV/XLSX exporters build dense `cols * lines` `results.Render` matrices (`101.96 MB` / `2.07M` mallocs in `export`), `ndjsonWriter.buf` never flushes mid-batch or shrinks, and `textUnits` scans past `maxChars`. Switch CSV/XLSX to sparse `LeafValues` cursors, flush `ndjsonWriter` at `64 KiB`, and short-circuit `textUnits`.
- **`P2-18` (`B-06`, `internal/results/sort.go:80-120,225-280`, `internal/results/decimal.go:1-40`):** `big.Rat.SetString` runs before `len(s) > 100` (allowing `"1e100000000"` exponent DoS), allocates `O(N log N)` cross-products during comparisons, and omits the `48 MB` `sortKey` slice from `SortLimits.KeyBytes`. Validate length first, parse decimals via `ParseDecimal`, split pointer-free numeric key slices, and charge slice backing bytes.
- **`P2-19` (`C-05`, `internal/acp/session.go:150-161,426-436`, `internal/acp/supervisor.go:251`, `internal/compose/service.go:417-420`):** Under `keep_warm = "0s"` (`StopWhenIdle`), cancelling a prompt before `Session.Close()` causes `Session.release()` to drop `a.active` to `0` without calling `a.onIdle()`, orphaning the agent subprocess. Invoke `onIdle()` inside `release()` after `<-s.busy` when idle.
- **`P2-20` (`C-07`+`B-09` item 2, `internal/store/queries.go:163-170`, `internal/store/library.go:257-276`, `internal/app/runagain.go:61,137-152`, `internal/app/jobdoc.go:55-69`):** `WriteQuery`, `CreateQuery`, `CheckRunSQL`, and `SaveJobDocTo` miss `-- bqui-id:` header bytes in the `16 MiB` limit, stranding unopenable `.sql`/workbooks on disk, while `SaveJobDocTo` dereferences `w.opts.Library` unchecked. Enforce `MaxQueryBytes` in `store`, `MaxNewQueryTextBytes` in `app`, nil-guard `w.Library()`, and roll back on `Switch`/`Open` errors.
- **`P2-21` (`C-08`, `internal/compose/profile.go:64-81`, `internal/compose/controller.go:364,936,1041-1056`):** `Candidates` omits custom `[ui.compose.agents.<key>]` profiles under `agent = "auto"`, and `boxError` resolves `""` instead of `st.agent` on both `openBox` and `stopped` failures. Append sorted custom profile keys in `Candidates` and pass `st.agent` to `boxError`.
- **`P2-22` (`CD-NEW-01`, `internal/ui/workbooks_darwin.go:840-905`, `internal/ui/querypanes_darwin.go:43-81`, `internal/app/querypanes.go:137`):** Trashing a query or workbook strands active/parked `*app.Run` instances in `Shell.panes`, pinning BigQuery jobs, `.spill` files, and `MaxRunningQueries = 8` slots. Add `QueryPanes.Forget` and cancel/drop trashed `"file:<uuid>"` runs across all open windows.
- **`P2-23` (`CD-NEW-02`, `internal/ui/compose_darwin.go:267-313`, `internal/ui/composewindow_darwin.go:71-104`, `internal/compose/controller.go:331`):** Background Compose snapshots stale paths, names, and config URIs across rename, move, and trash. Resolve `"file:<uuid>"` dynamically via `Library` and call `Controller.CloseDoc(doc)` on trash.
- **`P2-24` (`CD-NEW-03`, `internal/compose/service.go:402-430`):** `prepared()` overwrites `s.running[p.Key]` when a binary path changes without calling `old.sup.Stop()`, leaking warm supervisors. Stop any displaced supervisor after unlocking `s.mu`.
- **`P2-25` (`D-03`, `internal/e2e/tier1_features_test.go:986-995`, `internal/e2e/tier4_vm_smoke_test.go:78`, `internal/e2e/{e2e_helpers,helpers,tier4_toolchain}_test.go`):** `internal/e2e` (`6,483` LOC) is excluded from `Makefile`/CI and fails offline (`TestTier1F7InspectorMetadataAndSchema` case-sensitive `"SELECT"` check, QEMU `scp -P 2222`, hardcoded `"ff-homelab"`, missing `$(PUREGO)`). Wire `-tags e2e` offline tiers into `make test`/`vet`/CI and fix bit-rotted assertions. **Resolved by removal** (2026-12-05, `aa7f0e7`): the suite reached only 60 statements (0.45%) that the unit tests miss.
- **`P2-26` (`D-04`, `Makefile:114-198,217-222,269-272`, `tools/vmslot.sh:53-73`):** Parallel `VM_SLOTS` runs clobber shared local `dist/` outputs; `vm-profile` and `vm-screen` run `vm-deploy` before `flock` and omit `--all` guest locking; `vmslot.sh` overwrites FDs `>= 3` and deadlocks on duplicate non-default hosts; `open -W` lacks a timeout. Isolate per-slot artifacts, move deploys under `--all` locks, allocate FDs dynamically with full deduplication, and bound remote `open -W`.
- **`P2-27` (`D-05`, `.github/workflows/macos.yml:27-41`, `Makefile:39-61`, `tools/puregomod/main.go:157`):** CI runs `go test ./...` against prebuilt `googlesqlwasm2go` assembly instead of `$(PUREGO)` and omits `BQUI_OBJC_SAFE=1` and unified-log reentrancy checks; `vet`/`lint` omit `$(PUREGO)`; `dist/puregomod` goes stale; `puregomod` fails on concurrent cold-cache `os.Rename`. Enforce `puregomod`, safe-mode, and reentrancy gates in CI/Make and tolerate `EEXIST` in `puregomod`. The CI part is moot: the GitHub workflow never ran on Gitea and was removed (2026-12-05, `f0e66f6`).
- **`P2-28` (`D-06`, `cmd/bqui/main_darwin.go:179,452,468-487`, `internal/smoke/export_replaced_darwin.go:69-102`):** Smoke/restore/profile runs share live `~/Library/Caches/bqui/results` spills, and `exportReplacedFlow` risks a blocking FIFO `O_RDONLY` deadlock without `defer os.Remove`. Route smoke spills under `*smokeDir` and open the FIFO non-blocking or bounded.

#### Priority 3: Minor polish and enhancements (`P3-01`..`P3-17`)

- **`P3-01` (`A-13`+`B-09`+`D-08`):** Bound `store.LoadSettings` (`fsbound.ReadFile`), `theme.List`, `spillDir`, and `bquictl` stdin (`store.MaxQueryBytes+1`); `Sync()` atomic writes in `Settings.Save` and `theme.Save`; propagate `ListQueries` `truncated`; cache `theme.List`, move `WorkbooksPane`/`queryMenu` scans off main, and prune `WorkbooksPane.ids`; bound `fetchassets` HTTP timeout (`60 s`) and reject `>maxFile` tar entries (`io.LimitReader(r, maxFile+1)`).
- **`P3-02` (`C-06`+`AB-NEW-04`):** Cap `Bridge.sendQ`/`outbox` (`4,096` frames / `64 MiB`), cap `State.views`, prune `RemoveWindow` entries, add synchronous `State.Close()` before `closeDB()`, cap JS `drafts` at `64` MRU keys, and wrap `treeRSS`/`loginShell` stdout pipes in `io.LimitReader`.
- **`P3-03` (`C-04`):** Skip debounced `DocTablesLoader` RPCs (`849.21 MB` cum allocs in `allocs-end.pprof`) while Workbooks table groups and Lineage views stay hidden, marking `stale = true` until shown.
- **`P3-04` (`A-12`):** Bounds-check `HistoryPane`/`RunsPane` deferred row closures, route SQL copies through `CheckQuerySQL`/`startCopy`, move `RunsPane.SetFilter` timer to `p.s.main`, and slice `r.SQL` to `<= 8 KiB` before `app.SQLTip` (`38.827 ms` on `1 MiB` SQL).
- **`P3-05` (`A-14`):** Sync `logs.rotatingFile` size via `Stat()` to account for native `fd 2` writes, and shrink `sinkState.buf` when capacity exceeds `16 KiB`.
- **`P3-06` (`A-15`):** Cancel superseded `30 s` metadata RPC goroutines in `InspectorPane.Show` and `JobPane.ShowJob`, and fetch `GetJob` once inside `OpenJobDoc`.
- **`P3-07` (`B-07`):** Add the missing `runs_ad` (`AFTER DELETE`) trigger on `runs_fts`, cap persisted per-run SQL/error text, and prune oldest `runs` rows.
- **`P3-08` (`B-08`):** Cap BigQuery `.Pages(...)` metadata slices (`50,000` objects with visible truncation), enforce a `200 ms` floor in `waitForResults`, and call `cut()` when `total > maxRows` skips inline REST rows.
- **`P3-09` (`B-10`):** Pin extreme `KindDuration` `Compact` `UnitDays` ticks (`maxAbs >= 1e20` or `+Inf`) directly to `ladderDays` in `internal/numfmt/units.go:180-190`.
- **`P3-10` (`B-11`):** In `internal/sqlorder/names.go`, collect `ASTGroupBy` items only on `*googlesql.ASTPipeAggregate` (preserving classic `SELECT k, COUNT(*) ... GROUP BY k`), reject `matches > 1` duplicate aliases, and check `star && hasJoin` before returning matches.
- **`P3-11` (`C-09`):** Move `acp.Agent` `reply`/`replyErr` writes off the `readStdout` goroutine onto a bounded writer channel (`cap = 32`).
- **`P3-12` (`CD-NEW-05`):** Close and clear `b.statsWait` inside `Bridge.failPending()` and check closed-channel reads in `PageStats`.
- **`P3-13` (`C-10`):** Eliminate per-cell string concatenation in `chartdata.parseScaled` and harden `compose.releaseParses` against tiny-allocator `<16 B` merging.
- **`P3-14` (`D-07`):** Fix `len(full) <= len(path)` in `tomledit.Locate`, track escaped newlines in `scanQuoted`, and widen `encodeValue` slice support.
- **`P3-15` (`D-09`):** Add unit tests for `cmd/bquictl` (`591` LOC) and `internal/fakeacp` (`553` LOC), reject extra positional args / `-rows < 0`, and key `fakeacp` cancels by request/session ID.
- **`P3-16` (`D-10`):** Reclassify `6–21 s` multi-window/multi-round smoke flows (`results-window`, `sql-errors`, `query-slots`, `results-sort-edit`, `results-window-sort`, `lineage`, `editor-sync`) as `slow`, restore `s.Themes` in `uiFontFlow`, avoid `os.Setenv` in `composeFailuresFlow`, validate `BQUI_PROF_ONLY`, and join `sample` goroutines.
- **`P3-17` (`C-12`+`D-11`):** Shrink `TestPipelineDisableAfterBuild`'s `64x` `genScript(40)` loop (`453.430 s` under `-race`) to `genScript(4)`, update `Makefile:267` to `/usr/libexec/sshd-session`, add `docs/help.md` to `THIRD_PARTY_NOTICES.md`, and fix stale E2E commands.

#### Rejected findings, refuted sub-claims, and deep-module defenses (`REJ-01`..`REJ-10`)

- **`REJ-01` (`A-16` rejected in full):** `msgsend_darwin.go:64-66` comment is accurate, `cpu-history-sql.pprof` `RegisterFunc.func4` (`260 ms / 8.02%`) stems from `P2-06`, and adding unsafe `arm64`/`amd64` floating-point ABI packing before fixing `P2-06` and measuring `perf-bridge` AB1 adds complexity without proven benefit.
- **`REJ-02` (`C-04` sub-claims refuted):** `DocTablesLoader` already debounces at `250 ms` (`editor-burst` fires `2` RPCs across `120` keys), and `bqlang v1.17.0` (`googlesqlwasm2go v0.2.0`, `32`-op/`48 KiB` `drainFinalizers`) prevents permanent non-shrinking WASM heap growth.
- **`REJ-03` (`C-06` sub-item refuted):** `editor/assets.go` `gunzip` reads compile-time `//go:embed` bundles excluded by `CLAUDE.md:5`.
- **`REJ-04` (`A-02` sub-claim refuted):** Go `1.27` heap is non-moving and `PasteboardData`'s `out` remains live through `return out` (zero production callers).
- **`REJ-05` (`A-08` sub-claims refuted):** `ContentWidths` (`outline_columns_darwin.go:32-95`) clips to `1,024 B`; keeping `Details` SQL at `64 KiB` / `2,000` lines while eliminating redundant layout passes preserves product behavior.
- **`REJ-06` (`A-09` sub-claim refuted):** `drainMain` sets `pending = nil` (`dispatch_darwin.go:58-59`), releasing the slice backing array.
- **`REJ-07` (`A-14` sub-claims refuted):** `logs/file.go:38-52` opens with `O_APPEND` and re-runs `Dup2(fd, 2)` on every rotation.
- **`REJ-08` (`AB-NEW-02` fix rejected):** Rewriting `objc.String` breaks intentional `stringWithUTF8String:` contract (`TestStringConversionSemantics`); sanitize inside `internal/appkit` (`P2-11`).
- **`REJ-09` (Defective draft fixes corrected):** Corrected Settings `"bqui://editor/"` allowlist (`P2-08`), `ASTPipeAggregate`-only `ASTGroupBy` collection (`P3-10`), `TabChart` non-responder handling (`P1-01`), and keeping `chartFlow` free of `Editor.Focus()` masking (`P1-01`).
- **`REJ-10` (Arrow cache non-leak and deep-module defense):** `heap-window-2.pprof` `53.65 MB` `GoAllocator.Allocate` is Window 1's bounded `chunkCache` (`87.17 MiB <= 128 MiB`), freed via `PurgeCache()` on `doc-switch` (`96.529 MB` post-GC); `internal/objc`, `internal/appkit`, `internal/lineageview`, `internal/chartdata`, `internal/fsbound`, `internal/netbound`, and `bqlang/bqconfig` require no new wrapper layers.

#### Measured vs. pending verification

| Verification Item | Status | Exact Verification Command / Baseline |
| :--- | :---: | :--- |
| Storage vs. REST ingest & random scroll (fixtures, `owl@mac.home.arpa`) | **Measured (Synthetic)** | `query-storage` `500k` rows in `726.203 ms` vs. REST `200k` in `4,107.497 ms`; `scroll-random-storage` `946.474 ms` (`3.780 ms` lag) |
| Chart & multi-window smoke passes after `P1-01` + `P2-01` | **Passed** (2026-12-05, master `057855aa`: full `make vm-smoke` 561/561; `make vm-smoke-quick FLOWS=chart,chart-more,windows` 393/393 on the Mini, `chart-workbooks-focus` included) | `VM_SLOTS='owl@mac.home.arpa bqui-vm1' make vm-smoke-quick FLOWS=chart` and `FLOWS=windows` plus `make vm-smoke-quick` (`chart-more` `<1,000 ms`) |
| `job-details` stall (`157.117 ms`, `P2-06`) & `ResultsWindow` (`P2-09`) A/B | **Measured (2026-12-07, `85f79e6f`, Mini `96.9%` idle)** | `job-details`: `passes_per_show_64k` `4 → 2`, `lagMax` `156.55 ms` (`scroll_64k-t300` `157.7 ms`, `64k-tabs` `156.6 ms`); `history-sql`: `lagMax` `1,763 → 84.0 ms` (`menu ping 0 ms`, `tipsize_1024k` `41.0 ms`); `results-window` + `-cycles`: `20/20` passed, `0` Auto Layout constraint warnings, `0` leaks |
| `AppendRowJSON` alloc drop (`P2-15`) | **Regression Found (2026-12-07, `b0c07542^` vs `85f79e6f`, Linux pinned `CPU 8`, 10 alternating pairs)** | `BenchmarkAppendRowJSONWholeRow` `+51.4%` time (`2.019 → 3.055 ms`), `+155.5%` bytes (`3.29 → 8.40 MB`, `17 → 35` allocs); `BenchmarkRowJSONLine` `+91.5%` bytes (`29.4 → 56.4 KB`); `BenchmarkCopyLines` `−1.1%` (`18.96 → 18.75 ms`). See Known issues |
| Linux `-race` green gate (`P2-13`, `P2-14`, `P3-17`) | **Passed (2026-12-07, `85f79e6f`)** | `make puregomod && CGO_ENABLED=1 go test -race -count=1 -modfile=dist/puregomod/go.mod ./... ./tools/...` (`46/46` packages + `./tools/...`, `0` races; `internal/bq` `22.97 s`, `internal/netlog` `3.17 s`, `internal/lineageview` `20.06 s`) |
| `govulncheck` vulnerability scan | **Passed (2026-12-07, `85f79e6f`)** | `govulncheck ./...` and `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 govulncheck ./...` (`0` vulnerabilities on both targets; `govulncheck` does not accept `-modfile`) |
| `editor-corpus` (`1.4 MB` corpus) & `perf-bridge` AB1/AB2 | **Measured (2026-12-07, `85f79e6f`, Mini `--all` lock)** | `editor-corpus` (`1,366 KiB`, `20` inserts): `p50 31.6 ms`, `p95 36.5 ms`, `lagMax 11.2 ms`, `777.9 MB`; AB1 (`5` pairs `BQUI_OBJC_SAFE=1` vs `0`): `json` `+18.2%` p50 / `+23.6%` alloc, `scroll-seq` `+29.8%` alloc, `explorer-filter` `+34.6%` alloc; `scroll-random-storage` `p95 1.72–1.81 ms` (`< 16 ms` AB2 threshold) |
| Live BigQuery E2E & scale gates (`50M` rows, `10 GiB` export, `1M` JSON) | **Pending Live & Scale** | `BQUI_LIVE_PROJECT=<project> go test -tags live ./internal/app/` plus scale harnesses on `owl@mac.home.arpa` (`BQUI_LIVE_PROJECT` unset) |

### Known issues
- **A closed window keeps its editor web view when the editor had the keyboard focus** (found 2026-12-09 on `bqui-vm1`, `bqui-vm26` and the Mini, `master` `53bc2056` included). When the editor's `WKWebView` was the window's first responder and Monaco's text area had the focus, closing the window leaves the view and its WebContent process alive for good: the view's retain count is one higher than for an unfocused view, and it is still alive 60 s later. Either focus alone frees the view. The tool `leaks --traceTree`, run on a test binary re-signed with `get-task-allow`, traces the extra reference to a Swift closure stored as an Objective-C associated object (Writing Tools or text input services) and later to AppKit's private `previousKeyViews` table. These attempts did not release it: resigning first responder before the view leaves its window, unlinking it from the key-view loop, deactivating its input context, blurring the page, the Writing Tools throwaway selection (`internal/webkit/writingtools_darwin.go`) run without its affordance-window condition, and handing the focus to an `NSTextView` in the same window. Finding the holder needs the view's retain and release history (Instruments or `lldb`, which the guests lack). Darwin tests that close a window focus only the page (`TestCatalogSearchDoneAsksAgain`), since the leak check fails on a natively focused editor. The fix is done when a test that calls `EditorPane.Focus` and closes its window passes the leak check.
- **`P2-15` `AppendRowJSON` regression on long escaped strings** (found 2026-12-07 in pinned 10-pair A/B `b0c07542^` vs `85f79e6f` on Linux `CPU 8`): `appendStringLimit` in `internal/results/json.go` appends without pre-growing `dst`, so `BenchmarkAppendRowJSONWholeRow` (1 MiB string with escapes) slowed `+51.4%` (`2.019 → 3.055 ms`), allocated `+155.5%` more bytes (`3.29 → 8.40 MB`, `17 → 35` allocs), and `BenchmarkRowJSONLine` allocated `+91.5%` more bytes (`29.4 → 56.4 KB`).
- **`editor-sync-full-once` fails in `vm-smoke-only`** (found 2026-12-07 at `85f79e6f`, reproduced on both `owl@mac.home.arpa` and `bqui-vm1`): `2` full-text change reports arrive from switch to paste (expected `1`); the other 8 `editor-sync-*` checks pass.
- A script's statement listing costs 48–62 ms per show with the display when every visible row changed, as on a new 1,000-statement listing (`bqui-vm1`, 2026-12-07), 1.4 times the earlier single reload of the rows, which crashed on resize. A typical update, which changes a few rows, costs 2–3 ms. Rechecked 2026-12-07 (`85f79e6f`): `TestListingShowCost` passes on both the Mini (`542–551 µs` same listing, `880–899 µs` new listing across 3 runs) and `bqui-vm1`, because the test omits `displayIfNeeded` inside its loop. Fixes to consider: refresh the listings on hidden tabs only when they show, or update the visible cells in place and reload only rows whose height can change.
- The darwin/amd64 binary was about 200 MB with `-s -w` (2026-11-28): 90.9 MB of text and 86.2 MB of pclntab. By package, 58% of the text is bqlang's parser (`googlesqlwasm2go`), 15% `go-googlesql`, 8.6 MB arrow-go and 1.1 MB bqui itself. Since the pure-Go build of the parser (`4804bf9`, `make puregomod`), the arm64 build is 162 MB (2026-12-01); `go install` still builds the assembly version, about 195 MB.
  - About 6.5 MB of the arrow-go text (compute kernels, parquet, flight) comes in only through Parquet export (`internal/export/export.go`).
  - The embedded editor assets took 5.4 MB. They now take 1.6 MB (2026-11-29): Fira Code 6.2 as WOFF2 instead of the Nerd Fonts build (3.3 MB to 0.2 MB), and without the Monaco files a full smoke run never requests (other languages' syntax modes, the JSON service, the ESM worker, translations). The `editor-assets` smoke check fails if the editor requests a file that was left out.
  - No other safe cut was found on the bqui side (measured 2026-11-28).
- Network defects found while looking into the corporate-Mac launch hang (2026-11-30). The hang itself no longer waits for a log from that Mac (closed 2026-12-03). The fault-injection harness (faultproxy and the VM scripts) is in the archive branch (`hang-harness`).
  - bqlang's token cache gives ADC 5 s, then skips it for 5 minutes in favour of gcloud. Open; it lives in bqlang.
- **Open issues from the 2026-12-03 polish round and `bqui-vm1` ([roadmap-v0.md](roadmap-v0.md)):**
  - `bqui-vm1` WindowServer occasionally wedges (`~1 in 100` guest launches): add a 20 s WindowServer pre-check and watchdog timeout (`P2-26`).
  - An open health popover does not follow a live `font_size` change; Compose still calls `focus()` outside the editor's focus request; Image copy, refused copy, and failed column-style load still report via `Notify` as info rather than errors; `File ▸ Open` and `Go to Definition` lack smoke focus checks; Workbooks tree activation reread cost is unmeasured.
- `bqlang` allocates about 16 MB per keystroke in a 3,000-line document (4.8 GB for the `editor` phase's 300 inserts) and about 26 MB in a 695 KiB one (profiled 2026-12-04 on `v1.18.0`): it rebuilds whole-document token and statement arrays on every edit, and the collector took 47% of CPU in the `doc-switch` phase. Reopening a 240 KiB document took 540 ms, and once 25 s. Recorded with fixes and exit criteria in `bqlang` `docs/TODO.md`, section "Requested by `bqui` (Allocation per Edit)"; it closes when a `bqlang` release meets them and `bqui` bumps it.
  - `v1.19.0` against `v1.18.0` (2026-12-05, `make vm-profile PROFILE_ONLY=editor,doc-switch,wasm-stress` on the Mini, two alternating runs per side, master `32b01ab7` against `9ca17d36`): bytes allocated fell 15% in `editor` (16.1 to 13.7 MB per insert), 12% in `doc-switch` and 20% in `wasm-stress` (26.3 to 21.0 MB per insert); heap after GC fell 5–7% and RSS 3–7%. The allocation counts stayed within 1.5% and the time from insert to change report stayed at about 310 ms, so the smaller tokens shrank each allocation but no allocation went away. The issue stays open.
  - `v1.21.0` recheck (2026-12-07, `85f79e6f`, quiescent Mini `96.9%` idle): `editor` dropped to `1,156.9 MB` (`3.86 MB/insert`, `2.75M` mallocs; `−76%` vs `v1.18.0`, `−72%` vs `v1.19.0`; `p50 310.3 ms`), `doc-switch` dropped to `p50 10.7 ms` / `p95 17.5 ms` (`0` reopens, `4,491.7 MB`), and `wasm-stress` held `3,132.9 MB` (`20.9 MB/insert`, `0 KB` WASM growth above `44,560 KB`).
  - For a bqlang session (2026-12-05): the regular expression compiled in `ParseGoogleSQLError`, the full token copy in `spliceRescanTokens`, a new statement slab on every pass, `buildPreparedStatements`, and the worst reopen of 25 s. These are bqlang changes; bqui needs only the version bump.
- **Monaco's suggest model can throw while a word is typed** (found 2026-12-06 by the M21 smoke flow): `undefined is not an object (evaluating 'this._completionModel.getItemsByProvider')` in `_onNewContext`. When a new word starts while a completion list is open, `_onNewContext` calls `shouldAutoTrigger`, whose `tokenizeIfCheap` can tokenize the line on the spot. The token event makes Monaco deliver the same content change again before the first delivery ends; the nested delivery retriggers and cancels the session, and the outer one then reads the cleared list. A stack logged around `SuggestModel.cancel` (2026-12-06) shows that chain. It needs an open list and an untokenized line: in the smoke run, `editor-sync` typed ` AND y` after `x` at the end of a 100 KB text right after the `align` flow had typed `FROM`, `WHERE` and `AND`. The same flow with alignment off throughout still reproduced it on `bqui-vm1`, and without the `align` flow before it the error did not appear on the Mini, so it does not come from M21's code. The `align` flow now runs after `editor-sync`. A user loses the completion list for that one key; no fix is planned in bqui.
- **Plan stages in the inspector and Exec Graph** (`feat/ji-graph`, 2026-12-07):
  - A stage near the 256 KiB step text budget blocks the main thread for 320–390 ms when shown, 190–250 ms on a Names | $n switch and about 150 ms on a chip click (Mini, unpinned, `TestStagePanelBudgetTiming`, 261,097 bytes and 15,904 chips; rechecked 2026-12-07 at `85f79e6f` across 3 runs on a quiet Mini: show `306–308 ms`, `Names→$n` `236–241 ms`, `$n→Names` `192 ms`, chip click `147–149 ms`; Linux pinned `BenchmarkStageSectionsAtCaps` `30.1 ms/op`, `38.1 MB`). A switch rebuilds every step row. A chip click or a picked call restyles the visible rows in place since `feat/ji-graph`'s round 2: 151–154 ms against 175–180 ms for the row reload, four alternating runs each on an idle Mini. It still builds the spans of every step row; building them only for the visible rows is the next step.
  - A variable's readable name gives up past 48 bytes, and on a variable the plan never defines; the chip then shows `$n`.
  - `COUNT(DISTINCT x)` reads as `COUNT(x)`: the plan keeps no DISTINCT once BigQuery splits the aggregate.
  - A data source's record count under a stage that also reads other stages is an estimate, marked ≈, and has not been checked against a real plan's counts; a broadcast join could inflate it.
  - Exec Details shows the step rows of a plan with more than 32 KiB of step text as `$n` only, with a "$n only ·" mark, since naming variables there would run on the main thread.
- **SQL boxes in Exec Graph** (`feat/ji-sqlmap`, 2026-12-07; design and corpus in [sqlmap.md](sqlmap.md)):
  - On 36 captured plans the mapper draws 214 boxes, all true (precision 100%), and 200 of the 207 expected (recall 97%). The 7 misses:
    - p07: neither join of a three-way self-join gets a box. Their keys trace, but both joins pair the same column names.
    - p09: a boolean column used alone as a filter (`WHERE h.isEntrance`) gets no box.
    - p21: a `QUALIFY` on a window gets no box.
    - p37: `SAFE_CAST` gets no box.
    - p39: `COALESCE` over a folded read gets no box.
    - p38: a filter between two copies of one table gets no box.
  - When a READ folds identical tables ("(1 similar table omitted)"), the plan prints only the first table's filter, so the other branch's filter (p15, p39) is not expected.
  - No second reader has confirmed the expected boxes of p09, p21, p37 and p39 yet.
  - BigQuery may plan an uncorrelated scalar subquery as a CROSS join; if so, that join step boxes the statement's only CROSS JOIN, or nothing when there is none. The suspicion comes from review round 2 and is not checked against a real plan.
  - The c01 and n1 cases hold the recorded fixture, which has no record counts, so the graph's ≈ estimates are not checked against real counts there.
  - The check that the graph is centred beside the statement pane (`4e331664`) first runs in the integration's full smoke.
  - The statement pane's width and fold state are shared by every window, not kept per window.

### Fixed since v1.0.0

Kept as a record of causes and checks; none of these is open. Fixes up to v1.0.0 are in [roadmap-v0.md](roadmap-v0.md#fixed-known-issues).

- **Copy as Image on macOS 26 outlined the selected row** (found 2026-12-09 by `results-copy-image-selection` on `bqui-vm26`). The smoke helper `RunRowMenuItem` (`internal/appkit/click_darwin.go`) asked the table for its row menu with `menuForEvent:` and never ran AppKit's menu tracking, which on macOS 26 left the clicked row outlined in later image copies; the app's own menus were not affected. The helper now opens the menu as a right click does and dismisses it on the next turn of its tracking loop (`35ec893b`). The check passed in a full `bqui-vm26` smoke at `f3cef59d`.
- **Dragging the Exec Graph or job tree divider resized the window's other panes** (user feedback 2026-12-07 item 3 and 2026-12-09 item 1; fixed 2026-12-10). The Exec Graph tab held the statement pane and the graph in an `NSSplitView`. AppKit drags its divider at a layout priority above the holding priorities of the window's sidebar and inspector, so the drag resized the sidebar instead of the pane: on `bqui-vm26` a +140 pt drag left the pane at 360 pt and widened the sidebar from 240 to 310 pt. The tab now places the pane, a 1 pt divider and the graph by frame (`graphTab.place`, `statementFit`), so nothing inside it reaches the window's layout. A drag tracks the mouse as `NSSplitView` does and stops where the graph keeps 200 pt. The job tree left the tabs beside it at least 240 pt, but a tab's toolbar needs 357 pt, so a drag past that took 7 pt from the inspector. The tree now leaves the tab content its fitting width (`JobList.clampWidth`) and stops there. `TestGraphTabDividerDragOnlyMovesPane` and `TestJobTreeDividerDragKeepsWindowSplits` drag both dividers with mouse events in a main window after a run and check that the sidebar, content, inspector and editor keep their sizes. Both failed on the old code on `bqui-vm26`.
- **The Exec Graph divider could flood the main thread** (found 2026-12-09 when a full `bqui-vm26` smoke at `62c73391` stopped with the main thread unresponsive for 90 s). The method `graphTab.restore` posted a divider move on every frame change of the split, with a move still pending, and moved again whenever the pane missed its width; a layout that resized the split back after each move kept a move per layout pass going until the main dispatch queue held 4,096 of them. Restore now keeps one move pending and stops after `maxRestoreMisses` misses in a row (`f3cef59d`, `TestGraphTabRestoreBounded`: 41 moves for 40 frame changes before, at most 4 after). The tab no longer has a split view or a restore pass: see the Exec Graph divider entry above.
- **The review's three priority-1 defects** (2026-12-04): the Chart pane's cleared state let a run build a phantom chart and hid the Chart tab after a run (`P1-01`, also the reason quick smoke runs failed every `chart-more` check), a background refresh of the Settings window's agent status wrote to a text field the window had already freed (`P1-02`), and the login-shell `PATH` probe changed the process environment while other threads read it (`P1-03`). Fixed in `54bd1c98`; the full `make vm-smoke` at master passes the chart, `chart-more` and windows flows.
- **Showing a job with long SQL froze the UI for seconds on macOS 26** (bug 02, reported 2026-12-03 from a corporate M1; the Mini on macOS 27 never reproduced it). Clicks on other rows went unanswered until the inspector finished. A native sample from the reporter's Mac put the time in the height of the Details SQL row: `NSTextField`'s `cellSizeForBounds:` typesets the whole colored SQL as one CoreText line (`CTLineCreateWithAttributedString`), and AppKit asks for that height from the window's constraint update, from automatic row heights and again when drawing. On macOS 26 that line costs time per color run, and each run costs more as the runs grow. **Fixed** (2026-12-04): SQL rows in Details and in the Job tab show their text in a read-only TextKit 1 view, and the outline sets its height once per text and column width (`CellText.Body`, `internal/appkit/outline_body_darwin.go`). AppKit no longer measures the text. On a macOS 26.6.2 guest on the Mini (`bqui-vm26`), the `job-details` profile phase showed 64 KiB jobs in 7.2 to 10 s and scrolled a 2,000-column query into view in 13.7 s before the fix; after it, every case stays under 160 ms. The 2026-12-03 mitigations stay: the 2,000-line cut (`app.MaxShownSQLLines`), History and Runs query cells of at most 4 KiB (`app.SQLTip`), and the `inspector show was slow` log record, which holds each step's time and the SQL row's shape but never its text. The trial switch `BQUI_INSPECTOR_ONE_PASS=1` made no difference on either Mac.
- **The stall watchdog logged a context menu left open for over a second as a main-thread stall** (found 2026-12-03 while chasing bug 02, which it did not cause). The function `objc.Main` posted to the GCD main queue, which does not run while AppKit tracks a menu, so the watchdog's ping and the inspector's job update waited for the menu to close: 1.449 s for a menu open 1.5 s in the `history-sql` profile phase. **Fixed** by `e88ff79`, which moved `objc.Main` to a run loop source in the common modes: the same ping now waits 0 s (Mini, 2026-12-04). The smoke check `menu-open-main-runs` opens a History context menu for 1.5 s and fails if a closure waits 250 ms or more or the watchdog counts a stall; built with the old dispatch code, the ping waited 1.449 s again.
- **Switching back to a query re-analyzed it from scratch** (profiled 2026-12-04). The editor page disposed a query's Monaco model 3 s after hiding it, so `bqls` closed the document and analyzed it again on the way back: switching back to a 240 KiB query after 3.5 s took 540 ms median and up to 25 s on the Mini. **Fixed** (`06c67fe`): the page keeps the four most recently shown models, 4 Mi characters at most, and the same switches take 15–20 ms, 54 ms at worst, with no reopen and no change in retained heap (`doc-switch` profile phase, which now also switches at a reading pace).
- **The macOS 26 test slot failed three smoke checks on master** (2026-12-04). The `bqui-vm26` guest (macOS 26.6.2, `tools/vmguest.sh`) showed: the sidebar toggle drawn 34×28 against a rule written for square toggles; a 900 pt window held at 905 pt, because the sidebar's minimum follows its switch (177 pt on macOS 26), with the compact bottom tabs 405 pt wide in a 400 pt strip; and one or two more past main menus kept by AppKit than the window-cycle check allowed. **Fixed** (`4071bc8`, `8d645ae`, `81b8cd1`, `82bb26d`): toggles may be 1.5 times wider than tall, the inspector's minimum is 290 pt and the compact tabs' padding 16 pt, and the check counts one main menu (measured from the live menu) per kept window plus one. Eighty cycles keep the same single past menu as 20, so it is a bounded cache. The full smoke passes on the guest, which is in `VM_SLOTS`.
- **Corporate macOS 26 slowdowns (Preview row click after ⌘A and JSON downward scroll)** (reported 2026-12-05 on v1.1.0; confirmed fixed 2026-12-08). The `select-scroll` profile phase timed ⌘A and a single click on 450,000 rows at `2.5 ms` and `14.1 ms` on the Mini (`85f79e6f`), with JSON scroll at `2.7 ms` down vs. `3.0 ms` up; the view-query scroll stall matched bug 02 above.
- **A dark shade around windows** (reported 2026-12-03; confirmed fixed 2026-12-08).

### Verification still owed
- **Before each release:** the full `make vm-smoke`, `make vm-restore` and `make vm-test-all`. Since `b7a8c29c`, `make vm-test` runs only the six packages whose files differ on macOS (`cmd/bqui`, `appkit`, `objc`, `smoke`, `ui`, `webkit`); `vm-test-all` also runs the pure-Go packages on the Mac, where file system, process and log behaviour can differ from Linux.
- **Real Apple silicon** (a Mac Mini M4 is the `make vm-*` target since 2026-12-01; these measurements are still owed):
  - Scroll FPS, launch time and memory profiles.
  - The M5 50M-row memory test and the M9 10 GiB export (≤ 512 MiB RSS).
  - The M7 1M-row JSON view.
  - Keyboard audit.
  - The inspector's JSON tier bounds (64 KiB colored, 1 MiB plain): `TestRowJSONTierProbe` with `BQUI_ROWJSON_PROBE=1`. A first reading on the M4, provisional until a clean rerun, is in "Inspector round 2 (2026-12-01)": the colored tier grows with the square of the size. **Replaced** (2026-12-02): the inspector is on TextKit 1 and the tiers are 100,000 colored values and 8 MiB shown, measured on the Mini; see [roadmap-v0.md](roadmap-v0.md#inspector-json-on-textkit-1-2026-12-02). The app-path timing at the new bounds is still owed there.
  - The inspector's row JSON at the 2026-12-02 limits (100,000 colored keys and values, 8 MiB shown, lines cut at 4,096 characters), on a quiet Mini: time click to shown with `TestRowJSONCostProbe` (on `chore/inspector-probe`, `1a089c6`) at and just under each limit, and rerun `TestSpansCostProbe` for the `indented`, `numbers` and `longline` shapes. The first runs shared the Mini with a macOS guest using up to 170% of a core.
    - First run (2026-12-03, quiet Mini, master `7e47df2`, `TestRowJSONLimitProbe` through `go test -overlay`): from a cleared view, colored at the limit sets in 84 ms and draws in 8.6 ms; plain at 8 MiB takes 19–45 ms; over 8 MiB shows only the note; the off-main `ShownRowJSON` takes 13–184 ms. `TestSpansCostProbe` `numbers` costs about 0.7 µs per run (1 MiB in 245 ms). Replacing a filled view is now fixed (`fc3e7cd`; see Known issues).
    - Clean `TestSpansCostProbe` rerun on `tk1nc` (2026-12-07, quiet Mini `96.2%` idle, `85f79e6f`): `indented` takes `26.1 ms` (`38.0 ms` scroll-end) at `1 MiB` (`81.5k` runs) and `178.5 ms` colored / `20.2 ms` plain at `8 MiB` (`645k` runs); `longline` (`2` runs) takes `152.9 ms` at `512 KiB`, `303.0 ms` at `1 MiB`, and `706.9 ms` (`930.8 ms` scroll-end) at `8 MiB` regardless of coloring.
- **bqlang's requests to bqui** (bqlang `docs/TODO.md`, "Blocked on `bqui`"). Done on `feat/bqlang-1.15` (2026-12-03, merged on `integrate/2026-12-03b`): bqlang v1.15.0 with `[ui.usage] currency_symbol` forwarded to bqpls, `compose.QueryRefs` removed, `internal/sqlorder` on `bqlang.ParseScriptLocked`.
  - **The v1.14.0 bounds hold** (Mac Mini M4, `make vm-profile`; allocation and memory counts, which background load does not change):
    - Keystroke allocations, `editor` phase (300 inserts into the 3,000-line document), two alternating runs per side on `890ee59^` (v1.13.2) and `890ee59` (v1.14.0), whose only change is the bqlang version: 6,255 MB and 36.0 M objects before, 2,508 MB and 7.80 M after (−60% bytes, −78% objects). Heap after GC 130 → 91 MB. The insert-to-change-report time is the same on both (p50 310 ms). The branch tip (v1.15.0) allocates the same as v1.14.0.
    - Retained heap, `doc-switch` phase (60 switches among four 240 KiB workbook queries): live heap 67, 86, 91, 86 and 88 MB at switches 0, 15, 30, 45 and 60, all 60 switches answered with diagnostics.
    - WASM memory, `wasm-stress` phase (three windows on a 695 KiB document, 50 inserts each): the reserve reads 44,848 KiB and growth 0 at the start, with three windows open and after two close. Live heap 49 MB before, 246 MB with three windows, 115 MB after two close (the main window keeps the document).
  - **Against a delta protocol** for `publishDiagnostics` and `bqpls/queryCost`: a full republish costs bqui a few milliseconds, almost none of it on the page's thread.
    - Page (`make vm-profile PROFILE_ONLY=editor-corpus PROFILE_CORPUS=<bqlang>/e2e/testdata/bqlint_corpus`, two runs on the Mini with about half a core busy in background services): 20 inserts into the 1.4 MB corpus document, each republishing a 369 KB diagnostics frame. Per frame, the stand-in `JSON.parse` takes about 0.5 ms, arrival to Monaco's marker change about 0.2 ms and `recv` about 0.1 ms. The longest stall of the page's thread was 27–29 ms, against 23–24 ms in the `editor` phase, whose frames are about 560 bytes. WebKit's clock ticks in whole milliseconds, so these are sums over 20 frames divided by 20.
    - Go: 2.7 ms to route a 226 KiB diagnostics frame and 4.5–7 ms to decode a 765 KiB cost report, both off the main thread (`TestPublishCostProbe`, on the Linux host, not checked for idle cores).
- **Statement summaries on a real project:** a CTAS, `CREATE OR REPLACE`, `IF NOT EXISTS`, a `MERGE` and a jobless `INSERT`, to confirm the `ddlOperationPerformed` values (see [roadmap-v0.md](roadmap-v0.md#statement-summaries-2026-12-02)).
- **On screen in the VM** (2026-11-29 rounds, checked so far only by smoke checks): the menu symbols, the History state symbols, the Destination and Referenced Tables groups, the app icon in the Dock and Finder, and the editor in Fira Code 6.2, italic tokens included. The target `make vm-screen` stops any running bqui, so it waits for a free VM.
- **Screen captures over ssh** (2026-12-03): `screencapture` and `make vm-screen` need the Screen & System Audio Recording permission for `/usr/libexec/sshd-session`, which macOS checks for every ssh login. The Mini has it, granted that day; allowing `sshd-keygen-wrapper`, the program launchd starts for ssh, was not enough. The guest `bqui-vm1` has none, and since it runs without a display, granting it needs a Screen Sharing session.
- **The inspector's row JSON on TextKit 1** (2026-12-02, checked so far by tests and smoke checks only): selection, Copy and Select All, the font zoom, dark mode, the secondary color of a cut line's note, and scrolling a 1 MiB row to its end and back, on the Mini.

- **Completed in 2026-12-04 `v1.0.0` audit (fixture backend, `owl@mac.home.arpa` + `bqui-vm1`):** quiescent 33-phase `make vm-profile`, exclusive `40/40` `make vm-test` (including `BQUI_OBJC_SAFE=1`), 16-job smoke/restore queue, and Linux `test`/`-race`/`vet`/`lint`/`test-build` (see "Deep code review and empirical audit (2026-12-04)" above).
- **Completed in 2026-12-07 audit verification pass (`85f79e6f`, `bqlang v1.21.0`):** Linux `-race` (`46/46` packages, `0` races) and `govulncheck` (`linux/amd64` + `darwin/arm64`, `0` vulnerabilities); Linux pinned `CPU 8` `BenchmarkNodeInks*` (`7.98 ms` / `18.2 µs` / `3.31 µs`) and 10-pair `AppendRowJSON` A/B (caught regression); quiescent Mini `vm-profile` (`job-details`, `history-sql`, `editor`, `editor-corpus`, `doc-switch`, `wasm-stress`, `select-scroll`), `perf-bridge` AB1 (`5` alternating pairs), `scroll-random-storage` AB2 threshold (`p95 1.72–1.81 ms < 16 ms`), `editor-sync` profile stats (`js_sums` / `js_sum_sum` / `js_recv`), `results-window` / `-cycles` (`20/20`, `0` constraint warnings), and clean `tk1nc` `TestSpansCostProbe` (`indented` and `longline`).
- **Measurements owed from archived v0/v1.0 rounds ([roadmap-v0.md](roadmap-v0.md)):**
  - **Query sidecar files:** time a file open against a `stat` on the corporate Mac before adding a persistent cache.
  - **Zoomed column titles:** check 32 pt zoom title centring on the Mini.
  - **Retina 2x & results perf:** verify 2x cell geometry (half-point rounding, prototype text height), 1x↔2x window moves, historical AB2 comparison (`7801b06` vs tip), and Workbooks tree activation reread cost.
  - **Inspector JSON at 2026-12-02 bounds:** run `TestRowJSONCostProbe` (branch `chore/inspector-probe`, `1a089c6`) on a quiet Mini.
  - **Real apps & negative controls:** open exported workbooks in real Excel and Numbers; run `TestLastWindowKeepsLateTyping` negative control (`ui-arm64-negctl.test`; positive control passed on Mini at `85f79e6f`); add a negative control for `TestEditorFocusRequestKeepsOtherView` (skipped over SSH); test real divider drag past the 420 pt minimum; test `ParkCache` shared-run cache guard.
  - **Live BigQuery & keyboard edge cases:** check live permission-denied and not-found error formats, `Copy rows *` retry on master, key ordering and Shift with punctuation on real Apple hardware, non-Latin layouts, and macOS key repeat (`NSEvent`).

### Open user requests and minor follow-ups (from v0–v1.0 rounds)

Archived round histories live in [roadmap-v0.md](roadmap-v0.md); unresolved feature and polish requests extracted from those rounds are tracked here:
- **Cost-change warning pending flicker:** during a pending dry run the status text briefly shows the offline bound (`Est. <= 2.30 GiB (…, offline)`) or flashes empty after some edits.
- **Word wrap in the results grid** (2026-11-30, round 4): evaluate enabling optional line wrapping in grid cells.
- **Execution graph & plan IR requests** (2026-12-01, unspecified): highlight query elements in the execution graph tab; syntax-highlight the query plan with the target IR (confirm which IR first).
- **Export chart to Vega-Lite** (2026-12-02, unspecified): define data scope and file vs. clipboard output.
- **Results formatting & backgrounds** (2026-11-28 polish backlog): optional `Export Formatted` (grid-formatted export) and checkable `Reverse Colours` option on column backgrounds.
- **Shared snippets for bqlang CLI tools** (2026-11-28): bqpls-side enhancement if CLI tools should share bqui snippets.
- **User feedback (2026-12-07)** (requests, not yet built; one shared query grammar is the common thread of the first, eighth and ninth items):
  1. **Job search grammar.** Job search lists only 1,000 jobs today. Replace the plain filter with a small query grammar that goes to BigQuery's job list where the API can filter, and narrows the loaded rows otherwise: `id:`, `label-key:label-value`, `user:`, `state:` and `past:` (a relative age such as `10h` or `30d`). A help button next to the field explains the terms with one example each. Decide what the bound is when `past:` reaches further than the pages fetched, and say so in the status bar (see Bounded resources in `AGENTS.md`).
  2. **Autocomplete after `FROM` ignores the catalog.** A cursor after `FROM` should complete from the catalog index the way the explorer filter does (cached hits first, then live fills), and the status bar should show the search progress as the explorer's filter does. Likely a bqlang request as well; check which side owns the lookup.
  3. **Script job tree width.** Fixed 2026-12-10; see Fixed since v1.0.0.
  4. **Table inspector schema columns.** Auto-fit Field name, Type, Mode (attributes) and Description to their content, with a default cap per column (an auto-fit that wants 1,020 px is capped at a sensible width) and a horizontal scroll bar for the rest. When the panel grows past the width the columns want, Description takes the extra space up to its full auto-fit width. Resizing the panel alone does not change the other columns' widths.
  5. **Double-click a column edge to auto-fit** the column on its left. It applies to every grid with resizable columns: Results, Schema and Preview.
  6. **Health label counts "2 issues" with one item not green.** The status bar label (`HealthSnapshot.ShortLabel`, `internal/app/health.go`) says "2 issues" while the popover list shows one service that is not green. Compare `IssueCount` with the rows the popover marks; the Autocomplete row (bqpls plus Kiro detail) is the first suspect.
  7. **View preview falls back to the partition search.** A view with no required partition filter is previewed in full first. When that job fails on the maximum-bytes-billed limit, run the latest-partition heuristics (`internal/app/latestpartition.go`) and preview with the filter it finds. Show the maximum-bytes error only when the search finds nothing or the filtered job also fails.
  8. **Explorer filter grammar.** `ds:`, `tb:`, `vw:` and `model:` limit the filter's matches to datasets, tables, views or models. The explorer shows a short hint when the field is empty or focused.
  9. **One grammar parser for the explorer, job search and Search Everywhere (Telescope).** A single pure parser (terms, quoting, unknown terms kept as plain text) in its own package; each caller supplies its own term set. Search Everywhere adds `job:` and `q:` (library queries) to the object terms above, and both it and the explorer hint the terms the way the job search help does.
  10. **Search Everywhere polish.** The result list has no syntax highlighting in the SQL previews yet. The list on the left should get more columns (kind, project and dataset, and similar) with better width handling, and colour or icon cues so datasets, tables, views, models, jobs and queries tell apart at a glance.
  11. **Re-clicking an already selected explorer item does not reopen its inspector.** When a table is selected in the explorer and the user then inspects a job or another object, clicking that same already-selected table row again does not restore its details in the table inspector; the user must select a different table first and click back. Clicking an already-selected explorer item must re-show its details in the inspector.
- **User feedback (2026-12-09)**:
  1. **Statement pane width in Exec Graph.** Fixed 2026-12-10; see Fixed since v1.0.0.
- **Open a query's fresh results by themselves** (user, 2026-12-09; built on `feat/auto-past-results`, merged with the 2026-12-09 fixes). Opening a query whose latest run finished successfully under 12 hours ago (`app.PastRunFresh`, from the run's end), and was run by the current account, loads that job's results on the Results tab with no click. The keyboard focus stays where it was. Any other run keeps the "Last run … — Show Results" link. The results load through the same path as the link and never re-run the query. When they fail to load, the link comes back and the status bar says why. Runs now record the job's `user_email` (a new `runs` column). The current account is the account of the newest recorded run, because bqui cannot learn the signed-in account without a request. Runs recorded before this change name no account, so they are only offered. The launch's own query is never loaded this way: the launch restores the saved results, and safe mode depends on that.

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
  - A charts tab: **done**, merged in `3e25a0c` (archived in [roadmap-v0.md](roadmap-v0.md#charts-tab-planned-2026-11-29-merged-in-3e25a0c)). Alternatives considered: a JavaScript chart library vendored into the WKWebView, or `gonum/plot`, which renders static images with no hover and no theme support.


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
