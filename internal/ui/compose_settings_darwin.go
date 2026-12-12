package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
)

// userFileDisabledText says why a setting cannot be saved: the user
// turned the user file off. It is a warning, not an error.
const userFileDisabledText = "the bqlang user file is disabled (" + bqconfig.UserConfigEnv + ")"

// errUserFileDisabled: settings cannot be saved without a user file.
var errUserFileDisabled = errors.New(userFileDisabledText)

// composeOffText is what an open box shows when Compose is turned off.
const composeOffText = string(compose.ErrOff)

// agentsStatusDelay lets a stopped CLI exit before the status reads it.
const agentsStatusDelay = 500 * time.Millisecond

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

	if s.prefs != nil && s.prefs.view != nil {
		s.prefs.reload() // the Settings window shows the new value
	}

	return nil
}

// SetComposeAgent sets the agent setting (Query ▸ Compose Agent).
func (s *Shell) SetComposeAgent(value string) {
	switch err := s.setComposeKeys([]app.UserKey{{Name: "agent", Value: value}}); {
	case errors.Is(err, errUserFileDisabled):
		s.warn("Compose agent: " + userFileDisabledText)
	case err != nil:
		s.fail("Could not set the Compose agent", err)
	}
}

// StopComposeAgents stops every agent CLI now and frees its memory; the
// next Compose starts one again.
func (s *Shell) StopComposeAgents() {
	s.compose.StopAgents()

	if !s.closed {
		s.status("Compose agents stopped.")
	}

	appkit.After(agentsStatusDelay.Seconds(), func() { // app-wide: the open windows
		s.refreshAgentsStatus()

		for _, w := range s.windows {
			w.refreshComposeSegment()
		}
	})
}

// refreshAgentsStatus shows the running agents and their memory in the
// Settings window's Compose section. ps runs off the main thread.
func (a *App) refreshAgentsStatus() {
	if a.prefs == nil || a.prefs.agentsStatus == objc.Nil || a.compose == nil {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		text := agentsStatusText(a.compose.Agents(ctx))

		objc.Main(func() { // app-wide: the Settings window
			if a.prefs != nil && a.prefs.agentsStatus != objc.Nil {
				appkit.SetString(a.prefs.agentsStatus, text)
			}
		})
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

// ComposePrefsState reports the Settings window's Compose section: the
// agent pop-up's selected title and item count, the keep-warm value shown
// (the field's text, or the inherited value it shows as a placeholder),
// and the running-agents line (smoke checks).
func (s *Shell) ComposePrefsState() (agent, keepWarm, status string, agents int) {
	p := s.prefs
	if p == nil || p.pane == nil || p.agentsStatus == objc.Nil {
		return "", "", "", 0
	}

	if row := p.rowFor(p.pane, "ui.compose.agent"); row != nil && row.control != objc.Nil {
		agent = objc.GoString(objc.Msg(row.control, "titleOfSelectedItem"))
		agents = int(objc.Send[int64](row.control, "numberOfItems"))
	}

	if row := p.rowFor(p.pane, "ui.compose.keep_warm"); row != nil && row.control != objc.Nil {
		keepWarm = appkit.StringValue(row.control)
		if keepWarm == "" {
			keepWarm = objc.GoString(objc.Msg(row.control, "placeholderString"))
		}
	}

	return agent, keepWarm, appkit.StringValue(p.agentsStatus), agents
}
