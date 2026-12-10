package compose

import (
	"errors"
	"fmt"
)

// Key describes one [ui.compose] key for the Settings window and the
// generated settings doc. ParseSettings reads the same keys through the
// same checks, so the window cannot accept a value Compose rejects.
type Key struct {
	Name, Title, Description string
	// Kind is "enum" (agent), "bool", "duration", "path", "path_list" or
	// "table" (agents, edited in the TOML view).
	Kind string
	// Values says in words what the key accepts (the doc's Values column).
	Values string
	// Default is the value as the file spells it; nil for none.
	Default any
	// Check validates a value as the file holds it.
	Check func(v any) error
}

// Keys lists the [ui.compose] keys in the order the window shows them.
func Keys() []Key {
	timeout := func(v any) error {
		_, err := asTimeout(v, 0)

		return err
	}
	flag := func(v any) error {
		_, err := asFlag(v, false)

		return err
	}

	return []Key{
		{
			Name: "agent", Title: "Agent", Kind: "enum", Default: AgentAuto,
			Description: "The CLI that answers Compose boxes; auto tries Kiro, then Antigravity, then Codex.",
			Values:      "`\"auto\"`, `\"kiro\"`, `\"agy\"`, `\"codex\"`, a key under `[ui.compose.agents]`, or `\"off\"`",
			Check: func(v any) error {
				s, err := asString(v)
				if err == nil && s == "" {
					err = errors.New("use auto, off, kiro, agy, codex or a key under [ui.compose.agents]")
				}

				return err
			},
		},
		{
			Name: "keep_warm", Title: "Keep Warm", Kind: "duration", Default: "30m",
			Description: "How long an agent CLI keeps running after its last box closes; 0s stops it at once.",
			Values:      fmt.Sprintf("duration from `\"0s\"` to `%q`", FormatDuration(MaxKeepWarm)),
			Check: func(v any) error {
				_, err := asKeepWarm(v)

				return err
			},
		},
		{
			Name: "send_schemas", Title: "Send Table Schemas", Kind: "bool", Default: true,
			Description: "Send the metadata of the query's tables with each request.",
			Values:      "`true` or `false`", Check: flag,
		},
		{
			Name: "format_result", Title: "Format Results", Kind: "bool", Default: true,
			Description: "Format an answer with bqlang's formatter; one that does not parse stays as written.",
			Values:      "`true` or `false`", Check: flag,
		},
		{
			Name: "tools", Title: "Agent Tools", Kind: "bool", Default: true,
			Description: "Give the agent read-only describe_table and search_tables tools over MCP to look up schemas the prompt lacks.",
			Values:      "`true` or `false`", Check: flag,
		},
		{
			Name: "first_text_timeout", Title: "First Text Timeout", Kind: "duration", Default: "60s",
			Description: "How long a request waits for the first text of an answer.",
			Values:      timeoutValues, Check: timeout,
		},
		{
			Name: "silence_timeout", Title: "Silence Timeout", Kind: "duration", Default: "30s",
			Description: "How long a request waits between chunks of an answer.",
			Values:      timeoutValues, Check: timeout,
		},
		{
			Name: "total_timeout", Title: "Total Timeout", Kind: "duration", Default: "180s",
			Description: "How long a whole answer may take.",
			Values:      timeoutValues, Check: timeout,
		},
		{
			Name: "rules", Title: "Rules File", Kind: "path",
			Description: "A file of your own rules added to every request, at most 64 KiB; ~/ is the home folder.",
			Values:      "a file path",
			Check: func(v any) error {
				_, err := asString(v)

				return err
			},
		},
		{
			Name: "path", Title: "Search Path", Kind: "path_list",
			Description: "Folders searched first for the agent CLIs and put first on their PATH, which an app started from Finder lacks; ~/ is the home folder.",
			Values:      fmt.Sprintf("list of at most %d absolute folders, such as `[\"~/.local/bin\"]`", MaxPathDirs),
			Check: func(v any) error {
				_, err := asPathList(v)

				return err
			},
		},
		{
			Name: "agents", Title: "Agents", Kind: "table",
			Description: "Profiles by key: command (a list such as [\"/usr/local/bin/kiro-cli\", \"acp\"]), model, and effort (none, minimal, low, medium, high, xhigh, max or ultra) for a model with levels (ghost text always uses low); kiro, agy and codex override the built-in ones.",
			Values:      "tables `[ui.compose.agents.<key>]`",
			Check: func(v any) error {
				if _, w := parseAgents(v); len(w) > 0 {
					return errors.New(w[0])
				}

				return nil
			},
		},
	}
}

var timeoutValues = fmt.Sprintf("duration from `%q` to `%q`", FormatDuration(minTimeout), FormatDuration(maxTimeout))

// AgentValues lists the agent setting's values for the user file's [ui]
// table: auto, the built-in profiles, the user's own profiles, off.
func AgentValues(ui map[string]any) []string {
	s, _ := ParseSettings(ui)
	choices := AgentChoices(s)

	out := make([]string, len(choices))
	for i, c := range choices {
		out[i] = c.Value
	}

	return out
}
