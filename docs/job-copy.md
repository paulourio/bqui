# Open Job: a job's SQL as a draft query

Open Job shows a BigQuery job in the current window as if the user had just run it. The editor holds the job's SQL, editable; Results, Job info and the inspector show the job itself. The query is a draft named `Copy of <jobid>`: nothing is written until the user edits the text, presses ⌘S or runs it. Leaving an untouched draft drops it.

**Status:** planned 2026-12-05 on master `723b668c`, branch `feat/job-copy`. The user agreed to the decisions below in chat the same day. Nothing is built yet.

## Decisions (2026-12-05)

- **One action, current window.** History's job menu gets a single item, Open Job, and a double-click on a History row does the same. The inspector's title row gets an Open Job button while it shows a job. Opening in a new window was considered and dropped as confusing.
- **Name:** `Copy of <jobid>`, made fit for a file name the way `app.QueryOfName` does, with `-2`, `-3` and so on when the name is taken (`Workspace.NewNamedQuery`).
- **Workbook:** the one selected in the window the user works in, as New Query (⌘T) picks it. With no workbook, the draft sits under an italic placeholder workbook, named as ⌘T would name a new one, which is created only when the draft becomes a query.
- **Becoming a query:** the first change to the text, ⌘S or Run. Edits that arrive through the editor count, including Format, Compose's Accept and a header sort that rewrites `ORDER BY`. Moving the cursor, selecting text and browsing results do not.
- **Dropping it:** leaving an untouched draft drops it, with a status note `Copy of job_x was not kept.` The user leaves by picking another query, opening another job, ⌘T, ⇧⌘N, closing the window or quitting. Quitting shows no note.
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
| ⌘N New Window | stays in its window, still italic; the new window does not list it | a new window with `Untitled-N` in the draft's workbook |
| ⌘T New Query | dropped, with the note | `Untitled-N` in the same workbook, in this window |
| ⇧⌘N New Workbook | dropped, with the note | a new workbook with its first query, in this window |
| ⌘S | becomes a query | nothing else |
| ⌘W, last window or not | dropped without asking | nothing else |

`App.NewWindow` takes its workbook from `Workspace.CurrentQuery()`, which a draft does not have; without a change the new window would land in the library's first workbook. A new `Workspace.Workbook()` answers for drafts too. When the draft's workbook is still a placeholder, ⌘N creates it for the new window's query, and the draft then sits under the real workbook. Dropping the draft later leaves that workbook, which holds the other window's query.

### Rename and Delete on the italic row

The italic row's context menu keeps Rename and Delete. Rename turns the draft into a query under the new name. Delete drops it without the note and shows the query the window showed before the draft (`Workspace.prev`).

### Window title (option B)

macOS draws the window title and the Window menu in plain text: `SetWindowDocument` passes only strings to `setTitle:` and `setSubtitle:`. For an italic title, the window hides its native title (`titleVisibility` hidden) while a draft is shown and draws its own label in the title bar with the same fonts, colors and position: the title in italics, the workbook as the subtitle. The native title is still set, so the Window menu and Mission Control name the draft, in plain text. Once the draft becomes a query, the label goes and the native title returns.

The label must follow the toolbar layout, light and dark appearance, `[ui.appearance] font_size` and full-screen mode. Placement is checked on the Mini with window captures in both appearances.

## Design

The read-only job document (`Workspace.jobDoc`, `internal/app/jobdoc.go`) becomes the draft. It already skips autosave, the tab row and snapshots, and it already has a document key (`job:<id>`) and a language-server path (`.bqui-job-<id>.sql`). The draft adds the workbook, the name and the original text, and drops the read-only mode.

### `internal/app`

- `Workspace.OpenDraft(ref, workbook, sql)` saves the open query as `OpenJobDoc` does, then shows the draft.
- `Workspace.Draft() (Draft, bool)` replaces `JobDoc()`. `Draft` is an immutable value: `Job bq.JobRef`, `Workbook`, `Name`, `Placeholder bool` (the workbook does not exist yet).
- `Workspace.Materialize() (store.Query, error)` creates the workbook when it is a placeholder, creates the query with the current text through `Library.CreateNamedQuery` and opens it, keeping the cursor. `Edited` calls it when the text first differs from the original, and `Save` and `Prepare` call it before they write or run. A failure leaves the draft as it was, keeps the text in the editor and returns the error; the next edit, ⌘S or Run tries again.
- `Workspace.Workbook()` answers the open query's workbook, or the draft's.
- `Heading` and `DocTitle` gain a `Draft bool` field for the UI; `Dirty` and `Unsaved` stay false for a draft, so close and quit never ask about it.
- `Workspace.Switch`, `New`, `Open` and `OpenDraft` report whether they dropped a draft, so the UI can show the note.

### `internal/ui`

- `Shell.OpenJob(r app.JobRow)` replaces `OpenJobDoc`: it opens the draft, shows the job's results through `Runner.OpenJob`, and loads the inspector and Job info as `OpenJobDoc` does now (one `GetJob`, cancelling the previous fetch).
- History's `jobMenu` and its double-click call `OpenJob`. `OpenSQLInNewQuery` stays for Open in Editor on a view's or routine's SQL.
- The inspector gets the Open Job icon button beside Run Again, enabled for a job with SQL.
- The Workbooks tree adds the draft row, and the placeholder workbook row when there is one, in italics. `appkit` outline cells take `Italic` only with `Data` today; plain cells get it too.
- The title label (option B) lives in `appkit`, behind one call that takes title, subtitle and an italic flag, so `showTitle` stays one line.
- `App.NewWindow` uses `Workspace.Workbook()`.
- Removed: `SaveJobDocToWorkbook`, `syncReadOnly`, the editor's read-only option and `readOnlyMessage`, the File menu item, and `JobHistoryTitle`. `bqui.saveJobToWorkbook` maps to Save in `internal/app/keybindings.go`.

### Bounds

A window holds at most one draft, in memory; the draft's text is the editor's and falls under the 16 MiB query limit checked on open. No new caches, watchers or goroutines outlive the window: the `GetJob` fetch is the one `OpenJobDoc` already runs, with its timeout and cancel.

## Steps

1. **Draft state** in `internal/app`, replacing `jobDoc`, with host tests.
2. **UI:** Open Job in History and the inspector, the italic tree rows, the drop note, `NewWindow`'s workbook, and the removal of the read-only job document.
3. **Title label (option B)** in `appkit`, with captures on the Mini in light and dark.
4. **Smoke flow `job-copy`**, replacing `job-doc`, and the docs (Help, keybindings, ROADMAP).

## Verification

- **Host tests (`internal/app`):** each trigger (an edit, ⌘S, Run) creates exactly one query with the draft's text and name; a placeholder workbook is created once. Null control: opening and leaving a draft, moving the cursor and selecting text leave the library's file list unchanged. A name taken twice gives `-2`, then `-3`. A failed create keeps the draft and retries on the next edit. A restore test quits with a draft open and checks that relaunch shows the query the window held before.
- **Smoke flow `job-copy`:** Open Job from History; a second window does not list the draft; ⌘T drops it with the note and no file; each trigger creates the file and a second window lists it; ⌘N lands in the draft's workbook; the italic row and the title label appear and go away; a load job has no Open Job item.
- **Gates:** `make vm-smoke-quick FLOWS=job-copy` while building; the full `make vm-smoke` and `make vm-restore` when done, before merge.
