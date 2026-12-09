# Telescope

Press ⌘T (`bqui.searchEverywhere`) to open Telescope, a native AppKit search panel (`internal/ui/picker_darwin.go`) backed by a per-window `picker.Session` (`internal/app/picker`). Each session searches four sources concurrently under a per-request generation and cancellable context: the catalog (the Explorer's loaded tree, `bqlang/catalog` `PickerReader` names and projected metadata, and Explorer's `CatalogSearch` live fills with pinned-project and starred-dataset priority), active library queries (`internal/store`), BigQuery jobs (loaded History rows, one remote page, and local run records), and saved snapshots (`internal/store`).

## Search and Ranking

The panel opens in All with the last selected source checkboxes (**Catalog**, **Queries**, and **Jobs** are enabled by default; **Query Snapshot** starts unchecked). Toggling a source checkbox persists across openings, windows, and restarts in the shared UI state (`store.Layout.PickerSources`). Its four scope buttons show their shortcuts above the search field: ⌘1 searches the selected sources across all modes, ⌘2 searches tables, datasets and models by name, ⌘3 searches saved queries by name and ⌘4 searches jobs by ID, without overwriting the saved checkbox selection.

Four modes run across the selected source checkboxes: **All**, **Find by Name** (substring, ordered abbreviation, and the search grammar of [search-grammar.md](search-grammar.md): `tb:`, `ds:`, `p:`, `j:`/`job:`, `u:`/`user:`, `q:`, `w:`, phrases, `-negation`, and the empty-value exclusions `-p:`, `-ds:`, `-tb:`, `-j:`, `-w:` and `-q:`), **Grep SQL**, and **Grep Metadata**. Both grep modes match literal text by default and accept regular expressions. SQL and metadata hits record body-relative line numbers, byte excerpts, and UTF-16 editor columns.

Catalog hits and non-catalog hits each merge into their own bounded 100-entry min-heap keyed by object identity so stronger matches replace weaker ones and queries, jobs, or snapshots cannot evict catalog matches before sorted snapshots paint the table. Selecting a row cancels any prior preview read and loads a bounded preview window (`Preview`). Pressing Return resolves an `OpenAction` (`ResolveOpen`) and dispatches to the existing shell action: inspecting the catalog object in the Explorer, opening the query at its matching line, opening or inspecting a job, or opening a snapshot copy in a new query.

## Results and preview

The results table has four columns: **Name**, **Kind**, **Where** (the project and dataset, a job's project and location, or a query's workbook) and **Match** (the SQL line and excerpt, or the metadata excerpt). The Name, Where and Match columns show the parts the positive terms matched in bold, ignoring case and accents; negated terms bold nothing. Each kind renders as a tinted pill badge in one of seven colour families: tables, clones and shard groups in blue; views and materialized views in purple; queries in green; jobs in orange; snapshots and table snapshots in rose; external tables, models and routines in teal; and datasets and projects in neutral slate. The table is 1.4 times as wide as the preview. Its columns can be resized and reordered, and it scrolls sideways when they do not fit.

A "?" button beside the search field shows the prefixes Telescope accepts, generated from the same prefix table as the History and sidebar help. The preview colours the SQL body of a query, a snapshot or a job with the theme's SQL colours, as the editor does. Its title line and metadata excerpts stay plain. A theme or appearance change recolours both the kind pills and the open preview.

## Bounds

Resource limits reuse the repository's existing caps: 20,000 library files, 128 MiB of scanned query data, and 16 MiB per file (`internal/store`), a 32 MiB catalog metadata projection budget (`internal/app/picker`), at most 8 highlighted terms, 16 bold ranges and 4 KiB scanned per result cell, and store retention/row limits for runs and snapshots. Incomplete coverage is reported in the panel status line.
