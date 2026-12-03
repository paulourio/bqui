package compose

import "github.com/paulourio/bqui/internal/acp"

// MenuAction is what an entry of the status bar's Compose menu does.
type MenuAction int

// Menu actions.
const (
	MenuNone     MenuAction = iota // a header or a note
	MenuModel                      // select Value as the model of Agent
	MenuAgent                      // set the agent setting to Value
	MenuStop                       // stop the agent CLIs now
	MenuSettings                   // open the Settings window
)

// MenuItem is one entry of the status bar's Compose menu.
type MenuItem struct {
	Title     string
	Action    MenuAction
	Value     string // the model ID or agent setting
	Agent     string // the profile a model belongs to
	Checked   bool
	Enabled   bool
	Separator bool
}

// HealthInfo summarizes Compose's cached state for the status bar health
// popover without starting or probing any CLI process.
type HealthInfo struct {
	Disabled     bool
	Fail         string
	ActiveName   string
	RunningCount int
}

// Health returns Compose's current cached health status (non-blocking).
func (s *Service) Health() HealthInfo {
	s.mu.Lock()
	set := s.settings
	key := set.Agent

	if key == AgentAuto {
		key = s.lastKey
	}

	fail := s.failures[key]
	if f := s.failures[AgentAuto]; f != "" && set.Agent == AgentAuto {
		key, fail = "", f
	}

	runningCount := 0
	for _, r := range s.running {
		if r.sup.Pid() != 0 {
			runningCount++
		}
	}
	s.mu.Unlock()

	if set.Agent == AgentOff {
		return HealthInfo{Disabled: true}
	}

	name := ""
	if key != "" {
		name = profile(set, key).Name
	}

	return HealthInfo{
		Fail:         fail,
		ActiveName:   name,
		RunningCount: runningCount,
	}
}

// StatusMenu is the status bar's Compose segment.
type StatusMenu struct {
	// Title is what the segment shows, such as "✦ Kiro · Claude Haiku
	// 4.5", or "✕ Compose" while the agent cannot start (display only).
	Title string
	// Blocked says why the agent cannot start ("" when it can).
	Blocked string
	// Items is the menu: the models of the agent in use, the agent
	// choices, Stop Agents Now and Compose Settings.
	Items []MenuItem
}

// StatusMenu returns the status bar's Compose segment. It reads only what
// bqui already knows, so it never blocks: the models are those the
// agent's last session offered, and an "auto" agent is the one the last
// box used.
func (s *Service) StatusMenu() StatusMenu {
	s.mu.Lock()
	set := s.settings
	key := set.Agent

	if key == AgentAuto {
		key = s.lastKey
	}

	models, used := s.models[key], s.current[key]

	fail := s.failures[key]
	if f := s.failures[AgentAuto]; f != "" && set.Agent == AgentAuto {
		// auto found no CLI at all: the agent the last box used is gone
		// too, so the segment names none.
		key, fail, models, used = "", f, nil, ""
	}
	s.mu.Unlock()

	// ✕ while the agent's CLI could not start (not logged in, not found,
	// broken); the menu's first line says why.
	var blocked string
	if fail != "" && set.Agent != AgentOff {
		blocked = fail
	}

	icon := "✦ "
	if blocked != "" {
		icon = "✕ "
	}

	title := icon + "Compose"

	var items []MenuItem

	if blocked != "" {
		items = append(items, MenuItem{Title: blocked}, MenuItem{Separator: true})
	}

	switch {
	case set.Agent == AgentOff:
		title = "✦ Compose off"
	case key != "":
		p := profile(set, key)

		cur := p.Model
		if cur == "" {
			cur = used // the agent's own default, as its last session reported
		}

		name := modelName(models, cur)

		title = icon + p.Name
		if name != "" {
			title += " · " + name
		}

		items = append(items, MenuItem{Title: p.Name + " model"})

		for _, m := range models {
			items = append(items, MenuItem{
				Title: modelName(models, m.ID), Action: MenuModel, Value: m.ID, Agent: key,
				Checked: m.ID == cur, Enabled: true,
			})
		}

		if len(models) == 0 {
			if name == "" {
				name = "The agent's default"
			}

			items = append(items,
				MenuItem{Title: name, Checked: true},
				MenuItem{Title: "Other models show after the first Compose"})
		}

		items = append(items, MenuItem{Separator: true})
	}

	items = append(items, MenuItem{Title: "Agent"})

	for _, c := range AgentChoices(set) {
		items = append(items, MenuItem{Title: c.Title, Action: MenuAgent, Value: c.Value, Checked: c.Value == set.Agent, Enabled: true})
	}

	return StatusMenu{Title: title, Blocked: blocked, Items: append(items,
		MenuItem{Separator: true},
		MenuItem{Title: "Stop Agents Now", Action: MenuStop, Enabled: s.Running()},
		MenuItem{Title: "Compose Settings…", Action: MenuSettings, Enabled: true},
	)}
}

// modelName is the agent's name for model id, or the id itself.
func modelName(models []acp.Model, id string) string {
	for _, m := range models {
		if m.ID == id && m.Name != "" {
			return m.Name
		}
	}

	return id
}
