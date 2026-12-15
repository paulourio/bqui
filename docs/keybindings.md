# Keyboard shortcuts

bqui routes its shortcuts through one keymap. The main window sees every key pressed with Command or Control, and every function key, before the focused view does. A key bound to a bqui command runs that command whether the SQL editor, the explorer, a text field or the results grid has focus. A key that no bqui command takes goes on as usual: to the focused view, then to the menus.

Each command is a menu item, and the item shows its effective shortcut. Help > Keyboard Shortcuts shows this page in the app.

## The file

Shortcuts are personal, so they live only in your user folder, next to the bqlang user config:

```
~/Library/Application Support/bqlang/keybindings.json
```

bqui > Open Keyboard Shortcuts File creates the file when it is missing (an empty list under comments that name the commands and rules) and opens it. bqui reads the file at launch and each time the app comes to the front, so a saved edit applies when you switch back. With `BQLANG_USER_CONFIG` set to an empty value there is no user folder, and bqui uses its defaults.

The format is VS Code's: a JSON array of objects with `key`, `command` and an optional `when`. Comments and trailing commas are allowed.

```jsonc
[
  // Run with ⌘R as well as ⌘↩.
  {"key": "cmd+r", "command": "bqui.run"},
  // Give ⌘. back to Monaco's Quick Fix in the editor.
  {"key": "cmd+.", "command": "-bqui.stop"},
  // ⌘N opens a query only outside text fields.
  {"key": "cmd+n", "command": "-bqui.newQuery"},
  {"key": "cmd+n", "command": "bqui.newQuery", "when": "!textInputFocus"},
  // An editor command, active while the editor has focus.
  {"key": "cmd+u", "command": "editor.action.transformToUppercase"},
]
```

A key is a list of modifiers and one key, joined by `+`. The modifiers are `cmd` (or `meta`), `ctrl`, `alt` (or `option`) and `shift`. The key is a letter, a digit, a single punctuation character, or one of `enter`, `escape`, `tab`, `space`, `backspace`, `delete`, `up`, `down`, `left`, `right`, `home`, `end`, `pageup`, `pagedown` and `f1` to `f19`. Names are case-insensitive.

A `bqui.*` binding needs `cmd` or `ctrl`, or must be a function key: only those keys reach the window before the focused view. Without such a modifier the entry is skipped with a warning.

## Commands

