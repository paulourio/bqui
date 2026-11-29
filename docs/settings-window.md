# Settings window

The Settings window (⌘,) edits the bqlang configuration files for three levels: User, Library and Workbook. Each tab has a searchable list of settings and a switch to the file's TOML. Every change is written to disk at once and applies live. The window always shows which file decides each value, because levels do not cascade: the nearest `.bqlang/config.toml` decides `[format]`, `[lint]` and `[cost]` on its own (bqlang `docs/config.md`, section 1).

The user agreed four decisions on 2026-11-29:

1. **The TOML view is Monaco inside the Settings window**, with the editor's theme. Its WebContent process (about 130–165 MB, measured for a second editor window) is acceptable only while the window is open. bqui creates it the first time the TOML view is shown and releases it when the window closes.
2. **A new Library or Workbook file holds only the key that was changed.** bqui seeds neither `extends` nor a copy of the user settings. The new file then decides `[format]`, `[lint]` and `[cost]` for everything below it, and the source markers make that visible.
3. **bqlang owns the list of settings** for `[format]`, `[lint]` and `[cost]`, through `bqconfig.Schema()`, and bqui adds the `[ui]` entries. This needs a bqlang release (v1.8.0). The tag is public and permanent in the Go proxy, so it is created only when the user says so.
4. **Changes are written immediately**, as in VS Code. The Apply button goes away.

## 1. The window

```
┌ bqui Settings ────────────────────────────────────────────────────────┐
│ ( User )( Library: analytics ▾ )( Workbook: workbook-2026-11-28 ▾ ) {}│
│ 🔍 Search settings                                       3 modified   │
├─────────────┬─────────────────────────────────────────────────────────┤
│ Editor      │ Editor › Word Wrap                         ● set here   │
│ Results     │   How long lines wrap in the query editor.               │
│ Snapshots   │   [ off        ▾ ]                                       │
│ Format      │                                                          │
│ Lint        │ Format › Keyword Style      ⚠ the Workbook file decides │
│ Cost        │   Case of SQL keywords.                                  │
│ Labels      │   [ UPPER_CASE ▾ ]                                       │
│ This Mac    │                                                          │
│             │ Lint › Severity                       Edit in TOML…      │
└─────────────┴─────────────────────────────────────────────────────────┘
```

- **Tabs.** User is `os.UserConfigDir()/bqlang/config.toml`. Library and Workbook are the `.bqlang/config.toml` of the app's library root and of a workbook folder. The app opens one library, so only the Workbook tab has a menu; it lists at most 500 workbook folders (`fsbound.ReadDir`) and starts on the open query's workbook. A level without a file shows the list with every row reading its inherited source. The first change creates the file.
- **Sections.** The sidebar lists the schema's sections. The `[ui.*]` sections appear on the User tab only, matching the rule that a folder `[ui]` table is ignored.
- **This Mac.** Default location and default dataset stay in `settings.json`, per the decision that execution context stays out of the file. The group appears on the User tab and says that it is not part of `config.toml`. The TOML view never shows it.
- **Compose.** The User tab's Compose section lists the `[ui.compose]` keys from Compose's own key list (`compose.Keys`), so the window, the parser and `docs/settings.md` agree. Its agent menu follows the profiles under `[ui.compose.agents]`, and the section ends with the running agent CLIs, their memory and Stop Agents Now.
- **Search.** A query matches the dotted key, the title and the description, case-insensitively, and each word must match. The token `@modified` keeps the rows set in the current tab's file. The list has about 60 rows, so filtering runs on every keystroke without a debounce.
- **Rows.** A row shows a title (its tooltip is the dotted key), a one-line description, a control for its kind, a source marker and a Reset link while the tab's file sets the key; Reset removes the key from this file. The controls are a checkbox for booleans, a pop-up menu for enums, a text field for numbers, sizes and strings, and a text field of comma-separated items for lists. An empty text field removes the key, and its placeholder shows the inherited value. The labels row lists the effective labels, one line each: the key, the value in a field (editing it sets the label in this file), where it comes from, and Remove for the labels this file sets. A last line adds a label; it is disabled at 64, the most BigQuery accepts on one job.
- **Edit in TOML only.** These keys have no control: `[[format.styles]]`, `extends`, `unset`, `[lint] per_file_ignores`, `[lint.severity]`, per-rule lint options and `[billing_labels.*]`. The row's link switches to the TOML view with the cursor on the key, or on the section header when the key is absent.

**Source markers.** Every row compares the current tab's file with the effective configuration of a reference file: the open query, or a placeholder path in the chosen workbook when the open query lives elsewhere.

