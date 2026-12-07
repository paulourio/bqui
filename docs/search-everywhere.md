# Search Everywhere

Press ⌘T (`bqui.searchEverywhere`) to open a native AppKit search panel (`internal/ui/picker_darwin.go`) backed by a per-window `picker.Session` (`internal/app/picker`). Each session searches four sources concurrently under a per-request generation and cancellable context: catalog names and projected metadata (`bqlang/catalog` `PickerReader`), active library queries (`internal/store`), BigQuery jobs (loaded History rows, one remote page, and local run records), and saved snapshots (`internal/store`).

## Search and Ranking

The panel opens in All. Its four scope buttons show their shortcuts above the search field. ⌘1 searches all sources, ⌘2 searches tables, datasets and models by name, ⌘3 searches saved queries by name and ⌘4 searches jobs by ID.

Four modes run across the selected source checkboxes: **All**, **Find by Name** (substring and ordered abbreviation), **Grep SQL**, and **Grep Metadata**. Both grep modes match literal text by default and accept regular expressions. SQL and metadata hits record body-relative line numbers, byte excerpts, and UTF-16 editor columns.

Hits merge into a bounded 100-entry min-heap keyed by object identity so stronger matches replace weaker ones for the same item before sorted snapshots paint the table. Selecting a row cancels any prior preview read and loads a bounded preview window (`Preview`). Pressing Return resolves an `OpenAction` (`ResolveOpen`) and dispatches to the existing shell action: inspecting the catalog object in the Explorer, opening the query at its matching line, opening or inspecting a job, or opening a snapshot copy in a new query.

## Bounds

Resource limits reuse the repository's existing caps: 20,000 library files, 128 MiB of scanned query data, and 16 MiB per file (`internal/store`), a 32 MiB catalog metadata projection budget (`internal/app/picker`), and store retention/row limits for runs and snapshots. Incomplete coverage is reported in the panel status line.
