package ui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
)

// errUserFileDisabled: settings cannot be saved without a user file.
var errUserFileDisabled = errors.New("the bqlang user file is disabled (" + bqconfig.UserConfigEnv + ")")

// composeOffText is what an open box shows when Compose is turned off.
const composeOffText = string(compose.ErrOff)

// agentsStatusDelay lets a stopped CLI exit before the status reads it.
const agentsStatusDelay = 500 * time.Millisecond

// composePrefs are the Compose controls of the Settings window.
type composePrefs struct {
	agent, keepWarm  objc.ID // pop-up buttons
	schemas, format  objc.ID // check boxes
	status           objc.ID // running agents and their memory
	agents, keepings []compose.Choice
}

// composeRows builds the Compose section of the Settings window.
func (s *Shell) composeRows(p *prefsWindow) [][]objc.ID {
	c := &composePrefs{}
	p.compose = c

	c.agent = appkit.PopUp(nil, 0, nil)
	c.keepWarm = appkit.PopUp(nil, 0, nil)
	c.schemas = appkit.Checkbox("Send table schemas with the query", true, nil)
	c.format = appkit.Checkbox("Format results like the query", true, nil)
	c.status = appkit.SecondaryLabel("")
	stop := appkit.Button("Stop Agents Now", s.StopComposeAgents)

	return [][]objc.ID{
		{appkit.BoldLabel("Compose", 0), appkit.GridEmptyCell()},
		{appkit.Label("Agent:", 0), c.agent},
		{appkit.Label("Keep agent running:", 0), c.keepWarm},
		{appkit.GridEmptyCell(), c.schemas},
		{appkit.GridEmptyCell(), c.format},
		{appkit.GridEmptyCell(), c.status},
		{appkit.GridEmptyCell(), stop},
	}
}

// showComposePrefs fills the Compose controls from the settings in use.
func (s *Shell) showComposePrefs(c *composePrefs) {
	set := s.compose.Settings()

	c.agents = compose.AgentChoices(set)
	c.keepings = compose.KeepWarmChoices(set.KeepWarm)

	appkit.SetPopUpItems(c.agent, titles(c.agents), choiceIndex(c.agents, set.Agent))
	appkit.SetPopUpItems(c.keepWarm, titles(c.keepings), choiceIndex(c.keepings, compose.FormatDuration(set.KeepWarm)))
	appkit.SetChecked(c.schemas, set.SendSchemas)
	appkit.SetChecked(c.format, set.FormatResult)
	s.refreshAgentsStatus()
}

func titles(cs []compose.Choice) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Title
	}

	return out
}

func choiceIndex(cs []compose.Choice, value string) int {
	return max(slices.IndexFunc(cs, func(c compose.Choice) bool { return c.Value == value }), 0)
}

// composePrefsKeys are the [ui.compose] keys whose controls differ from
// the settings in use; only those are written.
func (s *Shell) composePrefsKeys(c *composePrefs) []app.UserKey {
	set := s.compose.Settings()

	var keys []app.UserKey

	if i := appkit.PopUpIndex(c.agent); i >= 0 && i < len(c.agents) && c.agents[i].Value != set.Agent {
		keys = append(keys, app.UserKey{Name: "agent", Value: c.agents[i].Value})
	}

	if i := appkit.PopUpIndex(c.keepWarm); i >= 0 && i < len(c.keepings) && c.keepings[i].Value != compose.FormatDuration(set.KeepWarm) {
		keys = append(keys, app.UserKey{Name: "keep_warm", Value: c.keepings[i].Value})
	}

	if on := appkit.Checked(c.schemas); on != set.SendSchemas {
		keys = append(keys, app.UserKey{Name: "send_schemas", Value: on})
	}

	if on := appkit.Checked(c.format); on != set.FormatResult {
		keys = append(keys, app.UserKey{Name: "format_result", Value: on})
	}

	return keys
}

