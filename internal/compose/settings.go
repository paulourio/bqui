package compose

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Default timeouts of a request (docs/compose.md, Timeouts).
const (
	DefaultFirstText = 60 * time.Second
	DefaultSilence   = 30 * time.Second
	DefaultTotal     = 180 * time.Second
	// DefaultKeepWarm is how long an agent CLI stays running after its
	// last box closes. A warm Kiro holds about 400 MiB, Antigravity about
	// 190 MiB; a cold start costs about 1.3 s.
	DefaultKeepWarm = 30 * time.Minute
	// MaxKeepWarm bounds keep_warm.
	MaxKeepWarm = 24 * time.Hour
)

// Timeout settings must lie in this range.
const (
	minTimeout = time.Second
	maxTimeout = 30 * time.Minute
)

// Agent names with a meaning of their own in the agent setting.
const (
	AgentAuto = "auto"
	AgentOff  = "off"
)

// Settings is the [ui.compose] table of the user file. A folder's
// configuration never reaches it: it chooses which program bqui runs.
type Settings struct {
	// Agent is "auto", "off", a built-in profile key or a key of Agents.
	Agent                     string
	FirstText, Silence, Total time.Duration
	SendSchemas               bool
	FormatResult              bool
	// Tools gives the agent read-only describe_table and search_tables MCP
	// tools through session/new (default true).
	Tools bool
	// KeepWarm is how long an agent stays running after its last box
	// closes; 0 stops it at once.
	KeepWarm time.Duration
	// Rules is the path of the user's rules file, or "".
	Rules string
	// Path lists absolute folders, in order, searched for the agent
	// binaries before the login shell and put first on each agent's PATH.
	Path []string
	// Agents overrides or adds profiles, by key.
	Agents map[string]AgentSettings
}

// AgentSettings is one [ui.compose.agents.<key>] table.
type AgentSettings struct {
	// Command is the program and its arguments; nil keeps the profile's.
	Command []string
	// Model is the model to select; "" keeps the profile's default. It is
	// a model ID the agent lists or, for a model listed per effort level,
	// the levels' shared ID (Family.ID).
	Model string
	// Effort is the model's level, one of Efforts; "" picks "high".
	// Models without levels ignore it.
	Effort string
}

// DefaultSettings is Compose with no [ui.compose] table.
func DefaultSettings() Settings {
	return Settings{
		Agent:        AgentAuto,
		FirstText:    DefaultFirstText,
		Silence:      DefaultSilence,
		Total:        DefaultTotal,
		SendSchemas:  true,
		FormatResult: true,
		Tools:        true,
		KeepWarm:     DefaultKeepWarm,
	}
}

// ParseSettings reads [ui.compose] from the user file's [ui] table. An
// invalid or unknown key is reported as a warning and keeps its default,
// as with [ui.editor].
func ParseSettings(ui map[string]any) (Settings, []string) {
	s := DefaultSettings()
	table, _ := ui["compose"].(map[string]any)

	var warnings []string

	warn := func(key string, err error) {
		warnings = append(warnings, fmt.Sprintf("[ui.compose] %s: %v", key, err))
	}

	for _, k := range slices.Sorted(maps.Keys(table)) {
		v := table[k]

		var err error

		switch k {
		case "agent":
			s.Agent, err = asString(v)
		case "first_text_timeout":
			s.FirstText, err = asTimeout(v, DefaultFirstText)
		case "silence_timeout":
			s.Silence, err = asTimeout(v, DefaultSilence)
		case "total_timeout":
			s.Total, err = asTimeout(v, DefaultTotal)
		case "send_schemas":
			s.SendSchemas, err = asFlag(v, true)
		case "format_result":
			s.FormatResult, err = asFlag(v, true)
		case "tools":
			s.Tools, err = asFlag(v, true)
		case "keep_warm":
			s.KeepWarm, err = asKeepWarm(v)
		case "rules":
			s.Rules, err = asString(v)
		case "path":
			s.Path, err = asPathList(v)
		case "agents":
			var w []string

			s.Agents, w = parseAgents(v)
			warnings = append(warnings, w...)
		default:
			err = errors.New("unknown option")
		}

		if err != nil {
			warn(k, err)
		}
	}

	if s.Agent == "" {
		s.Agent = AgentAuto
	}

	if s.Agent != AgentAuto && s.Agent != AgentOff && builtin(s.Agent) == nil {
		if _, ok := s.Agents[s.Agent]; !ok {
			warn("agent", fmt.Errorf("no profile %q: use auto, off, kiro, agy or a key under [ui.compose.agents]", s.Agent))
			s.Agent = AgentAuto
		}
	}

	return s, warnings
}

