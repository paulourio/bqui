# Telescope

Press ⌘T (`bqui.searchEverywhere`) to open Telescope, a native AppKit search panel (`internal/ui/picker_darwin.go`) backed by a per-window `picker.Session` (`internal/app/picker`). Each session searches four sources concurrently under a per-request generation and cancellable context: catalog names and projected metadata (`bqlang/catalog` `PickerReader`), active library queries (`internal/store`), BigQuery jobs (loaded History rows, one remote page, and local run records), and saved snapshots (`internal/store`).

## Search and Ranking

The panel opens in All. Its four scope buttons show their shortcuts above the search field. ⌘1 searches all sources, ⌘2 searches tables, datasets and models by name, ⌘3 searches saved queries by name and ⌘4 searches jobs by ID.

Four modes run across the selected source checkboxes: **All**, **Find by Name** (substring and ordered abbreviation), **Grep SQL**, and **Grep Metadata**. Both grep modes match literal text by default and accept regular expressions. SQL and metadata hits record body-relative line numbers, byte excerpts, and UTF-16 editor columns.

Hits merge into a bounded 100-entry min-heap keyed by object identity so stronger matches replace weaker ones for the same item before sorted snapshots paint the table. Selecting a row cancels any prior preview read and loads a bounded preview window (`Preview`). Pressing Return resolves an `OpenAction` (`ResolveOpen`) and dispatches to the existing shell action: inspecting the catalog object in the Explorer, opening the query at its matching line, opening or inspecting a job, or opening a snapshot copy in a new query.

## Results and preview

The results table has four columns: **Name**, **Kind**, **Where** (the project and dataset, a job's project and location, or a query's workbook) and **Match** (the SQL line and excerpt, or the metadata excerpt). Each kind has its own colour: tables blue, views teal, external tables orange, datasets indigo, models purple, routines pink, shard groups brown, projects grey, queries green, jobs mint and snapshots cyan. The table is 1.4 times as wide as the preview. Its columns can be resized and reordered, and it scrolls sideways when they do not fit.

The preview colours the SQL body of a query, a snapshot or a job with the theme's SQL colours, as the editor does. Its title line and metadata excerpts stay plain. A theme change recolours the open preview.

## Bounds

Resource limits reuse the repository's existing caps: 20,000 library files, 128 MiB of scanned query data, and 16 MiB per file (`internal/store`), a 32 MiB catalog metadata projection budget (`internal/app/picker`), and store retention/row limits for runs and snapshots. Incomplete coverage is reported in the panel status line.
