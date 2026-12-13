# Search Grammar and Catalog Predicate API

This specification defines one shared search-box grammar for `bqui` (`internal/search`) and the structured predicate API `bqlang/catalog` needs so catalog name search, live fills, and metadata walks evaluate multi-term queries before truncation. Syntax parsing, aliases, and relative time windows stay inside `bqui`. The `bqlang/catalog` package accepts typed predicates only and stays agnostic to query syntax.

## 1. Current State and Motivation

On `master` (`17ff4107`), `internal/search` parses whitespace-separated AND terms, double-quoted `"phrases"`, `-negation`, and `field:value` qualifiers. Three surfaces already read it: the Explorer tree ([tree.go](../internal/app/tree.go)), BigQuery job lists ([jobs.go](../internal/app/jobs.go)), and Telescope catalog search ([catalog_search.go](../internal/app/picker/catalog_search.go)).

Because `bqlang/catalog` (`v1.23.0`) only accepts a single dot-separated `SearchRequest.Query` string plus exact `Kinds` and `Projects` allowlists, `bqui` cannot push substring project filters, substring dataset filters, multi-term ANDs, negation, or label filters into SQLite or memory scans. Two concrete failure modes follow:

- **Pre-limit eviction:** `Store.SearchCached` and `PickerReader.Names` cap SQLite reads at `1024` rows (`maxDiskSearchRows`) and return at most `200` hits (`maxSearchCachedTablesLimit`). Broad queries such as `ds:sales tb:id` or `orders -staging` fill that cap with unrelated datasets or excluded rows before `bqui` can post-filter them.
- **Client fan-out overhead:** Telescope works around missing predicates in `internal/app/picker/catalog_search.go` by synthesizing multiple dot-qualified `SearchRequest` calls and intersecting hits in memory. Explorer's background catalog search ([explorersearch.go](../internal/app/explorersearch.go)) still passes the raw filter string to `bqlang`, where `:` is parsed as a domain-scoped GCP project prefix and returns zero hits for `ds:sales tb:orders`.

Status (2026-12-10): `bqlang/catalog` now takes a `SearchPredicate`. The Explorer sends its whole filter as one, and Telescope sends `p:`, `ds:`, `tb:` and its negated bare terms as one, keeping its positive bare terms as queries ([telescope.md](telescope.md)).

Status (2026-12-11): catalog search takes `SearchPredicate.Window` (`bqlang` v1.30.0).

Rejected alternative: moving the grammar parser into `bqlang`. The grammar covers `bqui`-only surfaces (BigQuery jobs, local runs, workbooks, Telescope modes) that `bqlang` does not own. Putting text syntax inside `bqlang` would leak UI vocabulary into the catalog library and force a `bqlang` release whenever a prefix or synonym changes.

---

## 2. Unified `bqui` Search Grammar

Every search box (History, the sidebar, the Explorer filter and Telescope) parses input with one grammar: `internal/search.Parse` under `search.NewGrammar`, which declares every prefix of section 2.1 in every box. Parsing never fails: unclosed quotes run to the end of input, and a `name:value` token whose name is not in the table stays bare text. The parser reads the first 4 KiB of the input (`search.MaxInputBytes`) in one pass; text past that is ignored, and the note under the field says `Text past 4 KB is ignored`. A time window reaches back at most 20 years, and a job list notes when one reaches past BigQuery's 180 days of job history (section 2.3). Matching is case-insensitive, all terms are ANDed, and `-` negates any bare term, phrase, or qualifier.

