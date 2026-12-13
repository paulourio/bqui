# Compose: inline AI edits in the editor

Compose lets the user type an instruction into a box inside the editor, sends it to an AI coding CLI (Kiro CLI, Antigravity CLI, or Codex through its ACP adapter), and applies the answer to the query only after the user reviews it. bqui talks to every CLI through the Agent Client Protocol (ACP, JSON-RPC over stdio), keeps one warm process per CLI, refuses every tool request, and runs each CLI with bqui's own instructions instead of the user's skills and steering. The answer names its scope (cursor, selection, statement, whole query, or no edit), and bqui merges it with any edits the user made while waiting.

Status: design agreed with the user on 2026-11-28; built on 2026-11-29. The ACP client (`internal/acp`) passes live runs against Kiro and Antigravity, and the box passes the VM smoke against the fake agent. The Codex profile, added on 2026-12-10, passed live runs on the Linux host the same day. Measurements behind the choices are in [Measurements](#measurements).

## User flow

The user opens Compose with ⇧⌘I, with **Compose…** in the editor's context menu, or with Query ▸ Compose…. ⌘I was the first choice, but bqui already binds it to Insert Reference; ⌘K starts Monaco's chords (⌘K ⌘C), and ⌘J is Join Lines in many editors. Monaco binds ⇧⌘I only on Linux. The `keybindings.json` file can move `bqui.compose`. A box opens below the cursor line, or below the selection:

```
 12 │ SELECT user_id, COUNT(*) AS n
 13 │ FROM `proj.ds.events`
 14 │ WHERE event_date >= '2026-01-01'
 15 │ GROUP BY user_id▏
    ┌────────────────────────────────────────────────────────────┐
    │ ✦ keep users with more than 10 events▏                     │
    │   Kiro · Claude Haiku 4.5 ▾               ⏎ Send  Esc Close │
    └────────────────────────────────────────────────────────────┘
```

When the answer arrives, bqui applies it in place and highlights it. Added text is green; removed lines appear above it in red with strikethrough:

```
 15 │ GROUP BY user_id
 16 │+HAVING COUNT(*) > 10
    ┌────────────────────────────────────────────────────────────┐
    │ ✦ keep users with more than 10 events   Inserted at cursor │
    │   [Accept ⌘⏎]   [Discard Esc]   [Refine…]           2.4 s  │
    └────────────────────────────────────────────────────────────┘
```

- **Accept** keeps the change as one undo step.
- **Discard** reverts only the AI's change, located through tracked decorations, so edits the user made in between survive.
- **Refine** sends a follow-up ("make it shorter") in the same conversation. One box allows at most 10 turns; after that it offers a fresh start. While the follow-up is being typed, the change stays applied and under review: **Back** (Esc) returns to the review and keeps the unsent follow-up for the next Refine, and **Accept** keeps the change as it is. Sending the follow-up reverts the change before the agent answers.
- An `<answer>` reply (for questions such as "what does this join do?") shows as text in the box and changes nothing.

The box is a Monaco view zone, so the editor stays usable while a request runs. It stays under its line as the text around it changes; a change that replaces that line, or is inserted right below it, takes the box under the change. When a review or an answer arrives while the box is out of view, the editor scrolls it to the middle, with the change when both fit; a box already in view stays where it is.

**Model picker.** While the user types an instruction or a refinement, the box's status line names the agent and shows its model as a pop-up menu of the models the session offers. A model with effort levels appears once, with a second pop-up of only the levels that model supports, such as "claude-haiku-5.5 ▾ High ▾". Antigravity lists such a model once per level, and Kiro lists it once with its levels (see "Agents"). Choosing another such model keeps the current level, or the nearest one it has. A switch applies to the box's next request, in the same conversation, and also writes `model` and `effort` into that agent's `[ui.compose.agents.<key>]` table, as the status bar's menu does, so the next box and the segment show the same model. While the switch runs, the line reads "Switching to …"; if the agent refuses it, the box keeps the old model and shows "Could not switch to …" as a warning. An agent that offers one model or none shows plain text. A model change never stops a running CLI: each session selects its model when it opens.

**From a table's menu.** The context menu of a table, view or snapshot, in the explorer and in the referenced tables, offers **Compose in Current Query…** and **Compose in New Query…**. The first focuses the editor and opens the box at the cursor of the open query; the second creates Untitled-N in the selected workbook first. The box lists the table as a chip under the instruction, and an empty query's placeholder reads "Ask for a query on `proj.ds.table`". The prompt's table block names it `-- picked:`, with its metadata and schema, whether or not the query already uses it (see "Table metadata"). Picking another table while the box waits for an instruction adds it to the same box, up to 8; a chip's × removes it. A box that is waiting for an answer or holds a review keeps its tables and says to finish first. A shard group goes in as its newest shard.

### Keys and focus

| State | Esc | ⌘⏎ |
| :--- | :--- | :--- |
| Typing | closes the box and keeps the instruction as a draft | sends (⏎ also sends) |
| Waiting, Receiving | stops the request; the box stays open with Retry, and a second Esc closes it | nothing |
| Review | discards the change and closes the box | accepts the change |
| Refining | returns to the review, change kept | sends the follow-up (⏎ also sends) |
| Stopped, error | closes the box | nothing |

Esc and ⌘⏎ act on Compose only while the focus is inside the box. With the focus in the query text, Esc keeps closing Monaco's suggestions, find and hover widgets, so an Esc meant for them never cancels a request or discards a change, and ⌘⏎ keeps meaning Run.

The instruction field takes several lines: ⏎ sends and ⇧⏎ starts a new line. The field grows with the text up to six lines, then scrolls. The draft is per query and held in memory; ⇧⌘I in the same query reopens the box with it. ↑ in an empty instruction field recalls earlier instructions, at most 50 per launch.

Run never executes an unreviewed change. The change under review sits in the document, so running the query would run SQL the user has not accepted, which for DML or DDL costs money or changes data. While a review is open, Run from any source (⌘⏎ in the query, the menu, the toolbar) does not start the job; the box shows "Accept (⌘⏎) or discard (Esc) the Compose change first" and takes the focus. While a follow-up is being typed, the change is still under review, and Run is held the same way.

Saving never writes an unreviewed change either. While a review is open, the editor reports the query to bqui as Discard would leave it: the user's own typing, without the AI lines still waiting for Accept. A change counts as accepted while its text differs from what the AI wrote: typing inside it accepts it, with the typing, and it is then reported like any other edit; undoing back to the AI's text puts it under review again, highlight included, and it is no longer reported. The review ends only by Accept, Discard or closing the box, even when every change was edited; Discard and closing keep the edited changes. Autosave, the title's edited marker and a draft's promotion to a query all follow that text, so an AI change alone does not make a draft a query. ⌘S during a review saves that text and leaves the review open. Accept reports the change, which marks the query edited and autosaves it. Quitting with a review open saves the text without the pending AI lines; the review is not restored at the next launch, as when the user switches queries or the file is renamed.

### When the agent asks

An instruction such as "keep the active customers" can mean several queries, and a guess the user then has to undo costs more than a question. The agent may therefore answer with questions instead of an edit (the `<questions>` tag, see "Reply contract"). bqui then moves the conversation out of the box into the **Compose window**, a native window with one form per round of questions:

```
┌─ Compose · orders.sql ─────────────────────────────────────┐
│ ✦ keep active customers from last month                    │
│ ────────────────────────────────────────────────────────── │
│ "Active" can mean several things in this schema.           │
│                                                            │
│ 1  What makes a customer active?                           │
│    ○ placed an order                                       │
│    ● logged in                                             │
│    ○ either                                                │
│    Add comment                                             │
│                                                            │
│ 2  Which columns should the result keep?  (choose any)     │
│    ☑ customer_id                                           │
│    ☑ email                                                 │
│    ☐ country                                               │
│    Comment: [only the primary email___________]            │
│                                                            │
│ 3  Any minimum order value?                                │
│    [__________________________________________]            │
│                                                            │
│ Anything else: [____________________________________]      │
│ ────────────────────────────────────────────────────────── │
│ Kiro · Claude Haiku 4.5 ▾      [Cancel Esc]  [Submit ⌘⏎]   │
└────────────────────────────────────────────────────────────┘
```

- **Opening.** The window opens when a complete reply holds questions. It grows out of the box's frame on screen and takes the focus. The box shrinks to one line, "The agent has questions in the Compose window", with **Show** and **Cancel**.
- **Questions.** A single-choice question shows radio buttons, a multiple-choice question shows check boxes, and an open question shows a text field. Each choice question has an **Add comment** button that reveals a comment field, and every round ends with one "Anything else" field. Unanswered questions are allowed; the agent is told to use its judgment for them.
- **Submit** (⌘⏎) sends every answer of the round as one follow-up turn in the same session. The agent keeps the conversation, so bqui sends only the answers, never the history. The round's controls are disabled at once and keep the chosen values, and a status line below counts the seconds. A new round of questions is added below the old one and scrolled into view, like a chat; earlier rounds stay visible and read-only.
- **Result.** When a reply holds an edit or an `<answer>`, the window closes, the focus returns to the editor, and the box shows the review or the answer as after any other request: Accept, Discard, Refine. A Refine that leads to questions opens the window again with every earlier round of the box.
- **Failures** during an answer turn (a timeout, a crash, a reply that cannot be used) appear in the window's status line in red. The form becomes editable again and **Submit** sends the answers again.
- **Cancel.** Closing the window (its close button, ⌘W, Esc or **Cancel**) cancels the Compose, as Esc does while waiting: a running turn stops, and the box returns to typing with the original instruction in its field. **Cancel** in the box does the same.
- **Model picker.** The window's footer has a model picker, with one entry per effort level, such as "Claude Opus 5.5 (High)". A switch applies to the next turn of the same session and writes `[ui.compose.agents.<key>] model` and `effort`.
- **Another query.** The window stays open while the user works on another query. A result that arrives then waits, as described in "One Compose at a time", and the window closes. Closing the query or its editor window closes the box and the Compose window with it.

The brief allows a question only when the readings of the instruction give clearly different queries and nothing in the query or the table block settles it. Small details still get a guess, named in the summary. Each round costs one turn against the limit of 10 per box (see "Bounds") and takes as long as any other turn, 2–5 s with Claude Haiku 4.5 in the probes.

**Memory.** The window is AppKit controls in a scroll view, with no web view. A web view would start its own WebContent process, which held 130–165 MB for the Settings window's TOML view. bqui creates the window on the first round of questions and releases it, with its views, when it closes. The rounds of the open box are the only other state, held in the controller and dropped with the box; a box has at most 10 turns, and each round is bounded (see "Bounds"). Nothing is created at launch or while no agent asks.

## Agents

bqui knows three agent profiles. A profile holds the launch command, the fast default model, and the quirks needed to isolate the CLI.

| | Kiro CLI | Antigravity CLI | Codex |
| :--- | :--- | :--- | :--- |
| Launch | `kiro-cli acp` | `agy acp --gemini-dir <compose dir>/agy-home` | `codex-acp`, with `CODEX_HOME` and `HOME` in bqui's folder |
| Default model | `claude-haiku-5.5`, effort `high`; `claude-haiku-4.5` when the account lacks it | `gemini-4-hydrogen-low` | `gpt-6-luna` at its highest level (`max`); `gpt-5.6-luna` at its highest when the account lacks it |
| Effort levels | per model, in the model choice's `_meta.kiro.effortLevels` (with `defaultEffortLevel`); set through the `effortLevel` option (category `thought_level`), which Kiro offers only while the selected model has levels | one model ID per level, such as `claude-opus-5-5-high` named "Claude Opus 5.5 (High)" | one model ID per level, such as `gpt-9-mini[low]` named "9 Mini (low)"; levels run from `none` and `minimal` to `ultra` |
| Model selection | `session/set_config_option` with `configId: "model"` (`session/set_model` fails with -32603) | `session/set_model` | `session/set_model` |
| Model list for the picker | `configOptions` entry `model` in the `session/new` reply, or from 3.8.0 only in `session/set_config_option` replies | `models.availableModels` in the `session/new` reply | `models.availableModels` in the `session/new` reply |
| Extra session setup | set `autopilot` to `off` before the model, since its reply lists the models; select bqui's agent with `_meta.kiro.modeId` | none | none |
| Brief delivery | body of the workspace agent file | `_meta.antigravity.systemPrompt.append` in `session/new` (a plain string there is ignored) | `systemPrompt` in `session/new` (`{"mode": "append", "content": [text]}`), sent when `initialize` lists the `systemPrompt` session capability, else in the first prompt |
| Usage reporting | none | `usage` in the `session/prompt` result | not checked yet |

The program `codex-acp` is the ACP adapter for the Codex CLI, published as `@agentclientprotocol/codex-acp` (`npm install -g @agentclientprotocol/codex-acp`); it starts `codex app-server` and translates between the two protocols. Zed's earlier adapter `@zed-industries/codex-acp` was archived in July 2026. The Codex column comes from the adapter's 2.13.0 source and from live runs of that adapter, which bundles codex-cli 0.172, on 2026-12-10 ([Measurements](#measurements)).

Any other ACP agent can be configured by command, but bqui cannot isolate it from the user's setup and says so in the box.

### Isolation from the user's setup

Each CLI runs in a folder bqui owns, `os.UserCacheDir()/bqui/compose` (`~/Library/Caches/bqui/compose` on macOS). bqui recreates the folder's contents when it starts the CLI, so a cache purge does no harm.

- **Antigravity:** `--gemini-dir` points at the empty folder `agy-home`. That flag drops the user's `~/.gemini/GEMINI.md` and skills: input per request fell from 34,067 tokens to 9,838 while login kept working. bqui empties `agy-home` at launch, because Antigravity writes its conversations there.
- **Kiro:** bqui runs `kiro-cli acp` with `HOME` set to `kiro-home` inside its folder, which hides the user's `~/.kiro` (steering, hooks, agents, saved sessions) and `~/.agents/skills`. A link from `kiro-home` to Kiro's real data folder keeps the login; on Linux that folder is `$XDG_DATA_HOME/kiro-cli` (`~/.local/share/kiro-cli`), and `XDG_DATA_HOME` is pointed into `kiro-home` too. bqui also writes `.kiro/agents/bqui-compose.md` into the workspace, with `tools: []`, `includeMcpJson: false` and `includePowers: false` in the front matter and the brief as the body, and selects it with `_meta.kiro.modeId`. Ghost text's `bqui-complete.md` sits beside it, with `tools: []` always and the completion brief. Kiro's documented switch, `chat.disableInheritingDefaultResources` in the workspace's `.kiro/settings/cli.json`, was tried first and did not drop the user's 1,513 skills ([Measurements](#measurements)). Kiro 3.7.1 advertises `session/delete`, which removes the saved session's files, so bqui deletes each session when its box closes.

- **Codex:** bqui runs `codex-acp` with `CODEX_HOME` set to `codex-home` inside its folder, which hides the user's `config.toml` (model, MCP servers, plugins, hooks), global `AGENTS.md`, skills and sessions, and with `HOME` set to `codex-user`, which hides `~/.agents/skills`. bqui empties `codex-home` at launch, because Codex writes its sessions and state database there, and keeps `codex-user`, where `npx` keeps its package cache. A link `codex-home/auth.json` points at the user's `$CODEX_HOME/auth.json` (`~/.codex/auth.json`) and keeps the login: Codex resolves that link before it replaces the file on a token refresh, so the user's own file stays current. The link is made even when the file is missing, so a later `codex login` works without restarting bqui. A login kept in the system keyring is not found, because Codex keys it by the `CODEX_HOME` path; `CODEX_API_KEY` and `OPENAI_API_KEY` pass through. bqui writes `codex-home/config.toml`: `shell_tool`, `apps`, `plugins`, `hooks`, `multi_agent`, image, browser, computer-use, memory and goal features off, `[agents] enabled = false` (without it the model still gets Codex's subagent tools), `web_search = "disabled"`, `sandbox_mode = "read-only"`, `approval_policy = "on-request"`, no history file, and `model_reasoning_effort = "low"`. codex-cli 0.172 and 0.175 read every key of that file (`codex features list` shows each feature off). The environment also sets `NO_BROWSER=1`, since bqui cannot open the adapter's browser login, and `INITIAL_AGENT_MODE=read-only`. A custom model provider in the user's own `config.toml` is not carried over.

Every CLI also gets the same guards:
- **Environment:** the built-in agents do not inherit cloud and forge credentials from bqui's environment: `AWS_*`, `AZURE_*`, `CLOUDSDK_*`, `GOOGLE_APPLICATION_CREDENTIALS`, `GH_TOKEN`, `GITHUB_TOKEN` and every `*_API_KEY`. Each keeps the variables its own login reads: Codex `CODEX_API_KEY` and `OPENAI_API_KEY`; Kiro `KIRO_API_KEY`; Antigravity `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS` and `CLOUDSDK_CONFIG`, for its Vertex AI and Agent Platform logins. The filter follows the agent, not its command: a built-in agent whose command the user overrides is still filtered. The table is `credentialEnv` in `internal/compose/env.go`. A custom agent keeps the whole environment, since its command is the user's.
- **Tools:** bqui refuses every `session/request_permission` and advertises no `fs` or `terminal` capability.
- **Instructions:** the brief tells the model not to use tools.
- **Empty answers:** an answer with no text counts as an error. In one probe Antigravity tried to run a shell command, the request was cancelled, and the turn ended with no text.

### Choosing the backend

The `agent` setting picks the backend: `auto` (the default), `kiro`, `agy`, `codex`, a key under `[ui.compose.agents]`, or `off`. With `auto`, bqui uses the first profile whose binary it finds, trying `kiro` before `agy` because Kiro with Haiku answered fastest, then `codex`, which came last. Detection only looks for the binary; bqui never starts a CLI before the user's first Compose, so a launch costs nothing and sends nothing.

An app started from Finder does not inherit the shell's `PATH`, so bqui looks for a binary in this order:
1. The absolute `command` from the settings, when one is set.
2. The folders of the `path` setting, in order.
3. `$SHELL -l -c 'command -v kiro-cli'`, run once off the main thread with a 3 s timeout.
4. `~/.local/bin`, `/opt/homebrew/bin` and `/usr/local/bin`.

The CLI runs with the `path` folders, then the found binary's folder and the folder of its link target, in front of bqui's own `PATH`. A CLI that starts helpers by name, or a script started through `env`, finds them although Finder gave bqui a bare `PATH`. On macOS `kiro-cli` is a launcher that starts `kiro-cli-chat` from `$HOME/.local/bin` or `PATH`, so for Kiro bqui also puts the real `~/.local/bin` on `PATH` and links it into `kiro-home`.

bqui caches the result for the launch and detects again when `[ui.compose]` changes or the user presses Retry. When nothing is found, **Compose…** stays in the menus and opens the box with "No agent found: install kiro-cli, agy or codex-acp, or set [ui.compose] agent". With `agent = "off"`, **Compose…** is disabled.

## Failure handling

Compose is optional, and a broken CLI must never break the rest of bqui. Four rules follow from that:

- **No CLI work on the main thread.** The main thread only sends messages to the box. Process start, I/O and waiting run in the `internal/acp` supervisor's goroutines.
- **Failures stay in the box.** Every failure becomes a Stopped state in the box, or a line in the status bar when the box is closed. Nothing else in the app waits on Compose.
- **Agent output is untrusted input.** Every read from the CLI has a size limit, every wait has a timeout, and malformed data stops the process instead of being guessed at.
- **bqui never runs a login, install or update.** Those need a terminal and the user's consent; bqui names the command to run.

| Failure | Detected by | The box shows | Recovery |
| :--- | :--- | :--- | :--- |
| Binary missing or not executable | lookup, `exec` error | "kiro-cli not found…" with the setting to change | Retry after installing |
| Process exits during start | exit before the `initialize` reply | "kiro-cli exited (status 2)" plus the last 20 stderr lines | Retry; restart limit applies |
| Not an ACP server, or an unsupported protocol version | non-JSON stdout, or `protocolVersion` other than 1 | "kiro-cli 3.7.1 did not answer as an ACP agent" | update the CLI or change `command` |
| Start hangs | no `initialize` or `session/new` reply within 15 s | "kiro-cli did not start within 15 s" | process killed; Retry |
| Not logged in | `session/new` fails with ACP error `-32000` (auth required); the `initialize` reply's `authMethods` describe the login | "Kiro isn't logged in. Run `kiro-cli login` in a terminal, then Retry." | the user logs in; bqui kills the process at once, so Retry starts a fresh one |
| Credits, quota or rate limit | error text in the `session/prompt` reply | the agent's message, cut to 300 characters | Retry later, or switch backend |
| Configured model unavailable | model missing from the `session/new` list, or the select call fails | the agent's default model is used, with "claude-haiku-4.5 unavailable; using auto" | change `model` |
| Reply too large | running byte count over 1 MiB | "Reply over 1 MiB" | request cancelled; nothing applied |
| Oversized JSON-RPC line | a stdout line over 2 MiB | "kiro-cli sent a malformed message" | process killed |
| Notification flood | over 10,000 messages in one request | "kiro-cli sent too many updates" | request cancelled |
| Process dies mid-request | stdout closes, or the process exits | "kiro-cli stopped unexpectedly" plus the stderr tail | next request restarts it |
| Agent asks for files, a terminal or a tool | `fs/*`, `terminal/*`, `session/request_permission` | nothing; bqui refuses and counts it | an answer with no text becomes "The agent tried to use tools instead of answering" |
| Repeated start failures | 3 failed starts within a minute; a missing login or binary does not count, since its retries back off on their own | "Compose unavailable: <last reason>" in the box and the status bar | Retry, or a settings change, resets the count |

Defensive details:
- **Process group:** each CLI runs in its own process group, so killing it also kills its children. At quit bqui sends SIGTERM, then SIGKILL after 2 s.
- **Replies are cleaned before use:** CRLF becomes LF, and NUL and other control characters except tab and newline are removed. A reply with no valid scope tag is never applied, and the parse check still runs.
- **Unknown data is ignored:** notification types bqui does not know, and responses to IDs it never sent, are ignored and counted in the log. Over 100 of them in one request is treated as a malformed stream.
- **Logs:** each start logs the CLI's name, version (`agentInfo` from `initialize`) and command line, so a CLI update that changes behavior can be traced; the Kiro `set_model` failure above is that kind of change. Prompt text, replies and the CLI's stderr are logged only at debug level, which bqui.log keeps only when bqui runs with `--verbose`.
- **Prompt injection:** a query or a table description can contain text aimed at the model. Tools are refused and every edit goes through the review, so injected text can at worst produce a bad suggestion.

### What the user sees on failure

Failures never open a dialog. Each one appears inside the box, keeps the instruction the user typed, and offers the action that fixes it.

- **Menu and shortcut:** **Compose…** and ⇧⌘I stay enabled when no CLI was found, because the box can explain what is missing and a disabled menu item cannot. Only `agent = "off"` disables them.
- **Checking when the box opens:** opening the box starts the CLI and creates the session in the background (`initialize`, then `session/new`), so a problem shows while the user is still typing, and the first answer arrives about 1 s sooner. Kiro reports a missing login only at `session/new`, which is why the check goes that far. A box closed without sending deletes its session, as every closed box does. The session is reused when the user sends; Send before the start finishes waits for it inside the box.
- **Retry on return:** when bqui becomes active again while the box shows a login or missing-CLI error, it starts the CLI again by itself. The user typically ran `kiro-cli login` in Terminal and switched back. The retries back off: the first waits 5 s after the failure, and each failed retry doubles the wait, up to 5 minutes, so switching apps often never floods the CLI or its service. A retry only starts the CLI and a session; it sends no prompt, so it spends no credits, and the user presses Send. A broken CLI (a crash, a start timeout) is not retried this way; Retry in the box starts it.
- **Another CLI:** **Use agy** (or **Use Kiro**) appears when the other CLI was detected and applies to this request only. bqui never switches CLIs by itself: Kiro sends the query to AWS and Antigravity to Google, and a workplace may allow one vendor and not the other.
- **Query not shown:** an answer that arrives while the user is in another query becomes the status bar line "Compose ready in *orders*", and a failure becomes "Compose failed in *orders*: Quota exceeded". Clicking the line opens that query, where the box shows the review or the error.
- **Repeated failures:** after 3 failed starts within a minute, ⇧⌘I opens the box straight into the last error and starts nothing until the user presses Retry.

| Problem | Box | Actions |
| :--- | :--- | :--- |
| No CLI found | ⚠ No agent found. Compose works with kiro-cli, agy or codex-acp. | **How to set up** (expands to the install commands and `[ui.compose]` lines, with copy buttons), **Open settings**, **Retry** |
| Not logged in | ⚠ Kiro isn't logged in. Run `kiro-cli login` in a terminal. | **Copy command**, **Retry**, **Use agy** |
| CLI broken (crash, not ACP, start timeout) | ✕ kiro-cli stopped unexpectedly (exit 2). | **Retry**, **Show details** (version, command line, stderr tail, **Copy details**), **Use agy** |
| Failure after Send (credits, timeout, crash) | ✕ the reason, for example "No reply after 60 s" | **Retry** resends the same instruction; the query is unchanged |

Example, with the login failure found while the user types:

```
    ┌────────────────────────────────────────────────────────────┐
    │ ✦ rewrite this as CTEs▏                                    │
    │ ⚠ Kiro isn't logged in. Run kiro-cli login in a terminal.  │
    │   [Copy command]  [Retry]  [Use agy]                       │
    └────────────────────────────────────────────────────────────┘
```

### Login failures

A logged-out Kiro 3.7.1, tested on 2026-11-28, behaves like this:
- `initialize` succeeds, with a smaller capability set than when logged in (`embeddedContext: false`, `loadSession: false`). Its `authMethods` holds one entry, `kiro-login`, whose description reads "Run 'kiro-cli login' in a terminal, then reconnect to this agent."
- `session/new` fails with `-32000` and the message "Authentication required. Not logged in. Set the KIRO_API_KEY environment variable or run `kiro-cli login` first. Then reconnect to start the Kiro agent."
- `kiro-cli chat --no-interactive` prints the same text and exits with status 1.
- `kiro-cli whoami` prints "Not logged in" but exits with status 0, so its exit status cannot detect a missing login.

The capabilities a process reports belong to its login state, and Kiro asks the client to reconnect after a login. On `-32000` bqui therefore kills the process instead of keeping it warm, and the next request starts and initializes a new one. The box shows the agent's own message, cut to 300 characters, which also names `KIRO_API_KEY`; that variable reaches Kiro, since the environment filter keeps it (see Isolation from the user's setup).

A logged-out Antigravity 1.5.20, tested on macOS on 2026-11-29, behaves the same way. Its `initialize` succeeds and lists four `authMethods` (Google, Gemini Enterprise, a Gemini API key, Agent Platform), and `session/new` fails with "Authentication required". Antigravity keeps its login in the macOS keychain, outside `--gemini-dir`, so bqui's empty folder does not hide it. In an SSH session, though, it switches to file-based token storage ("Using file-based token storage because SSH session detected"), so a login made in the GUI looks absent there. Tests that run Antigravity from SSH must launch through `open`, as `make vm-smoke` does.

A logged-out Codex fails `session/new` with ACP's auth-required error `-32000` ("Authentication required") within a second, which bqui already handles as above; the box names `codex login`. With `NO_BROWSER=1`, `initialize` lists only the API-key method.

## Prompt

Each request carries four parts, in this order:

1. **Brief.** Kiro ACP reads bqui's GoogleSQL guide and reply instructions from its agent file. The guide covers schema and temp-table scope, joins and row counts, arrays, window functions, partition filters, numeric types, script edits and naming. A worked query shows how to count matching array elements while retaining one row per parent. The guide lives in [`brief/guide.md`](../internal/compose/brief/guide.md), and Compose's role and reply tags in [`brief/compose.md`](../internal/compose/brief/compose.md), which also preserves Jinja2/dbt templates. Ghost text's brief puts the same guide under its own completion contract ([ghost-text.md](ghost-text.md#agent-backend)), so the guide has one source. Tests check delivery to the agent and enforce bqui's 12,000-byte limit on each built-in brief. The optional user rules file (`rules` setting) is appended separately.
2. **Tables**: the metadata of tables the query reads and writes, described below.
3. **Query**: the document text with markers. The marker pair `⟦STMT⟧ … ⟦/STMT⟧` surrounds the statement that holds the cursor or selection, taken from `bqpls/statements`. Inside it, `⟦CURSOR⟧` marks the cursor when nothing is selected, or `⟦SEL⟧ … ⟦/SEL⟧` marks the selection.
4. **Instruction**: the user's text.

### Reply contract

The brief asks for exactly one of these tags; text outside the tag is ignored.

| Tag | Allowed when | Effect |
| :--- | :--- | :--- |
| `<insert_at_cursor>` | no selection | inserts at the cursor |
| `<replace_selection>` | a selection exists | replaces the selection |
| `<replace_statement>` | always | replaces the statement between the `STMT` markers |
| `<replace_document>` | the whole query was sent | replaces the whole query |
| `<answer>` | always | shows text; no edit |
| `<questions>` | always | opens the Compose window with the agent's questions; no edit |

The brief tells the model to pick the narrowest scope that does the job, and to widen it when the change needs text outside the selection. Reordering joins or moving logic into CTEs touches the `WITH` clause, `ON` conditions or the `SELECT` list, so those requests take `<replace_statement>` even when the user selected only the join. Tags stream well: once the opening tag arrives, the box can say "Replacing selection…". A reply with no valid tag fails with "The agent's reply had no edit" and a **Show reply** button.

Small models do not always follow the contract, so the parser makes the best of a reply rather than rejecting it. It reads only top-level tags: a tag name inside a body or a `<summary>`, such as a SQL comment that mentions `<answer>`, is text. When a reply holds several tags, an edit wins over an `<answer>`, whose text becomes the summary when the reply has none; the last edit wins over earlier ones; and a tag whose scope was not offered is skipped when an offered one exists.

The brief also forbids refusals, and keeps the `<answer>` tag for questions that ask for no change. It allows `<questions>` only when the instruction can be read in ways that give clearly different queries and neither the query nor the table block settles it; otherwise the agent guesses. An unfinished query (an open `CASE`, a missing `END`) gets completed, a missing table or column gets a guessed name, and a new query with no known table is written against `` `project.dataset.table` ``; the summary names each guess, and the review shows the diff before anything changes.

A `<questions>` reply holds an optional `<intro>` and one `<question>` per question. The `kind` attribute is `single`, `multi` or `text`, and each option is a Markdown list item:

```
<questions>
<intro>"Active" can mean several things in this schema.</intro>
<question kind="single">What makes a customer active?
- placed an order
- logged in
</question>
<question kind="text">Any minimum order value?</question>
</questions>
```

The parser accepts what small models write instead: options as `*`, `1.` or `1)` items, a missing or unknown `kind` (single choice when the question lists options, otherwise text), a choice question without options (text), an open question that lists options (single choice), and text before the first `<question>` (the intro). An edit wins over questions in the same reply, and questions win over an `<answer>`. A reply that asks without the tag, as an `<answer>` or as bare text whose last sentence ends with "?", becomes one round with that text as the intro and one open question, so the user can still reply. The answers go back as one turn:

```
Answers to your questions. Make the change against the same query and markers as before.
Ask again with <questions> only if something essential is still unclear.
Allowed tags: <insert_at_cursor>, <replace_statement>, <replace_document>, <answer>, <questions>.

<answers>
1. What makes a customer active?
Answer: logged in
Comment: in the app, not the website
2. Any minimum order value?
Answer: none given; use your judgment
Anything else: keep it simple
</answers>
```

The reply may also carry one optional `<summary>` line before the edit tag, one plain sentence naming what changed ("Moved the two subqueries into CTEs `orders` and `stores`; joins unchanged"). The box shows it above the diff. It costs a few tokens and makes a large rewrite easier to judge than the diff alone; the brief asks for it on a `<replace_statement>` or `<replace_document>` edit and allows it otherwise. A missing summary is never an error.

**Templated queries.** bqlang reads Jinja2/dbt templates such as `{{ ref('orders') }}`. The brief tells the model to keep every template tag verbatim and never to expand or rewrite one. The parse check below treats a statement that holds a template tag through bqlang's template support rather than as plain SQL, so a correct answer is never flagged as "doesn't parse".

### Table metadata

bqui asks bqpls for the tables the query reads and writes, with their cached metadata, through the request `bqpls/documentTables`. bqlang has served that request since v1.5.1, and bqui requires a later version (it advertises the request as `capabilities.experimental.bqplsDocumentTables`). The bridge does not keep the server's capabilities, so bqui simply sends the request: a bqpls without it answers "method not found", and the prompt goes without a table block, as with `send_schemas = false`, with a line in the log. The model then works from the query text alone: edits that rearrange the query lose little, while edits that bring in new tables or columns may guess at names the parse check cannot catch. bqui also passes the table names written in the instruction (`join with sales.customer_dim`), so they are looked up the same way. A statement the user is still typing (an open `CASE`, a missing `END`) often does not parse; since bqlang v1.13.0 bqpls still lists the tables after its `FROM`, `JOIN` and `TABLE`, so bqui no longer scans the query text for table names itself. The lookup reads the cache only, so the first request on a new table would find it uncached. To avoid that, opening the box sends the same lookup in the background and drops the answer: each table bqpls does not find in its cache starts a fetch, which runs while the user types the instruction. A table whose metadata is not cached appears in the prompt as "schema not loaded". bqpls returns no metadata both for an uncached table and for a write target that does not exist yet, so a write target without metadata appears as "schema not loaded, or the table does not exist yet". Tables found in the instruction appear only when the cache holds them, so a false match costs only a lookup. A table the user picked from a table's menu goes first, as `-- picked:`, even before its metadata is cached (then marked "schema not loaded"), since its name alone tells the model which table is meant; it is not repeated under `-- read:`. The box sends its picked tables when it opens and again when one is added, so bqpls fetches them while the user types.

The prompt describes tables in DDL-like text, which costs fewer tokens than JSON:

```
-- read: proj.sales_01_lnd.order_fact  TABLE ~1.2 TB
--   PARTITION BY DATE(order_ts) (filter required)  CLUSTER BY customer_id, store_id
order_id     INT64 NOT NULL,  -- order business key
customer_id  STRING,
items        ARRAY<STRUCT<sku STRING, qty INT64, price_amt NUMERIC>>,
-- write: proj.sales_02_met.customer_order_met  (schema not loaded, or the table does not exist yet)
```

Column names and descriptions leave the machine; `send_schemas = false` turns the table block off.

## Request lifecycle

```
 Typing ──⏎──▶ Waiting ──first text──▶ Receiving ──done──▶ Review ──⌘⏎──▶ Accepted
                 │                        │                   └──Esc──▶ Discarded
                 └── Esc / timeout / error ┴──▶ Stopped (Retry · Close)
```

| State | The box shows |
| :--- | :--- |
| Waiting | `◌ Waiting for Kiro · Haiku 4.5   3 s   [Stop  Esc]` |
| Waiting, past 10 s | `◌ Still waiting…  14 s   Esc stops it; the editor stays usable` |
| Receiving | `▸ Replacing selection · 412 chars  4 s   [Stop]`, with the incoming SQL as grey text inside the box |
| Review | the diff in place, the optional summary above it, with Accept, Discard and Refine |
| Refining | the diff still in place, the follow-up field, with Send, Accept and Back |
| Stopped | the reason and Retry, for example `✕ No reply after 60 s` or `kiro-cli is not logged in: run kiro-cli login` |

The answer stays inside the box until it is complete. Writing it into the document while it streams would fight the user's typing, and the scope tag decides where it goes. The instruction field is locked from Send until the answer arrives or the user stops the request.

### Timeouts

| Timeout | Default | Setting |
| :--- | :--- | :--- |
| No first text | 60 s | `first_text_timeout` |
| Silence once text started | 30 s | `silence_timeout` |
| Whole request | 180 s | `total_timeout` |

Corporate networks are slower than the measurements below, so the defaults are generous. bqui logs time to first text and total time for every request, and the user tunes the settings from those numbers.

### Cancelling

The request stops when the user presses Esc or Stop, closes the box, closes or deletes the query, quits bqui, or a timeout fires. Typing elsewhere and switching to another query do not stop it.

The UI changes state at once and never waits on the CLI:
1. bqui sends `session/cancel`.
2. Every request carries an ID, and text for a stopped request is dropped. An answer that arrives after a timeout is never applied.
3. If the CLI keeps streaming 5 s after the cancel, bqui kills the process. The next request starts a new one, which takes about 1.3 s.

### One Compose at a time

The whole app has at most one Compose, counting from Send until Accept or Discard. Starting another one discards the first, with a notice. This rule bounds the work in flight and the results waiting in memory.

When the answer arrives while the user is in another query, bqui does not edit or save that query. The answer waits in memory, and the status bar says "Compose ready in *orders.sql*". The review opens when the user returns to that query. Quitting bqui loses a waiting answer.

## Applying the answer

At Send, bqui keeps a snapshot of the query, the target range, and a tracked decoration on that range that moves with edits. When the answer arrives:

1. bqui turns the answer into line changes against the snapshot.
2. It computes the user's changes since Send, snapshot against current text.
3. A three-way merge in pure Go applies the AI's changes that do not overlap the user's. Overlaps become a conflict.

| While the request runs, the user… | Result |
| :--- | :--- |
| edits other lines or another query | applies normally where the range now is |
| types inside the target range | conflict: "The selection changed while waiting", with **Apply anyway**, **Retry with current text** and **Discard**, and the diff against the current text |
| deletes the whole target | "The selected text was deleted", with **Insert here anyway**, **Copy result** and **Discard** |
| moves the cursor (insert scope) | inserts at the original spot, which moves with edits |
| edits anywhere, on a whole-query answer | edits that do not overlap survive; overlaps become a conflict |
| types inside a highlighted change during review | that change counts as accepted, with the typing kept, while its text differs from the AI's; ⌘Z back to the AI's text puts it under review again; the rest stays under review |
| types next to a highlighted change, deletes text next to it that is not its own, or bqui appends a statement after it | the change stays under review; the edit is the user's own |
| deletes a highlighted change's own line break (Backspace at the start of the line below it; Delete at the end of a last line that had no line break, when the change was added after that line) | the deletion edits the change, so it counts as accepted; ⌘Z puts it under review again |

### Parse check

Before the review, bqui parses the statements the answer touches with bqlang's parser. A statement that parsed before the edit and fails after it triggers one automatic retry in the same session. The retry says what failed to parse and asks for a wider scope. If the retry also fails, the review opens with the warning "Result doesn't parse" and the parser's message, and Accept still works. A statement that already failed to parse before the edit is not checked, so the check never blocks work on a draft. A statement holding a Jinja2/dbt template tag is parsed through bqlang's template support, so a kept template tag is not read as a syntax error. A `<replace_document>` answer is checked only where it differs from the query: each change in the line diff widens to the statements on its lines, and those regions are parsed one by one. On a 240 KiB query with one changed statement, the check took 4–6 ms in the VM instead of 1.7 s for the whole query. Without the statement list from bqpls, the whole query is parsed.

### Formatting

Before the diff is shown, bqlang's formatter formats the answer, using the query's `.bqlang/config.toml`, whether or not the original was formatted. Formatting is a best effort: text that does not parse stays as the model wrote it, and no error or warning is shown for it. Only the parse check below reports a statement the answer broke.

- An answer that replaces the whole query is formatted whole: a `<replace_document>` answer, a statement or selection that is all of the query but blank space and semicolons, or an answer inserted into an empty query.
- An insert, a selection or a `<replace_statement>` answer inside a statement is formatted as that statement; the rest of the query keeps its layout.
- A query over 128 KiB (`wholeFormatBytes`), or one that does not parse whole, such as a draft with an unfinished statement elsewhere, is formatted only on the statements the answer changed, each keeping its own final semicolon and newline.
- A fragment outside any statement bqpls reported stays as written.

### Cost

The review puts the change in the document, so bqpls re-estimates the query as it does after any edit, and the status bar's estimate shows the new cost when `bigquery_api_enabled` is on. Compose adds no cost check of its own. An AI rewrite can drop a partition filter, but so can a hand edit or a paste, so the warning when the estimate jumps belongs to the editor's cost display and covers every edit: see "Cost-change warning" in the roadmap.

### Privacy and first use

Compose sends the whole target statement and the schemas of the tables it uses to the agent's provider: Kiro to AWS, Antigravity to Google. A query's `WHERE` clauses can hold literal emails, identifiers or customer names, so the first time each backend is used in a launch the box shows a one-line notice above the instruction field — "Compose sends this query and its table schemas to AWS (Kiro)" — with an **OK** that dismisses it for the launch and a link to the `send_schemas` and `agent` settings. The notice states a fact; it is not a consent gate, and Send stays available. The `send_schemas = false` setting drops the table block but still sends the query text.

## Agent tools

Compose gives the agent two read-only tools, `describe_table` and `search_tables`, so the model can fetch a schema the table block lacks instead of guessing a name. Neither tool runs a query or costs money. bqui, not the model, checks the answer against BigQuery with a dry run.

### Transport

ACP lets the client name MCP servers in `session/new`, and every CLI starts them and pass their tools to the model. A probe on 2026-12-01 ran agy 1.5.21 with Gemini 4 Hydrogen (Low) and Kiro 3.7 with Claude Haiku 4.5, each against a stub server whose table had an invented column `zq_status_cd`. Both models called the tool before answering and wrote the invented column into their SQL.

- **Server:** `{"name": "bqui", "command": <bqui executable>, "args": ["--compose-mcp"], "env": [...]}`, a stdio server. agy advertises no HTTP transport, so stdio serves both CLIs. The child process is bqui itself in a helper mode, as with `--fake-acp`. It connects back to the app over a Unix socket in the Compose folder, which is mode 0700, and presents the token bqui put in its environment for that session. Each agent session gets its own random token, revoked when its box closes, and a call is served only for the turn of the box whose token it carries; the app refuses any other client.
- **Kiro:** the agent file lists `tools: ["@bqui"]` instead of `tools: []`. Before the first call Kiro runs its own "Tool Load" step, which asks no permission.
- **Antigravity:** no change; the empty `--gemini-dir` already hides the user's own servers.
- **Codex:** no change; the isolated `CODEX_HOME` hides the user's own servers. The adapter takes stdio servers from `session/new`. Every model Codex offered on 2026-12-10 is marked `code_mode_only`: the model gets one `exec` tool that runs JavaScript in a V8 isolate, and calls `mcp__bqui__describe_table` from inside it. With bqui's `config.toml` that isolate reaches only bqui's two tools, `apply_patch`, `clock__curr_time` and the three MCP resource readers. The isolate reserves more address space than an 8 GB `ulimit -v` allows; under that cap every `exec` failed with "code-mode host transport failed", and the model answered that the catalog was unavailable.

### Permission rule

bqui allows a `session/request_permission` (with `allow_once`) only for its own server's tools and refuses every other request, as today. agy names the tool in `toolCall.name` (`mcp_bqui_describe_table`). Kiro titles the request `@bqui/describe_table` and adds `_meta.kiro.serverName = "bqui"`. codex-acp first reports the call as a `tool_call` titled `bqui: describe_table` with `rawInput` `{"server": "bqui", "tool": "describe_table", "arguments": {...}}`, then asks with a request that carries only that call's `toolCallId`; bqui names the request from the turn's `tool_call` with that ID, and only when that `rawInput` holds exactly `server`, `tool` and `arguments` and the title agrees with it, the request carries no title, input, content or locations of its own and no kind other than `execute`, and no earlier request used that call: each call is approved at most once. A later `tool_call` with that ID replaces the call, and one that names no tool clears it; a `tool_call_update` with its own title or input does the same. In the live run Codex asked no permission for `search_tables` or `describe_table` and sent no `tool_call` for them, so this path is tested against the fake agent only; the box's tool status still comes from bqui's own server. bqui matches on the name and the server, never on the title alone.

### Tools

| Tool | Input | Source | Result |
| :--- | :--- | :--- | :--- |
| `describe_table` | `table`, a dotted path | `bqpls/documentTables` with the path as an extra ref, resolved with the query's default project and dataset | the table block entry for that table, in the same DDL-like text |
| `search_tables` | `words` | the catalog cache in bqpls and the datasets already loaded in the Explorer; no listing calls | up to 30 table paths with their type, and the matching column names where the schema is cached |

On a cache miss `describe_table` waits for the fetch that bqpls starts in the background. It asks again every 250 ms for up to 5 s, then answers "schema not loaded". The `search_tables` tool stays inside what bqui already holds, because listing every dataset of a project has no useful bound.

### Bounds and progress

- **Calls:** at most 6 tool calls per turn. Past the limit the server answers "Tool limit reached; answer with what you have".
- **Result size:** 16 KiB per call, cut at a table boundary with a note.
- **Timeouts:** each `tool_call` and `tool_call_update` event counts as activity for the 30 s silence timeout. The 180 s total and the 60 s first-text timeouts stay as they are.
- **Box:** while a call runs, the box shows the event's subject, such as "Looking up shop.sales.orders…".

### Setting and cost

The setting `tools = true` in `[ui.compose]` turns the tools on, and it is the default. With `tools = false` bqui sends `"mcpServers": []`, and Kiro's agent file keeps `tools: []`, as today. The tool descriptions make every prompt longer, whether a call happens or not. In the probe a Kiro prompt with one call cost 0.028 credits, against 0.008 without tools, and Kiro counted about 4,500 tokens of tool descriptions. The agy prompt read 12,828 input tokens; a short prompt without tools (`TestLiveAntigravity`, the same day) read 10,161.

### Dry-run check

When `bigquery_api_enabled` is on, bqui dry-runs the edited statement after the parse check passes. It also dry-runs the statement as it stood before, unless bqpls holds a recent estimate for that text. A rejection counts only when the result fails and the original did not, or when the original was empty, as for a new query. Errors already present, temp tables made by an earlier statement, query parameters and template tags therefore never block a result. A statement that holds a template tag is skipped. The review opens at once and shows "Checking with BigQuery…" until the dry run returns. A new rejection appears in the review as BigQuery's message with a **Fix** button, which sends that message as a follow-up turn. bqui sends no automatic retry, because an answer would replace a review the user is reading. Byte estimates stay with the editor-wide "Cost-change warning".

The model gets no dry-run tool, for four reasons:
- To check an `<insert_at_cursor>` fragment, the model would retype the whole statement, and the dry run would check that copy rather than the applied text.
- A model that has written the whole statement tends to answer with `<replace_statement>`, which widens the diff.
- An unfinished draft elsewhere in the statement fails the dry run for reasons the request did not touch, and small models then rewrite unrelated code or answer instead of editing.
- Each call costs a round trip to BigQuery plus another model turn.

### Deferred

A tool `sample_values(table, column)` would show a column's distinct values, such as the status codes in use. It runs a billed query and sends row data to the agent's provider, so it waits for an explicit opt-in setting and a byte cap.

### To verify on real CLIs and BigQuery

- Whether Kiro's "Tool Load" step can load tools other than `@bqui` when the agent file names only bqui's server. (Starting `bqui --compose-mcp` from inside `bqui.app` on macOS is verified in the VM smoke `compose-mcp-tools`.)
- How long the dry run takes from the VM and the Mac Mini against live BigQuery, and whether the review should wait for it on small statements.

## Settings

Compose reads `[ui.compose]` from the user file only. A folder's `.bqlang/config.toml` must never choose which program bqui runs.

```toml
[ui.compose]
agent = "auto"                 # "auto", "kiro", "agy", "codex", a key under [ui.compose.agents], or "off"
first_text_timeout = "60s"
silence_timeout = "30s"
total_timeout = "180s"
send_schemas = true
format_result = true
tools = true
rules = "~/notes/sql-rules.md" # optional, at most 64 KiB
keep_warm = "30m"              # how long a CLI keeps running after its last box closes; "0s" stops it at once

[ui.compose.agents.kiro]
command = ["/Users/me/.local/bin/kiro-cli", "acp"]
model = "claude-haiku-5.5"
effort = "high"                # "none", "minimal", "low", "medium", "high", "xhigh", "max" or "ultra"; the nearest level the model has

[ui.compose.agents.agy]
model = "claude-opus-5-5"      # a model Antigravity lists per level, named without the level
effort = "medium"

[ui.compose.agents.codex]
command = ["npx", "-y", "@agentclientprotocol/codex-acp"]  # when codex-acp is not installed
model = "gpt-9-mini"        # Codex lists gpt-9-mini[low], gpt-9-mini[medium], ...
effort = "low"
```

The `kiro`, `agy` and `codex` profiles work without an agents table. A table only overrides the command, the model or the effort. A `model` that is a full ID the agent lists, such as `gemini-4-hydrogen-low`, is used as written and `effort` is ignored. A settings change stops the running CLI; the next Compose starts the new one. A change of `model` or `effort` alone keeps it running, since each session selects its model when it opens. An invalid value is reported as a configuration warning and that key keeps its default, as with `[ui.editor]`.

The app changes the common keys too, and writes them back into the same file:
- **Settings window (⌘,):** a Compose section on the User tab with a row for each `[ui.compose]` key; `agents` opens in the TOML view. The agent menu lists the profiles the user file defines. The section ends with the CLIs that run and how much memory each holds, with **Stop Agents Now**. Each change is written at once, as everywhere in the window (see [settings-window.md](settings-window.md)).
- **Query ▸ Compose Agent:** the agent choices as checked items, and **Stop Agents Now**.

bqui changes only the lines of the keys it sets, so comments, other keys and other tables stay as they were. It parses the result before writing it and replaces the file atomically. It refuses a file that already has a TOML error, or that defines these keys as dotted keys or an inline table, and leaves that file as it was.

**Status bar.** A Compose segment on the right of the status bar, just left of the billing project, names the agent and model in use, such as "✦ Kiro · Claude Haiku 4.5". Its menu lists the models the agent's last session offered, with the one in use checked. A model with effort levels opens a submenu of its levels instead of being chosen at once. Choosing a model or a level writes `model` and `effort` into that agent's `[ui.compose.agents.<key>]` table, and the next box uses it; the box's own pickers write the same keys. The menu also holds the agent choices, a Ghost Text submenu, Stop Agents Now and Compose Settings. Ghost Text sets when AI ghost text runs (Off, the default, On Request or Automatic) and its source (the Compose agent or Kiro's autocomplete API), as [ghost-text.md](ghost-text.md#modes) describes; Query ▸ Ghost Text shows the same items. Before the first box of a launch the agent has not listed its models, so the menu shows only the configured or default one. While the agent's CLI cannot start (not logged in, not found, crashing), the segment shows ✕ instead of ✦, such as "✕ Antigravity", and the menu and tooltip begin with the reason; a failed request does not count, since the CLI works. The next successful start, including a retry on return, brings back ✦.

**Memory.** A warm CLI is a separate process with its own memory. On the Linux host, with one open session, Kiro held about 404 MiB (`kiro-cli` plus a `node` child) and Antigravity about 188 MiB. The `keep_warm` setting trades that memory against the start time of the next Compose, about 1.3 s; the default of 30 minutes keeps a working session fast. Stopping a CLI returns all of its memory: **Stop Agents Now** stops every CLI, and `agent = "off"` stops them, ends any open box with a message, and returns bqui's freed heap to the system. What Compose keeps inside bqui is small: the open box's snapshot of the query, and the parser memory it shares with bqpls, which the check no longer grows on large queries.

## Bounds

| Input or structure | Bound | At the bound |
| :--- | :--- | :--- |
| Query text sent | 256 KiB | sends the target statement plus 100 lines on each side; `replace_document` is refused |
| Reply | 1 MiB | stops the request: "Reply over 1 MiB" |
| Table block | 20 tables, 500 columns each (nested fields count), 200-char descriptions, 64 KiB total | notes the cut, such as "(37 more columns omitted)" |
| Agent tool calls | 6 per turn; 16 KiB per result; `describe_table` waits at most 5 s for a fetch; `search_tables` returns 30 tables | the server answers "Tool limit reached", or cuts the result with a note |
| Table names looked up | 16 from the instruction, 8 picked from table menus | later names are not looked up |
| Wait for the agent's model catalog | 5 s when a box opens, only while the agent lists one model or none and not the configured one | selects what the agent lists, with the "unavailable" warning |
| Tables picked from table menus | 8 per box; a name over 1 KiB is dropped | the box says it takes at most 8 tables |
| Model switch from the box | 15 s | keeps the old model with a warning |
| Brief | 4,000 tokens | a unit test fails |
| User rules file | 64 KiB, read with `fsbound.ReadFile` | error naming the limit |
| Turns (the first request, refinements and answer rounds) | 10 per box | offers a fresh start |
| Questions per round | 6 questions, 8 options each; 500 characters per question, 200 per option, 2,000 for the intro | the window shows the first ones and notes the cut |
| Answers of a round | 2,000 characters per field, 16 KiB in all | the window refuses Submit and names the limit |
| Automatic retries after a parse failure | 1 per answer | opens the review with "Result doesn't parse" |
| Compose requests | 1 app-wide | a new one discards the old, with a notice |
| CLI processes | 1 per profile; stopped `keep_warm` after the last box closes (30 min by default) | started again on demand |
| CLI start (`initialize` plus `session/new`) | 15 s | process killed: "did not start within 15 s" |
| CLI restarts | 3 failed starts per minute | "Compose unavailable" until Retry or a settings change |
| One JSON-RPC line from the CLI | 2 MiB; the largest seen was 613 KB, from a Kiro that loaded 1,513 user skills | process killed: malformed message |
| Messages per request | 10,000 | request cancelled |
| Unknown or unmatched messages per request | 100 | treated as a malformed stream |
| Binary lookup through the login shell | 3 s, once per launch | falls back to the fixed folders |
| CLI stderr | 64 KiB ring buffer, copied to the log | oldest bytes dropped |

## Modules

- `internal/acp`: ACP client and process supervisor. It covers `initialize`, `session/new`, model and config selection, `session/prompt`, `session/cancel` and permission refusal. It also owns the warm process, idle stop, crash restart and the stderr ring.
- `internal/compose`: everything that does not need macOS, tested on Linux. The pure parts build the prompt, render the table block, parse the streamed tags, check and format the answer, and run the three-way merge; the agent profiles, the settings and the embedded briefs live here too, and so does `Ghost`, ghost text's agent backend. `Service` finds and starts the CLIs, one supervisor per profile, and `Controller` turns the page's compose messages into service calls on goroutines; its tests drive the fake agent.
- `internal/editor/web/bqui-compose.js`: the box, an overlay widget drawn over a view zone, the review's decorations, the Run guard and the switch between queries.
- `internal/ui/composewindow_darwin.go`: the Compose window, built when the agent asks and released when it closes.
- `internal/ui/compose_darwin.go`: the controller's host (the bridge to the page, bqpls and the query's print options), the menu item and the settings.
- bqlang (since v1.5.1): the `bqpls/documentTables` request; a bqpls without it leaves the table block out.

## Testing

- **Fake agent:** `cmd/fakeacp` is an ACP agent in Go that replays scripted scenarios: delays, chunked text, tool requests, crashes, empty, malformed and oversized replies, and each scope tag. It also covers every row of the failure table: exit during start, non-JSON output, a wrong protocol version, a hang, auth-required and quota errors, an unknown model, a 2 MiB line, a notification flood, and death mid-request. It records every prompt it receives, so tests check the brief, the markers and the table block, crossing each bound with a control just under it.
- **Host tests:** the ACP client and supervisor run against the fake agent. The merge, the tag parser and the prompt builder are tested as pure functions against golden files.
- **Live tests** (build tag `live`, run by hand): the ACP client against real `agy` and `kiro-cli` on the Linux host. Each Kiro run costs credits on the 50-credit free tier, so the suite stays small.
- **No CLI at all:** a host test and a smoke check run with an empty `PATH` and `agent = "auto"`. The app must launch, run queries and open the box with the "No agent found" message. A second check points `command` at a binary that exits at once.
- **VM smoke:** the UI runs only on macOS. The VM target `make vm-smoke` runs the bqui binary itself as the fake agent (`--fake-acp`) and drives the box: open, an edit under review, Run held during the review, Accept, Stop, a text answer, Discard, a deleted session per closed box, and a round of questions answered in the Compose window that ends in a review. Timeouts and conflicts are covered by the host tests of `internal/acp` and `internal/compose`.

## To verify during implementation

- Codex on macOS, and on Linux: that a token refresh writes through the `auth.json` link, that Codex refuses an `apply_patch` once bqui refuses its permission request, and the memory held by the `node` adapter plus `codex app-server`.

- Kiro isolation on macOS. The `HOME` override was verified on Linux only. On macOS Kiro's data folder is probably `~/Library/Application Support/kiro-cli`, and the login might live in the keychain instead, which a different `HOME` does not hide. One run on a Mac settles both.
- How each CLI reports exhausted credits or a rate limit.
- Whether provider prompt caching carries across new sessions, which decides what the brief costs per box.
- How the answer feels on a long statement: a 300-line `<replace_statement>` streams for many seconds on a small model. The find/replace tag under [Roadmap after the first version](#roadmap-after-the-first-version) waits on this measurement.

## Rejected alternatives

- **Open Terminal** beside Copy command in the login error: the user pastes the copied command into a terminal of their choice. Opening Terminal.app with the command typed in needs AppleScript or a `.command` file, and many users work in another terminal.

- **Print mode** (`agy -p`, `kiro-cli chat --no-interactive`): each request starts a process, and Kiro's headless mode can run tools only with `--trust-all-tools`. ACP gives a warm process, streaming, cancel and permission refusal.
- **Vendoring the whole skill:** its own files are about 820 KB and the fetched Google docs 5 MB, more than a small model's context.
- **Streaming the answer into the document:** it fights concurrent typing, and the scope is not known until the opening tag.
- **One long-lived Kiro session** to avoid saved-session clutter: context would grow with every Compose and earlier queries would leak into later answers.

## Measurements

These are single runs on 2026-11-28 from the Linux host, network-bound, with the prompt "add a HAVING clause" on a four-line query, in an empty folder. They guided the design; they are not benchmarks.

| Call | Time |
| :--- | :--- |
| `agy -p`, default model (Gemini 4 Neon High) | 118 s |
| `agy -p --model gemini-3.8-flash-low` | 5.9 s |
| `agy acp` start + `initialize` / `session/new` | 0.1 s / 1.1 s |
| `agy acp`, Flash Low, per prompt | 4.0–4.7 s |
| `kiro-cli chat --no-interactive --model claude-haiku-4.5` | 4.75 s |
| `kiro-cli acp` start + `initialize` / `session/new` | 1.3 s / 0.7 s |
| `kiro-cli acp`, Haiku 4.5, per prompt (first text) | 2.1 s (1.7 s), 3.2 s (2.8 s) |

| Antigravity ACP variant | Input tokens per prompt |
| :--- | :--- |
| default | 34,067 |
| `--include-default-customizations=false` | 34,062 |
| `--gemini-dir <empty>` | 9,838 |

These Kiro runs on 2026-11-29 used Claude Haiku 4.5 and the bqui agent selected with `_meta.kiro.modeId`. The credits are Kiro's own per-turn report.

| Kiro ACP variant | Skills loaded | Tool tokens | Credits per prompt |
| :--- | :--- | :--- | :--- |
| default agent, user `HOME` | 1,513 | 77,968 | 0.113 |
| bqui agent, `disableInheritingDefaultResources` in the workspace | 1,513 | 77,442 | 0.115 |
| bqui agent, `HOME` in bqui's folder | 0 | 4,412 | 0.008 |

Real answers through Compose, on 2026-11-29: the `live` test `TestLiveCompose` sent five tasks through the whole path (brief, table block, markers, reply parser, parse check) to Antigravity 1.5.20 with Gemini 3.8 Flash (Low), from the macOS VM with bqui's empty `--gemini-dir`. Every reply carried exactly one scope tag, no Markdown fences and no markers, and every result parsed.

| Task | Reply | First text |
| :--- | :--- | :--- |
| keep users with more than 10 events (cursor) | `<insert_at_cursor>` `HAVING COUNT(*) > 10` | 2.15 s |
| move the subquery into a CTE | `<replace_statement>` with a summary; the partition filter kept | 2.19 s |
| count distinct sessions instead (selection) | `<replace_selection>` `COUNT(DISTINCT session_id) AS session_qty` | 2.54 s |
| what does this query count? | `<answer>`, no edit | 2.21 s |
| also select session_id, under `{{ ref('events') }}` | `<insert_at_cursor>` `, session_id`; the template tag kept | 2.02 s |

The model inserted the `HAVING` without a newline, so it joined the `GROUP BY` line; the formatter tidies that.

On 2026-12-01, Antigravity 1.5.21 no longer offered Gemini 3.8 Flash (Low), so a box fell back to the CLI's default, Gemini 4 Neon (High), with a warning. The smallest model it offered was Gemini 4 Hydrogen (Low), which became the default. From the Linux host, `TestLiveCompose` ran its 12 tasks once on the new default and all passed; each reply took 2.4–4.1 s.

On 2026-12-04, Antigravity 1.5.23 listed each model once per effort level it supports: Claude Opus and Sonnet 5.5 at Low, Medium and High, and Gemini 4 Neon and Hydrogen with XHigh as well. The pickers group those levels under one model. Kiro's engine 3.8.2 gives each model choice its levels in `_meta.kiro.effortLevels`, and offers the `effortLevel` option once such a model is selected; no model on the Linux host's account had levels, so they are tested against the fake agent only. Kiro 3.8.0 also no longer lists its models in `session/new`; the list comes only in the reply to `session/set_config_option`, which accepts any value without an error. Before bqui read those replies, it found no models, refused the configured `claude-haiku-4.5` with "unavailable; using the agent's default", and every Kiro box ran on Kiro's `auto`. bqui now sets `autopilot` first and selects the model from that reply's list. While Kiro's model catalog has not loaded, which one live run hit on 2026-12-04, its replies list only the current model and the catalog arrives later as a `config_option_update`. bqui applies those updates, and a box whose configured model is missing from a list of one model waits up to 5 s for the catalog; `TestLiveModels` against kiro-cli 3.8.0 lists 8 models and selects `claude-haiku-4.5` with no warning.

The same day, at the user's request, Kiro's default moved to Claude Haiku 5.5 at effort High: Haiku 5.5 at its lowest level answered Compose requests poorly on the corporate account, where Kiro offers it. Haiku is a Kiro model only; Antigravity lists none. The Linux host's Kiro account lists no Haiku 5.5, so the profile falls back to `claude-haiku-4.5` without a warning. The Haiku 5.5 default has not been measured with `TestLiveCompose`, and its ID, `claude-haiku-5.5`, comes from the model policy example on Kiro's enterprise page (https://kiro.dev/enterprise/), which lists `claude-sonnet-5.5`, `claude-haiku-5.5` and `claude-opus-5.5`. Kiro's model docs give display names only, and the Linux host's catalog spells Haiku 4.5 the same way (`claude-haiku-4.5`). The corporate Mac's model menu remains the final check.

On 2026-12-10, `codex-acp` 2.13.0 (bundling codex-cli 0.172) ran from the Linux host on a ChatGPT login linked into bqui's `CODEX_HOME`. The `initialize` reply lists `systemPrompt` among the session capabilities, so the brief goes in `session/new`. The `session/new` reply lists every model once per level, such as `<model>[low]` named "<Name> (low)", with levels from `low` to `ultra`; bqui added `ultra` to its levels. With no model set, the box ran Codex's own default model at `low`, from bqui's `config.toml`. The live test `TestLiveCompose` passed 11 of its 12 tasks, each reply taking 2.2–7.7 s. The failing task, "new query below", asks for a second query after the first: at `low` the model replaced the statement in five of five runs when the prompt carried a table block, and inserted the query in five of five without one. At `medium` it inserted the query in three of three runs with the table block, at about 7 s a reply against 3–5 s at `low`. The live test `TestLiveGhost` passed, with suggestions in 1.6–2.4 s and a request after a cancel answered normally. A box asked to find a table by description called `search_tables` and then `describe_table` from Codex's `exec` tool, and answered with the columns only that call returns, in 10–13 s.

The same day, at the user's request, Codex's default became the cheapest model at its highest level: GPT-6 Luna, at $0.10 per million input tokens and $0.50 per million output tokens in December 2026 (third-party price lists; GPT-5.6 Luna, the fallback, costs about $1.20 per million output tokens), at `max`, the highest level it lists. The profile asks for `ultra`, so a later Luna that lists `ultra` gets it. A fallback model now takes the profile's effort, where it took the agent's default before. On the Linux host, `TestLiveCompose` passed 9 of 12 tasks at `max`, with replies in 6–31 s: both "new query below" tasks replaced the statement, and "empty query" asked a question about the time range. Ghost suggestions took 6–20 s. The same model at `low` passed 10 of 12, failing only the two "new query below" tasks, with replies in 2.3–6.2 s and ghost suggestions in 1.0–4.1 s, apart from one 16.5 s request. At the user's request, ghost text now runs at `low` with every agent, whatever the Compose effort is ([ghost-text.md](ghost-text.md#agent-backend)).

## Roadmap after the first version

- **An evaluation set.** Choosing the brief, the model and the scope rules is guesswork without measurement. A fixed set of 15–20 SQL tasks, each with automatic checks — the result parses, it uses only real columns, it follows the house style, it picks the expected scope — run by hand against both CLIs before the brief or the default model changes. Each run spends credits, so it stays manual, and it also serves ghost text.
- **A diagnostic command.** The command `bquictl compose check` finds the CLI, starts it, confirms the login, sends one tiny Compose prompt and one ghost-text request, and prints what failed. At a slow or locked-down workplace it is the quickest way to see why Compose or ghost text shows "unavailable" without reading logs. It shares the detection and failure classification with the app.
- **Topic chapters:** keyword heuristics that add one reference chapter, capped at about 15 KB, for less common features. Pipe syntax (`|>`), DML (`MERGE`), BigQuery ML (`CREATE MODEL`), graph queries (`GRAPH_TABLE`), AI functions (`AI.GENERATE`) and differential privacy (`WITH DIFFERENTIAL_PRIVACY`) are the first candidates.
- **Find/replace edits:** a `<edit><find>…</find><replace>…</replace></edit>` tag, repeatable, so the model returns only the changed lines of a long statement. A 300-line statement is about 4,000 output tokens, which may take 15–25 s on a small model (not yet measured); a join swap changes a few lines of it. Small models sometimes copy the find text inexactly, so this tag waits for a measurement of hit rate and latency against `<replace_statement>` on real queries, and a find text that does not match exactly falls back to asking for `<replace_statement>`.