// setComposeKeys writes [ui.compose] keys to the user file and applies
// them, as if the user had edited the file.
func (s *Shell) setComposeKeys(keys []app.UserKey) error {
	if len(keys) == 0 {
		return nil
	}

	path := s.opts.Config.UserConfigPath()
	if path == "" {
		return errUserFileDisabled
	}

	if err := app.SetUserKeys(path, "ui.compose", keys); err != nil {
		return err
	}

	_ = s.opts.Config.Invalidate()
	s.ApplyUserSettings()

	return nil
}

// SetComposeAgent sets the agent setting (Query ▸ Compose Agent).
func (s *Shell) SetComposeAgent(value string) {
	if err := s.setComposeKeys([]app.UserKey{{Name: "agent", Value: value}}); err != nil {
		s.warn("Compose agent: " + err.Error())
	}
}

// StopComposeAgents stops every agent CLI now and frees its memory; the
// next Compose starts one again.
func (s *Shell) StopComposeAgents() {
	s.compose.StopAgents()
	s.status("Compose agents stopped.")

	appkit.After(agentsStatusDelay.Seconds(), func() {
		s.refreshAgentsStatus()
		s.refreshComposeSegment()
	})
}

// refreshAgentsStatus shows the running agents and their memory in the
// Settings window. ps runs off the main thread.
func (s *Shell) refreshAgentsStatus() {
	if s.prefs == nil || s.prefs.compose == nil {
		return
	}

	label := s.prefs.compose.status

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		text := agentsStatusText(s.compose.Agents(ctx))

		objc.Main(func() { appkit.SetString(label, text) }) // app-wide: the Settings window
	}()
}

func agentsStatusText(agents []compose.AgentStatus) string {
	if len(agents) == 0 {
		return "No agent running."
	}

	parts := make([]string, 0, len(agents))

	for _, a := range agents {
		p := a.Name + " running"
		if a.Bytes > 0 {
			p += ", " + compose.FormatMiB(a.Bytes)
		}

		parts = append(parts, p)
	}

	return strings.Join(parts, "; ") + "."
}

// composeAgentMenu is Query ▸ Compose Agent: the agent setting as checked
// items, and Stop Agents Now.
func (s *Shell) composeAgentMenu() appkit.MenuItem {
	set := compose.DefaultSettings()
	if s.compose != nil {
		set = s.compose.Settings()
	}

	choices := compose.AgentChoices(set)
	items := make([]appkit.MenuItem, 0, len(choices)+2)

	for _, c := range choices {
		items = append(items, appkit.MenuItem{
			Title:   c.Title,
			Run:     func() { s.SetComposeAgent(c.Value) },
			Checked: func() bool { return s.compose != nil && s.compose.Settings().Agent == c.Value },
		})
	}

	items = append(items, appkit.MenuItem{}, appkit.MenuItem{
		Title: "Stop Agents Now", Symbol: "stop.circle", Run: s.StopComposeAgents,
		Enabled: func() bool { return s.compose != nil && s.compose.Running() },
	})

	return appkit.MenuItem{Title: "Compose Agent", Symbol: "cpu", Submenu: &appkit.Menu{Title: "Compose Agent", Items: items}}
}

// ComposePrefsState reports the Compose controls of the Settings window:
// the selected agent and keep-warm titles, the agent count, and the
// status line (smoke checks).
func (s *Shell) ComposePrefsState() (agent, keepWarm, status string, agents int) {
	if s.prefs == nil || s.prefs.compose == nil {
		return "", "", "", 0
	}

	c := s.prefs.compose
	title := func(p objc.ID) string { return objc.GoString(objc.Msg(p, "titleOfSelectedItem")) }

	return title(c.agent), title(c.keepWarm), objc.GoString(objc.Msg(c.status, "stringValue")),
		int(objc.Send[int64](c.agent, "numberOfItems"))
}
