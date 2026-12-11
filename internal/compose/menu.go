package compose

import (
	"slices"

	"github.com/paulourio/bqui/internal/acp"
)

// MenuAction is what an entry of the status bar's Compose menu does.
type MenuAction int

// Menu actions.
const (
	MenuNone        MenuAction = iota // a header or a note
	MenuModel                         // select Value as the model of Agent
	MenuAgent                         // set the agent setting to Value
	MenuStop                          // stop the agent CLIs now
	MenuSettings                      // open the Settings window
	MenuGhostMode                     // set [ui.completion] ai to Value
	MenuGhostSource                   // set [ui.completion] ai_source to Value
)

// MenuItem is one entry of the status bar's Compose menu.
type MenuItem struct {
	Title     string
	Action    MenuAction
	Value     string // the model ID or agent setting
	Effort    string // with MenuModel, the level Kiro takes through its option
	Agent     string // the profile a model belongs to
	Checked   bool
	Enabled   bool
	Separator bool
	// Items is the entry's submenu: a model's effort levels. An entry
	// with Items has no action of its own.
	Items []MenuItem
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
		key, fail, models, used = "", f, nil, Pick{}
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

		cur := used // the agent's own default, as its last session reported
		if p.Model != "" {
			cur = profileModel(models, p)
		}

		name := pickName(models, cur)

		title = icon + p.Name
		if name != "" {
			title += " · " + name
		}

		items = append(items, MenuItem{Title: p.Name + " model"})
		items = append(items, modelItems(models, key, cur)...)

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

// Ghost text's AI modes, the values of [ui.completion] ai.
const (
	GhostOff       = "off"
	GhostOnRequest = "on_request"
	GhostAutomatic = "automatic"
)

// ghostModes are the modes in menu order. Off hides all ghost text, local
// included; On Request, the default, shows local ghost text and asks the
// AI on ⌃\; Automatic also asks it after a typing pause.
var ghostModes = []Choice{{GhostOff, "Off"}, {GhostOnRequest, "On Request"}, {GhostAutomatic, "Automatic"}}

// ghostSources are the values of [ui.completion] ai_source: the Compose
// agent, the default, and Kiro's autocomplete API.
var ghostSources = []Choice{{"compose", "Compose Agent"}, {"kiro_api", "Kiro Autocomplete API"}}

// GhostMenu is the Ghost Text submenu that the Compose pull-down and
// Query ▸ Ghost Text share, with mode and source checked. A reason AI
// ghost text is unavailable leads it as a note.
func GhostMenu(mode, source, unavailable string) MenuItem {
	m := MenuItem{Title: "Ghost Text", Enabled: true}

	if unavailable != "" && mode != GhostOff {
		m.Items = append(m.Items, MenuItem{Title: "Unavailable: " + unavailable}, MenuItem{Separator: true})
	}

	for _, c := range ghostModes {
		m.Items = append(m.Items, MenuItem{Title: c.Title, Action: MenuGhostMode, Value: c.Value, Checked: c.Value == mode, Enabled: true})
	}

	m.Items = append(m.Items, MenuItem{Separator: true}, MenuItem{Title: "Source"})

	for _, c := range ghostSources {
		m.Items = append(m.Items, MenuItem{Title: c.Title, Action: MenuGhostSource, Value: c.Value, Checked: c.Value == source, Enabled: true})
	}

	return m
}

// WithGhost puts the Ghost Text submenu g after the agent choices, before
// Stop Agents Now.
func (m StatusMenu) WithGhost(g MenuItem) StatusMenu {
	at := len(m.Items)

	for i, it := range slices.Backward(m.Items) {
		if it.Separator {
			at = i

			break
		}
	}

	m.Items = slices.Insert(slices.Clone(m.Items), at, MenuItem{Separator: true}, g)

	return m
}

// modelItems are the menu's models of the agent profile key, with cur
// checked. A model with effort levels is a submenu of its levels,
// checked when one of them is cur.
func modelItems(models []acp.Model, key string, cur Pick) []MenuItem {
	var items []MenuItem

	for _, f := range Families(models) {
		if len(f.Levels) == 0 {
			items = append(items, MenuItem{
				Title: f.Name, Action: MenuModel, Value: f.ID, Agent: key, Checked: f.ID == cur.Model, Enabled: true,
			})

			continue
		}

		it := MenuItem{Title: f.Name, Enabled: true, Items: make([]MenuItem, 0, len(f.Levels))}

		for _, l := range f.Levels {
			p := normalize(models, l.pick())
			it.Items = append(it.Items, MenuItem{
				Title: l.Name, Action: MenuModel, Value: p.Model, Effort: p.Effort, Agent: key, Checked: l.is(cur), Enabled: true,
			})
			it.Checked = it.Checked || l.is(cur)
		}

		items = append(items, it)
	}

	return items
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
