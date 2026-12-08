# bqui Help

bqui is a BigQuery client for the Mac. Browse projects, datasets and tables in the Explorer, write SQL in the editor with completion and cost estimates, and read results in a grid that expands nested and repeated fields into sub-rows.

## Reference

- [Keyboard Shortcuts](keybindings.md): every command, its default key, and how to change keys in `keybindings.json`.
- [Settings Reference](settings.md): every setting of the bqlang settings files, with its default.

## Getting around

- **Sidebar:** the Explorer lists projects and their objects; Workbooks lists your saved queries. View > Sidebar switches between them. A query that runs shows a dotted circle in Workbooks, then ✓, ✗ or ⊘ for how it ended, until you open it.
- **Editor:** Query > Run runs the whole script, the selection, or the statement at the cursor. The status bar shows the dry-run cost estimate before you run. It turns orange with ⚠ when an edit makes the scan more than ten times larger, as in "1.00 GiB → 340.00 GiB ⚠", or reads a table that requires a partition filter without one. Sizes under 10 MiB, BigQuery's minimum per table, count as 10 MiB. Running the query accepts the larger size.
- **Bottom pane:** Results, JSON, Chart, Lineage, Diags (diagnostics), Plan (execution details), Graph (execution graph), Job (job info) and History. View > Bottom Pane switches tabs.
- **Scripts:** a query with several statements runs as a script, and BigQuery runs each statement as a job of its own. The job tree, a column at the bottom pane's left edge beside the tabs, lists them under the script, each with its status and duration; it unfolds when a script runs, and » or « folds it to a strip beside the tab content. The statement you pick fills Results, JSON, Chart, Exec Details, Exec Graph and Job Info, and Lineage selects its statement. When the script ends, bqui picks its last statement, unless you picked one while it ran. With the script itself picked, Results, Exec Details and Exec Graph list its statements with their status, position, SQL, stages, bytes and cost: View Results opens a statement's rows, the line:col button moves the editor to it, and the triangle shows its whole SQL. A right click on a statement opens it in a new window or copies its job as JSON.
- **Repeated statements:** a loop or a called procedure runs one statement several times, each run a job of its own. The tree groups them under one row, "×150  SELECT …", whose runs read "#1 of 150" and on; a group stays folded unless it holds your pick. A run that failed while the script went on, caught by an EXCEPTION handler, keeps its red mark, and its group shows how many runs failed. Picking a group lists only its runs, and Job Info sums them up. Sorting a statement's results writes the order into that statement in the editor; bqui says why when it cannot, as for a statement a loop runs.
- **CREATE TABLE … AS SELECT:** Results shows the statement's summary and a Load Rows button; bqui reads no rows until you click it. Load Rows reads the first rows of the table the statement created and shows them under the summary, which shrinks to one line and keeps its Preview and Show in Explorer buttons. Until then, JSON and Chart say the rows are not loaded. This holds for a CTAS run on its own and for one picked in a script; a statement whose rows you loaded shows them again when you pick it again. If the table can no longer be read, for example because the script dropped it, the summary says why. Sorting those rows sorts the grid but never edits the query, since a created table keeps no order. CREATE TABLE IF NOT EXISTS on a table that already exists creates nothing, and Results says so: "Table already exists: nothing was created". Preview shows that existing table's rows.
- **Open Job:** a double click on a job in History, its menu's Open Job, or the inspector's Open Job button shows the job as if you had just run it: its SQL in the editor, its results and its details. The query, named "Copy of" and the job ID, is a draft, shown in italics: your first edit, Save or Run keeps it in the selected workbook, and leaving it untouched drops it.
- **Lineage:** the tables, statements and CTEs of the open query, drawn from its SQL without running it. A click on a node moves the editor to its SQL, and a double click or the ▸ expands a statement into its CTEs. The window button at the tab's top-right opens the same graph in a window that follows the editor window. While the SQL does not parse, the graph keeps its last version and turns grey after 2 s. The feature is experimental: `[ui.lineage] enabled = false` in the user settings file removes it.
- **Diags:** the open query's SQL errors, dry-run and placed run errors, and lint findings, up to 500 problems. The tab's title counts them when any exist. A click on a row reveals its line and column in the editor, a double click moves the focus there, Fix All applies safe lint fixes, and Copy copies the selected or listed problems.
- **Exec Graph:** the stages of a run's query plan, inputs on top, centred in the tab. A dashed node above a stage is a table it reads, and the count under a node is the records it passes on; ≈ marks a count the plan gives only as a difference of other counts. Highlight by colours the stages by slot time, duration, records written, shuffle output or spill. The pills on a stage name its aggregates, window functions, joins and user or AI functions; a click on one outlines every stage that calls it, and ✕ in the toolbar clears that.
- **Statement beside the graph:** Exec Graph shows the run's statement on its left. A click on a stage outlines the parts of the SQL that stage computes, as the BigQuery console does, and scrolls to the first one when none is in view. BigQuery's plan has no positions in the SQL, so bqui infers them from the plan's steps and outlines a part only when exactly one part of the statement fits; a note under the title says when a stage matches nothing for sure or when outlines are off. The button in the pane's title folds it away, and the button at the tab's bottom-left brings it back; bqui remembers its width.
- **Plan stages:** a click on a stage in Exec Graph or Exec Details shows it in the inspector, with each step as a block. Each `$n` variable of the plan has its own colour. Hover over one to see what it is and where its value comes from, back through earlier stages; a click marks its uses in the stage, and a second click clears the marks. The Names | $n switch shows variables by readable names, such as `word` or `COUNT(corpus)`, or as the plan writes them. Exec Details' step rows follow the same switch.
- **Inspector:** the schema, details and a free preview of the table the explorer or the editor points at.
- **Settings:** bqui > Settings opens the Settings window. Its Library and Workbook tabs edit the settings of the open query's library and workbook.

## Search Everywhere

Press ⌘T to search catalog names and metadata, queries in the active library, jobs and saved snapshots. Press ⌘1 for All, ⌘2 for tables, datasets and models, ⌘3 for saved queries or ⌘4 for jobs. The search field keeps your text when you switch. Choose **Find by Name** for abbreviations, **Grep SQL** for query text or **Grep Metadata** for descriptions, labels and nested field names. The source checkboxes narrow the search. Both grep modes support literal text and regular expressions.

Use the arrow keys to preview a result. Press Return to inspect a catalog object, open a query at its matching line, open a job or open a snapshot as an editable copy. Escape returns to the invoking window.

## Where your files are

| What | Path |
|---|---|
| Saved queries, one folder per library and workbook | `~/Documents/bqui/libraries` |
| bqui settings (billing project, pinned projects, theme) | `~/Library/Application Support/bqui/settings.json` |
| bqlang settings and keyboard shortcuts | `~/Library/Application Support/bqlang` |
| Logs | `~/Library/Logs/bqui` |