| Command | Menu item | Default |
|---|---|---|
| `bqui.settings` | bqui > Settings… | ⌘, |
| `bqui.openUserConfig` | bqui > Open bqlang Settings File | none |
| `bqui.openKeybindings` | bqui > Open Keyboard Shortcuts File | none |
| `bqui.resetLayout` | bqui > Reset Interface to Defaults… | none |
| `bqui.newWindow` | File > New Window | ⇧⌘N |
| `bqui.newQuery` | File > New Query | ⌘N |
| `bqui.newWorkbook` | File > New Folder… | none |
| `bqui.open` | File > Open… | ⌘O |
| `bqui.openFolder` | File > Open Folder… | ⌃⌘O |
| `bqui.save` | File > Save | ⌘S |
| `bqui.saveAs` | File > Save As… | ⇧⌘S |
| `bqui.openQuery1` | Query > Open Query > Open Query 1 | ⌘1 |
| `bqui.openQuery2` | Query > Open Query > Open Query 2 | ⌘2 |
| `bqui.openQuery3` | Query > Open Query > Open Query 3 | ⌘3 |
| `bqui.openQuery4` | Query > Open Query > Open Query 4 | ⌘4 |
| `bqui.openQuery5` | Query > Open Query > Open Query 5 | ⌘5 |
| `bqui.openQuery6` | Query > Open Query > Open Query 6 | ⌘6 |
| `bqui.openQuery7` | Query > Open Query > Open Query 7 | ⌘7 |
| `bqui.openQuery8` | Query > Open Query > Open Query 8 | ⌘8 |
| `bqui.openQuery9` | Query > Open Query > Open Query 9 | ⌘9 |
| `bqui.insertReference` | Edit > Insert Reference | ⌘I |
| `bqui.copyReference` | Edit > Copy SQL Reference | none |
| `bqui.toggleContent` | View > Show/Hide Editor and Results | ⌃⌘E |
| `bqui.showExplorer` | View > Sidebar > Explorer (reveals the Explorer section) | ⇧⌘0 |
| `bqui.showWorkbooks` | View > Sidebar > Folders (reveals the Folders section) | ⇧⌘1 |
| `bqui.showResults` | View > Bottom Pane > Results | ⌃⌘1 |
| `bqui.showJSON` | View > Bottom Pane > JSON | ⌃⌘2 |
| `bqui.showChart` | View > Bottom Pane > Chart | ⌃⌘3 |
| `bqui.showLineage` | View > Bottom Pane > Lineage | ⌃⌘4; none with Lineage off |
| `bqui.showDiagnostics` | View > Bottom Pane > Diagnostics | ⌃⌘5; ⌃⌘4 with Lineage off |
| `bqui.showExecutionDetails` | View > Bottom Pane > Execution Details | ⌃⌘6; ⌃⌘5 with Lineage off |
| `bqui.showExecutionGraph` | View > Bottom Pane > Execution Graph | ⌃⌘7; ⌃⌘6 with Lineage off |
| `bqui.showJobInfo` | View > Bottom Pane > Job Info | ⌃⌘8; ⌃⌘7 with Lineage off |
| `bqui.showHistory` | View > Bottom Pane > History | ⌘Y, ⌃⌘9; ⌃⌘8 with Lineage off |
| `bqui.inspectorSchema` | View > Inspector > Schema | ⌃⇧1 |
| `bqui.inspectorDetails` | View > Inspector > Details | ⌃⇧2 |
| `bqui.inspectorPreview` | View > Inspector > Preview | ⌃⇧3 |
| `bqui.inspectorPartitions` | View > Inspector > Partitions | ⌃⇧4 |
| `bqui.inspectorOpenWindow` | View > Inspector > Open in New Window | none |
| `bqui.zoomIn` | View > Zoom In | ⌘+, ⌘=, ⇧⌘+ |
| `bqui.zoomOut` | View > Zoom Out | ⌘- |
| `bqui.actualSize` | View > Actual Size | ⌘0 |
| `bqui.vimHints` | View > Vim Hints | ⌃;; none with Vim navigation off |
| `bqui.refreshAllMetadata` | View > Refresh All Table Metadata | none |
| `bqui.searchEverywhere` | View > Telescope… | ⌘T |
| `bqui.reindexCatalog` | View > Re-index the Catalog | none |
| `bqui.run` | Query > Run | ⌘↩ |
| `bqui.runStatement` | Query > Run Statement at Cursor | ⇧⌘↩ |
| `bqui.stop` | Query > Stop | ⌘. |
| `bqui.compose` | Query > Compose… | ⇧⌘I |
| `bqui.askGhostText` | Query > Ghost Text > Ask for AI Completion | ⌃\ |
| `bqui.format` | Query > Format | ⇧⌘F |
| `bqui.fixAll` | Query > Fix All Lint Problems | none |
| `bqui.goToDefinition` | Query > Go to Definition | F12 |
| `bqui.showHover` | Query > Show Hover | ⌃J; none with Vim navigation on |
| `bqui.toggleSession` | Query > BigQuery Session Mode | none |
| `bqui.endSession` | Query > End Session | none |
| `bqui.help` | Help > bqui Help | none |
| `bqui.helpKeyboardShortcuts` | Help > Keyboard Shortcuts | none |
| `bqui.helpVim` | Help > Vim Mode | none |
| `bqui.helpSettings` | Help > Settings Reference | none |

In Telescope, ⌘1 searches all sources, ⌘2 searches tables, datasets and models by name, ⌘3 searches saved queries by name and ⌘4 searches jobs by ID. Switching scopes keeps the search text.

In the main window, ⌘1 to ⌘9 open the first nine queries of the folder that holds the open query, in the order the Folders section lists them, and put the focus in the editor. Dragging sibling queries in the Folders section updates that same slot order. Those keys work whichever sidebar section is open, and a filter does not change them. A slot with no query disables its menu item and its key beeps. While the sidebar has focus on a query or folder, Return or F2 renames the selected query or folder, and ⌘⌫ moves it to the Trash.

