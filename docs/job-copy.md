# Open Job: a job's SQL as a draft query

Open Job shows a BigQuery job in the current window as if the user had just run it. The editor holds the job's SQL, editable; Results, Job info and the inspector show the job itself. The query is a draft named `Copy of <jobid>`: nothing is written until the user edits the text, presses ⌘S or runs it. Leaving an untouched draft drops it.

**Status:** built 2026-12-05 on branch `feat/job-copy` (from master `723b668c`), not merged. The user agreed to the decisions below in chat the same day. Where the build differs from the first plan, this page says how; [Measured](#measured-2026-12-05) lists what ran on the Mini.

## Decisions (2026-12-05)

- **One action, current window.** History's job menu gets a single item, Open Job, and a double-click on a History row does the same. The inspector's title row gets an Open Job button while it shows a job. Opening in a new window was considered and dropped as confusing.
- **Name:** `Copy of <jobid>`, made fit for a file name the way `app.QueryOfName` does, with `-2`, `-3` and so on when the name is taken (`Workspace.NewNamedQuery`).
- **Workbook:** the one selected in the window the user works in, as New Query (⌘N) picks it. With no workbook, the draft sits under an italic placeholder workbook, named as ⌘N would name a new one, which is created only when the draft becomes a query.
- **Becoming a query:** the first change to the text, ⌘S or Run. Edits that arrive through the editor count, including Format, Compose's Accept and a header sort that rewrites `ORDER BY`. Moving the cursor, selecting text and browsing results do not.
- **Dropping it:** leaving an untouched draft drops it, with a status note `Copy of job_x was not kept.` The user leaves by picking another query, opening another job, ⌘N, choosing New Workbook, closing the window or quitting. Quitting shows no note.
- **Unsaved marks:** the draft's row in the window's Workbooks tree is italic, and so is the window title (option B below). Other windows do not list a draft.
- **Run history:** the job is not recorded as a run of the new query. It may be another user's job, and listing it under the query's Runs would suggest the user ran it.
- **Starting text:** the job's SQL exactly, with no `-- From job` line. The name carries the ID, and an untouched draft stays equal to the job's SQL.
- **Removed:** Open Job SQL and Save Job SQL to Workbook (History menu and File menu), the read-only job document, and the read-only editor mode. ⌘S on a draft does what Save Job SQL to Workbook did. The keybinding command `bqui.saveJobToWorkbook` stays as an alias of Save, so keybinding files that name it keep working.

## What the user sees

```
History row ▸ right-click            Inspector title row (a job is shown)
  Insert SQL into Editor               job_abc123                    ⧉
  Run Again                            Query job · done        🔍 ⇤ ▶ ⧉+   ← Open Job
  Open Job              ← also a double-click
  ─────
  Show Results
  Show Details

┌──────────────────────────────────────────┐   Workbooks tree
│ ● ● ●  𝘊𝘰𝘱𝘺 𝘰𝘧 𝘫𝘰𝘣_𝘢𝘣𝘤123                  │     ▾ reports
│        reports                           │         daily_kpis
└──────────────────────────────────────────┘         𝘊𝘰𝘱𝘺 𝘰𝘧 𝘫𝘰𝘣_𝘢𝘣𝘤123
```

A job without SQL (load, extract, copy) gets no Open Job item, and the inspector's button stays disabled for it. SQL past `app.CheckQuerySQL`'s bound (the 16 MiB query file limit less its header) shows an error and opens nothing.

### Keys while a draft is open

| Key | The draft | What opens |
|---|---|---|
| ⇧⌘N New Window | stays in its window, still italic; the new window does not list it | a new window with `Untitled-N` in the draft's workbook |
| ⌘N New Query | dropped, with the note | `Untitled-N` in the same workbook, in this window |
| New Workbook | dropped, with the note | a new workbook with its first query, in this window |
| ⌘S | becomes a query | nothing else |
| ⌘W, last window or not | dropped without asking | nothing else |

`App.NewWindow` takes its workbook from `Workspace.CurrentQuery()`, which a draft does not have; without a change the new window would land in the library's first workbook. A new `Workspace.Workbook()` answers for drafts too. When the draft's workbook is still a placeholder, ⇧⌘N creates it for the new window's query, and the draft then sits under the real workbook. Dropping the draft later leaves that workbook, which holds the other window's query.

### The italic row's menu

The italic row's context menu holds Keep, Rename… and Discard. Keep does what ⌘S does. Rename… (and F2) turns the draft into a query under the name given, with `-2` when it is taken. Discard drops it without the note and shows the query the window showed before the draft (`Workspace.prev`), or another query as after a trash. The placeholder workbook's row offers only New Workbook and Refresh.

### Window title (option B)

macOS has no API for an italic window title: `setTitle:` and `setSubtitle:` take plain strings, and the Window menu and Mission Control show them upright. A probe on the Mini (macOS 27) found the title drawn by an ordinary text field, `_NSToolbarTitleField`, in the toolbar's title view. Its font can be set in italics, and that survives a key change and a resize. AppKit sets the font again whenever the title or the subtitle changes.

So the build keeps the native title instead of hiding it and drawing a label of its own: `appkit.SetWindowDocument` takes an italic flag, finds the field that shows the title (a walk of the frame view that skips the content view), and sets its font after each call and once more on the next turn of the run loop. The native title keeps its position, colors and size in both appearances, at every interface font size, without extra layout. An event that restyles the title field without a title change would show the draft's title upright until the next update; none was seen.

## Design

The read-only job document (`Workspace.jobDoc`, `internal/app/jobdoc.go`) becomes the draft. It already skips autosave, the tab row and snapshots, and it already has a document key (`job:<id>`) and a language-server path (`.bqui-job-<id>.sql`). The draft adds the workbook, the name and the original text, and drops the read-only mode.

### Document key and path

The editor's `setPath` keeps the text but drops Monaco's undo history, so a draft whose path changed on its first keystroke would lose ⌘Z. A draft therefore takes its query's file ID and path when it opens: `Draft.ID` is the document key and `Draft.Path` (the free name in its workbook) the document path. Becoming a query writes the file with that ID at that path, so the editor's document changes neither. Only a name taken between the open and the first edit moves the path.

### `internal/app` and `internal/store`

- `Workspace.OpenDraft(ref, workbook, sql, now)` checks the SQL (`CheckQuerySQL`), picks the name, ID and path, saves the open query, then shows the draft.
- `Workspace.Draft() (Draft, bool)` replaces `JobDoc()`. `Draft` is an immutable value: `Job`, `Workbook`, `Placeholder`, `Name`, `ID` and `Path`.
- `Workspace.Materialize(name, now)` creates a placeholder workbook unless one of that name appeared meanwhile, writes the query with the editor's text through `Library.CreateNamedQueryID`, and links the tab to it, keeping the cursor and the document key. A failure leaves the draft as it was; the next edit, ⌘S or Run tries again. The window calls it (`Shell.keepDraft`), so it can rebuild its tree and tell the other windows.
- `DraftChanged` reports the first change of the text; `DiscardDraft` drops the draft quietly and names the query to show again; `TakeDroppedDraft` names a draft another document replaced, once, for the note; `EnsureDraftWorkbook` creates a placeholder workbook for a new window or a new query; `Workbook` answers for the open query or draft.
- `DocTitle` gains `Draft`; `Dirty` and `Unsaved` stay false for a draft, so close and quit never ask about it. A draft is not remembered as the previous document, so a second Open Job still goes back to the query before the first.
- `store.Library` gains `FreeWorkbookName`, `WorkbookExists`, `FreeQueryName` and `CreateNamedQueryID`.

### `internal/ui` and `internal/appkit`

- `Shell.OpenJob(ref, sql)` replaces `OpenJobDoc`: it opens the draft, shows the job's results through `Runner.OpenJob`, and puts the inspector in its loading state. When that run finishes, its `GetJob` fills Job info and the inspector (`feedOpenedJob`), so Open Job costs one RPC, as the read-only document did. A reopened job's Job info no longer asks BigQuery again in any case: the job had finished, so the run's copy is final.
- History's `jobMenu` and its double-click call `OpenJob`. `OpenSQLInNewQuery` stays for Open in Editor on a view's or routine's SQL.
- The inspector's Open Job button sits after Run Again, enabled once the job loaded with SQL; its tooltip says why it is disabled otherwise.
- The window keeps the draft on its first text change (`onEdited`), on Save and Save As, and before an editor run (`startRun`). Runs that are not the editor's (the tree's Run, previews) do not touch it.
- The Workbooks tree adds the draft row after its workbook's queries, and the placeholder workbook after the others, in italics (`appkit.OutlineCell.Italic`). A click on the draft row opens nothing.
- `App.NewWindow` and New Query create a placeholder workbook first (`EnsureDraftWorkbook`) and use `Workspace.Workbook()`.
- Removed: `SaveJobDocToWorkbook`, `syncReadOnly`, `EditorPane.SetReadOnly` and its message, the read-only checks of Query in Current Query, Compose in Current Query, Insert Reference and Fix All, the File menu item, and `JobHistoryTitle`. `bqui.saveJobToWorkbook` maps to `bqui.save` in `internal/app/keybindings.go`.