func parseAgents(v any) (map[string]AgentSettings, []string) {
	table, ok := v.(map[string]any)
	if !ok {
		return nil, []string{fmt.Sprintf("[ui.compose] agents: use a table such as [ui.compose.agents.kiro], not %v", v)}
	}

	out := map[string]AgentSettings{}

	var warnings []string

	for _, key := range slices.Sorted(maps.Keys(table)) {
		warn := func(field string, err error) {
			warnings = append(warnings, fmt.Sprintf("[ui.compose.agents.%s] %s: %v", key, field, err))
		}

		entry, ok := table[key].(map[string]any)
		if !ok || key == AgentAuto || key == AgentOff {
			warn("", errors.New("not a usable profile table"))

			continue
		}

		var (
			a          AgentSettings
			badCommand bool
		)

		for _, field := range slices.Sorted(maps.Keys(entry)) {
			var err error

			switch field {
			case "command":
				a.Command, err = asCommand(entry[field])
				badCommand = err != nil
			case "model":
				a.Model, err = asString(entry[field])
			case "effort":
				a.Effort, err = asEffort(entry[field])
			default:
				err = errors.New("unknown option")
			}

			if err != nil {
				warn(field, err)
			}
		}

		if builtin(key) == nil && a.Command == nil {
			if !badCommand {
				warn("command", errors.New("a new profile needs a command"))
			}

			continue
		}

		out[key] = a
	}

	return out, warnings
}

func asString(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("use a string, not %v", v)
	}

	return s, nil
}

func asEffort(v any) (string, error) {
	e, err := asString(v)
	if err != nil || e == "" || slices.Contains(Efforts, e) {
		return e, err
	}

	return "", fmt.Errorf("use %s, not %q", strings.Join(Efforts, ", "), e)
}

func asFlag(v any, def bool) (bool, error) {
	b, ok := v.(bool)
	if !ok {
		return def, fmt.Errorf("use true or false, not %v", v)
	}

	return b, nil
}

func asTimeout(v any, def time.Duration) (time.Duration, error) {
	s, ok := v.(string)
	if !ok {
		return def, fmt.Errorf(`use a duration such as "60s", not %v`, v)
	}

	d, err := time.ParseDuration(s)
	if err != nil || d < minTimeout || d > maxTimeout {
		return def, fmt.Errorf("use a duration from %s to %s, not %q", minTimeout, maxTimeout, s)
	}

	return d, nil
}

// asKeepWarm reads keep_warm: a duration from 0 (stop when the box
// closes) to MaxKeepWarm.
func asKeepWarm(v any) (time.Duration, error) {
	s, ok := v.(string)
	if !ok {
		return DefaultKeepWarm, fmt.Errorf(`use a duration such as "30m", or "0s" to stop when the box closes, not %v`, v)
	}

	d, err := time.ParseDuration(s)
	if err != nil || d < 0 || d > MaxKeepWarm {
		return DefaultKeepWarm, fmt.Errorf("use a duration from 0s to %s, not %q", MaxKeepWarm, s)
	}

	return d, nil
}

// MaxPathDirs bounds the path setting.
const MaxPathDirs = 64

// asPathList reads the path setting: a list of absolute folders, "~/"
// meaning the home folder. The TOML file gives []any, the Settings
// window []string.
func asPathList(v any) ([]string, error) {
	var items []any

	switch l := v.(type) {
	case []any:
		items = l
	case []string:
		for _, s := range l {
			items = append(items, s)
		}
	default:
		return nil, fmt.Errorf(`use a list of folders such as ["~/.local/bin", "/opt/homebrew/bin"], not %v`, v)
	}

	if len(items) > MaxPathDirs {
		return nil, fmt.Errorf("use at most %d folders, not %d", MaxPathDirs, len(items))
	}

	out := make([]string, 0, len(items))

	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("every folder must be a string, not %v", item)
		}

		dir, err := expandHome(s)
		if err != nil {
			return nil, err
		}

		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("use an absolute folder or one under ~/, not %q", s)
		}

		if !slices.Contains(out, filepath.Clean(dir)) {
			out = append(out, filepath.Clean(dir))
		}
	}

	return out, nil
}

// expandHome replaces a leading "~/" with the home folder.
func expandHome(s string) (string, error) {
	rest, ok := strings.CutPrefix(s, "~/")
	if !ok {
		return s, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, rest), nil
}

func asCommand(v any) ([]string, error) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, fmt.Errorf(`use a list such as ["/usr/local/bin/kiro-cli", "acp"], not %v`, v)
	}

	out := make([]string, 0, len(list))

	for _, item := range list {
		s, ok := item.(string)
		if !ok || s == "" {
			return nil, fmt.Errorf("every word of the command must be a non-empty string, not %v", item)
		}

		out = append(out, s)
	}

	return out, nil
}