The bottom pane and inspector commands number their tabs by position, as Xcode does: ⌃⌘1 to ⌃⌘9 for the bottom pane and ⌃⇧1 to ⌃⇧4 for the inspector, since ⌃⇧⌘3 and ⌃⇧⌘4 take screenshots. The Lineage tab sits fourth, so `[ui.lineage] enabled = false` removes it and its key, and the five tabs after it take ⌃⌘4 to ⌃⌘8 again. A binding in keybindings.json names a command, not a position, so it keeps its command either way. In the sidebar, ⇧⌘0 shows Explorer and ⇧⌘1 shows Folders. No default uses ⌥: on layouts such as Dvorak, ⌥ with a character key types an accent, so the key never arrives. A command for a collapsed pane shows the pane first, and the focus stays where it was. A tab that is disabled, such as Execution Details without a job or Preview for a view, disables its command, and its key beeps.

With `[ui.vim] navigation = true`, View > Vim Hints (`bqui.vimHints`) takes ⌃; in the main, Results, Inspector and Lineage windows, and `bqui.showHover` yields ⌃J to pane navigation (in Vim Normal mode, `K` shows hover and `gd` goes to definition; see [Vim Mode](vim.md)). With `navigation = false` (the default), `bqui.vimHints` stays hidden and claims no shortcut, and ⌃J runs `bqui.showHover`.

⌘N creates a query in the selected folder (or at the folder root when none is selected). ⇧⌘N opens a new window with a new query in the current query’s folder. ⌃⌘O opens another folder in a window, or focuses its window when that folder is already open.

Insert Reference acts on the explorer's selection while the explorer has focus. Otherwise it acts on the object the inspector shows, and failing that on the explorer's selection. While Telescope (⌘T) is in front, it inserts Telescope's selected table, view, shard group or routine and closes Telescope: an empty editor gets a `SELECT *` query on a table, a name typed after an opening backtick or single quote closes it, and elsewhere the name goes in backticks. Edit > Copy (⌘C) in the explorer copies the selected object's SQL reference, or a project's ID; text fields, the editor and the results grid keep their own Copy.

Save writes the text the editor shows, including keystrokes typed within the last 300 ms, and the status bar confirms it.

Library queries also save themselves within seconds of an edit. Two kinds of file save only with Save: a file opened from outside the library (the command line, Finder, File > Open…) and a file reached through a symbolic link. The title shows "— Edited" until the save. Switching to another query, closing the window or quitting first asks Save, Cancel or Don't Save, and the question covers the keystrokes typed just before. A window that held such a file reopens it at the next launch; edits that were neither saved nor declined come back as unsaved edits. When the file changed on disk in the meantime, the status bar says so and Save asks before replacing the newer file.

A file bqui may not change (no write permission, a read-only folder, Locked in Finder) opens read-only: a note above the editor says so and offers Save As… for an editable copy. Run, copy and search work as usual. Coming back to the window checks again, so a file made writable unlocks in place. Unsaved edits to a file that turned read-only stay editable until you save them elsewhere or discard them.

On a job opened with Open Job, Save creates the query `Copy of <job ID>` from the draft. The retired command `bqui.saveJobToWorkbook` still binds its key, now to Save.

Undo, Redo, Cut, Copy, Paste, Select All, the Find items, Command Palette, Show/Hide Sidebar, Show/Hide Inspector and Full Screen stay outside the keymap: they keep their native or Monaco behavior. A binding can still take their keys (rule 4 below).

In a native text field (the explorer filter, a rename in the Folders section), ⌘. keeps its macOS meaning and cancels editing, as Escape does; the editor and other views use it for Stop.

A bound key whose command is disabled still belongs to the command: bqui beeps, as for a disabled menu item, and the key does not reach Monaco. Run and Run Statement say that a query is running instead. Holding a key down runs its command once.

## Conditions

A `when` clause on a `bqui.*` binding joins up to 8 conditions with `&&`, each optionally negated with `!`:

| Condition | True while |
|---|---|
| `editorFocus` (or `editorTextFocus`) | the SQL editor has focus |
| `textInputFocus` | the SQL editor or a text field has focus |
| `listFocus` | any tree, list or table has focus |
| `explorerFocus` | the sidebar has focus on an Explorer row |
| `workbooksFocus` | the sidebar has focus on a Folders or Current Query row |
| `resultsFocus` | the results grid has focus |

Other operators (`||`, `==`, parentheses) and unknown conditions skip the entry with a warning. Editor commands pass their `when` to Monaco unchanged, which evaluates its own context keys.

## Rules

1. A `-bqui.x` entry with a key removes bqui's default binding of `bqui.x` on that key, and warns when there is none. A `-editor.x` entry goes to Monaco.
2. A binding for a key replaces every bqui default on that key, whatever its `when`.
3. When several bindings match a key in the current focus, the last one in the file wins. An editor command matches only while the editor has focus.
4. A built-in menu item loses its key when a `bqui.*` binding without `when` takes that key. With `when`, the item keeps the key and receives it whenever the condition is false, so `{"key": "cmd+c", "command": "bqui.copyReference", "when": "explorerFocus"}` leaves ⌘C copying text in fields and cells in the results grid.
5. A menu item and the matching tooltip show the command's first binding without `when` that is still effective (no later such binding takes its key); otherwise its first default. Bindings with `when` are not shown.

## Editor commands

In the SQL editor, Tab accepts a visible inline suggestion, ⌘→ accepts one word, ⌘↓ accepts one line, and Esc dismisses it. In the suggestion list, ⌃N and ⌃P move down and up, as ↓ and ↑ do. Press ⌃\ (`bqui.askGhostText`, Query > Ghost Text > Ask for AI Completion) to ask the AI for up to four suggestions once Query > Ghost Text, or Ghost Text in the status bar's Compose menu, is set to On Request (the default) or Automatic; under Off, which also hides the local ghost text, the key says so in the status bar. While the suggestion list is open, close it with Esc first. Press ⌃\ again to show the next suggestion; after the last one it starts over. The status bar shows which one you see, such as suggestion 2/4, or no suggestions. The same submenus choose the source: the Compose agent or Kiro's autocomplete API.

A command outside `bqui.*`, such as `editor.action.transformToUppercase` or `actions.find`, goes to Monaco through `addKeybindingRules`. It applies only while the editor has focus. Its key must have a Monaco key code: letters, digits, the named keys and the unshifted punctuation keys `; = , - . / `` ` `` [ \ ] '`. A shifted character such as `>` is skipped with a warning; write `shift+.` instead.

In the editor, bqui's defaults take these keys from Monaco:

- ⌘. (Quick Fix, still on the light bulb and the context menu) for Stop.
- ⌘I (Trigger Suggest, still on ⌃Space) for Insert Reference.
- ⌘↩ and ⇧⌘↩ (Insert Line Below and Above) for Run and Run Statement at Cursor.
- F12 for Go to Definition, which runs Monaco's own Go to Definition, so the editor keeps the action. Outside the editor the item is disabled and F12 beeps.

An entry that removes a default gives its key back to Monaco, for example `{"key": "f12", "command": "-bqui.goToDefinition"}`. On a Mac keyboard F12 needs fn unless "Use F1, F2, etc. keys as standard function keys" is on in System Settings ▸ Keyboard.

## Limits

- The file is read up to 1 MiB. A larger file, or one that is not a JSON array, leaves the defaults in place, and the warning names the limit or the parse error.
- Only the first 1,000 entries are used.
- A key is at most 64 bytes, a command 128 and a `when` clause 256.
- An invalid entry is skipped with a warning naming its position, key and command. bqui logs at most 20 warnings, then the count of the rest, and shows the first one in the status bar. A missing file produces no warning.
- Chords (`cmd+k cmd+c`) and `args` are not supported; such entries are skipped with a warning.

The main window routes all `bqui.*` commands through the keymap; Results, Inspector and Lineage windows route their own supported commands through it as well (such as zoom, inspector tabs and Vim Hints). In other windows (Settings, alerts, panels) a command answers only to the shortcut its menu item shows, so secondary shortcuts such as ⌘= and bindings with `when` do not apply there.
