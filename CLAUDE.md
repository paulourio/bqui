# Notes for coding agents

## Bounded resources

Any input the app does not produce can be arbitrarily large: user folders and files, BigQuery results, pasted text, server replies. Give every path that consumes such input an explicit bound, and decide what the app does when it reaches that bound.

- **Folder walks** go through `internal/fsbound.Walk`. It skips hidden folders (`.git`, `.venv`) and dependency or build trees (`node_modules`, `vendor`, `target`), does not follow symbolic links, and caps the entries visited and the depth. A new walk that needs other limits passes its own `fsbound.Limits`; it does not call `filepath.WalkDir` directly.
- **User-supplied files** are read with `fsbound.ReadFile` and a size limit chosen for that kind of file: 16 MiB for queries (`store.MaxQueryBytes`), 4 MiB for themes (`theme.MaxFileBytes`). When only a prefix matters, read only that prefix with `fsbound.ReadHead`; `store.ListQueries` reads 64 KiB per file for its header.
- **Long-lived structures** each need a cap and an eviction or back-pressure rule. That covers watchers, caches, queues, goroutine pools, retry loops and history lists. Result data stays inside the shared cache budget (`internal/results/cache.go`) and the spill limit.
- **At the bound**, fail or degrade visibly: return an error that names the limit, log a warning, or document the cut on a truncated list. Never block the main thread while reaching the bound.
- **Tests** cross each bound and keep a control just under it. Sparse files made with `os.Truncate` give large inputs at no disk cost, as `internal/fsbound/fsbound_test.go` shows.

## VM smoke runs

The smoke run has two modes. Pick one by the stage of the work:

- **While a feature is in progress:** `make vm-smoke-quick FLOWS=<flows>`. It leaves out the flows marked `slow` in `internal/smoke/steps_darwin.go`. `FLOWS` (comma-separated step names from that file, such as `FLOWS=compose,undo`) adds back the slow flows the change touches.
- **When the feature is finished, on an integration branch's tip, before merging into master, and before pushing:** the full `make vm-smoke`, which runs every flow.

The targets `vm-smoke` and `vm-restore` run on the first free test Mac in `VM_SLOTS`: the Mini, then macOS guests on it (`tools/vmguest.sh`). The log's `== test Mac:` line names the one used. When a check fails on one slot only, rerun with `VM_SLOTS=<that host>` before blaming the code.

Report which mode ran. The report's `run` field says `full` or `quick,…`, and the flows left out appear as skipped checks named `flow-<name>`. A quick run never counts as a passing `vm-smoke`. A brief for a subagent states the same rule: quick runs while iterating, one full run at the end. Mark a new flow `slow` when it takes several seconds in the VM.
