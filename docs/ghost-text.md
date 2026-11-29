# Ghost text: inline completions in the editor

Ghost text shows a grey suggestion after the cursor that Tab accepts. bqui fills it from two layers. The first is bqpls, bqlang's language server running inside bqui, which knows the query's structure and schemas, costs nothing and runs automatically. The second is an AI completion service; it runs on request by default, and Kiro's completion API is the first backend. The agent CLIs that Compose uses ([compose.md](compose.md)) are not involved: an agent request takes 2–5 s and spends chat credits, while ghost text needs an answer within a few hundred milliseconds, many times a minute.

Status: design agreed with the user on 2026-11-28. The Kiro completion client (`internal/kiroapi`) is built and passes against the live service; the editor side is not started.

## Keys

The keys follow VS Code, Kiro and Cursor, and Monaco 0.57's own rules settle the conflicts with Tab's other jobs.

| Action | Key | Rule |
| :--- | :--- | :--- |
| Accept all | Tab | Monaco accepts only while ghost text is visible, the suggestion list is closed, nothing is selected, no hover has focus, and the suggestion does not start with less indentation than one Tab. Otherwise Tab indents or accepts the list item, as today. |
| Accept one word | ⌘→ | only while ghost text is visible and the cursor sits right before it; otherwise end of line |
| Accept one line | ⌘↓ | Monaco's `acceptNextLine`, which has no default key; bqui binds it while ghost text is visible |
| Reject | Esc, or keep typing | a typed character that matches the ghost text keeps it; any other character drops it |
| Ask now | ⌥\ | requests an AI suggestion at the cursor |

The ⇧Tab binding in Monaco applies only to "next edit" suggestions elsewhere in the file. bqui shows only ghost text at the cursor, so ⇧Tab keeps outdenting.

bqui shows no ghost text and sends no request in four cases:
- **Snippet active:** Monaco's placeholder jump has lower priority than accepting ghost text, so ghost text would take Tab away from the placeholders.
- **Suggestion list open:** Monaco hides ghost text anyway, so a request would be wasted.
- **Text selected:** there is nothing to complete.
- **Compose busy at the cursor:** the Compose box or a change under review is in that area.

## Modes

The `[ui.completion]` settings pick when each layer runs, and how long a pause in typing must be before it asks.

| Key | Default | Values |
| :--- | :--- | :--- |
| `bqpls` | `"automatic"` | `"automatic"`, `"off"` |
| `ai` | `"on_request"` | `"automatic"`, `"on_request"`, `"off"` |
| `bqpls_delay` | `"150ms"` | duration from `"0ms"` to `"2s"` |
| `ai_delay` | `"300ms"` | duration from `"100ms"` to `"5s"`; a longer pause sends fewer requests |

- **Automatic:** asks after a pause in typing.
- **On request:** the AI asks only when the user presses ⌥\.
  - That is the default: each request sends up to 20 KiB of the query to the vendor and counts against the account's quota.
  - Quiet by default also suits workplaces that restrict where query text may go.

A toggle in the Query menu and an indicator in the status bar switch the AI mode without opening the settings. The indicator shows `✦ on request`, `✦ auto`, `✦ off`, or `✦ unavailable` with the reason as a tooltip.

