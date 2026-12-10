package compose

import "slices"

// Kind says how bqui isolates a CLI from the user's own setup.
type Kind int

// Profile kinds.
const (
	// KindOther is a configured ACP agent bqui cannot isolate; the brief
	// goes in the first prompt.
	KindOther Kind = iota
	KindKiro
	KindAntigravity
	KindCodex
)

// Profile is one agent bqui can run: how to launch it, its fast default
// model, and how to isolate it.
type Profile struct {
	// Key is "kiro", "agy", "codex" or a key under [ui.compose.agents].
	Key string
	// Name is the box's name for it, such as "Kiro".
	Name string
	Kind Kind
	// Command is the program and its arguments. Command[0] is a bare name
	// to look up, or an absolute path from the settings.
	Command []string
	// Model is the model to select, as AgentSettings.Model names it; ""
	// keeps the agent's default.
	Model string
	// Effort is Model's effort level (AgentSettings.Effort).
	Effort string
	// Fallback is the model selected, without a warning, when the agent
	// does not list Model: a built-in default some accounts lack. It is
	// "" once the settings name a model.
	Fallback string
	// Provider is who receives the query, for the privacy notice.
	Provider string
	// Login is the command that logs the CLI in, shown when it is not.
	Login string
	// Path lists the folders of the path setting: searched first for
	// Command[0] and put first on the CLI's PATH.
	Path []string
}

var builtins = []Profile{
	{
		Key: "kiro", Name: "Kiro", Kind: KindKiro, Command: []string{"kiro-cli", "acp"},
		Model: "claude-haiku-5.5", Effort: "high", Fallback: "claude-haiku-4.5",
		Provider: "AWS", Login: "kiro-cli login",
	},
	{
		Key: "agy", Name: "Antigravity", Kind: KindAntigravity, Command: []string{"agy", "acp"},
		Model: "gemini-4-hydrogen-low", Provider: "Google", Login: "agy",
	},
	{
		// codex-acp is the ACP adapter for the Codex CLI
		// (@agentclientprotocol/codex-acp). The default is the cheapest
		// model, GPT-6 Luna ($0.10/$0.50 per million tokens in December
		// 2026), at its highest level: ultra resolves to the nearest level
		// the model lists, max today. GPT-5.6 Luna is the next cheapest.
		Key: "codex", Name: "Codex", Kind: KindCodex, Command: []string{"codex-acp"},
		Model: "gpt-6-luna", Effort: "ultra", Fallback: "gpt-5.6-luna",
		Provider: "OpenAI", Login: "codex login",
	},
}

func builtin(key string) *Profile {
	for i := range builtins {
		if builtins[i].Key == key {
			p := builtins[i]
			p.Command = slices.Clone(p.Command)

			return &p
		}
	}

	return nil
}

// Candidates lists the profiles the agent setting allows, in the order
// detection tries them: for "auto", Kiro before Antigravity (Kiro with
// Haiku answered fastest), then Codex, then any configured agents by key.
// "off" allows none.
func Candidates(s Settings) []Profile {
	switch s.Agent {
	case AgentOff:
		return nil
	case AgentAuto:
		out := make([]Profile, 0, len(builtins)+len(s.Agents))
		for _, b := range builtins {
			out = append(out, profile(s, b.Key))
		}

		var custom []string
		for k := range s.Agents {
			if builtin(k) == nil {
				custom = append(custom, k)
			}
		}

		slices.Sort(custom)

		for _, k := range custom {
			out = append(out, profile(s, k))
		}

		return out
	default:
		return []Profile{profile(s, s.Agent)}
	}
}

// profile is the built-in profile for key with the settings' overrides,
// or a configured agent.
func profile(s Settings, key string) Profile {
	p := builtin(key)
	if p == nil {
		p = &Profile{Key: key, Name: key, Kind: KindOther}
	}

	if a, ok := s.Agents[key]; ok {
		if a.Command != nil {
			p.Command = slices.Clone(a.Command)
		}

		if a.Model != "" {
			p.Model, p.Effort, p.Fallback = a.Model, a.Effort, ""
		} else if a.Effort != "" {
			p.Effort = a.Effort
		}
	}

	p.Path = slices.Clone(s.Path)

	return *p
}