### Bounds

A window holds at most one draft, in memory; the draft's text is the editor's and falls under the 16 MiB query limit checked on open. No new caches, watchers or goroutines outlive the window: the `GetJob` fetch is the one `OpenJobDoc` already runs, with its timeout and cancel.

## Verification

- **Host tests (`internal/app/draft_test.go`):** the first edit creates exactly one query with the draft's text, name, ID and path, keeping the cursor and key; it then autosaves. Null control: the same text, cursor moves and a flush write nothing, and relaunch shows the query from before the draft. Leaving drops the draft and names it once; Discard names nothing. A taken name gives `-2`, and a name taken after the open gives `-2-2`. A placeholder workbook is created once, by `EnsureDraftWorkbook` or with the query. A failed create (a read-only workbook) keeps the draft and its text, and the retry succeeds. Bounds: blank SQL and SQL one byte over `store.MaxNewQueryTextBytes` open nothing; SQL at the limit opens, is kept, and opens again. The keybinding alias has its own test, with an unknown ID as the control.
- **Mac tests (`internal/ui`, `internal/appkit`):** Save keeps the draft and the row turns upright; New Query drops it with the note; Discard goes back without one; a placeholder workbook shows in italics and New Query creates it; Open Job asks `GetJob` once; the window title stays italic across a subtitle change, a key change and a resize, and an upright title is the control.
- **Smoke flow `job-copy`** (quick): History's menu has Open Job and Copy SQL, not the old items; the draft writes nothing and shows an italic row and title (`job-copy.png`); ⇧⌘N opens in the draft's workbook and does not list it; the first edit keeps it and the other window lists it; a second Open Job gets `-2` and New Query drops it with the note; the inspector's button opens it and Run keeps it; a draft in a window that closes leaves nothing. `sql-history-open` checks that two double-clicks give one draft and no file.

## Measured (2026-12-05)

On the Mini (macOS 27, dark), at the branch's last code change (`780ce71a`): `make vm-test` passed; the full `make vm-smoke` (run `full`) passed 565 of 565 checks, the 9 Open Job checks among them; `make vm-restore` passed its four phases (55 checks, 0 failed). The `job-copy` flow takes about 3.3 s. Each commit before it builds for Linux and both Mac architectures and passes vet, lint and the store and app tests.