The AI layer sends query text to the provider, so the first AI completion in a launch shows the one-time notice Compose uses (see [compose.md](compose.md#privacy-and-first-use)) in the status bar: "Code completion sends text around the cursor to AWS (Kiro)". In automatic mode bqui shows it and makes no request until the user dismisses it, so the first suggestion is never sent before the notice is seen.

## Layer 1: bqpls

bqpls answers LSP 3.18's `textDocument/inlineCompletion` request with suggestions it derives with certainty from the parsed query and the catalog cache, such as the `GROUP BY` expressions of a `SELECT` or the closing `END` of a `CASE`. bqlang has served the suggestions since v1.5.1.

On the bqui side, the editor asks bqpls after a `bqpls_delay` pause (150 ms by default) through the existing bridge (`Bridge.Call`). When bqpls has a suggestion, bqui shows it at once and asks the AI nothing, even in automatic mode. An empty answer passes the turn to the AI layer, if that layer is in automatic mode.

## Layer 2: AI completion

A small Go interface hides the backend, because several real backends exist:

```go
type Source interface {
	Complete(ctx context.Context, req Request) (Suggestion, error)
}
```

The type `Request` holds the text before and after the cursor, the file's base name, and the table block. The type `Suggestion` holds the text and any license references.

### Request flow

1. **Trigger:** the user presses ⌥\, or, in automatic mode, typing pauses for `ai_delay` (300 ms by default).
2. **Context:** up to 10,240 characters before the cursor and 10,240 after, the same limits the Kiro IDE uses. The DDL-like table block from `bqpls/documentTables` (see [compose.md](compose.md#table-metadata)) goes at the top of the text before the cursor, every line made an SQL comment, in at most 4,096 characters. Whole lines are kept, and the query keeps the rest of the 10,240.
3. **Cancel:** at most one request is in flight. A keystroke, a cursor move or a document switch cancels it through its context, and an answer for an older document version is dropped.
4. **Timeout:** 2 s. A later answer is useless for ghost text.
5. **Cache:** the last 20 answers, keyed by a hash of prefix and suffix. Typing over a suggestion character by character reuses it instead of asking again.
6. **Answer:** at most 4 KiB, with CRLF turned into LF and control characters other than tab and newline removed. An empty answer shows nothing.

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

bqui never refreshes a token itself. A refresh can rotate the refresh token and invalidate the copy Kiro stores, which would log the user out of Kiro. When the stored token has expired, bqui asks Kiro to refresh it, then reads the store again. If the store still holds an expired token, the AI layer turns off for the launch with "Kiro login expired: run kiro-cli login".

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

| Input or structure | Bound | At the bound |
| :--- | :--- | :--- |
| Context sent | 10,240 characters before and after the cursor; table block 4,096 characters of that | the outer part of the query, or whole table lines, are cut |
| Requests in flight | 1 | the older one is cancelled |
| Request time | 2 s | cancelled; nothing shown |
| Answer | 4 KiB | dropped; nothing shown |
| Cache | 20 answers | oldest evicted |
| Backoff after errors | 1 s doubling to 60 s | requests skipped until the pause ends |
| Token store read | 1 s busy timeout, once per expiry window | AI layer off with the reason |

## Modules

- bqlang (since v1.5.1): `textDocument/inlineCompletion` in bqpls.
- `internal/complete`: pure logic. Context building, the cache, the merge with bqpls, and the `Source` interface.
- `internal/kiroapi`: token reading and the HTTP client.
- Editor page: a Monaco inline-completions provider. It asks Go through an app message carrying a request ID and document version, and binds ⌘↓ and ⌥\.

## Testing

- **Token store:** fixture SQLite files with fake tokens cover each key name, a missing `profile_arn`, an expired token, a locked database and an unknown schema.
- **HTTP:** a fake server in Go answers with each response row above, slow answers past 2 s, and oversized answers. The VM smoke test uses it to accept, partly accept and reject ghost text with the real keys.
- **Keys:** smoke checks prove that Tab still indents with text selected, still accepts an open suggestion list, and still jumps between snippet placeholders.
- **Live test** (build tag `live`, run by hand): one request with the real token, logging latency.

## To verify

- Which Kiro command refreshes an expired token in the store: `kiro-cli whoami`, starting `kiro-cli acp`, or neither. The test: wait for expiry, run the command, and see whether `expires_at` moves.
- Whether completions spend chat credits. The client lists `CODE_COMPLETIONS` as its own usage type, apart from agentic requests and credits; comparing the usage figures before and after ten requests settles it.
- The Kiro CLI data folder on macOS.
- Latency on the Mac and on the corporate network.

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
