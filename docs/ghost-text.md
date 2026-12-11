# Ghost text: inline completions in the editor

Ghost text shows a grey suggestion after the cursor that Tab accepts. bqui fills it from two layers. The first is bqpls, bqlang's language server running inside bqui, which knows the query's structure and schemas, costs nothing and runs automatically. The second is AI completion, which asks nothing until the user presses ⌃\ by default, with two sources:

- **The Compose agent** (`ai_source = "compose"`, the default): the agent CLI that Compose runs ([compose.md](compose.md)), in a session of its own with the GoogleSQL guide that Compose's brief carries. It sees up to 32 KiB of the query, the table schemas and the temp tables, and answers with several lines when the query calls for them. A warm Kiro answered in 1.1–1.5 s on 2026-12-09, with Claude Haiku 4.5 at 0.40× credits; each request spends agent credits.
- **Kiro's autocomplete API** (`ai_source = "kiro_api"`): an answer within a few hundred milliseconds from 10,240 characters around the cursor, usually short.

The editor implements both sources. The Kiro client passed a live service check on 2026-11-29, and the agent source a live run on 2026-12-09 ([Agent backend](#agent-backend)). Editor integration tests use synthetic queries, a loopback service and a fake agent.

## Keys

The keys follow VS Code, Kiro and Cursor. The editor uses the Tab rules in [the vendored Monaco build](../internal/editor/web/monaco/VERSION).

| Action | Key | Rule |
| :--- | :--- | :--- |
| Accept all | Tab | Monaco accepts only while ghost text is visible, the suggestion list is closed, nothing is selected, no hover has focus, and the suggestion does not start with less indentation than one Tab. Otherwise Tab indents or accepts the list item, as today. |
| Accept one word | ⌘→ | only while ghost text is visible and the cursor sits right before it; otherwise end of line |
| Accept one line | ⌘↓ | Monaco's `acceptNextLine`, which has no default key; bqui binds it while ghost text is visible |
| Reject | Esc, or keep typing | a typed character that matches the ghost text keeps it; any other character drops it |
| Ask now | ⌃\ | the command `bqui.askGhostText` (Query ▸ Ghost Text ▸ Ask for AI Completion) requests up to four different AI suggestions at the cursor and shows the first. While the suggestion list is open, it asks nothing: the status bar says to close the list with Esc first. While AI ghost text is off, the status bar says so, and an ask that shows nothing says why: the source's problem, or no suggestions. While a suggestion from ⌃\ shows, the status bar names it as x/y, such as `suggestion 2/4`, until it is accepted, dismissed or typed away |
| Next suggestion | ⌃\ again | over an AI suggestion, shows the next one without another request, wrapping around after the last. Typing over a suggestion keeps the others that start with the typed text, and x/y counts only those. Over the only suggestion, the key asks nothing and the status bar keeps `1/1`; over an automatic suggestion, it asks for alternatives |
| Move in the suggestion list | ⌃N, ⌃P | Monaco's own Mac keys, like ↓ and ↑. Without the list they move the cursor a line down or up, as in any macOS text view |

Ask now takes ⌃ where VS Code, Kiro and Cursor use ⌥\: on layouts such as Dvorak, ⌥ with a character key types an accent and the key never arrives. As a bqui command, it can be rebound in [keybindings.json](keybindings.md).

The ⇧Tab binding in Monaco applies only to "next edit" suggestions elsewhere in the file. bqui shows only ghost text at the cursor, so ⇧Tab keeps outdenting.

bqui shows no ghost text and sends no request in four cases:
- **Snippet active:** Monaco's placeholder jump has lower priority than accepting ghost text, so ghost text would take Tab away from the placeholders.
- **Suggestion list open:** Monaco hides ghost text anyway, so a request would be wasted.
- **Text selected:** there is nothing to complete.
- **Compose busy at the cursor:** the Compose box or a change under review is in that area.

## Modes

The `[ui.completion]` settings pick when each layer runs, which source the AI layer asks, and how long a pause in typing must be before it asks. [settings.md](settings.md#uicompletion) lists the keys with their ranges, generated from the settings schema:

- `bqpls`: `"automatic"` (the default) or `"off"`, after a `bqpls_delay` pause (150 ms). It applies while `ai` is not `"off"`.
- `ai`: `"off"`, `"on_request"` (the default) or `"automatic"`.
- `ai_source`: `"compose"` (the default) or `"kiro_api"`.
- `agent_delay` (1 s) and `ai_delay` (300 ms): the automatic pause for the agent and for the autocomplete API. The agent's pause is longer because each request spends agent credits.

The AI modes:
- **Off:** no ghost text at all: no AI request, and bqpls' ghost text hidden too, so the menu's Off means what it says.
- **On request:** the default. bqpls' ghost text shows, and the AI layer asks only when the user presses ⌃\, so ordinary typing sends nothing. Each request sends query text and table schemas to the vendor and spends the account's quota or credits, and some workplaces restrict where query text may go: the first one in a launch waits for the permission notice below.
- **Automatic:** asks after a pause in typing, only when bqpls has nothing at the cursor.

The status bar's Compose pull-down holds a Ghost Text submenu: Off, On Request and Automatic, then the source, Compose Agent or Kiro Autocomplete API. Query ▸ Ghost Text shows the same items, built from the same list (`compose.GhostMenu`). Both write the user file. When the source in use cannot answer, such as an agent that is not logged in, the submenu starts with the reason, and the health popover's Autocomplete row turns to an error with it.

Before the first AI completion in a launch, the status bar's message area asks for permission, once per source. For the autocomplete API it asks to send nearby SQL, the filename and table schemas to AWS (Kiro); for the agent, to send the SQL around the cursor and table schemas to the Compose agent, with a reminder that each request spends agent credits. Clicking the notice allows that source in every window for the rest of the launch. In on-request mode, press ⌃\ again at the desired cursor. In automatic mode the next eligible typing pause can trigger a request.

## Layer 1: bqpls

bqpls answers LSP 3.18's `textDocument/inlineCompletion` request with suggestions it derives with certainty from the parsed query and the catalog cache, such as the `GROUP BY` expressions of a `SELECT` or the closing `END` of a `CASE`. bqlang has served the suggestions since v1.5.1.

On the bqui side, the editor asks bqpls after a `bqpls_delay` pause (150 ms by default) through the page’s LSP transport. When bqpls has a suggestion, bqui shows it at once and asks the AI nothing, even in automatic mode. An empty answer passes the turn to the AI layer, if that layer is in automatic mode.

## Layer 2: AI completion

The editor receives one completion function per source from the app. Each request carries the bounded text around the cursor and the table block; the autocomplete API also gets the base filename, and the agent the temp tables. The page takes its context windows and its wait from Go (`ghostLimits`), so the two sources cannot disagree with the page about them.

### Agent backend

The type `compose.Ghost` asks the Compose agent, through `internal/acp` and the Compose service's warm CLI. It reuses the profile and model that Compose uses, the detection and launch, the isolation from the user's Kiro setup, the table block and the failure classification. It adds only what a completion needs:

- **Its own agent and brief.** Beside `bqui-compose.md`, bqui writes `bqui-complete.md` into the Kiro workspace with `tools: []`, and selects it with `_meta.kiro.modeId`. Antigravity takes the brief through `_meta.antigravity.systemPrompt.append`, Codex through `systemPrompt` in `session/new`, and any other agent before the first prompt of each session. The brief is the GoogleSQL guide that Compose's brief carries ([`brief/guide.md`](../internal/compose/brief/guide.md)), under a contract of its own ([`brief/complete.md`](../internal/compose/brief/complete.md)): one `<completion>` tag that holds the text to insert at `⟦CURSOR⟧`, several lines when the query calls for them, or nothing. When the request carries `<alternatives>N</alternatives>`, the reply holds up to N tags, each a real alternative. It has no scope tags, questions or `<answer>`. The user's rules file applies to both briefs.
- **Low effort.** The completion session asks for the `low` effort level, whatever effort Compose uses: a suggestion is useless after a few seconds. On 2026-12-10, Codex's default model at its `max` level took 6–20 s per suggestion, and the same model at `low` took 1.0–4.1 s in all but one request ([compose.md](compose.md#measurements)). A model without `low` gets its nearest level below, such as `minimal`, else its lowest level, and a model without levels is used as it is. Only the effort changes: the session keeps Compose's model, and the Compose boxes, the status bar and `[ui.compose.agents.<key>]` keep the user's level. Each agent keeps the model and level per session (Codex in `session/set_model`, Antigravity per model ID, Kiro through its `effortLevel` option), so the completion session never changes a box's level. The info log line `compose: ghost` names the model and the effort used.
- **Its own session.** Ghost text never shares a Compose box's conversation. Each request carries the query around the cursor, the table block with the cursor's statement first, and the `CREATE TEMP TABLE` statements that the cursor's statement names when they lie above the text sent, all inline. The session has no MCP server and refuses every tool request. Since each request stands alone, the session is replaced after 8 requests or 256 KiB, so its context stays small.
- **Parsing.** Text outside the tag is ignored, and so are stray markers and one Markdown fence. A leading newline stays, except after a cursor that starts its line; a trailing newline goes when the text after the cursor starts a line.
- **Cancel.** A keystroke, a cursor move or a document switch cancels the request through its context, and `internal/acp` sends `session/cancel`. In the live run, the request after a cancelled one answered in 1.4 s, as an uncancelled one does. A cold CLI keeps starting in the background, so typing never keeps it from warming up, and the next request finds the session open.
- **Failures.** A missing login, a missing CLI, Compose turned off and repeated start failures block requests until the Compose settings change or Compose is retried, since only those fix them. A timeout, a crash or an agent error shows nothing, adds a status warning after ⌃\, and pauses automatic requests for 1 s, doubling to a minute. A crashed CLI restarts on the next request, as for Compose.
- **Idle.** An idle completion session closes after `keep_warm`, so it never keeps the CLI running longer than Compose would.

Live results on 2026-12-09 from the Linux host, Kiro 3.8.2, one explicit request each (`TestLiveGhost`). The Kiro profile asks for Claude Haiku 5.5 at its High level; this account does not list that model, so the session took the profile's fallback, Claude Haiku 4.5, without levels. A second run took within 0.2 s of these times, except 6.0 s for the cold start. Three of its suggestions were the same; the others chose `LEFT JOIN` and also selected the customer columns, or other aggregates. Both runs compared the `TIMESTAMP` partition column with `CURRENT_DATE()` in the first row, which BigQuery rejects: the guide does not yet cover that mistake.

| Cursor | Suggestion | Time |
| :--- | :--- | :--- |
| after `SELECT o.order_id, `, CLI cold | `o.customer_id, o.order_ts, o.net_amt`, then `FROM` and a partition filter, 4 lines | 4.6 s |
| at the end of the `FROM` line of the orders table | a newline, then `JOIN` of the customers table `ON` its key, 2 lines | 1.3 s |
| on the empty line after `GROUP BY` | ` ORDER BY order_qty DESC` | 1.1 s |
| after `SELECT s.` from a temp table sent in `<temp_tables>` | `customer_id, s.total_net_amt, s.order_qty` | 1.1 s |
| inside an open `CASE` | the remaining `WHEN`, `ELSE` and `END AS order_size`, 3 lines | 1.2 s |
| after a request cancelled at 0.5 s | five lines of aggregates, `FROM`, partition filter and `GROUP BY` | 1.4 s |

### Request flow

1. **Trigger:** the user presses ⌃\, or, in automatic mode, typing pauses for `agent_delay` (1 s) or `ai_delay` (300 ms) after bqpls had nothing.
2. **Context.** For the autocomplete API, referenced table schemas appear as SQL comments in up to 4,096 characters, the SQL nearest the cursor fills the rest of the 10,240-character prefix, and up to 10,240 characters after the cursor follow. The agent gets the [larger windows below](#bounds). See [table metadata](compose.md#table-metadata).
3. **Cancel:** at most one request is in flight. A keystroke, a cursor move or a document switch cancels it through its context, and an answer for an older document version is dropped.
4. **Timeout:** 2 s for the autocomplete API, 20 s for the agent. A later answer is useless for ghost text.
5. **Cache:** the last 20 answers of each source, keyed by a hash of the request. Typing over a suggestion character by character reuses it instead of asking again.
6. **Alternatives:** an answer holds up to four different suggestions, best first, which ⌃\ rotates through. ⌃\ asks the agent for four with an `<alternatives>4</alternatives>` tag after the query; an automatic request asks for one, since each extra completion makes the reply longer. The autocomplete API's response already lists completions: bqui keeps up to four, without empty ones and repeats. Whether the API returns more than one, or takes a field that asks for more, needs a live check (To verify).
7. **Answer:** at most 4 KiB per suggestion from the autocomplete API and 16 KiB from the agent, with CRLF turned into LF and control characters other than tab and newline removed. An empty answer shows nothing.

### Kiro backend

The Kiro IDE 1.5.49 calls a private REST operation, and bqui calls the same one:

```
POST https://runtime.<region>.kiro.dev/generatecompletions
Authorization: Bearer <access_token>
{"fileContext": {"leftFileContent": …, "rightFileContent": …,
                 "filename": "orders.sql", "programmingLanguage": {"languageName": "sql"}},
 "profileArn": <profile_arn>}
→ {"completions": [{"content": …, "references": […]}]}
```

The region comes from the profile ARN. At the user's choice, bqui identifies itself with the Kiro IDE 1.5.49's `User-Agent` and its `x-amzn-kiro-agent-mode: autocomplete` header rather than a `bqui` agent. The `User-Agent` carries the IDE's version and the IDE's own fixed placeholder in place of a machine ID, so the header carries no fingerprint of the machine. The service accepted both identities in the live tests on 2026-11-29: a `bqui/<version>` agent without the agent-mode header, and the IDE's headers (565 ms).

The service also takes `supplementalContexts`, extra files sent beside the document, but bqui does not use them. In single live requests on 2026-11-29 the model ignored a table block sent that way: it invented `SUM(revenue)` for a table whose amount column is `net_amt`. The same block written as comments at the top of `leftFileContent` produced `order_dt, store_id, SUM(net_amt) AS total_revenue`, with the uppercase `AS` the house style asks for.

Live results on 2026-11-29 from the Linux host, one request each:

| Prefix ends with | Suggestion | Time |
| :--- | :--- | :--- |
| `SELECT ` with no tables | `DATE(order_datetime) as order_date, store_id, SUM(revenue) as daily_revenue` | 804 ms |
| `SELECT ` with the table block in the prefix (Go client) | `order_dt, store_id, SUM(net_amt) AS rev` | 845 ms |
| ` GROUP BY ` | none, twice | 574–828 ms |
| a Python function header (control) | the function body | 3.3 s cold, 577 ms warm |

The service returned nothing after `GROUP BY`, which is the case the bqpls layer covers.

The user chose to read the token from Kiro's own files. bqui reads them and never writes to them:

1. **Kiro CLI store:** `data.sqlite3` in the Kiro CLI data folder, `~/.local/share/kiro-cli` on Linux, probably `~/Library/Application Support/kiro-cli` on macOS.
   - bqui opens it read-only with a 1 s busy timeout, through `modernc.org/sqlite`.
   - Table `auth_kv` holds one JSON value under `kirocli:social:token`, `kirocli:odic:token` or `kirocli:external-idp:token`, whichever exists. The fields are `access_token`, `expires_at` (RFC 3339 UTC), `refresh_token`, `provider` and `profile_arn`.
   - When `profile_arn` is missing, `state` key `api.codewhisperer.profile` supplies it as `{"arn": …}`.
2. **Kiro IDE file:** `~/.aws/sso/cache/kiro-auth-token.json`, field `accessToken`.
3. **`KIRO_API_KEY`:** with the header `TokenType: API_KEY`.

Tokens live one hour; the login on 2026-11-28 issued one at 01:44:14 UTC that expired at 02:44:09 UTC. bqui keeps the token in memory, never logs it, and reads the store again when `expires_at` is under 5 minutes away.

bqui never refreshes a token itself. A refresh can rotate the refresh token and invalidate the copy Kiro stores, which would log the user out of Kiro. If the stored token has expired, the AI layer turns off for the launch with "Kiro login expired: run kiro-cli login". The Kiro command that renews the stored login remains an open question.

| Response | Action |
| :--- | :--- |
| 401 or 403 | read the store once more and retry once; then off for the launch, "Kiro login rejected" |
| `ThrottlingException` with `MONTHLY_REQUEST_COUNT` | off for the launch, "Kiro completion quota used up for this month" |
| other 4xx | logged; this request shows nothing |
| 5xx, timeout, network error | this request shows nothing; in automatic mode, pauses of 1 s doubling to 60 s between requests |
| unexpected JSON, store schema changed | off for the launch, "Kiro completion API changed", with the details in the log |

None of these failures shows a dialog or blocks typing. The status bar indicator turns to `✦ unavailable`, and the bqpls layer keeps working.

A suggestion with license references shows the license name in Monaco's ghost-text hover toolbar, so the user sees that the text may come from public code.

## Bounds

The agent's bounds are constants in `internal/compose/ghost.go`, and each has a test that crosses it with a control just under it.

| Input or structure | Autocomplete API | Compose agent | At the bound |
| :--- | :--- | :--- | :--- |
| Query before the cursor | 10,240 characters, table block included | 32,768 code points read by the page, 32 KiB sent | the lines furthest from the cursor are cut |
| Query after the cursor | 10,240 characters | 8,192 code points, 8 KiB sent | the lines furthest from the cursor are cut |
| Table block | 4,096 characters | 16 KiB | whole table lines are cut |
| Temp tables | none | 16 KiB of `CREATE TEMP TABLE` statements | the statements furthest from the cursor are left out |
| One request | 20,480 characters | 73 KiB (`MaxGhostPromptBytes`) | cannot be passed: the parts above add up to less |
| Requests in flight | 1 | 1 | the older one is cancelled |
| Request time | 2 s | 20 s, the wait for a session included | cancelled; nothing shown |
| Answer | 4 KiB per suggestion | 16 KiB as it streams | dropped, or the turn cancelled; nothing shown |
| Suggestions per answer | 4 (`MaxSuggestions`) | 4 (`GhostAlternatives`) | the rest are ignored |
| Session | none | 8 requests or 256 KiB of requests and replies | a fresh session takes the next request |
| Cache | 20 answers | 20 answers | oldest evicted |
| Backoff after errors | 1 s doubling to 60 s | 1 s doubling to 60 s | automatic requests skipped until the pause ends |
| Token store read | 1 s busy timeout, once per expiry window | none: the CLI reads its own login | AI layer off with the reason |

## Modules

- bqlang (since v1.5.1): `textDocument/inlineCompletion` in bqpls.
- `internal/complete` manages the autocomplete API's shared login, cache, auth retry and backoff. The editor gives the local provider first choice on automatic requests.
- `internal/kiroapi`: token reading and the HTTP client.
- `internal/compose`: `Ghost`, the agent backend, with its brief, bounds and session; `GhostTemps` picks the temp tables; `GhostMenu` is the Ghost Text submenu both menus show.
- The Monaco provider in `bqui-ghost.js` uses the existing LSP transport for bqpls and a cancellable app message for AI. It binds ⌘↓, and registers the Ask now action that the keymap's ⌃\ runs. The action keeps the answer's suggestions and rotates through them.

## Testing

- **Token store:** fixture SQLite files with fake tokens cover each key name, a missing `profile_arn`, an expired token, a locked database and an unknown schema.
- **HTTP:** a fake server in Go answers with each response row above, slow answers past 2 s, and oversized answers. The macOS integration test `TestGhostEditor` exercises the editor with a loopback AI service and checks that switching queries cancels a delayed HTTP request.
- **Agent:** `internal/compose/ghost_test.go` drives `cmd/fakeacp` and checks the prompt it receives (guide, query, tables, temp tables), multi-line and empty replies, the low effort level beside a Compose box at its own level, the cancel on a keystroke, session rotation, a crash and a missing login, and every bound. The macOS test `TestGhostAgentEditor` runs the shipped editor with a fake agent: the temp table outside the window arrives, Tab accepts a multi-line answer, a keystroke cancels, a stale answer never shows, and typing in on-request mode asks nothing. The test `TestGhostTextMenu` checks the submenu, its Off default and the Query menu's copy.
- **Keys.** The WebKit test dispatches Tab, ⌘→, ⌘↓ and Esc through Monaco. It also exercises Tab with selected text, an open suggestion list and a snippet placeholder. `TestGhostAskKey` sends ⌃\ and Esc as macOS builds them from the keyboard layout: the hint while the suggestion list is open, the ask after Esc, the rotation with its wrap-around and no second request, typing over alternatives, and the status lines for one suggestion, none and a blocked agent. `TestGhostAlternatives` checks the agent prompt's `<alternatives>` tag and the parsed, deduplicated answers.
- **Live tests** (build tag `live`, run by hand): one autocomplete API request with the real token, and `TestLiveGhost`, five agent requests and a cancel through the real CLI, logging latency and suggestions.

## Editor implementation order

1. **Local completions.** Register a Monaco inline provider for SQL. Send the open model URI and UTF-16 cursor position through the bridge. Honor the local mode and typing delay. Drop a pending answer on an edit, cursor move or model switch, and check the [editor exclusions](#keys) before asking and before display. A Mac smoke check can use a query with no catalog dependencies. After `SELECT CASE WHEN TRUE THEN 1 ELSE 0 `, expect `END`. Immediately after `ELSE `, expect an empty result. Exercise Tab and Esc on a visible suggestion, then verify Tab with a selection, an open list, a snippet placeholder and an alignment stop.
2. **AI on request.** Wire the explicit shortcut, first-use notice and Ghost Text menu to the provider. Reuse the context limits, text cleanup and license names from `internal/kiroapi`. A fake HTTP service can return a multiline suggestion with a license, then hold a second answer while the editor switches documents. Check partial acceptance and license display on the first answer. The second must never appear in the new document. Count requests to verify ordinary typing sends none in the default mode.
3. **Automatic AI fallback.** Wire the remaining settings and Query menu control. Start the AI request only after the pause, an empty local result (or local mode off), and dismissal of the first-use notice. Use a counting fake to check that a local hit costs zero AI requests and that typing through a cached suggestion costs no second request. Exercise cancellation, auth retry, quota exhaustion and transient-error backoff while local suggestions remain available.

The editor steps can all run with synthetic queries and a fake AI service. The account and network checks below require a live installation.

## To verify

- Which Kiro command refreshes an expired token in the store: `kiro-cli whoami`, starting `kiro-cli acp`, or neither. The test: wait for expiry, run the command, and see whether `expires_at` moves.
- Whether completions spend chat credits. The client lists `CODE_COMPLETIONS` as its own usage type, apart from agentic requests and credits; comparing the usage figures before and after ten requests settles it.
- The Kiro CLI data folder on macOS.
- Latency on the Mac and on the corporate network, for both sources.
- How many credits one agent completion spends, and whether the guide in the agent file is cached across requests.
- Whether the autocomplete API returns more than one completion, and whether it accepts a field such as `maxResults` that asks for more.

## Google's completion route

Antigravity's ghost text was traced through the installed binaries on 2026-11-28, and bqui does not use it.

- **IDE:** the Antigravity IDE's built-in `agy` extension registers an inline-completion provider. It starts the language server that `agy` embeds in a hidden local mode, `--hub` with `--hub-port`, launched from `extensions/agy/vscode/extension.js`. The extension then streams requests to `LanguageServerService/HandleStreamingCommand` on 127.0.0.1, with a per-launch CSRF token in `x-codeium-csrf-token`.
- **Request:** the whole document with the cursor offset, diagnostics and the clipboard; the server builds the prompt itself.
- **Model and upstream:** an internal model, `MODEL_GOOGLE_GEMINI_INTERNAL_TAB_FLASH_LITE`. The `agy` binary also contains `v1internal:completeCode` on `cloudcode-pa.googleapis.com`.
- **Gemini Code Assist:** the VS Code extension reaches the same `v1internal` methods through its bundled `cloudcode_cli`.

Every layer is private:
- **Hidden mode:** `--hub` is absent from `agy --help`.
- **Internal names:** the `exa.*` protobuf services and the `v1internal` API.
- **Weight:** each server is a 280 MB process with a startup of up to 60 s, and `agy` updates itself.
- **Credentials:** the Kiro route reads the token the user's own CLI stored. This route would instead drive another product's server, or reuse Google's OAuth client.

A documented Google option stays open for later: the public Gemini API (`generateContent` on the Gemini Developer API or Vertex AI) with a prefix-and-suffix prompt, using the user's own API key or Application Default Credentials.

## Later

- A local model backend (Ollama or llama.cpp with a small coding model) or a documented hosted completion API, such as the public Gemini API with Application Default Credentials, depending on what workplaces allow.
- The fish-style → key as an alternative to Tab, through the planned keybinding settings.
- The evaluation set and the `bquictl compose check` diagnostic in [compose.md](compose.md#roadmap-after-the-first-version), which both cover ghost text as well.