A qualifier filters the kinds of object it describes (the Applies-to column). A result of another kind fails a positive qualifier and passes a negated one: `l:team=data` drops local runs and snapshots, which have no labels, and `-l:team=data` keeps them. A box that lists none of the kinds a typed qualifier describes ignores that qualifier, runs the rest of the search, and names what it ignored in a note: beside the History search field, under the sidebar's field, and in Telescope's status line. Examples: `w: doesn't apply to jobs` in History, `q: doesn't apply to the sidebar` (the sidebar never reads a query's SQL), and `state: doesn't apply to the catalog or queries` in Telescope with only those two sources checked.

### 2.1 Prefix Table

| Prefix | Aliases | Applies to | Matches |
| :--- | :--- | :--- | :--- |
| `p:` | — | Catalog, Jobs | Project ID (and project friendly name on project hits). |
| `ds:` | — | Datasets, Tables | Dataset name (and dataset friendly name on dataset hits). |
| `tb:` | — | Tables | Any dataset leaf: tables, views, materialized views, external tables, snapshots, shard groups, models, and routines. |
| `l:` | `label:` | Datasets, Tables, Jobs, Queries | Resource, job or saved-query header labels. Accepts `key=value`, `key` (any value), or `=value` (any key), matched by case-insensitive substring. |
| `j:` | `job:` | Jobs | Job ID. |
| `u:` | `user:` | Jobs | User email or local user. |
| `q:` | — | Jobs, Queries, Snapshots | Any SQL code: job SQL, saved library queries, and open query tabs. |
| `w:` | — | Queries, Snapshots | Workbook name or path. |
| `state:` | — | Jobs | Job state (`done`, `running`, `error`). |
| `type:` | — | Jobs | Job type (`QUERY`, `LOAD`, `COPY`, `EXTRACT`). |
| `error:` | — | Jobs | Job error message text. |
| `past:` | — | Datasets, Tables, Jobs, Queries, Snapshots | Created or changed within a span ending now (for example `past:10h`, `past:30d`); see section 2.3. |
| `between:` | — | Datasets, Tables, Jobs, Queries, Snapshots | Created or changed between two offsets from now (for example `between:30d-15d`); see section 2.3. |

The Prefix, Aliases and Applies-to columns are checked against the grammar's prefix table by a test; the Matches column is free text. In the Applies-to column, Catalog stands for projects, datasets and tables, Tables means every dataset leaf (tables, views, models, routines, shard groups), and Jobs includes local runs. Projects have no times, so a time window drops them.

Removed prefixes: `pj:` (replaced by `p:`), `id:` (replaced by `j:` and `job:`), `sql:` (replaced by `q:`), and the planned `vw:` and `model:` (both covered by `tb:`).

### 2.2 Empty-Value Qualifiers and Kind Exclusion

`internal/search.Parse` drops qualified terms whose value is empty, so typing `p:prod` never flashes an empty result list on the colon keystroke. Surfaces that act on an empty value take those terms out of the input first with `search.Extract`, which sees them. Callers handle empty values by polarity:

- **Positive empty prefix (any prefix with no value):** ignored during matching so typing `p:prod` never flashes an empty result list on the colon keystroke.
- **Negated empty kind prefix in Telescope:** drops that result category while keeping every other kind and source.

| Token | Effect in Telescope |
| :--- | :--- |
| `-p:` | Exclude project hits (`catalog.SearchKindProject`); datasets, leaves, jobs, and workbooks remain. |
| `-ds:` | Exclude dataset hits (`catalog.SearchKindDataset`); leaves inside datasets remain. |
| `-tb:` | Exclude catalog leaf hits (`catalog.SearchKindsLeaf()`). |
| `-j:`, `-job:` | Exclude BigQuery jobs (`picker.Jobs`). |
| `-w:` | Exclude workbooks and library queries (`picker.Queries`). |
| `-q:` | Skip SQL-body matching; return name and metadata hits only. |

Negated empty non-kind prefixes (`-u:`, `-l:`, `-state:`, `-type:`, `-error:`, `-past:`, `-between:`) stay no-ops until a value is typed. In the Explorer tree, a negated `-p:` or `-ds:` hides the matching project or dataset together with everything under it, so `tb:orders -ds:staging` lists the orders tables outside datasets whose name contains `staging`.

In Telescope, a positive qualifier with a value also narrows the sources to those that list what it describes: `state:error` searches jobs only, `w:finance` queries and snapshots only, and `p:prod` the catalog and jobs. A negated qualifier narrows nothing. A qualifier that none of the checked sources can use is ignored with a note, as above, instead of emptying the list. When the positive qualifiers together describe no kind any checked source lists, such as `ds:sales state:error` with the catalog and jobs checked, the list is empty and the status line says `ds: and state: never match the same item`.
### 2.3 Time Windows (`past:` and `between:`)

The app resolves relative offsets against one instant per search: the time History last fetched, or the time Telescope first saw the window.

- Supported units: `m` (minutes), `h` (hours), `d` (days, 24 h), `w` (weeks, 7 d).
- An offset may be up to 20 years (7,305 days, leap days included) and applies as typed: `past:730d` reaches back 730 days. A longer offset is malformed and adds no term, like `past:abc`.
- `past:30d` is the window from `now - 30d` to now. The window `between:30d-15d` is `[now - 30d, now - 15d]`; reversed bounds (`between:15d-30d`) normalize. Several windows intersect.
- An object passes a window when its creation time or its modification time falls in it. An object with neither time fails it. A job's modification time is its end time; a local run's is its start plus its elapsed time; a saved query has its file's modification time only, and the open tab counts as changed now while it has unsaved edits; a snapshot has the time it was taken.
- A negated `-past:1d` shows exactly the objects with a time that `past:1d` hides: those neither created nor changed in the last day. An object created five days ago and changed two hours ago passes `past:1d` and not `-past:1d`. An object with neither time fails both, as it fails any window. Several `-past:` terms hide the longest span.
- A negated `-between:` window hides an object whose creation time (or, without one, its modification time) falls in it. Objects without times stay. This keeps History's meaning of `-between:`.
- BigQuery `jobs.list` filters by creation time: `bqui` forwards the window as `minCreationTime` and `maxCreationTime`, with `-past:1d` as the upper bound `now - 1d`. History applies the same window to its loaded rows; when a window holds more jobs than its page cap, the History status bar names the cut. Telescope fetches up to four History pages (200 jobs) per distinct window, again when the window changes, and says when pages were left. BigQuery keeps about 180 days of job history (`search.JobHistoryDays`): when an offset of the window reaches further back (`past:181d`, `between:200d-190d`, `-past:181d`), the note beside History's search field and Telescope's status line say `BigQuery keeps about 180 days of job history`.
- Malformed durations (`past:abc`, `between:30d-`, `past:7306d`) and spans no time fits in a single term (`past:0h`, or a point such as `between:15d-15d` and `between:2w-14d`) add no term while the user finishes typing.

Catalog objects match on the times the catalog cache holds; a search never fetches times.

- Creation times come from `tables.list`, `routines.list` and `models.list`.
- Modification times come from cached `tables.get` payloads, and from what Telescope reads when it opens, at most once a day per project and location: `SCHEMATA`, `TABLE_STORAGE` or each dataset's `__TABLES__`, and `VIEWS` (with `[ui.catalog] information_schema`), and the `INFORMATION_SCHEMA.PARTITIONS` copy (`[ui.catalog] information_schema_partitions_table`).
- Tables never opened or indexed match on their creation time only.
- Datasets have times only from `SCHEMATA`, so without `information_schema` a window drops them.
- A view takes the latest of its own modification time and its base tables' times, through views of views up to depth 4.
- A window applies to each object's own times. A container does not pass it to what it holds: `finance past:1d` lists the queries under `finance` changed in the last day, and a dataset in the window shows only its tables that are in it.
- Placeholders and notes ("Loading…", "No tables", an error) pass a window only beside a positive bare term, which shows a matching container's subtree. A window alone, or with qualifiers only, shows the objects in it and their ancestors, not empty or failed containers. A window no time fits shows nothing.
- Every surface resolves a window once per search and compares times at millisecond precision, as BigQuery keeps them.
- A `-between:` window hides a catalog object whose creation time (or, without one, modification time) falls in it, and a `-past:` span one with either time in it. A hit without times takes the times the loaded Explorer holds for the same object first. Objects with no known time stay. The catalog cannot apply a hide window itself, so it applies its limit first, and a list that a hide window thins out can come back short of the limit.

### 2.4 `internal/search` API

`search.Schema` maps each alias to its field, so callers match the canonical field names without a switch branch per synonym:

```go
type Schema struct {
	Fields  []string
	Aliases map[string]string // e.g. {"job": "j", "user": "u", "label": "l"}
	Default []string
}
```

The function `Parse` resolves an alias to its canonical lower-case `Term.Field`. The file `internal/search/help.go` holds the one prefix table: each prefix's aliases, the kinds of object it describes (`Prefix.Scope`, a `search.Kind` set), its description and an example. A test compares that table with section 2.1, so the two cannot drift apart.

- `NewGrammar(defaults...)` returns the grammar every box parses with: every prefix of the table and its aliases, with `defaults` as the fields a bare term searches.
- `Box{Kinds, Skip, Noun}` describes a search box: the kinds it lists, the prefixes it skips although they describe one of them (the sidebar skips `q:`), and the noun its note uses. The method `Box.Filter(q)` drops the qualifiers the box cannot apply; `Box.Note(q)` names them; `Help(box)` renders the help a field's "?" button shows.
- Rows implement `Row` (`Field(name)`), and optionally `Labeled` (`RowLabels()`, which `l:` reads) and `Timed` (`RowTimes()`, which the windows read). A row that is not `Labeled` has no labels, and one that is not `Timed` has no times.
- `Query.Window()` returns the positive window, `Query.At(now)` resolves windows at an instant, and `Query.Keep(take)` keeps some terms and recomputes the windows from them.
- `Query.Text()` is the query without its windows, `Query.InWindow(row)` applies only the windows to one row, and `Query.Hides(created, modified)` applies the `-between:` windows and the `-past:` span to an object that is not a row, such as a catalog hit. A tree passes `Text` matches down to a subtree and applies `InWindow` to each object.
- `Extract(input, schema, take)` takes the terms `take` accepts out of the input and returns the rest as typed; Telescope reads its exclusion tokens that way.

The per-box schemas (`NewSchema`, `Undocumented`, `Prefix.JobsOnly`) are gone: with one table, no box can accept a prefix the table does not describe.

One part of the table is not implemented yet: History's Runs scope still uses the local database's full-text search, so prefixes and time windows apply to My jobs and Project jobs only.

---

## 3. `bqlang/catalog` Predicate API

### 3.1 Public Types

Add three immutable value types and one kind helper to package `catalog`:

```go
package catalog

// TextFilter matches a string case-insensitively: every Must substring must
// appear, and no MustNot substring may appear. Zero value matches everything.
type TextFilter struct {
	Must    []string
	MustNot []string
}

// Empty reports whether the filter has no positive or negative terms.
func (f TextFilter) Empty() bool { return len(f.Must) == 0 && len(f.MustNot) == 0 }

// LabelFilter matches BigQuery resource labels case-insensitively.
// Key and Value are substrings; either may be empty:
//   - Key="env", Value="prod" matches a label whose key contains "env" and value contains "prod".
//   - Key="env", Value=""     matches any label whose key contains "env".
//   - Key="",    Value="prod" matches any label whose value contains "prod".
// A filter with both Key and Value empty is ignored.
// Negated drops resources that carry a matching label.
type LabelFilter struct {
	Key     string
	Value   string
	Negated bool
}

// SearchPredicate narrows catalog searches across hierarchy levels, free text,
// and labels. All non-empty fields are ANDed.
type SearchPredicate struct {
	Project TextFilter    // matches project ID (and project friendly name on project rows)
	Dataset TextFilter    // matches dataset ID (and dataset friendly name on dataset rows)
	Leaf    TextFilter    // matches any dataset leaf: table, view, MV, external, snapshot, shard group, routine, model
	Any     TextFilter    // bare terms: each term matches project, dataset, name, or friendly name
	Labels  []LabelFilter // matches resource labels
	Window  TimeWindow    // creation or modification time; zero: any
}

// Empty reports whether all fields of p are unconstrained.
func (p SearchPredicate) Empty() bool

// TimeWindow is [Since, Until]; a zero bound is open and the zero value
// is unconstrained.
type TimeWindow struct {
	Since, Until time.Time
}

// Matches reports whether created or modified falls in w; an object with
// neither time fails a non-empty window.
func (w TimeWindow) Matches(created, modified time.Time) bool

// SearchKindsLeaf returns every leaf SearchObjectKind matched by SearchPredicate.Leaf.
func SearchKindsLeaf() []SearchObjectKind {
	return []SearchObjectKind{
		SearchKindTable,
		SearchKindShardGroup,
		SearchKindRoutine,
		SearchKindModel,
	}
}
```

The `bqui` app sends the window resolved at search time and filters every hit it shows with `TimeWindow.Matches` (section 2.3).

### 3.2 Entry Points

1. **`SearchRequest.Predicate`:** extend `SearchRequest` without breaking existing callers (`Query` continues to support single dot-qualified lookups and `bqpls` completions):

   ```go
   type SearchRequest struct {
   	Query                string          // existing dot-path / single-term query
   	Predicate            SearchPredicate // structured filters (ANDed with Query when both are set)
   	Limit                int
   	Kinds                []SearchObjectKind
   	Projects             []string        // exact project allowlist (unchanged)
   	PriorityProjects     []string
   	PriorityDatasets     []DatasetRef
   	LocalOnly            bool
   	DisableShardCollapse bool
   }
   ```

   `Store.SearchCached`, `Store.Search`, and `PickerReader.Names` treat a request as active whenever `req.Query != "" || !req.Predicate.Empty()`.

2. **`PickerReader.WalkMetadataFiltered`:** push structural filters into `table_cache` queries before reading or decoding `payload` JSON blobs for subtree metadata search (such as `ds:sales customer_id` or `p:prod l:tier=gold`):

   ```go
   // WalkMetadataFiltered visits cached tables matching pred's structural
   // filters (Project, Dataset, Leaf, and Labels), pushing those predicates
   // into SQLite before decoding table_cache.payload. Predicate.Any is ignored
   // here because callers match bare terms against column names and descriptions.
   func (r *PickerReader) WalkMetadataFiltered(
   	ctx context.Context,
   	pred SearchPredicate,
   	visit func(*TableMeta) bool,
   ) (partial bool, err error)
   ```

   Existing `PickerReader.WalkMetadata(ctx, visit)` delegates to `WalkMetadataFiltered(ctx, SearchPredicate{}, visit)`.

### 3.3 Matching Semantics

Every field of `SearchPredicate` is evaluated under one invariant: **a hit is kept if and only if every positive constraint matches it and no negative constraint rejects it.**

- **Hierarchy scope:**
  - `Leaf.Must` non-empty restricts candidate kinds to `SearchKindsLeaf()` (intersected with `req.Kinds` when provided). Projects and datasets never satisfy `Leaf.Must`.
  - `Dataset.Must` non-empty restricts candidate kinds to datasets and leaves (projects alone do not match).
  - `Project.Must` non-empty matches projects, datasets, and leaves whose project satisfies `Project`.
  - `MustNot` applies only to objects that carry that field: `-ds:tmp` drops datasets and leaves in `*tmp*` without dropping project rows; `-tb:bak` drops leaves named `*bak*` without dropping datasets or projects.
  - `Any.Must` matches if a term appears in `project`, `dataset`, `name`, or `friendlyName` (and `Any.MustNot` drops a row if the term appears in any of those fields).
- **Shard collapse:** `SearchPredicate.Leaf` inspects `shard_base_lower` for collapsed shard groups unless any `Leaf.Must` or `Any.Must` term targets shard digits (reusing `queryTargetsShardDigits`), in which case shard collapse turns off just as `Query` does today.
- **SQLite query planning:** inside `bqlang/catalog`, pick the single most selective positive filter to drive the B-tree index scan (`Leaf.Must` on `table_lower` or `shard_base_lower`, then `Any.Must`, then `Dataset.Must` on `dataset_lower`, then `Project.Must` on `project_lower`, then `Labels` on `idx_object_label_kv`). Push all remaining `Must`, `MustNot`, and `Labels` predicates into the SQL `WHERE` clause before `LIMIT` and `maxDiskSearchRows`.
- **Fuzzy fallback:** when `req.Query == ""` and there is exactly one positive term in `Leaf.Must` or `Any.Must`, keep the existing SIMD ordered-abbreviation fallback while still enforcing `Project`, `Dataset`, `MustNot`, and `Labels`.
- **Live fills (`search_live.go`):** use `Predicate.Project` to narrow candidate projects for `datasets.list` and `Predicate.Dataset` to narrow candidate datasets for `tables.list`, skipping any project or dataset excluded by `MustNot`. Queries with only `Labels` or `MustNot` terms stay local-only so they cannot trigger unbounded remote listing.

### 3.4 Storage Additions for Labels

Support for `p:`, `ds:`, `tb:`, bare multi-term ANDs, and `-negation` requires **zero SQLite schema changes** because `project_lower`, `dataset_lower`, `table_lower`, `shard_base_lower`, `name_lower`, and `friendly_name` already exist in `cache.db`.

Support for `l:` / `label:` on name searches adds one schema migration in `bqlang/catalog`:

1. Add `Labels map[string]string` to `TableSummary`, `DatasetSummary`, and `SearchHit`. Populate it from BigQuery `tables.list`, `datasets.list`, `TableMeta`, `PutTableList`, and `PutDatasetList`.
2. Add one indexed child table in `cache.db` (bumping `catalogIndexSchemaVersion`):

   ```sql
   CREATE TABLE IF NOT EXISTS object_label_cache (
   	kind          TEXT NOT NULL, -- 'dataset' or 'table'
   	project_lower TEXT NOT NULL,
   	dataset_lower TEXT NOT NULL,
   	name_lower    TEXT NOT NULL, -- '' for datasets
   	key_lower     TEXT NOT NULL,
   	value_lower   TEXT NOT NULL,
   	PRIMARY KEY (kind, project_lower, dataset_lower, name_lower, key_lower)
   ) WITHOUT ROWID;
   CREATE INDEX IF NOT EXISTS idx_object_label_kv
   	ON object_label_cache (key_lower, value_lower);
   ```

   Positive label filters push an `EXISTS` check (or drive the outer scan when no name/dataset/project term exists). Negated label filters push `NOT EXISTS`. When a cached table or dataset listing predates the migration (or came from `INFORMATION_SCHEMA.TABLES` without options), its labels are absent; `LabelFilter` does not fabricate matches and `SearchUpdate.Coverage` reflects local coverage.

### 3.5 Bounds and Failure Modes

- **Input bounds:** `bqlang/catalog` normalizes and caps predicate terms (`<= 32` terms per `TextFilter`, `<= 16` `LabelFilter` entries) so adversarial pasted text cannot construct unbounded SQL `WHERE` clauses or exceed SQLite parameter limits. Excess terms mark `SearchUpdate.Truncated = true`.
- **Scan bounds:** existing `maxDiskSearchRows` (`1024`), `maxSearchCachedTablesLimit` (`200`), and `pickerMaxMetadataRecords` (`20,000`) caps remain unchanged; pushing predicates before `LIMIT` ensures bounded scans spend their budget on matching rows.
- **Unknown or empty predicates:** a `LabelFilter` with both `Key == ""` and `Value == ""` is ignored rather than matching or rejecting all rows. A `SearchPredicate` containing only `MustNot` terms without any positive term returns local matches up to `Limit` (or zero live fills) without scanning unbounded remote scopes.

---

## 4. Rollout Order and Verification

1. **`bqui` grammar & UI update (no `bqlang` bump required):**
   - Update `internal/search` with `Schema.Aliases` and retention of empty-value terms.
   - Update `ExplorerGrammar` (`p:`, `ds:`, `tb:` for all leaves including `KindModel` and `KindRoutine`, dropping `pj:`), `jobGrammar` (`j:`/`job:`, `u:`/`user:`, `l:`/`label:`, `q:`, `past:`, `between:`, `state:`, `type:`, `error:`, dropping `id:` and `sql:`), and Telescope kind exclusions (`-p:`, `-ds:`, `-tb:`, `-j:`, `-w:`, `-q:`).
   - Add inline qualifier hints and help popovers documenting `past:` and `between:` as jobs-only.
2. **`bqlang/catalog` predicate API:**
   - Implement `TextFilter`, `LabelFilter`, `SearchPredicate`, `SearchKindsLeaf`, `SearchRequest.Predicate`, and `PickerReader.WalkMetadataFiltered` with unit tests covering pre-limit pushdown (synthetic dataset with >200 decoys + 1 target), negation, shard collapse, label `key=value`/`key`/`=value` matching, `live` fill scoping, and parameter-cap truncation.
   - Bump `bqlang` in `bqui`, replace the client fan-out workaround in `internal/app/picker/catalog_search.go`, and wire `Explorer.searchCatalog` ([explorersearch.go](../internal/app/explorersearch.go)) to send `SearchPredicate`.
