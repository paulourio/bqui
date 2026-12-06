# Search Everywhere

F3 opens a native search panel for the current editor window. Its four sources are the catalog, the active query library, jobs and snapshots. The source checkboxes apply in every mode. Find by Name accepts abbreviations. Grep SQL and Grep Metadata match literal text by default and offer a regex toggle.

## Session ownership

| Lifetime | Owner | Data and work |
|---|---|---|
| Application | Command keymap | Four command registrations and the F3 binding |
| Open panel | AppKit and the picker session | Native controls, selected object, library inventory, snapshot file IDs, the fetched History page and private read-only database connections |
| Search request | Session coordinator | Generation, cancellation context, compiled matcher, source workers, result heap and pending UI update |
| Selection | Preview worker | One cancellable read and a bounded display buffer |

The UI sends a request through a one-slot queue when the prompt, mode or sources change. A new request cancels the previous one. Discovery continues across keystrokes. The coordinator waits for the previous search workers to finish before starting the next search. The UI accepts results and previews only for the current generation and selection.

One coordinator owns a heap of up to 100 hits. A map from object identity to heap index lets a stronger hit replace an earlier one. The weakest result is at the root. A deterministic ordering breaks ties. The UI receives sorted snapshots, with a single pending paint. Moving the selection replaces the queued preview. Closing the panel cancels both search and preview.

## How Telescope shaped the picker

Telescope's one-shot finder keeps discovered entries while the prompt changes. Its live-grep finder replaces the running command for each prompt. The sorter remembers rejected entries as a prompt grows, and the picker uses a search ID to ignore old updates. The bqui session uses those lifetimes for file discovery, name rejection and publication. Database reads, the invoking editor's unsaved text and snapshot activation stay in Go. [Telescope finder and sorter source at the revision used for comparison](https://github.com/nvim-telescope/telescope.nvim/tree/1e1bab7/lua/telescope)

Telescope's entry manager keeps entries and scores in a linked list and tracks the position at the visible result limit. In bqui, a table can arrive once for its name and again for a nested column. The map points both hits to the same heap entry. Looking up a duplicate costs O(1) on average and restoring rank costs O(log 100). Sorting happens when publishing the visible rows. [Telescope entry manager](https://github.com/nvim-telescope/telescope.nvim/blob/1e1bab7/lua/telescope/entry_manager.lua)

The Telescope buffer previewer can reuse buffers by name and records them for teardown. A bqui snapshot also needs a file ID and a version ID to distinguish two previews of the same filename. The picker reads the selected version's byte window and discards its result if selection changes. [Telescope buffer previewer](https://github.com/nvim-telescope/telescope.nvim/blob/1e1bab7/lua/telescope/previewers/buffer_previewer.lua)

In bqui, `internal/ui` owns the panel and the existing open actions. The `internal/app/picker` package owns the coordinator, matcher, ranking and selected preview. The `internal/store` package reads workbook files and the local history database. The catalog's `PickerReader` owns retained-record decoding, index filtering and shard grouping. Each editor window can close its session independently.

## How the sources run

**Queries.** A worker enumerates eligible files and sends batches of names as it discovers them. The session retains the complete bounded inventory. A bitset remembers rejected names when the next prompt extends the previous one. Backspacing, another edit or a source change starts a fresh filter. At 20,000 names the bitset occupies 2,504 bytes. SQL scans use the invoking editor's text for its open file. Disk matches exclude the optional bqui header.

**Catalog.** The picker reader queries indexed names on a private SQLite connection and merges them with in-memory names. Qualified references identify the results. An ordered abbreviation can fill remaining slots after ordinary matches. Metadata search projects descriptions, labels and nested schema paths once per opening. Its budget is 32 MiB. A name preview uses the retained hit, and a metadata preview uses the selected table's projection.

**Jobs.** Each opening can fetch one History page of 50 jobs. The session combines that page with the rows already loaded in History and the local run records. Project, location and job ID identify remote jobs. SQLite row IDs distinguish local-only runs. SQL matching checks the body for substrings inside tokens. A short page read releases the database cursor before the matcher runs.

**Snapshots.** The session maps file IDs in the active library to queries. It pages through version metadata and reads SQL only for eligible files. File ID and snapshot ID identify a version. Opening it verifies that both still match and creates an editable copy. If retention has removed the version, the panel reports the error.

## Match locations and limits

A content hit carries its source, match field, body-relative line, byte range and a copied excerpt. SQL results also carry the editor column in UTF-16 code units. A selected SQL preview reads an 8 KiB window near the match. The full stored text is resolved on activation.

The library scan uses the existing limits of 20,000 entries, 128 MiB of total query data and 16 MiB per file. The status line reports incomplete coverage. Jobs and snapshots are bounded by the local retention limits. The picker opens no search database or file-tool subprocess at application startup.

## Verification

Run the picker integration and file parity tests with the repository test target. The file benchmarks compare Go enumeration with installed rg and fd, and compare native content matching with an rg prefilter followed by body verification.

```sh
make test
CGO_ENABLED=0 go test -modfile=dist/puregomod/go.mod ./internal/app/picker -run '^$' -bench 'Benchmark(FileSearch|PickerRequests)' -benchmem
make vm-profile PROFILE_ONLY=idle,picker,idle-after
make vm-smoke
```

The target p95 budgets are 100 ms from F3 to the focused panel, 16 ms from a keypress to prompt paint and 50 ms from a keypress to a correct warm local name match. Measure full completion and absent text separately. Compare launch, idle, typing and process memory against the same build workload before first use and after repeated closes.

The picker profile drives F3 and a native key event, checks the filename in the first result row, and waits for completion. It records separate p95 values for panel opening, prompt paint, first correct result, full completion and a no-match request. The smoke suite checks Return, Escape, restored focus and worker and delegate cleanup.