| Marker | Meaning |
| :--- | :--- |
| `● set here` | This tab's file sets the key and its value is in effect. |
| `⚠ the Workbook file decides this` | This tab's file sets the key, but a nearer file decides the section, so the value has no effect on the reference query. |
| `inherited from Library` | This tab's file does not set the key; the value shown comes from that level, or through `extends`. |
| `default` | No level sets the key. |
| `stricter limit in User` | For `max_bytes_billed` only: the lowest value wins, and another level has it. |

On the User tab, `[format]`, `[lint]` and `[cost]` rows carry the ⚠ marker whenever a folder file exists above the reference query, because the user file fills in only when no folder file exists.

## 2. Writing changes

A control commits when its value is chosen: a checkbox or menu at once, a text field on Return or when it loses focus. Validation runs before any write. An invalid value is not written; the field shows the reason below it, taken from the schema's validator.

The write path is the same for every change:

1. Read the file with `fsbound.ReadFile` and `bqconfig.MaxFileBytes` (1 MiB, the loader's existing bound, exported). Record its stat identity and SHA-256.
2. Apply the edit with `tomledit` (section 4), which changes one key's lines and leaves comments, blank lines and key order alone.
3. Parse the result with `bqconfig.CheckFile`. A failure aborts the write and reports the error. A correct edit never fails here, so a failure is a `tomledit` bug, and the log records it with the key.
4. Compare the file's stat identity and hash with step 1. A mismatch means another program wrote the file. bqui rereads the file, shows "Changed on disk; reloaded" and does not retry the edit.
5. Write a temporary file in the same folder and `rename(2)` it over the original. A new file creates `.bqlang/` with mode 0755 and the file with 0644.
6. Run the reload that coming to the front already runs: `ApplyUserSettings`, which sends `bqpls/reloadConfig` and reapplies the editor options and spill limit.

The rename changes the inode, so the bqconfig loader's cache entry is invalidated without a special call.

**The TOML view** is an editor buffer, not a live view. ⌘S saves it through steps 3 to 6 with the whole buffer as the edit. A parse error blocks the save and appears as a Monaco marker at the line and column `CheckFile` reports. Switching tabs, switching back to the list or closing the window with unsaved edits asks Save, Discard or Cancel; Save continues the action only after the save succeeds. While the buffer is clean, a change on disk reloads it; while it is dirty, a banner offers Reload, Overwrite or Keep editing.

**Failure modes.**

| Condition | Behavior |
| :--- | :--- |
| File larger than 1 MiB | The tab shows the error naming the limit; the list and TOML view are read-only. |
| File does not parse | The list is read-only with an error banner; the TOML view opens with the error marked. |
| File owned by another user | The loader skips it; the tab says so and is read-only. |
| Folder not writable | The write fails with the path and `EACCES`; nothing changes. |
| User file disabled (`BQLANG_USER_CONFIG=""`) | The User tab says the file is disabled; only This Mac is editable. |
| Disk full during step 5 | The temporary file is removed; the original stays intact. |

## 3. bqlang: `bqconfig.Schema`, `Explain`, `CheckFile`

bqlang gains three exported pieces and an exported size limit, released together as v1.8.0. The request, with its done conditions, is in bqlang `docs/TODO.md` under "Requested by bqui"; the sketch below follows it.

```go
type Setting struct {
    Path    string   // "format.keyword_style"
    Title   string   // "Keyword Style"
    Doc     string   // one sentence
    Kind    Kind     // Bool, Int, Float, Size, SizeOrMoney, String, Enum, StringList, SelectorList, GlobList, StringMap, Complex
    Values  []string // Enum only
    Default any      // nil: the key has no default (labels, extends)
    Combine Combine  // Nearest, AddUp (labels), Strictest (max_bytes_billed)
    Check   func(any) error // the decoder's own parsing of one value
}

func Schema() []Setting

// Explain resolves filename like ConfigFor and reports, per setting path,
// the effective value and the file that supplied it ("" for the default).
func (l *Loader) Explain(filename, billingProject string) (map[string]Source, error)

// CheckFile parses one file without following extends and returns every
// problem with its line and column.
func CheckFile(path string, data []byte) []Problem
```

The list from `Schema()` covers the top-level keys of `[format]` (the 28 `PrintOptions` keys), `[lint]` and `[cost]`, plus `extends`, `unset`, `[labels]` and `[billing_labels]`. Complex keys such as `[lint.rules.<rule>]` get an entry with a description but no control. The unexported `lintKeyDocs` table in bqlang's `internal/rulegen` moves into the schema, and the `[lint]` JSON Schema is rendered from it. A test decodes a file that sets every schema path, checks that the strict decoder accepts each one, and checks that every field the decoder knows has a schema entry. A second test compares each `Default` with `DefaultPrintOptions` and the cost defaults. Together the two tests stop the list drifting from the decoder.

bqui adds its `[ui]` entries in `internal/settings/schema.go`. The readers of `[ui.editor]`, `[ui.snapshots]` and `[ui.results]` in `internal/app` go through `settings.ReadUI`, so validation and the window share one table. The `[ui]` tables of `docs/settings.md` are generated from it by `go run ./tools/settingsdoc`, and a test fails when the committed file is stale; bqlang documents its own keys.

Until the tag exists, bqui builds against a bqlang worktree through an uncommitted `go.work`, as feat/config did.

## 4. bqui modules

- **`internal/tomledit`** (pure Go, no AppKit): `Set(data []byte, path string, value any) ([]byte, error)` and `Remove(data []byte, path string) ([]byte, error)`. It handles `[table]` headers, dotted keys, multi-line arrays and strings, and inline tables at the value position. A path under an array of tables (`[[format.styles]]`) is refused with an error, because those keys are TOML-only. A missing table is appended at the end of the file. Values are encoded by BurntSushi's encoder, so quoting matches the decoder.
- **`internal/settings`** (pure Go): the schema above, and `Load`, which builds the rows for one tab from the schemas, that tab's parsed file and `Explain` for the reference file; filters rows by the search query; turns a control value into a `tomledit` call and runs the write path. The window module holds no settings logic.
- **`internal/ui/settings_darwin.go`** replaces the old Settings window: the segmented controls, `NSSearchField`, a sidebar of section links and, per tab, a one-column view-based table (`appkit.ViewList`) with automatic row heights. AppKit asks only for the rows it shows, and a row's views are made on its first display, so a tab costs the layout of its visible rows. A stack view of all about 60 rows stalled the main thread for over a second in the VM on every layout pass. The User tab starts with a This Mac group for location and dataset.
- **The TOML page** is a second page, `settings.html`, served on the `bqui://` scheme. It loads Monaco without the LSP client and registers a Monarch tokenizer for TOML; Monaco 0.57 ships `ini` but no TOML. The Shell sends it the same `setTheme` payload as the editor, and again on every theme change. It has its own `WKWebView`, created on the first switch to TOML and released, with its WebContent process, in `windowWillClose:`.

## 5. Bounds

| Input | Bound | At the bound |
| :--- | :--- | :--- |
| A configuration file | 1 MiB (`bqconfig.MaxFileBytes`) | The tab is read-only and names the limit. |
| The TOML buffer at save | 1 MiB | The save is refused with the limit. |
| The library and workbook menus | `fsbound.Walk` of the libraries folder, default limits | The menu ends with "More workbooks not listed". |
| Label rows in one map | 64 (BigQuery's per-job limit) | "Add Label" is disabled with a tooltip naming the limit. |
| The WebContent process | one, only while the window is open | released on close |

## 6. Steps

Each step ends with zero lint and type-check debt and passing tests, in its own commit.

1. **bqlang:** `Schema`, `Explain`, `CheckFile`, `MaxFileBytes`, with the drift tests. Release v1.8.0 after the user's OK; bump bqui's `go.mod`.
2. **bqui schema:** `internal/settings/schema.go`; `editorOptions`, `snapshots` and `results` read from it; the `[ui]` tables of `docs/settings.md` generated.
3. **`internal/tomledit`:** tests over real files with comments, multi-line arrays, dotted keys and a missing table. Each edit must keep every other line byte-for-byte, and parsing the result must give the old map plus exactly the one change.
4. **`internal/settings`:** rows, markers, search, write path. Tests build library and workbook trees in `t.TempDir()` and check each marker, including ⚠ after a Workbook file is created and the strictest-limit case, plus the on-disk change in step 4 of the write path.
5. **Native window:** tabs, search, sections, rows, This Mac, the menus, "Edit in TOML…" links (switching only, before step 6 lands).
6. **TOML view:** `settings.html`, the tokenizer, theme payload, ⌘S, markers, the reload banner, lazy creation and release.
7. **Verification:** smoke checks for the DOM IDs and bridge messages of `settings.html`, a list edit reaching the open query's formatting, a parse error blocking ⌘S, and the source markers. A `vm-profile` phase pair `settings-open` and `settings-closed` shows the WebContent process gone after close. `make vm-test`, `vm-smoke` and `vm-restore` pass.

## 7. Rejected alternatives

- **Seeding `extends = ".."` in a new workbook file** made workbooks inherit from the library, as VS Code's tabs suggest. The user chose to write only the changed key and rely on the markers.
- **A library file extending the user file** would put a machine-specific path into a file that may be committed and would break invariant 1 of `docs/config.md`.
- **A native text view for TOML** cost no memory but had no find, undo across saves, markers or theme.
- **Opening the file in the main editor**, as VS Code does, needed the main editor to hold a non-query document.
- **The settings list in bqui only** needed every bqfmt option change copied by hand, and its drift test could only probe bqlang's private structs through decoding.
- **An Apply button** lost edits when the window closed, and VS Code users do not expect it.
