# bqui Help

bqui is a BigQuery client for the Mac. Browse projects, datasets and tables in the Explorer, write SQL in the editor with completion and cost estimates, and read results in a grid that expands nested and repeated fields into sub-rows.

## Reference

- [Keyboard Shortcuts](keybindings.md): every command, its default key, and how to change keys in `keybindings.json`.
- [Settings Reference](settings.md): every setting of the bqlang settings files, with its default.

## Getting around

- **Sidebar:** the Explorer lists projects and their objects; Workbooks lists your saved queries. View > Sidebar switches between them.
- **Editor:** Query > Run runs the whole script, the selection, or the statement at the cursor. The status bar shows the dry-run cost estimate before you run.
- **Bottom pane:** Results, JSON, Chart, Exec Details (the execution details), Exec Graph (the execution graph), Job Info and History. View > Bottom Pane switches tabs.
- **Inspector:** the schema, details and a free preview of the table the explorer or the editor points at.
- **Settings:** bqui > Settings opens the Settings window. Its Library and Workbook tabs edit the settings of the open query's library and workbook.

## Where your files are

| What | Path |
|---|---|
| Saved queries, one folder per library and workbook | `~/Documents/bqui/libraries` |
| bqui settings (billing project, pinned projects, theme) | `~/Library/Application Support/bqui/settings.json` |
| bqlang settings and keyboard shortcuts | `~/Library/Application Support/bqlang` |
| Logs | `~/Library/Logs/bqui` |
